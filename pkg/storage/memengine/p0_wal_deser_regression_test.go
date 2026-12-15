package memengine

import (
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestUnmarshalWALRecordBinary_RejectsOversizedOpCount(t *testing.T) {
	buf := make([]byte, 30)
	buf[0] = walBinaryMagic
	binary.BigEndian.PutUint64(buf[1:9], 1)          // LSN
	binary.BigEndian.PutUint64(buf[9:17], 1)         // TxID
	binary.BigEndian.PutUint64(buf[17:25], 12345678) // Timestamp
	binary.BigEndian.PutUint32(buf[25:29], 0xFFFFFFFF)

	var rec WALRecord
	err := UnmarshalWALRecordBinary(buf, &rec)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected io.ErrUnexpectedEOF for crafted opCount, got %v", err)
	}
}
