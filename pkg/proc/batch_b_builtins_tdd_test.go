package proc

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestBatchB_Math_DomainErrors(t *testing.T) {
	if _, err := evalMathBuiltinWithErr("COT", []storage.Value{storage.FloatValue(0)}); err == nil {
		t.Fatalf("expected error for COT(0), got nil")
	}
	if _, err := evalMathBuiltinWithErr("ASIN", []storage.Value{storage.FloatValue(2)}); err == nil {
		t.Fatalf("expected error for ASIN(2), got nil")
	}
	if _, err := evalMathBuiltinWithErr("ACOS", []storage.Value{storage.FloatValue(-2)}); err == nil {
		t.Fatalf("expected error for ACOS(-2), got nil")
	}
}

func TestBatchB_String_NumericStringLengthArgs(t *testing.T) {
	if got := evalStringBuiltin("LEFT", []storage.Value{storage.StringValue("hello"), storage.StringValue("2")}); got.SVal != "he" {
		t.Fatalf("expected LEFT('hello', '2') = 'he', got %q", got.SVal)
	}
	if got := evalStringBuiltin("RIGHT", []storage.Value{storage.StringValue("hello"), storage.StringValue("2")}); got.SVal != "lo" {
		t.Fatalf("expected RIGHT('hello', '2') = 'lo', got %q", got.SVal)
	}
	if got := evalStringBuiltin("SUBSTRING", []storage.Value{storage.StringValue("hello"), storage.StringValue("2"), storage.StringValue("3")}); got.SVal != "ell" {
		t.Fatalf("expected SUBSTRING('hello', '2', '3') = 'ell', got %q", got.SVal)
	}
}
