package memengine

import (
	"testing"
)

func TestSecurity_AppendWALRecordBinary_FrameCap(t *testing.T) {
	rec := WALRecord{
		LSN: 1,
		Ops: []WALOp{
			{
				Type:  OpInsert,
				Table: "t",
				Key:   "1",
				Data:  make([]byte, maxWALFrameSize+1),
			},
		},
	}
	if _, err := appendWALRecordBinary(nil, rec); err == nil {
		t.Fatal("expected error when WAL op data exceeds maxWALFrameSize")
	}
}
