package wire

import (
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestBatchFinal_PGWire_AppendStorageValueBinary_DateTimestamp(t *testing.T) {
	d := time.Date(2000, 1, 2, 0, 0, 0, 0, time.UTC)
	bufDate, okDate, _ := appendStorageValueBinary(nil, storage.DateValue(d), 1082)
	if !okDate || len(bufDate) != 4 {
		t.Fatalf("expected 4-byte PG binary DATE, got ok=%v len=%d", okDate, len(bufDate))
	}

	ts := time.Date(2000, 1, 1, 0, 0, 1, 0, time.UTC)
	bufTS, okTS, _ := appendStorageValueBinary(nil, storage.DateTimeValue(ts), 1114)
	if !okTS || len(bufTS) != 8 {
		t.Fatalf("expected 8-byte PG binary TIMESTAMP, got ok=%v len=%d", okTS, len(bufTS))
	}
}
