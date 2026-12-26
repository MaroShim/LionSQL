package memengine

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/storage"
)

// FsyncPolicy defines the disk synchronization frequency for AOF logs.
type FsyncPolicy int

const (
	// FsyncEverySec syncs the AOF file every second in the background (Redis default, recommended).
	FsyncEverySec FsyncPolicy = iota
	// FsyncAlways syncs the AOF file synchronously on every commit (Zero data loss).
	FsyncAlways
	// FsyncNone lets the operating system handle disk flushing (Maximum throughput).
	FsyncNone
)

// WALOpType represents the type of mutation stored in the WAL.
type WALOpType string

const (
	OpCreateTable   WALOpType = "CREATE_TABLE"
	OpDropTable     WALOpType = "DROP_TABLE"
	OpRenameTable   WALOpType = "RENAME_TABLE"
	OpCreateIndex   WALOpType = "CREATE_INDEX"
	OpDropIndex     WALOpType = "DROP_INDEX"
	OpInsert        WALOpType = "INSERT"
	OpUpdate        WALOpType = "UPDATE"
	OpDelete        WALOpType = "DELETE"
	OpTruncateTable WALOpType = "TRUNCATE_TABLE"
	OpDropPartition WALOpType = "DROP_PARTITION"
	OpAlterTable    WALOpType = "ALTER_TABLE"
)

// WALOp represents a single atomic row or DDL mutation.
type WALOp struct {
	Type        WALOpType            `json:"type" msgpack:"type"`
	Table       string               `json:"table" msgpack:"table"`
	Key         string               `json:"key,omitempty" msgpack:"key,omitempty"`
	Data        []byte               `json:"data,omitempty" msgpack:"data,omitempty"`
	Record      storage.Record       `json:"record,omitempty" msgpack:"record,omitempty"`
	BaseVer     int64                `json:"base_ver,omitempty" msgpack:"base_ver,omitempty"`
	Schema      *storage.TableSchema `json:"schema,omitempty" msgpack:"schema,omitempty"`
	Column      *storage.Column      `json:"column,omitempty" msgpack:"column,omitempty"`
	IndexSchema *storage.IndexSchema `json:"index_schema,omitempty" msgpack:"index_schema,omitempty"`
	IndexName   string               `json:"index_name,omitempty" msgpack:"index_name,omitempty"`
}

// WALRecord represents a committed transaction batch in the AOF log.
type WALRecord struct {
	LSN       int64   `json:"lsn" msgpack:"lsn"`
	TxID      int64   `json:"tx_id" msgpack:"tx_id"`
	Timestamp int64   `json:"ts" msgpack:"ts"`
	Ops       []WALOp `json:"ops" msgpack:"ops"`
}

// WALWriter handles thread-safe append-only logging with configurable fsync policies and MessagePack binary frames.
type WALWriter struct {
	mu           sync.Mutex
	file         *os.File
	path         string
	policy       atomic.Int32
	periodicOnce sync.Once
	stopCh       chan struct{}
	closed       bool
	brokenErr    error
	closeOnce    sync.Once
	bytesTotal   int64
	syncCount    atomic.Int64

	// Group commit state. Lock order: syncMu -> mu.
	// writeSeq is guarded by mu; syncedSeq is guarded by syncMu.
	syncMu    sync.Mutex
	writeSeq  int64
	syncedSeq int64
	syncFn    func(*os.File) error
	writeFn   func(*os.File, []byte) (int, error)
}

// NewWALWriter opens or creates a WAL file at the given path.
func NewWALWriter(path string, policy FsyncPolicy) (*WALWriter, error) {
	cleanPath := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0755); err != nil {
		return nil, fmt.Errorf("failed to create WAL directory: %w", err)
	}

	file, err := os.OpenFile(cleanPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, fmt.Errorf("failed to open WAL file %s: %w", cleanPath, err)
	}

	stat, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	w := &WALWriter{
		file:       file,
		path:       cleanPath,
		stopCh:     make(chan struct{}),
		bytesTotal: stat.Size(),
	}
	w.SetPolicy(policy)

	return w, nil
}

// SetPolicy atomically updates the fsync policy.
func (w *WALWriter) SetPolicy(policy FsyncPolicy) {
	w.policy.Store(int32(policy))
	if policy == FsyncEverySec {
		w.periodicOnce.Do(func() {
			go w.startPeriodicSync()
		})
	}
}

// Policy returns the current fsync policy.
func (w *WALWriter) Policy() FsyncPolicy {
	return FsyncPolicy(w.policy.Load())
}

// SetHooks configures custom write and sync hooks (e.g. for testing and fault injection).
func (w *WALWriter) SetHooks(writeFn func(*os.File, []byte) (int, error), syncFn func(*os.File) error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writeFn = writeFn
	w.syncFn = syncFn
}

func (w *WALWriter) startPeriodicSync() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if w.Policy() == FsyncEverySec {
				if err := w.syncAll(); err != nil {
					log.Printf("[WAL] periodic sync failed: %v", err)
				}
			}
		case <-w.stopCh:
			return
		}
	}
}

// Append writes a binary MessagePack length-prefixed frame to the WAL file
// and synchronizes to disk if the policy is FsyncAlways.
func (w *WALWriter) Append(rec WALRecord) error {
	seq, err := w.writeFrame(rec)
	if err != nil {
		return err
	}
	return w.syncForPolicy(seq, false)
}

// walFrameHeaderSize is the 8-byte header size for each WAL frame:
// walBinaryMagic is the 1-byte version magic for pure binary WAL frames (Invariant 13).
// Frames starting with 0x02 use pure binary streaming encoding; older frames fallback to MessagePack.
const walBinaryMagic = 0x02

// MarshalWALRecordBinary encodes a WALRecord into high-performance zero-reflection binary format.
// Frame format:
//   [1B Magic: 0x02]
//   [8B LSN][8B TxID][8B Timestamp][4B OpCount]
//   Per Op:
//     [1B OpType]
//     [2B TableLen][N bytes Table]
//     [2B KeyLen][N bytes Key]
//     [8B BaseVer]
//     [4B DataLen][N bytes Data]
//     [1B HasMeta: 0 or 1]
//     (if HasMeta == 1: [4B MetaLen][N bytes JSON-encoded extra fields])
func MarshalWALRecordBinary(rec WALRecord) ([]byte, error) {
	return appendWALRecordBinary(nil, rec)
}

const maxWALFrameSize = 64 * 1024 * 1024 // 64MB cap per tx batch (matches ReplayWAL)

// appendWALRecordBinary appends the binary encoding of rec onto buf and returns the resulting slice.
func appendWALRecordBinary(buf []byte, rec WALRecord) ([]byte, error) {
	// Pre-calculate estimated buffer size and reject oversized payloads before allocation.
	startLen := len(buf)
	size := 1 + 8 + 8 + 8 + 4
	for _, op := range rec.Ops {
		if len(op.Data) > maxWALFrameSize {
			return nil, fmt.Errorf("wal: op data length %d exceeds max frame size (%d)", len(op.Data), maxWALFrameSize)
		}
		opSize := 1 + 2 + len(op.Table) + 2 + len(op.Key) + 8 + 4 + len(op.Data) + 1
		if opSize > maxWALFrameSize-size {
			return nil, fmt.Errorf("wal: record payload exceeds max frame size (%d)", maxWALFrameSize)
		}
		size += opSize
		if op.Schema != nil || op.IndexSchema != nil || op.IndexName != "" || op.Column != nil || op.Record != nil {
			size += 4 + 256 // estimated meta size
		}
	}
	if cap(buf)-len(buf) < size {
		grown := make([]byte, len(buf), len(buf)+size)
		copy(grown, buf)
		buf = grown
	}

	buf = append(buf, walBinaryMagic)
	var numBuf [8]byte

	binary.BigEndian.PutUint64(numBuf[0:8], uint64(rec.LSN))
	buf = append(buf, numBuf[0:8]...)

	binary.BigEndian.PutUint64(numBuf[0:8], uint64(rec.TxID))
	buf = append(buf, numBuf[0:8]...)

	binary.BigEndian.PutUint64(numBuf[0:8], uint64(rec.Timestamp))
	buf = append(buf, numBuf[0:8]...)

	binary.BigEndian.PutUint32(numBuf[0:4], uint32(len(rec.Ops)))
	buf = append(buf, numBuf[0:4]...)

	for _, op := range rec.Ops {
		buf = append(buf, byte(walOpTypeToByte(op.Type)))

		// Table string
		tLen := len(op.Table)
		if tLen > math.MaxUint16 {
			return nil, fmt.Errorf("wal: table name length %d exceeds uint16 max (%d)", tLen, math.MaxUint16)
		}
		binary.BigEndian.PutUint16(numBuf[0:2], uint16(tLen))
		buf = append(buf, numBuf[0:2]...)
		if tLen > 0 {
			buf = append(buf, op.Table...)
		}

		// Key string
		kLen := len(op.Key)
		if kLen > math.MaxUint16 {
			return nil, fmt.Errorf("wal: key length %d exceeds uint16 max (%d)", kLen, math.MaxUint16)
		}
		binary.BigEndian.PutUint16(numBuf[0:2], uint16(kLen))
		buf = append(buf, numBuf[0:2]...)
		if kLen > 0 {
			buf = append(buf, op.Key...)
		}

		// BaseVer
		binary.BigEndian.PutUint64(numBuf[0:8], uint64(op.BaseVer))
		buf = append(buf, numBuf[0:8]...)

		// Data (tuple bytes)
		dLen := len(op.Data)
		if uint64(dLen) > math.MaxUint32 || dLen > maxWALFrameSize {
			return nil, fmt.Errorf("wal: op data length %d exceeds limit (%d)", dLen, maxWALFrameSize)
		}
		binary.BigEndian.PutUint32(numBuf[0:4], uint32(dLen))
		buf = append(buf, numBuf[0:4]...)
		if dLen > 0 {
			buf = append(buf, op.Data...)
		}

		// HasMeta (DDL schemas or non-standard fields)
		if op.Schema != nil || op.IndexSchema != nil || op.IndexName != "" || op.Column != nil || op.Record != nil {
			metaBytes, err := json.Marshal(walOpMeta{
				Record:      op.Record,
				Schema:      op.Schema,
				Column:      op.Column,
				IndexSchema: op.IndexSchema,
				IndexName:   op.IndexName,
			})
			if err != nil {
				return nil, fmt.Errorf("failed to marshal WALOp metadata: %w", err)
			}
			if uint64(len(metaBytes)) > math.MaxUint32 || len(metaBytes) > maxWALFrameSize {
				return nil, fmt.Errorf("wal: metadata length %d exceeds limit (%d)", len(metaBytes), maxWALFrameSize)
			}
			buf = append(buf, 1) // hasMeta = true
			binary.BigEndian.PutUint32(numBuf[0:4], uint32(len(metaBytes)))
			buf = append(buf, numBuf[0:4]...)
			buf = append(buf, metaBytes...)
		} else {
			buf = append(buf, 0) // hasMeta = false
		}
		if len(buf)-startLen > maxWALFrameSize {
			return nil, fmt.Errorf("wal: record payload %d exceeds max frame size (%d)", len(buf)-startLen, maxWALFrameSize)
		}
	}
	return buf, nil
}

type walOpMeta struct {
	Record      storage.Record       `json:"record,omitempty"`
	Schema      *storage.TableSchema `json:"schema,omitempty"`
	Column      *storage.Column      `json:"column,omitempty"`
	IndexSchema *storage.IndexSchema `json:"index_schema,omitempty"`
	IndexName   string               `json:"index_name,omitempty"`
}

func walOpTypeToByte(t WALOpType) byte {
	switch t {
	case OpInsert:
		return 1
	case OpUpdate:
		return 2
	case OpDelete:
		return 3
	case OpCreateTable:
		return 4
	case OpDropTable:
		return 5
	case OpRenameTable:
		return 6
	case OpCreateIndex:
		return 7
	case OpDropIndex:
		return 8
	case OpAlterTable:
		return 9
	case OpTruncateTable:
		return 10
	case OpDropPartition:
		return 11
	default:
		return 0
	}
}

func byteToWALOpType(b byte) WALOpType {
	switch b {
	case 1:
		return OpInsert
	case 2:
		return OpUpdate
	case 3:
		return OpDelete
	case 4:
		return OpCreateTable
	case 5:
		return OpDropTable
	case 6:
		return OpRenameTable
	case 7:
		return OpCreateIndex
	case 8:
		return OpDropIndex
	case 9:
		return OpAlterTable
	case 10:
		return OpTruncateTable
	case 11:
		return OpDropPartition
	default:
		return ""
	}
}

// UnmarshalWALRecordBinary decodes binary bytes into rec. If data does not start with
// walBinaryMagic (0x02), it transparently falls back to UnmarshalMsgPack for backwards compatibility.
func UnmarshalWALRecordBinary(data []byte, rec *WALRecord) error {
	if len(data) == 0 {
		return io.ErrUnexpectedEOF
	}
	if data[0] != walBinaryMagic {
		return UnmarshalMsgPack(data, rec)
	}

	if len(data) < 1+8+8+8+4 {
		return io.ErrUnexpectedEOF
	}

	rec.LSN = int64(binary.BigEndian.Uint64(data[1:9]))
	rec.TxID = int64(binary.BigEndian.Uint64(data[9:17]))
	rec.Timestamp = int64(binary.BigEndian.Uint64(data[17:25]))
	opCount := int(binary.BigEndian.Uint32(data[25:29]))
	offset := 29

	// Each serialized WALOp requires at least 18 bytes:
	// opType(1) + tableLen(2) + keyLen(2) + baseVer(8) + dataLen(4) + hasMeta(1).
	const minWALOpEncodedBytes = 18
	if opCount < 0 || opCount > (len(data)-offset)/minWALOpEncodedBytes {
		return io.ErrUnexpectedEOF
	}
	rec.Ops = make([]WALOp, 0, opCount)
	for i := 0; i < opCount; i++ {
		if offset >= len(data) {
			return io.ErrUnexpectedEOF
		}
		opTypeByte := data[offset]
		offset++

		// Table string
		if offset+2 > len(data) {
			return io.ErrUnexpectedEOF
		}
		tLen := int(binary.BigEndian.Uint16(data[offset : offset+2]))
		offset += 2
		if offset+tLen > len(data) {
			return io.ErrUnexpectedEOF
		}
		tableStr := string(data[offset : offset+tLen])
		offset += tLen

		// Key string
		if offset+2 > len(data) {
			return io.ErrUnexpectedEOF
		}
		kLen := int(binary.BigEndian.Uint16(data[offset : offset+2]))
		offset += 2
		if offset+kLen > len(data) {
			return io.ErrUnexpectedEOF
		}
		keyStr := string(data[offset : offset+kLen])
		offset += kLen

		// BaseVer
		if offset+8 > len(data) {
			return io.ErrUnexpectedEOF
		}
		baseVer := int64(binary.BigEndian.Uint64(data[offset : offset+8]))
		offset += 8

		// Data
		if offset+4 > len(data) {
			return io.ErrUnexpectedEOF
		}
		dLen := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		offset += 4
		if dLen < 0 || dLen > len(data)-offset {
			return io.ErrUnexpectedEOF
		}
		var tupleData []byte
		if dLen > 0 {
			tupleData = make([]byte, dLen)
			copy(tupleData, data[offset:offset+dLen])
			offset += dLen
		}

		// HasMeta
		if offset >= len(data) {
			return io.ErrUnexpectedEOF
		}
		hasMeta := data[offset]
		offset++

		op := WALOp{
			Type:    byteToWALOpType(opTypeByte),
			Table:   tableStr,
			Key:     keyStr,
			BaseVer: baseVer,
			Data:    tupleData,
		}

		if hasMeta == 1 {
			if offset+4 > len(data) {
				return io.ErrUnexpectedEOF
			}
			metaLen := int(binary.BigEndian.Uint32(data[offset : offset+4]))
			offset += 4
			if metaLen < 0 || metaLen > len(data)-offset {
				return io.ErrUnexpectedEOF
			}
			metaBytes := data[offset : offset+metaLen]
			offset += metaLen

			var meta walOpMeta
			if err := json.Unmarshal(metaBytes, &meta); err != nil {
				return fmt.Errorf("failed to unmarshal WALOp metadata: %w", err)
			}
			op.Record = meta.Record
			op.Schema = meta.Schema
			op.Column = meta.Column
			op.IndexSchema = meta.IndexSchema
			op.IndexName = meta.IndexName
		}
		rec.Ops = append(rec.Ops, op)
	}
	return nil
}

// [4-byte big-endian payload length | 4-byte big-endian IEEE CRC32 checksum].
const (
	walFrameHeaderSize = 8
	walFrameDefaultCap = 4096
	walFrameMaxPoolCap = 256 * 1024
)

var walFramePool = sync.Pool{
	New: func() any {
		buf := make([]byte, walFrameHeaderSize, walFrameDefaultCap)
		return &buf
	},
}

func getWALFrameBuf() *[]byte {
	return walFramePool.Get().(*[]byte)
}

func putWALFrameBuf(bufPtr *[]byte) {
	if bufPtr == nil || cap(*bufPtr) > walFrameMaxPoolCap {
		return
	}
	*bufPtr = (*bufPtr)[:0]
	walFramePool.Put(bufPtr)
}

// writeFrame marshals rec into a pooled contiguous frame buffer and writes a single
// length+CRC32-prefixed frame to the OS file buffer under w.mu, returning the assigned
// write sequence number without calling fsync.
func (w *WALWriter) writeFrame(rec WALRecord) (int64, error) {
	framePtr := getWALFrameBuf()
	defer putWALFrameBuf(framePtr)

	frame := (*framePtr)
	if cap(frame) < walFrameHeaderSize {
		frame = make([]byte, walFrameHeaderSize, walFrameDefaultCap)
	} else {
		frame = frame[:walFrameHeaderSize]
	}

	frame, err := appendWALRecordBinary(frame, rec)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal binary WAL record: %w", err)
	}
	*framePtr = frame

	// Build single contiguous frame [4-byte big-endian length | 4-byte CRC32 | payload]
	// outside the lock so we issue a single write(2) syscall under w.mu.
	payload := frame[walFrameHeaderSize:]
	if uint64(len(payload)) > math.MaxUint32 || len(payload) > maxWALFrameSize {
		return 0, fmt.Errorf("wal: frame payload %d exceeds max frame size (%d)", len(payload), maxWALFrameSize)
	}
	checksum := crc32.ChecksumIEEE(payload)
	binary.BigEndian.PutUint32(frame[0:4], uint32(len(payload)))
	binary.BigEndian.PutUint32(frame[4:8], checksum)

	w.mu.Lock()
	if w.closed || w.file == nil {
		w.mu.Unlock()
		return 0, fmt.Errorf("WAL writer is closed")
	}
	if w.brokenErr != nil {
		err := w.brokenErr
		w.mu.Unlock()
		return 0, err
	}

	prevOffset := w.bytesTotal
	var n int
	if w.writeFn != nil {
		n, err = w.writeFn(w.file, frame)
	} else {
		n, err = w.file.Write(frame)
	}
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	if err != nil {
		// If a partial write occurred before the error, truncate back to prevOffset immediately
		// so partial garbage bytes do not remain in the WAL file ([RULE:AtomicSaves]).
		if n > 0 {
			if truncErr := w.file.Truncate(prevOffset); truncErr != nil {
				w.brokenErr = fmt.Errorf("failed to roll back partial WAL write (%d bytes at offset %d) after write error (%v): %w", n, prevOffset, err, truncErr)
				bErr := w.brokenErr
				w.mu.Unlock()
				return 0, bErr
			}
			_, _ = w.file.Seek(prevOffset, io.SeekStart)
		}
		w.mu.Unlock()
		return 0, fmt.Errorf("failed to write WAL frame: %w", err)
	}
	w.bytesTotal += int64(n)
	w.writeSeq++
	seq := w.writeSeq
	w.mu.Unlock()

	return seq, nil
}

// syncForPolicy performs leader/follower group commit fsync up to seq when policy is FsyncAlways or forceSync is true.
func (w *WALWriter) syncForPolicy(seq int64, forceSync bool) error {
	if seq > 0 && (forceSync || w.Policy() == FsyncAlways) {
		if err := w.syncUpTo(seq); err != nil {
			return fmt.Errorf("failed to sync WAL: %w", err)
		}
	}
	return nil
}

// syncUpTo makes every frame with sequence <= seq durable using leader/follower
// group commit: the first waiter to take syncMu becomes the leader and fsyncs
// all frames written so far; followers that queued behind it find their frame
// already covered and return without issuing a syscall. The fsync runs outside
// mu so other committers keep appending while the leader waits on the disk.
func (w *WALWriter) syncUpTo(seq int64) error {
	w.syncMu.Lock()
	defer w.syncMu.Unlock()

	if w.syncedSeq >= seq {
		return nil
	}
	return w.syncLeaderLocked()
}

// syncAll flushes everything written so far (no-op if already durable).
func (w *WALWriter) syncAll() error {
	w.syncMu.Lock()
	defer w.syncMu.Unlock()
	return w.syncLeaderLocked()
}

// syncLeaderLocked must be called with syncMu held.
// Aligning with WiredTiger (WT_PANIC) and PostgreSQL (fsyncgate PANIC), if fsync fails after
// frames have been written into the OS page cache, the WAL writer is immediately tainted
// (w.brokenErr) so all concurrent followers and subsequent write/commit attempts fail-stop.
func (w *WALWriter) syncLeaderLocked() error {
	w.mu.Lock()
	if w.brokenErr != nil {
		err := w.brokenErr
		w.mu.Unlock()
		return err
	}
	target := w.writeSeq
	file := w.file
	closed := w.closed
	syncFn := w.syncFn
	w.mu.Unlock()

	if closed || file == nil || w.syncedSeq >= target {
		return nil
	}
	w.syncCount.Add(1)
	var err error
	if syncFn != nil {
		err = syncFn(file)
	} else {
		err = file.Sync()
	}
	if err != nil {
		taintErr := fmt.Errorf("wal: fatal fsync failure (WAL tainted): %w", err)
		w.mu.Lock()
		if w.brokenErr == nil {
			w.brokenErr = taintErr
		} else {
			taintErr = w.brokenErr
		}
		w.mu.Unlock()
		return taintErr
	}
	w.syncedSeq = target
	return nil
}

// SyncCount returns the number of fsync calls issued by WAL sync operations.
func (w *WALWriter) SyncCount() int64 { return w.syncCount.Load() }

// Sync flushes internal buffers and forces file synchronization to disk.
func (w *WALWriter) Sync() error {
	return w.syncAll()
}

// Size returns the total bytes written to the current WAL file.
func (w *WALWriter) Size() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.bytesTotal
}

// Rotate atomically syncs the active WAL file, opens and verifies a fresh staging WAL file FIRST,
// renames the active WAL to rotatedPath and the staging file to w.path, and only then closes the old handle.
// This guarantees that neither w.file nor w.path is left closed or missing if file creation or rename fails.
func (w *WALWriter) Rotate(rotatedPath string) error {
	w.syncMu.Lock()
	defer w.syncMu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed || w.file == nil {
		return fmt.Errorf("WAL writer is closed")
	}

	// 1. Flush any pending buffers to disk while current file remains open
	if err := w.file.Sync(); err != nil {
		return fmt.Errorf("failed to sync WAL file before rotation: %w", err)
	}

	// 2. Open and verify the new WAL file FIRST (at staging path) before renaming or closing the old file
	tmpNewPath := w.path + ".new"
	newFile, err := os.OpenFile(tmpNewPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("failed to create staging WAL file before rotation: %w", err)
	}

	// 3. Atomically rename current file to rotatedPath while keeping w.file open
	if err := os.Rename(w.path, rotatedPath); err != nil {
		_ = newFile.Close()
		_ = os.Remove(tmpNewPath)
		return fmt.Errorf("failed to rename WAL file to %s: %w", rotatedPath, err)
	}

	// 4. Atomically move the verified new file into w.path
	if err := os.Rename(tmpNewPath, w.path); err != nil {
		if rbErr := os.Rename(rotatedPath, w.path); rbErr != nil {
			w.brokenErr = fmt.Errorf("fatal: failed to activate new WAL file %s (%w) and rollback rename from %s failed: %v", w.path, err, rotatedPath, rbErr)
			_ = newFile.Close()
			_ = os.Remove(tmpNewPath)
			return w.brokenErr
		}
		_ = newFile.Close()
		_ = os.Remove(tmpNewPath)
		return fmt.Errorf("failed to activate new WAL file after rotation: %w", err)
	}

	// 5. Swap active file handle and close old descriptor
	oldFile := w.file
	w.file = newFile
	w.bytesTotal = 0
	w.brokenErr = nil
	w.syncedSeq = w.writeSeq

	if err := oldFile.Close(); err != nil {
		return fmt.Errorf("failed to close rotated WAL file descriptor: %w", err)
	}

	// 6. Fsync parent directory so the rename (w.path -> rotatedPath) and new file entry are durable on disk
	if err := syncDir(filepath.Dir(w.path)); err != nil {
		return fmt.Errorf("failed to sync WAL directory after rotation: %w", err)
	}
	return nil
}

// Truncate safely resets the WAL file to 0 bytes after an AOF rewrite.
// Opens and verifies a new staging file descriptor first, atomically renames it over w.path,
// and only then closes the old descriptor.
func (w *WALWriter) Truncate() error {
	w.syncMu.Lock()
	defer w.syncMu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed || w.file == nil {
		return fmt.Errorf("WAL writer is closed")
	}

	// 1. Open fresh empty staging file descriptor FIRST while preserving O_APPEND semantics.
	// If OpenFile fails, w.file and its contents on disk remain open and intact.
	tmpNewPath := w.path + ".new"
	newFile, err := os.OpenFile(tmpNewPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("failed to create staging file for WAL truncate: %w", err)
	}

	// 2. Atomically replace w.path with the new empty file BEFORE closing the old descriptor
	if err := os.Rename(tmpNewPath, w.path); err != nil {
		_ = newFile.Close()
		_ = os.Remove(tmpNewPath)
		return fmt.Errorf("failed to rename staging file for WAL truncate: %w", err)
	}

	// 3. Swap active file handle and close old descriptor
	oldFile := w.file
	w.file = newFile
	w.bytesTotal = 0
	w.brokenErr = nil
	// Everything previously written has been discarded; nothing is pending.
	w.syncedSeq = w.writeSeq

	if err := oldFile.Close(); err != nil {
		return fmt.Errorf("failed to close previous WAL file descriptor after truncate: %w", err)
	}

	if err := syncDir(filepath.Dir(w.path)); err != nil {
		return fmt.Errorf("failed to sync WAL directory after truncate: %w", err)
	}

	return nil
}

// Close gracefully closes the WAL writer and terminates background sync routines.
func (w *WALWriter) Close() error {
	var err error
	w.closeOnce.Do(func() {
		close(w.stopCh)

		w.syncMu.Lock()
		defer w.syncMu.Unlock()
		w.mu.Lock()
		defer w.mu.Unlock()

		w.closed = true
		if w.file != nil {
			if syncErr := w.file.Sync(); syncErr != nil && err == nil {
				err = syncErr
			}
			if closeErr := w.file.Close(); closeErr != nil && err == nil {
				err = closeErr
			}
			w.file = nil
		}
	})
	return err
}

// ReplayWAL reads an existing AOF file and applies all records via applyFn.
// Supports high-speed binary MessagePack frames and automatically recovers from torn writes at the tail.
func ReplayWAL(path string, applyFn func(rec WALRecord) error) (int64, error) {
	cleanPath := filepath.Clean(path)
	file, err := os.OpenFile(cleanPath, os.O_RDWR, 0644)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		// Fallback to read-only open if write permissions are restricted
		file, err = os.Open(cleanPath)
		if err != nil {
			return 0, err
		}
	}
	defer func() { _ = file.Close() }()

	stat, err := file.Stat()
	if err != nil {
		return 0, fmt.Errorf("wal: failed to stat WAL file %s: %w", cleanPath, err)
	}
	if stat.Size() == 0 {
		return 0, nil
	}

	var maxLSN int64
	var validOffset int64
	fileSize := stat.Size()
	isTailTorn := false

	// Binary MessagePack length+CRC32-prefixed frames:
	// [4-byte BigEndian frameLen | 4-byte BigEndian CRC32 | payload (frameLen bytes)]
	reader := bufio.NewReaderSize(file, 64*1024)
	frameIdx := 0

	for {
		var hdrBuf [walFrameHeaderSize]byte
		n, err := io.ReadFull(reader, hdrBuf[:])
		if err == io.EOF {
			// Case 1: Clean EOF exactly on record boundary.
			break
		}
		if err == io.ErrUnexpectedEOF {
			// Case 2-a: Incomplete 8-byte header at physical tail (1..7 bytes written before crash).
			if validOffset+int64(n) == fileSize {
				isTailTorn = true
				break
			}
			return maxLSN, fmt.Errorf("wal: premature unexpected EOF reading header at offset %d (file size %d)", validOffset, fileSize)
		}
		if err != nil {
			// Case 3: Fatal OS / hardware I/O read error. Zero truncation.
			return maxLSN, fmt.Errorf("wal: fatal I/O read error at offset %d: %w", validOffset, err)
		}

		frameLen := binary.BigEndian.Uint32(hdrBuf[0:4])
		expectedCRC := binary.BigEndian.Uint32(hdrBuf[4:8])
		if frameLen == 0 || frameLen > 64*1024*1024 { // Cap at 64MB per tx batch
			// Case 4: Invalid/corrupted frame length in complete 8-byte header.
			// Never mistake a corrupt header length for a torn write or truncate the file.
			return maxLSN, fmt.Errorf("wal: corrupted frame length %d at offset %d (file size %d)", frameLen, validOffset, fileSize)
		}

		payload := make([]byte, frameLen)
		pn, err := io.ReadFull(reader, payload)
		if err != nil {
			if (err == io.EOF || err == io.ErrUnexpectedEOF) && validOffset+walFrameHeaderSize+int64(pn) == fileSize {
				// Case 2-b: True incomplete/torn write in payload at exact physical tail (fewer than frameLen bytes exist).
				isTailTorn = true
				break
			}
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return maxLSN, fmt.Errorf("wal: premature EOF reading payload at offset %d (file size %d)", validOffset+walFrameHeaderSize, fileSize)
			}
			return maxLSN, fmt.Errorf("wal: fatal I/O read error for payload at offset %d: %w", validOffset+walFrameHeaderSize, err)
		}

		// All 8 + frameLen bytes of the frame are completely present on disk (NOT an incomplete write).
		// Any CRC32 mismatch or MessagePack unmarshal failure from this point on is genuine data corruption,
		// even on the final frame of the file, and MUST fail-closed without truncating ([RULE:ExplicitError], Invariant 9).
		actualCRC := crc32.ChecksumIEEE(payload)
		if actualCRC != expectedCRC {
			return maxLSN, fmt.Errorf("wal: frame checksum mismatch at offset %d (expected 0x%08x, got 0x%08x, file size %d)", validOffset, expectedCRC, actualCRC, fileSize)
		}

		var rec WALRecord
		if err := UnmarshalWALRecordBinary(payload, &rec); err != nil {
			return maxLSN, fmt.Errorf("wal: corrupted payload unmarshal at offset %d (file size %d): %w", validOffset+walFrameHeaderSize, fileSize, err)
		}

		if err := applyFn(rec); err != nil {
			return maxLSN, fmt.Errorf("failed to apply WAL record (LSN=%d, frame=%d): %w", rec.LSN, frameIdx, err)
		}

		frameIdx++
		if rec.LSN > maxLSN {
			maxLSN = rec.LSN
		}
		validOffset += int64(walFrameHeaderSize + frameLen)
	}

	// Strictly restrict truncation to verified tail torn writes.
	// Never truncate on clean EOF, I/O errors, or mid-file corruption ([RULE:ExplicitError], ADR-027).
	if isTailTorn && fileSize > validOffset {
		if err := file.Truncate(validOffset); err != nil {
			return maxLSN, fmt.Errorf("wal: failed to truncate torn tail at offset %d: %w", validOffset, err)
		}
		if err := file.Sync(); err != nil {
			return maxLSN, fmt.Errorf("wal: failed to sync WAL after truncating torn tail at offset %d: %w", validOffset, err)
		}
	}

	return maxLSN, nil
}
