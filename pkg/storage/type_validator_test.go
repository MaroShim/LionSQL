package storage

import (
	"math"
	"testing"
)

func TestTypeValidator_BatchCHardening(t *testing.T) {
	// 1. TypeInt overflow from Float/Decimal & invalid type rejection
	intCol := &Column{Name: "i", Type: TypeInt, RawType: "INT"}
	if _, err := ValidateAndNormalizeValue(intCol, FloatValue(math.NaN()), "t"); err == nil {
		t.Errorf("expected NaN to fail TypeInt")
	}
	if _, err := ValidateAndNormalizeValue(intCol, FloatValue(1e20), "t"); err == nil {
		t.Errorf("expected 1e20 to overflow TypeInt")
	}
	bigDec, _ := ParseDecimal("99999999999999999999999")
	if _, err := ValidateAndNormalizeValue(intCol, DecimalValueFromDecimal(bigDec), "t"); err == nil {
		t.Errorf("expected >int64 decimal to overflow TypeInt")
	}
	if _, err := ValidateAndNormalizeValue(intCol, BinaryValue([]byte{1, 2}), "t"); err == nil {
		t.Errorf("expected TypeBinary into TypeInt to fail")
	}

	// 2. TypeFloat / TypeReal invalid string rejection & Decimal conversion
	fltCol := &Column{Name: "f", Type: TypeFloat}
	if _, err := ValidateAndNormalizeValue(fltCol, StringValue("not_a_float"), "t"); err == nil {
		t.Errorf("expected invalid float string to fail")
	}
	decVal, _ := ParseDecimal("12.5")
	normFlt, err := ValidateAndNormalizeValue(fltCol, DecimalValueFromDecimal(decVal), "t")
	if err != nil || normFlt.FVal != 12.5 {
		t.Errorf("expected Decimal 12.5 -> Float 12.5, got %v (err=%v)", normFlt, err)
	}

	// 3. TypeDecimal(Precision=0) must still validate string syntax
	bareDecCol := &Column{Name: "d", Type: TypeDecimal}
	if _, err := ValidateAndNormalizeValue(bareDecCol, StringValue("abc"), "t"); err == nil {
		t.Errorf("expected invalid decimal string into bare DECIMAL to fail")
	}

	// 4. TypeBinary rejects non-binary/non-hex-string
	binCol := &Column{Name: "b", Type: TypeBinary, Precision: 4}
	if _, err := ValidateAndNormalizeValue(binCol, IntValue(123), "t"); err == nil {
		t.Errorf("expected IntValue into TypeBinary to fail")
	}

	// 5. TypeJSON, TypeUUID, TypeTime validation
	jsonCol := &Column{Name: "j", Type: TypeJSON}
	if _, err := ValidateAndNormalizeValue(jsonCol, StringValue("{bad json"), "t"); err == nil {
		t.Errorf("expected invalid JSON to fail")
	}
	if _, err := ValidateAndNormalizeValue(jsonCol, StringValue(`{"ok":true}`), "t"); err != nil {
		t.Errorf("expected valid JSON to pass, got: %v", err)
	}

	uuidCol := &Column{Name: "u", Type: TypeUUID}
	if _, err := ValidateAndNormalizeValue(uuidCol, StringValue("not-a-uuid"), "t"); err == nil {
		t.Errorf("expected invalid UUID to fail")
	}
	normUUID, err := ValidateAndNormalizeValue(uuidCol, StringValue("550E8400-E29B-41D4-A716-446655440000"), "t")
	if err != nil || normUUID.SVal != "550e8400-e29b-41d4-a716-446655440000" {
		t.Errorf("expected canonical lowercase UUID, got %v (err=%v)", normUUID, err)
	}

	timeCol := &Column{Name: "tm", Type: TypeTime}
	if _, err := ValidateAndNormalizeValue(timeCol, StringValue("99:99:99"), "t"); err == nil {
		t.Errorf("expected invalid time to fail")
	}
	if _, err := ValidateAndNormalizeValue(timeCol, StringValue("12:34:56"), "t"); err != nil {
		t.Errorf("expected valid time to pass, got: %v", err)
	}

	// 6. ValidateAndNormalizeRecord case-insensitive & ValidateAndNormalizeRow trailing NOT NULL
	sch := &TableSchema{
		Name: "t",
		Columns: []Column{
			{Name: "id", Type: TypeInt, Nullable: false},
			{Name: "req", Type: TypeVarChar, Precision: 5, Nullable: false},
		},
	}
	if _, err := ValidateAndNormalizeRecord(sch, Record{"ID": IntValue(1), "REQ": StringValue("ok")}); err != nil {
		t.Errorf("expected case-insensitive record to pass, got: %v", err)
	}
	if _, err := ValidateAndNormalizeRow(sch, Row{Values: []Value{IntValue(1)}}); err == nil {
		t.Errorf("expected missing trailing NOT NULL column in Row to fail")
	}
}
