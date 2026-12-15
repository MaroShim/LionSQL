package engine

import (
	"bytes"
	"compress/gzip"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

// TestRegression_RotatingLogWriterPermissions verifies TASK-SEC-02:
// Rotating log writers (slow query and general logs) must strictly enforce 0600 permissions
// on initial open, reopening, and log rotation ([RULE:PathSecurity]).
func TestRegression_RotatingLogWriterPermissions(t *testing.T) {
	tempDir := t.TempDir()
	logPath := filepath.Join(tempDir, "test_query.log")

	// 1. Initial creation must enforce 0600
	writer, err := NewRotatingLogWriter(logPath, 500)
	if err != nil {
		t.Fatalf("NewRotatingLogWriter failed: %v", err)
	}

	stat, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("failed to stat initial log file: %v", err)
	}
	if stat.Mode().Perm() != 0600 {
		t.Fatalf("expected initial log permission 0600, got %04o", stat.Mode().Perm())
	}

	// 2. Write enough records to trigger rotation (maxBytes = 500)
	entry := map[string]string{
		"query": "SELECT * FROM sensitive_accounts WHERE ssn = '123-45-6789'",
	}
	for i := 0; i < 20; i++ {
		if err := writer.WriteLine(entry); err != nil {
			t.Fatalf("failed to write log line: %v", err)
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatalf("failed to close writer: %v", err)
	}

	// Verify rotated backup file (.1) exists and has 0600 permissions
	backupPath := logPath + ".1"
	backupStat, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("expected rotated backup file %s to exist: %v", backupPath, err)
	}
	if backupStat.Mode().Perm() != 0600 {
		t.Fatalf("expected backup log permission 0600, got %04o", backupStat.Mode().Perm())
	}

	// Verify active log file after rotation also has 0600 permissions
	activeStat, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("expected active log file to exist: %v", err)
	}
	if activeStat.Mode().Perm() != 0600 {
		t.Fatalf("expected active log permission 0600 after rotation, got %04o", activeStat.Mode().Perm())
	}

	// 3. Re-open with relaxed permission (0644) to ensure openFile tightens it to 0600
	if err := os.Chmod(logPath, 0644); err != nil {
		t.Fatalf("failed to chmod 0644: %v", err)
	}
	writer2, err := NewRotatingLogWriter(logPath, 1024)
	if err != nil {
		t.Fatalf("re-opening writer failed: %v", err)
	}
	_ = writer2.Close()

	tightenedStat, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("failed to stat tightened log: %v", err)
	}
	if tightenedStat.Mode().Perm() != 0600 {
		t.Fatalf("log permission was not tightened to 0600: got %04o", tightenedStat.Mode().Perm())
	}
}

func TestRotatingLogWriter_GzipAndWrite(t *testing.T) {
	tempDir := t.TempDir()
	logPath := filepath.Join(tempDir, "lionsql.log")

	w, err := NewRotatingLogWriterWithOptions(logPath, 80, 2, true)
	if err != nil {
		t.Fatalf("NewRotatingLogWriterWithOptions failed: %v", err)
	}
	defer w.Close()

	line := []byte("2026/12/14 23:00:00 [LionSQL] sample log line for gzip rotation test\n")
	for i := 0; i < 6; i++ {
		if _, err := w.Write(line); err != nil {
			t.Fatalf("Write %d failed: %v", i, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	gz1 := logPath + ".1.gz"
	f, err := os.Open(gz1)
	if err != nil {
		t.Fatalf("expected compressed backup %s: %v", gz1, err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip.NewReader failed: %v", err)
	}
	defer gzr.Close()

	decompressed, err := io.ReadAll(gzr)
	if err != nil {
		t.Fatalf("io.ReadAll gzip failed: %v", err)
	}
	if !bytes.Contains(decompressed, []byte("sample log line for gzip rotation test")) {
		t.Fatalf("unexpected decompressed content: %q", string(decompressed))
	}
	if _, err := os.Stat(logPath + ".3.gz"); !os.IsNotExist(err) {
		t.Fatalf("expected at most maxBackups=2 rotated files, got .3.gz")
	}
}

func TestCoordinator_DevMode_QueryErrorGating(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevOut)

	// Default (DevMode = false): [QUERY-ERROR] must NOT be logged
	_, _ = coord.ExecuteSessionSQL("s1", "SELECT * FROM non_existent_table_xyz;")
	if strings.Contains(logBuf.String(), "[QUERY-ERROR]") {
		t.Fatalf("expected no [QUERY-ERROR] in non-dev mode, got %q", logBuf.String())
	}

	// DevMode = true: [QUERY-ERROR] must be logged
	coord.SetDevMode(true)
	_, _ = coord.ExecuteSessionSQL("s1", "SELECT * FROM non_existent_table_xyz;")
	if !strings.Contains(logBuf.String(), "[QUERY-ERROR]") {
		t.Fatalf("expected [QUERY-ERROR] in dev mode, got %q", logBuf.String())
	}
}
