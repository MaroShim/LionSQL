package proc

import (
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestEval_RegCasts_Formatters_And_Helpers(t *testing.T) {
	// EvalRegNamespaceCast
	if v := EvalRegNamespaceCast(storage.NullValue(storage.TypeInt)); !v.IsNull {
		t.Fatalf("expected null for null regnamespace")
	}
	for oid, name := range map[int64]string{
		2200:  "public",
		2201:  "dbo",
		11:    "pg_catalog",
		13000: "information_schema",
		99999: "99999",
	} {
		if got := EvalRegNamespaceCast(storage.IntValue(oid)); got.SVal != name {
			t.Fatalf("EvalRegNamespaceCast(%d) = %q, want %q", oid, got.SVal, name)
		}
	}
	for name, oid := range map[string]int64{
		"public":             2200,
		"dbo":                2201,
		"pg_catalog":         11,
		"information_schema": 13000,
		"custom":             0,
	} {
		if got := EvalRegNamespaceCast(storage.StringValue(name)); got.IVal != oid {
			t.Fatalf("EvalRegNamespaceCast(%q) = %d, want %d", name, got.IVal, oid)
		}
	}

	// EvalRegTypeCast
	if v := EvalRegTypeCast(storage.NullValue(storage.TypeInt)); !v.IsNull {
		t.Fatalf("expected null for null regtype")
	}
	for oid, want := range map[int64]string{16: "boolean", 17: "bytea", 20: "bigint"} {
		if got := EvalRegTypeCast(storage.IntValue(oid)); got.SVal != want {
			t.Fatalf("EvalRegTypeCast(%d) = %q, want %q", oid, got.SVal, want)
		}
	}
	if got := EvalRegTypeCast(storage.StringValue("not_an_oid")); got.SVal != "not_an_oid" {
		t.Fatalf("EvalRegTypeCast(text) = %q", got.SVal)
	}

	// formatMoneyToString
	dec, _ := storage.ParseDecimal("-1234567.89")
	if got := formatMoneyToString(dec, 1); got != "-1,234,567.89" {
		t.Fatalf("formatMoneyToString(style=1) = %q", got)
	}
	if got := formatMoneyToString(dec, 2); got != "-1234567.8900" {
		t.Fatalf("formatMoneyToString(style=2) = %q", got)
	}
	if got := formatMoneyToString(dec, 0); got != "-1234567.89" {
		t.Fatalf("formatMoneyToString(style=0) = %q", got)
	}

	// formatDateTimeByStyle
	dt := time.Date(2026, 12, 21, 14, 5, 9, 0, time.UTC)
	if got := formatDateTimeByStyle(dt, 101); got != "12/21/2026" {
		t.Fatalf("formatDateTimeByStyle(101) = %q", got)
	}
	if got := formatDateTimeByStyle(dt, 102); got != "2026.12.21" {
		t.Fatalf("formatDateTimeByStyle(102) = %q", got)
	}

	// Misc eval.go & bytecode.go helpers
	if f := asFloat(storage.IntValue(5)); f != 5.0 {
		t.Fatalf("asFloat mismatch: %v", f)
	}
	if !areCaseTypesCompatible(storage.TypeInt, storage.TypeFloat) {
		t.Fatalf("expected int and float CASE compatible")
	}
	if typeOfVal(storage.IntValue(1)) == "" {
		t.Fatalf("expected non-empty typeOfVal")
	}
	if !IsPostgresCompat(map[string]any{"__postgres_compat__": true}) || IsPostgresCompat(nil) {
		t.Fatalf("IsPostgresCompat mismatch")
	}
	if got := storageValToAny(storage.IntValue(42)); got != int64(42) {
		t.Fatalf("storageValToAny = %#v", got)
	}
	if !isFloatVal(storage.FloatValue(1.5)) || isFloatVal(storage.IntValue(1)) {
		t.Fatalf("isFloatVal mismatch")
	}
	if d, ok := toDecimalVal(storage.IntValue(7)); !ok || d.String() != "7" {
		t.Fatalf("toDecimalVal = (%v, %v)", d, ok)
	}
	if !isJSONProducingExpr(&FunctionCallExpr{Name: "JSON_OBJECT"}) || isJSONProducingExpr(&LiteralExpr{Val: storage.IntValue(1)}) {
		t.Fatalf("isJSONProducingExpr mismatch")
	}

	// bytecode.go String() and GetAux()
	op := OpAdd
	if op.String() == "" {
		t.Fatalf("expected non-empty OpCode.String()")
	}
	p := &Program{}
	idx := p.AddAux("meta")
	if got := p.GetAux(idx); got != "meta" {
		t.Fatalf("GetAux = %#v, want meta", got)
	}
}
