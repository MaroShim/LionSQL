package storage

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func TestValidateIdentifier_BoundariesAndPrefixes(t *testing.T) {
	if err := ValidateIdentifier(""); err != nil {
		t.Fatalf("empty identifier should pass, got: %v", err)
	}
	if err := ValidateIdentifier("users"); err != nil {
		t.Fatalf("normal identifier should pass, got: %v", err)
	}
	longIdent := strings.Repeat("a", MaxIdentifierLength+1)
	if err := ValidateIdentifier(longIdent); !errors.Is(err, ErrIdentifierTooLong) {
		t.Fatalf("expected ErrIdentifierTooLong, got: %v", err)
	}
	if err := ValidateIdentifier("__temp_sess1234567890_oktbl"); err != nil {
		t.Fatalf("valid temp table identifier should pass, got: %v", err)
	}
	if err := ValidateIdentifier("__db_salesdb_dbo_users"); err != nil {
		t.Fatalf("valid 3-tier composite key should pass, got: %v", err)
	}
	if err := ValidateIdentifier("__db_" + longIdent + "_dbo_users"); !errors.Is(err, ErrIdentifierTooLong) {
		t.Fatalf("expected ErrIdentifierTooLong for oversized 3-tier segment, got: %v", err)
	}
}

func TestParsePKValue_And_BoolValueFromAny(t *testing.T) {
	if v := ParsePKValue("42", TypeInt); v.Type != TypeInt || v.IVal != 42 {
		t.Fatalf("unexpected int PK: %+v", v)
	}
	if v := ParsePKValue("3.5", TypeFloat); v.Type != TypeFloat || v.FVal != 3.5 {
		t.Fatalf("unexpected float PK: %+v", v)
	}
	if v := ParsePKValue("abc", TypeVarChar); v.Type != TypeVarChar || v.SVal != "abc" {
		t.Fatalf("unexpected varchar PK: %+v", v)
	}
	if v := ParsePKValue("true", TypeBool); v.Type != TypeBool || !v.BVal {
		t.Fatalf("unexpected bool PK: %+v", v)
	}

	if v := BoolValueFromAny(BoolValue(true)); !v.BVal {
		t.Fatalf("expected true, got %+v", v)
	}
	if v := BoolValueFromAny(BoolValue(false)); v.BVal {
		t.Fatalf("expected false, got %+v", v)
	}
	if v := BoolValueFromAny(NullValue(TypeBool)); !v.IsNull {
		t.Fatalf("expected null for null Value, got %+v", v)
	}
	if v := BoolValueFromAny(IntValue(1)); !v.BVal {
		t.Fatalf("expected true for IntValue(1), got %+v", v)
	}
	if v := BoolValueFromAny(IntValue(0)); v.BVal {
		t.Fatalf("expected false for IntValue(0), got %+v", v)
	}
}

func TestPartialIndexValueHelpers(t *testing.T) {
	cases := []struct {
		in   Value
		want bool
		ok   bool
	}{
		{NullValue(TypeBool), false, false},
		{BoolValue(true), true, true},
		{BoolValue(false), false, true},
		{IntValue(1), true, true},
		{IntValue(0), false, true},
		{StringValue("true"), true, true},
		{StringValue("f"), false, true},
		{StringValue("maybe"), false, false},
	}
	for _, tc := range cases {
		got, ok := valueAsBool(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("valueAsBool(%+v) = (%v, %v), want (%v, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	if comparePartialValues(BoolValue(false), BoolValue(true)) >= 0 {
		t.Fatal("expected false < true")
	}
	if comparePartialValues(BoolValue(true), IntValue(1)) != 0 {
		t.Fatal("expected true == 1")
	}
	if comparePartialValues(BoolValue(true), BoolValue(false)) <= 0 {
		t.Fatal("expected true > false")
	}
	if comparePartialValues(IntValue(10), IntValue(20)) >= 0 {
		t.Fatal("expected 10 < 20")
	}
}

func TestEncodeIndexKeyPart_MonotonicOrder(t *testing.T) {
	ints := []int64{math.MinInt64, -100, -1, 0, 1, 100, math.MaxInt64}
	nullKey := EncodeIndexKeyPart(NullValue(TypeInt))
	prev := nullKey
	for _, n := range ints {
		cur := EncodeIndexKeyPart(IntValue(n))
		if !(prev < cur) {
			t.Fatalf("int key order violated at %d: %q >= %q", n, prev, cur)
		}
		prev = cur
	}

	floats := []float64{-1e10, -1.5, 0.0, 1.5, 1e10}
	prevF := EncodeIndexKeyPart(NullValue(TypeFloat))
	for _, f := range floats {
		cur := EncodeIndexKeyPart(FloatValue(f))
		if !(prevF < cur) {
			t.Fatalf("float key order violated at %f: %q >= %q", f, prevF, cur)
		}
		prevF = cur
	}
}

func TestStripOuterParens(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"((42))", "42"},
		{"(a) + (b)", "(a) + (b)"},
		{"'hello'", "'hello'"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := stripOuterParens(tc.in); got != tc.want {
			t.Fatalf("stripOuterParens(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
