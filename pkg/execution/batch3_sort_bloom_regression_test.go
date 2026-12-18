package execution

import (
	"bufio"
	"bytes"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestBatch3_SortSpill_PreservesDecimalAndDateTimeTypes(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 34, 56, 0, time.UTC)
	tuple := Tuple{
		Values: []any{
			storage.DecimalValue("123.45"),
			storage.DateTimeValue(now),
			storage.BinaryValue([]byte{0xAA, 0xBB}),
		},
	}

	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	if err := encodeSpillTuple(bw, tuple, make([]byte, 16)); err != nil {
		t.Fatalf("encodeSpillTuple failed: %v", err)
	}
	if err := bw.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	dec := &spillDecoder{r: bufio.NewReader(&buf)}
	out, err := dec.Decode(nil)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	if len(out.Values) != 3 {
		t.Fatalf("expected 3 decoded values, got %d", len(out.Values))
	}
	d, ok := out.Values[0].(storage.Decimal)
	if !ok || d.String() != "123.45" {
		t.Fatalf("expected storage.Decimal(123.45), got %T (%v)", out.Values[0], out.Values[0])
	}
	dt, ok := out.Values[1].(time.Time)
	if !ok || !dt.Equal(now) {
		t.Fatalf("expected time.Time(%v), got %T (%v)", now, out.Values[1], out.Values[1])
	}
	bin, ok := out.Values[2].([]byte)
	if !ok || len(bin) != 2 || bin[0] != 0xAA || bin[1] != 0xBB {
		t.Fatalf("expected []byte{0xAA, 0xBB}, got %T (%v)", out.Values[2], out.Values[2])
	}
}
