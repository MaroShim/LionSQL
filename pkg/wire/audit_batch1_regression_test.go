package wire

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestEncodePgBinaryNumeric_PreservesFloatPrecision(t *testing.T) {
	raw64 := encodePgBinaryNumeric(3.14159)
	got64, err := decodePgBinaryNumeric(raw64)
	if err != nil {
		t.Fatalf("decodePgBinaryNumeric(float64): %v", err)
	}
	if got64.String() != "3.14159" {
		t.Fatalf("float64 encoded as %q, want %q", got64.String(), "3.14159")
	}

	raw32 := encodePgBinaryNumeric(float32(1.2345))
	got32, err := decodePgBinaryNumeric(raw32)
	if err != nil {
		t.Fatalf("decodePgBinaryNumeric(float32): %v", err)
	}
	if got32.String() != "1.2345" {
		t.Fatalf("float32 encoded as %q, want %q", got32.String(), "1.2345")
	}
	_ = storage.TypeDecimal
}

func TestBinaryIntOverflow_Check(t *testing.T) {
	if _, ok := checkBinaryIntOverflow(int64(3000000000), 23); ok {
		t.Fatalf("expected overflow check to reject 3000000000 for INT4 (OID 23)")
	}
	if _, ok := checkBinaryIntOverflow(int64(40000), 21); ok {
		t.Fatalf("expected overflow check to reject 40000 for INT2 (OID 21)")
	}
	if v, ok := checkBinaryIntOverflow(int64(3000000000), 20); !ok || v != 3000000000 {
		t.Fatalf("expected INT8 (OID 20) to accept 3000000000, got (%d, %v)", v, ok)
	}
}
