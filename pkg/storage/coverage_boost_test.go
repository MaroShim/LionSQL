package storage

import (
	"encoding/json"
	"math/big"
	"testing"
)

func TestCoverageBoost_Storage_HelpersAndCodecs(t *testing.T) {
	// Arena.
	arena := NewArena()
	if s := arena.AllocStringBytes([]byte("hello")); s != "hello" {
		t.Fatalf("AllocStringBytes: got %q", s)
	}
	sub := arena.NewSubArena()
	if sub == nil {
		t.Fatalf("expected non-nil SubArena")
	}

	// PhysRecord pool.
	pr := AcquirePhysRecord(OpInsert, "t", IntValue(1), []byte("old"), []byte("new"))
	ReleasePhysRecord(pr)

	// Decimal helpers.
	d := NewDecimal(big.NewInt(12345), 2)
	if d.Neg().String() != "-123.45" {
		t.Fatalf("Neg: got %q", d.Neg().String())
	}
	df := NewDecimalFromFloat(3.25, 2)
	if df.Float64() != 3.25 {
		t.Fatalf("NewDecimalFromFloat: got %v", df.Float64())
	}
	if _, err := d.Mod(NewDecimal(big.NewInt(100), 0)); err != nil {
		t.Fatalf("Mod: %v", err)
	}
	if !NewDecimal(big.NewInt(42), 0).IsInt64() {
		t.Fatalf("expected IsInt64 true")
	}
	var d2 Decimal
	if err := json.Unmarshal([]byte(`"99.50"`), &d2); err != nil || d2.String() != "99.50" {
		t.Fatalf("Decimal UnmarshalJSON: d2=%v err=%v", d2, err)
	}

	// Error & enum helpers.
	if !IsWriteConflict(ErrSerializationFailure) {
		t.Fatalf("expected IsWriteConflict true for ErrSerializationFailure")
	}
	if FastRandN(10) >= 10 {
		t.Fatalf("FastRandN out of range")
	}
	if ParseForeignKeyAction("CASCADE") == 0 {
		t.Fatalf("unexpected FK action parse")
	}
	if !IsMemoryOnlyDurability("SCHEMA_ONLY") {
		t.Fatalf("expected SCHEMA_ONLY memory-only")
	}

	// Schema helpers.
	sch := &TableSchema{
		Name: "s_cov",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true, Identity: true},
			{Name: "v", Type: TypeVarChar},
		},
		CheckConstraints: []string{"CONSTRAINT ck_v CHECK (id > 0)"},
		ForeignKeys: []ForeignKeySchema{{Name: "fk_p", ParentTable: "p"}},
	}
	if !sch.HasPrimaryKey() || !sch.HasCheckConstraints() || !sch.HasConstraint("fk_p") {
		t.Fatalf("expected schema predicate helpers true")
	}
	if _, _, ok := sch.FindForeignKey("fk_p"); !ok {
		t.Fatalf("expected FindForeignKey true")
	}
	if sch.PhysicalTableName() == "" || sch.LegacyIndexURI("idx") == "" {
		t.Fatalf("expected non-empty table/legacy URIs")
	}
	if sch.Columns[0].GetIdentitySeed() != 1 || sch.Columns[0].GetIdentityIncrement() != 1 {
		t.Fatalf("unexpected identity defaults")
	}
	if sch.IsTemporary() {
		t.Fatalf("expected non-temp table")
	}

	// UUID & literals.
	if len(generateUUIDv4()) != 36 || len(generateUUIDv7()) != 36 {
		t.Fatalf("unexpected UUID length")
	}
	if !IsDynamicDefault("CURRENT_TIMESTAMP") || IsDynamicDefault("'abc'") {
		t.Fatalf("IsDynamicDefault mismatch")
	}
	if got := unescapePostgresString(`a\nb\tc\\`); got != "a\nb\tc\\" {
		t.Fatalf("unescapePostgresString: got %q", got)
	}
	if v := ParseLiteralDefault("42", TypeInt); v.IsNull || v.IVal != 42 {
		t.Fatalf("ParseLiteralDefault(42): v=%v", v)
	}
	if _, err := ConvertValueToColumn(IntValue(7), Column{Name: "s", Type: TypeVarChar}); err != nil {
		t.Fatalf("ConvertValueToColumn: %v", err)
	}
}
