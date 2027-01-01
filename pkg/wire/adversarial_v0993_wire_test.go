package wire

import (
	"bytes"
	"math"
	"testing"
)

func TestAdversarialV0993_FormatColumnValue_Int4Overflow(t *testing.T) {
	// #7: formatColumnValue binary INT4 fallback must not silently truncate int64 to uint32.
	if got := formatColumnValue(int64(math.MaxInt32)+100, 23, true); got != nil {
		t.Fatalf("expected nil on INT4 binary overflow, got %x", got)
	}
	if got := formatColumnValue(int64(math.MinInt32)-100, 23, true); got != nil {
		t.Fatalf("expected nil on INT4 binary underflow, got %x", got)
	}
	if got := formatColumnValue("9999999999999", 23, true); got != nil {
		t.Fatalf("expected nil on INT4 binary string overflow, got %x", got)
	}
}

func TestAdversarialV0993_EncodePgBinaryNumeric_NaN(t *testing.T) {
	// #18: NaN float must encode as PG NUMERIC_NAN (sign 0xC000), not zero.
	want := []byte{0x00, 0x00, 0x00, 0x00, 0xC0, 0x00, 0x00, 0x00}
	if got := encodePgBinaryNumeric(math.NaN()); !bytes.Equal(got, want) {
		t.Fatalf("encodePgBinaryNumeric(NaN) = %x, want %x", got, want)
	}
	if got := encodePgBinaryNumeric(float32(math.NaN())); !bytes.Equal(got, want) {
		t.Fatalf("encodePgBinaryNumeric(float32(NaN)) = %x, want %x", got, want)
	}
}
