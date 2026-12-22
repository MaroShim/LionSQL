package storage

import (
	"errors"
	"testing"
)

func TestStorage_SliceCursor_And_ValueFromAny(t *testing.T) {
	schema := &TableSchema{
		Name: "items",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
			{Name: "name", Type: TypeVarChar},
		},
	}

	curRows := NewSliceCursor(schema, []Row{
		{Values: []Value{IntValue(1), StringValue("a")}},
	}, nil)
	if _, err := curRows.Row(); !errors.Is(err, ErrCursorOutOfRange) {
		t.Fatalf("expected ErrCursorOutOfRange before Next, got %v", err)
	}
	if !curRows.Next() {
		t.Fatal("expected Next() true")
	}
	if r, err := curRows.Row(); err != nil || r.Values[0].IVal != 1 {
		t.Fatalf("Row: %+v, err=%v", r, err)
	}
	if rec, err := curRows.Record(); err != nil || rec["name"].SVal != "a" {
		t.Fatalf("Record from row: %+v, err=%v", rec, err)
	}
	if curRows.Err() != nil || curRows.Close() != nil {
		t.Fatal("expected nil Err/Close")
	}

	curRecs := NewSliceCursor(schema, nil, []Record{
		{"id": IntValue(2), "name": StringValue("b")},
	})
	if !curRecs.Next() {
		t.Fatal("expected Next() true for records")
	}
	if r, err := curRecs.Row(); err != nil || r.Values[0].IVal != 2 {
		t.Fatalf("Row from record: %+v, err=%v", r, err)
	}
	if rec, err := curRecs.Record(); err != nil || rec["id"].IVal != 2 {
		t.Fatalf("Record: %+v, err=%v", rec, err)
	}
	_ = curRecs.Close()

	// ValueFromAny
	if v := ValueFromAny(nil, TypeInt); !v.IsNull {
		t.Fatal("expected null for nil")
	}
	if v := ValueFromAny(IntValue(5), TypeInt); v.IVal != 5 {
		t.Fatalf("expected 5, got %+v", v)
	}
	if v := ValueFromAny(int64(7), TypeInt); v.IVal != 7 {
		t.Fatalf("expected 7, got %+v", v)
	}
	if v := ValueFromAny(3.5, TypeFloat); v.FVal != 3.5 {
		t.Fatalf("expected 3.5, got %+v", v)
	}
	if v := ValueFromAny("hi", TypeVarChar); v.SVal != "hi" {
		t.Fatalf("expected hi, got %+v", v)
	}
	if v := ValueFromAny(true, TypeBool); !v.BVal {
		t.Fatalf("expected true, got %+v", v)
	}
}

func TestStorage_PartialIndex_And_RowVersion(t *testing.T) {
	schema := &TableSchema{
		Name: "orders",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
			{Name: "active", Type: TypeBool},
			{Name: "amount", Type: TypeInt},
			{Name: "note", Type: TypeVarChar},
		},
	}
	idx := &IndexSchema{
		Name:        "idx_active_orders",
		Columns:     []string{"id"},
		WhereClause: "(active IS TRUE AND amount >= 100) OR note IS NOT NULL",
	}

	if !MatchPartialIndexRecord(nil, nil) || !MatchPartialIndexRow(schema, nil, Row{}) {
		t.Fatal("nil index should match")
	}
	if !MatchPartialIndexRecord(idx, Record{
		"active": BoolValue(true),
		"amount": IntValue(150),
		"note":   NullValue(TypeVarChar),
	}) {
		t.Fatal("expected record to match partial index")
	}
	if MatchPartialIndexRecord(idx, Record{
		"active": BoolValue(false),
		"amount": IntValue(50),
		"note":   NullValue(TypeVarChar),
	}) {
		t.Fatal("expected record not to match partial index")
	}
	if !MatchPartialIndexRow(schema, idx, Row{
		Values: []Value{IntValue(1), BoolValue(false), IntValue(10), StringValue("ok")},
	}) {
		t.Fatal("expected row with non-null note to match partial index")
	}

	b1 := GetCurrentDBTS()
	b2 := AdvanceDBTS()
	rv := NextRowVersion()
	if len(b1) != 8 || b2 == 0 || len(rv) != 8 {
		t.Fatalf("unexpected DBTS/RowVersion: len(b1)=%d b2=%d len(rv)=%d", len(b1), b2, len(rv))
	}
}

func TestStorage_JSON_Tuple_And_SchemaHelpers(t *testing.T) {
	doc := `{"a":{"b":1},"tags":["x","y"]}`
	if ok, _ := JSONPathExists(doc, "$.a.b"); !ok {
		t.Fatal("expected JSONPathExists $.a.b true")
	}
	if ok, _ := JSONPathExists(doc, "$.a.missing"); ok {
		t.Fatal("expected JSONPathExists $.a.missing false")
	}
	if !JSONKeyExists(doc, "a") || JSONKeyExists(doc, "zzz") {
		t.Fatal("unexpected JSONKeyExists result")
	}
	if !JSONKeyExistsAny(doc, []string{"zzz", "tags"}) {
		t.Fatal("expected JSONKeyExistsAny true")
	}
	if JSONKeyExistsAll(doc, []string{"a", "zzz"}) {
		t.Fatal("expected JSONKeyExistsAll false")
	}
	if merged, err := ConcatJSON(`{"x":1}`, `{"y":2}`); err != nil || merged == "" {
		t.Fatalf("expected non-empty ConcatJSON, got %q, err=%v", merged, err)
	}
	if arr := ParseStringArray(`["one","two"]`); len(arr) != 2 {
		t.Fatalf("expected 2 elements from ParseStringArray, got %v", arr)
	}

	schema := &TableSchema{
		Name: "users",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
			{Name: "name", Type: TypeVarChar},
		},
		Indexes: []IndexSchema{
			{Name: "idx_name", Columns: []string{"name"}},
		},
	}
	if schema.TableURI() == "" || schema.IndexFileURI() == "" || schema.Indexes[0].KeyPrefix() == "" {
		t.Fatal("expected non-empty URIs and KeyPrefix")
	}
	if schema.PrimaryKeyIndex() != 0 {
		t.Fatalf("expected PrimaryKeyIndex 0, got %d", schema.PrimaryKeyIndex())
	}
	pk := ParsePKValue("42", TypeInt)
	if pk.IVal != 42 {
		t.Fatalf("expected ParsePKValue 42, got %+v", pk)
	}
	row := Row{Values: []Value{IntValue(42), StringValue("alice")}}
	if rpk, ok := schema.ResolveRowPK(row); !ok || rpk.IVal != 42 {
		t.Fatalf("expected ResolveRowPK 42, got %+v, ok=%v", rpk, ok)
	}
	cloned := row.Clone()
	if len(cloned.Values) != 2 || cloned.Values[1].SVal != "alice" {
		t.Fatal("Row.Clone mismatch")
	}

	rec := Record{"id": IntValue(42), "name": StringValue("alice")}
	if v := rec.GetValue("id"); v.IVal != 42 {
		t.Fatalf("Record.GetValue mismatch: %+v", v)
	}
	if r2 := rec.ToRow(schema); len(r2.Values) != 2 {
		t.Fatalf("Record.ToRow mismatch: %+v", r2)
	}

	buf, err := EncodeTupleToBuffer(schema, rec, nil)
	if err != nil || len(buf) == 0 || !IsTupleCodec(buf[0]) {
		t.Fatalf("EncodeTupleToBuffer failed: len=%d err=%v", len(buf), err)
	}
	var out [2]Value
	if err := DecodeTupleSelectedInto(schema, buf, []bool{false, true}, 1, out[:]); err != nil || out[1].SVal != "alice" {
		t.Fatalf("DecodeTupleSelectedInto failed: out=%+v err=%v", out, err)
	}

	if IsSyncAlwaysDurability("off") || !IsSyncAlwaysDurability(DurabilitySyncAlways) {
		t.Fatal("unexpected IsSyncAlwaysDurability")
	}
}
