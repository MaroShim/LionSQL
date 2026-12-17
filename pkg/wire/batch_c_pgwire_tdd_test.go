package wire

import (
	"testing"
)

func TestBatchC_PGWire_DecodeBinaryParam_RejectsTruncated(t *testing.T) {
	if _, err := decodeBinaryParamValueChecked([]byte{0x01, 0x02}, 23); err == nil {
		t.Fatalf("expected error for truncated INT4 binary param, got nil")
	}
	if _, err := decodeBinaryParamValueChecked([]byte{0x01, 0x02}, 2950); err == nil {
		t.Fatalf("expected error for invalid UUID binary param length, got nil")
	}
}
