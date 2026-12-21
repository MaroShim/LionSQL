package storage

import (
	"encoding/json"
	"math/big"
	"testing"
)

func TestDecimalAndLiteralCoverage(t *testing.T) {
	// 1. Decimal helpers: NewDecimal, NewDecimalFromFloat, Neg, Mod, IsInt64, UnmarshalJSON
	d1 := NewDecimal(big.NewInt(12345), 2) // 123.45
	if d1.String() != "123.45" {
		t.Fatalf("expected 123.45, got %s", d1.String())
	}
	if d1.Neg().String() != "-123.45" {
		t.Fatalf("expected -123.45, got %s", d1.Neg().String())
	}
	df := NewDecimalFromFloat(45.5, 1)
	if df.String() != "45.5" {
		t.Fatalf("NewDecimalFromFloat(45.5, 1) = %s", df.String())
	}
	dModA, _ := ParseDecimal("10.5")
	dModB, _ := ParseDecimal("3.0")
	modRes, err := dModA.Mod(dModB)
	if err != nil || modRes.String() != "1.5" {
		t.Fatalf("10.5 %% 3.0 = %s (err=%v)", modRes.String(), err)
	}
	dZero, _ := ParseDecimal("0")
	if _, err := dModA.Mod(dZero); err == nil {
		t.Fatalf("expected Mod by zero to error")
	}
	dInt, _ := ParseDecimal("42.00")
	if !dInt.IsInt64() {
		t.Fatalf("expected 42.00.IsInt64() == true")
	}
	var unmarshaled Decimal
	if err := json.Unmarshal([]byte(`"987.65"`), &unmarshaled); err != nil || unmarshaled.String() != "987.65" {
		t.Fatalf("Decimal UnmarshalJSON failed: %s (err=%v)", unmarshaled.String(), err)
	}

	// 2. Literal defaults, UUID generators, unescapePostgresString
	v4 := generateUUIDv4()
	if _, err := ParseUUID(v4); err != nil {
		t.Fatalf("generateUUIDv4 invalid: %q (%v)", v4, err)
	}
	v7 := generateUUIDv7()
	if _, err := ParseUUID(v7); err != nil {
		t.Fatalf("generateUUIDv7 invalid: %q (%v)", v7, err)
	}
	if !IsDynamicDefault("GETDATE()") || !IsDynamicDefault("NEWID()") || IsDynamicDefault("42") {
		t.Fatalf("IsDynamicDefault mismatch")
	}
	if v := ParseLiteralDefault("('42')", TypeInt); v.IVal != 42 {
		t.Fatalf("ParseLiteralDefault INT = %+v", v)
	}
	if v := ParseLiteralDefault("true", TypeBool); !v.BVal {
		t.Fatalf("ParseLiteralDefault BOOL = %+v", v)
	}
	if v := ParseLiteralDefault(`'{"a":1}'`, TypeJSON); v.Type != TypeJSON || v.SVal != `{"a":1}` {
		t.Fatalf("ParseLiteralDefault JSON = %+v", v)
	}
	if v := ParseLiteralDefault("'12:30:00'", TypeTime); v.Type != TypeTime {
		t.Fatalf("ParseLiteralDefault TIME = %+v", v)
	}
	if s := unescapePostgresString(`a\nb\tc`); s != "a\nb\tc" {
		t.Fatalf("unescapePostgresString = %q", s)
	}

	// 3. TimeValueFromAny & ParseDateTime
	dt, err := ParseDateTime("2026-12-21 16:00:00")
	if err != nil {
		t.Fatalf("ParseDateTime failed: %v", err)
	}
	if tv := TimeValueFromAny(DateTimeValue(dt)); tv.Type != TypeTime {
		t.Fatalf("TimeValueFromAny(DateTime) = %+v", tv)
	}
	if tv := TimeValueFromAny(NullValue(TypeDateTime)); !tv.IsNull {
		t.Fatalf("TimeValueFromAny(Null) expected IsNull")
	}
	if tv := TimeValueFromAny(StringValue("08:15:30")); tv.Type != TypeTime {
		t.Fatalf("TimeValueFromAny(String) = %+v", tv)
	}
}
