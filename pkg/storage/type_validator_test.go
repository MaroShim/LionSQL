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

	// 7. TypeReal overflow, TypeBool->Float, TypeInt->Real, TypeBinary hex & truncation, DateTime->Time
	realCol := &Column{Name: "r", Type: TypeReal}
	if _, err := ValidateAndNormalizeValue(realCol, FloatValue(1e40), "t"); err == nil {
		t.Errorf("expected 1e40 to overflow TypeReal")
	}
	if v, err := ValidateAndNormalizeValue(realCol, IntValue(7), "t"); err != nil || v.FVal != 7 {
		t.Errorf("expected Int 7 -> Real 7, got %v (err=%v)", v, err)
	}
	if v, err := ValidateAndNormalizeValue(fltCol, BoolValue(true), "t"); err != nil || v.FVal != 1 {
		t.Errorf("expected Bool true -> Float 1, got %v (err=%v)", v, err)
	}
	if _, err := ValidateAndNormalizeValue(binCol, StringValue("0x0102030405"), "t"); err == nil {
		t.Errorf("expected 5-byte hex string into BINARY(4) to fail truncation")
	}
	if v, err := ValidateAndNormalizeValue(binCol, StringValue("0x0102"), "t"); err != nil || len(v.BinVal) != 2 {
		t.Errorf("expected 2-byte hex string into VARBINARY(4) to pass, got %v (err=%v)", v, err)
	}

	// 8. Additional coverage: SMALLINT/INT bounds, DECIMAL(2,2) maxIntDigits==0, CHAR(1), Date/DateTime/Time/JSON/UUID non-string
	smallCol := &Column{Name: "s", Type: TypeInt, RawType: "SMALLINT"}
	if _, err := ValidateAndNormalizeValue(smallCol, IntValue(40000), "t"); err == nil {
		t.Errorf("expected 40000 to overflow SMALLINT")
	}
	if _, err := ValidateAndNormalizeValue(intCol, IntValue(3000000000), "t"); err == nil {
		t.Errorf("expected 3000000000 to overflow INT")
	}
	if _, err := ValidateAndNormalizeValue(intCol, StringValue("not_int"), "t"); err == nil {
		t.Errorf("expected 'not_int' into INT to fail")
	}

	fracDecCol := &Column{Name: "fd", Type: TypeDecimal, Precision: 2, Scale: 2}
	if _, err := ValidateAndNormalizeValue(fracDecCol, StringValue("1.00"), "t"); err == nil {
		t.Errorf("expected 1.00 to overflow DECIMAL(2,2)")
	}
	if v, err := ValidateAndNormalizeValue(fracDecCol, StringValue("0.99"), "t"); err != nil || v.Decimal().String() != "0.99" {
		t.Errorf("expected 0.99 into DECIMAL(2,2) to pass, got %v (err=%v)", v, err)
	}

	char1Col := &Column{Name: "c1", Type: TypeVarChar, IsFixed: true}
	if v, err := ValidateAndNormalizeValue(char1Col, StringValue(""), "t"); err != nil || v.SVal != " " {
		t.Errorf("expected empty string into CHAR(1) to pad to ' ', got %q (err=%v)", v.SVal, err)
	}
	if _, err := ValidateAndNormalizeValue(char1Col, StringValue("ab"), "t"); err == nil {
		t.Errorf("expected 'ab' into CHAR(1) to fail truncation")
	}

	dateCol := &Column{Name: "dt", Type: TypeDate}
	if _, err := ValidateAndNormalizeValue(dateCol, StringValue("not-a-date"), "t"); err == nil {
		t.Errorf("expected invalid date string to fail")
	}
	if _, err := ValidateAndNormalizeValue(dateCol, StringValue("2026-12-21"), "t"); err != nil {
		t.Errorf("expected valid date string to pass, got: %v", err)
	}

	dtCol := &Column{Name: "dtm", Type: TypeDateTime}
	if _, err := ValidateAndNormalizeValue(dtCol, StringValue("not-a-datetime"), "t"); err == nil {
		t.Errorf("expected invalid datetime string to fail")
	}
	dtVal, err := ValidateAndNormalizeValue(dtCol, StringValue("2026-12-21 15:04:05"), "t")
	if err != nil {
		t.Errorf("expected valid datetime string to pass, got: %v", err)
	}
	if tmVal, err := ValidateAndNormalizeValue(timeCol, dtVal, "t"); err != nil || tmVal.Type != TypeTime {
		t.Errorf("expected DateTime -> Time conversion to succeed, got %v (err=%v)", tmVal, err)
	}
	if _, err := ValidateAndNormalizeValue(jsonCol, IntValue(1), "t"); err == nil {
		t.Errorf("expected IntValue into TypeJSON to fail")
	}
	if _, err := ValidateAndNormalizeValue(uuidCol, IntValue(1), "t"); err == nil {
		t.Errorf("expected IntValue into TypeUUID to fail")
	}
	if _, err := ValidateAndNormalizeValue(timeCol, IntValue(1), "t"); err == nil {
		t.Errorf("expected IntValue into TypeTime to fail")
	}
}

func TestValidateAndNormalizeRow_EmptyValuesNotNullViolation(t *testing.T) {
	sch := &TableSchema{
		Name: "empty_row_tbl",
		Columns: []Column{
			{Name: "id", Type: TypeInt, Nullable: false},
		},
	}
	_, err := ValidateAndNormalizeRow(sch, Row{Values: nil})
	if err == nil {
		t.Fatal("expected ValidateAndNormalizeRow with empty Values to reject missing NOT NULL column")
	}
}
