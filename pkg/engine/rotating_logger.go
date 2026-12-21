package engine

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const (
	// DefaultMaxLogFileSize caps log files at 5MB per engineering guidelines ([RULE:BoundedBuffers]).
	DefaultMaxLogFileSize int64 = 5 * 1024 * 1024
	// MaxRotatedBackups specifies maximum rotated historical log files to retain.
	MaxRotatedBackups = 3
)

// RotatingLogWriter manages thread-safe, bounded append-only log files with automatic rolling.
type RotatingLogWriter struct {
	mu          sync.Mutex
	filePath    string
	maxBytes    int64
	maxBackups  int
	compress    bool
	currentSize int64
	file        *os.File
	closed      bool
	closeOnce   sync.Once
	compressWg  sync.WaitGroup
}

// NewRotatingLogWriter creates a new RotatingLogWriter for target file.
func NewRotatingLogWriter(filePath string, maxBytes int64) (*RotatingLogWriter, error) {
	return NewRotatingLogWriterWithOptions(filePath, maxBytes, MaxRotatedBackups, false)
}

// NewRotatingLogWriterWithOptions creates a RotatingLogWriter with configurable backup count and gzip compression.
func NewRotatingLogWriterWithOptions(filePath string, maxBytes int64, maxBackups int, compress bool) (*RotatingLogWriter, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLogFileSize
	}
	if maxBackups <= 0 {
		maxBackups = MaxRotatedBackups
	}
	cleanPath := filepath.Clean(filePath)
	dir := filepath.Dir(cleanPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, fmt.Errorf("failed to create log directory: %w", err)
		}
	}

	w := &RotatingLogWriter{
		filePath:   cleanPath,
		maxBytes:   maxBytes,
		maxBackups: maxBackups,
		compress:   compress,
	}

	if err := w.openFile(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *RotatingLogWriter) openFile() error {
	// [RULE:PathSecurity] Enforce strict 0600 permissions to protect sensitive query data
	f, err := os.OpenFile(w.filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return fmt.Errorf("failed to open log file %q: %w", w.filePath, err)
	}
	_ = os.Chmod(w.filePath, 0600)
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("failed to stat log file %q: %w", w.filePath, err)
	}
	w.file = f
	w.currentSize = fi.Size()
	return nil
}

// FilePath returns the clean path of the managed log file.
func (w *RotatingLogWriter) FilePath() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.filePath
}

// Write implements io.Writer with thread-safe automatic log rotation.
func (w *RotatingLogWriter) Write(p []byte) (int, error) {
	return w.writeBytes(p)
}

// WriteLine serializes any payload to JSON and appends a single newline-delimited record.
func (w *RotatingLogWriter) WriteLine(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("failed to marshal log entry: %w", err)
	}
	data = append(data, '\n')
	_, writeErr := w.writeBytes(data)
	return writeErr
}

func (w *RotatingLogWriter) writeBytes(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return 0, os.ErrClosed
	}

	if w.file == nil {
		if err := w.openFile(); err != nil {
			return 0, err
		}
	}

	entryLen := int64(len(data))
	var compressSrc, compressDst string
	if w.currentSize+entryLen > w.maxBytes {
		var rotErr error
		compressSrc, compressDst, rotErr = w.rotate()
		if rotErr != nil {
			return 0, rotErr
		}
	}

	n, writeErr := w.file.Write(data)
	w.currentSize += int64(n)
	if compressSrc != "" && compressDst != "" {
		w.compressWg.Add(1)
		go func(src, dst string) {
			defer w.compressWg.Done()
			_ = compressLogFile(src, dst)
		}(compressSrc, compressDst)
	}
	return n, writeErr
}

// rotate rolls log files up to maxBackups (.1[.gz], .2[.gz], ...).
// Opens the new staging log file first and checks for errors before renaming or closing the existing file.
// Returns (compressSrc, compressDst, err) so gzip compression runs asynchronously outside w.mu.
func (w *RotatingLogWriter) rotate() (string, string, error) {
	// Ensure any previous rotation's async compression of .1 -> .1.gz has finished before shifting backups.
	w.compressWg.Wait()
	tmpNewPath := w.filePath + ".new"
	// [RULE:PathSecurity] Enforce 0600 on rotated staging log
	f, err := os.OpenFile(tmpNewPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0600)
	if err != nil {
		return "", "", fmt.Errorf("failed to create rotated log file %q: %w", w.filePath, err)
	}
	_ = os.Chmod(tmpNewPath, 0600)

	ext := ""
	if w.compress {
		ext = ".gz"
	}
	for i := w.maxBackups - 1; i >= 1; i-- {
		oldPath := fmt.Sprintf("%s.%d%s", w.filePath, i, ext)
		newPath := fmt.Sprintf("%s.%d%s", w.filePath, i+1, ext)
		if _, err := os.Stat(oldPath); err == nil {
			_ = os.Rename(oldPath, newPath)
		}
	}

	backupPath := fmt.Sprintf("%s.1", w.filePath)
	if err := os.Rename(w.filePath, backupPath); err != nil && !os.IsNotExist(err) {
		_ = f.Close()
		_ = os.Remove(tmpNewPath)
		return "", "", fmt.Errorf("failed to rotate log file %q to %q: %w", w.filePath, backupPath, err)
	}

	if err := os.Rename(tmpNewPath, w.filePath); err != nil {
		_ = os.Rename(backupPath, w.filePath)
		_ = f.Close()
		_ = os.Remove(tmpNewPath)
		return "", "", fmt.Errorf("failed to activate rotated log file %q: %w", w.filePath, err)
	}

	oldFile := w.file
	w.file = f
	w.currentSize = 0
	if oldFile != nil {
		_ = oldFile.Close()
	}

	if w.compress {
		return backupPath, backupPath + ".gz", nil
	}
	return "", "", nil
}

func compressLogFile(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to open rotated log for compression %q: %w", srcPath, err)
	}
	defer func() { _ = src.Close() }()

	tmpDst := dstPath + ".tmp"
	dst, err := os.OpenFile(tmpDst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("failed to create compressed log %q: %w", tmpDst, err)
	}

	gz := gzip.NewWriter(dst)
	if _, err := io.Copy(gz, src); err != nil {
		_ = gz.Close()
		_ = dst.Close()
		_ = os.Remove(tmpDst)
		return fmt.Errorf("failed to compress rotated log %q: %w", srcPath, err)
	}
	if err := gz.Close(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpDst)
		return fmt.Errorf("failed to finalize gzip stream %q: %w", tmpDst, err)
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpDst)
		return fmt.Errorf("failed to close compressed log %q: %w", tmpDst, err)
	}
	if err := os.Rename(tmpDst, dstPath); err != nil {
		_ = os.Remove(tmpDst)
		return fmt.Errorf("failed to activate compressed log %q: %w", dstPath, err)
	}
	_ = os.Remove(srcPath)
	return nil
}

// Close gracefully closes the underlying file handle and waits for any in-flight gzip compression.
func (w *RotatingLogWriter) Close() error {
	var err error
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		if w.file != nil {
			err = w.file.Close()
			w.file = nil
		}
		w.mu.Unlock()
		w.compressWg.Wait()
	})
	return err
}
