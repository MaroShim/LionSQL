package memengine

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
)

func TestWALWriter_WriteFrame_ZeroAllocAndFormatParity(t *testing.T) {
	tmpDir := t.TempDir()
	walPath := filepath.Join(tmpDir, "wal.log")
	f, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0644)
	if err != nil {
		t.Fatalf("open wal file: %v", err)
	}
	defer f.Close()

	var captured []byte
	w := &WALWriter{
		file: f,
		writeFn: func(_ *os.File, p []byte) (int, error) {
			if captured == nil {
				captured = append([]byte(nil), p...)
			}
			return len(p), nil
		},
	}

	rec := WALRecord{
		LSN:       42,
		TxID:      7,
		Timestamp: 1700000000,
		Ops: []WALOp{
			{
				Type:    OpInsert,
				Table:   "accounts",
				Key:     "1001",
				BaseVer: 3,
				Data:    []byte("sample_tuple_payload"),
			},
		},
	}

	// 1. Verify binary frame format parity against MarshalWALRecordBinary
	if _, err := w.writeFrame(rec); err != nil {
		t.Fatalf("writeFrame failed: %v", err)
	}
	expectedPayload, err := MarshalWALRecordBinary(rec)
	if err != nil {
		t.Fatalf("MarshalWALRecordBinary failed: %v", err)
	}
	if len(captured) != walFrameHeaderSize+len(expectedPayload) {
		t.Fatalf("frame length = %d, want %d", len(captured), walFrameHeaderSize+len(expectedPayload))
	}
	gotLen := binary.BigEndian.Uint32(captured[0:4])
	gotCRC := binary.BigEndian.Uint32(captured[4:8])
	if int(gotLen) != len(expectedPayload) {
		t.Fatalf("header length = %d, want %d", gotLen, len(expectedPayload))
	}
	if gotCRC != crc32.ChecksumIEEE(expectedPayload) {
		t.Fatalf("header CRC = %#x, want %#x", gotCRC, crc32.ChecksumIEEE(expectedPayload))
	}
	if !bytes.Equal(captured[walFrameHeaderSize:], expectedPayload) {
		t.Fatalf("payload mismatch")
	}

	// 2. Verify steady-state 0 allocations per writeFrame call
	allocs := testing.AllocsPerRun(100, func() {
		if _, err := w.writeFrame(rec); err != nil {
			t.Fatalf("writeFrame failed: %v", err)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs/op on steady-state writeFrame, got %v", allocs)
	}
}
