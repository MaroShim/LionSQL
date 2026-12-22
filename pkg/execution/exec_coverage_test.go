package execution

import (
	"context"
	"errors"
	"io"
	"testing"

	"lionsql/pkg/storage"
)

func TestExecution_SetOp_And_SliceIterator(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want SetOpType
		ok   bool
	}{
		{"UNION", SetOpUnion, true},
		{"union all", SetOpUnionAll, true},
		{"INTERSECT", SetOpIntersect, true},
		{"EXCEPT", SetOpExcept, true},
		{"MINUS", SetOpExcept, true},
		{"BADOP", 0, false},
	} {
		got, err := ParseSetOpType(tc.raw)
		if (err == nil) != tc.ok || got != tc.want {
			t.Fatalf("ParseSetOpType(%q) = (%v, %v), want (%v, ok=%v)", tc.raw, got, err, tc.want, tc.ok)
		}
	}

	cols := []string{"id", "name"}
	left := NewSliceIterator([]map[string]any{
		{"id": int64(1), "name": "a"},
		{"id": int64(2), "name": "b"},
	}, cols)
	right := NewSliceIterator([]map[string]any{
		{"id": int64(2), "name": "b"},
		{"id": int64(3), "name": "c"},
	}, cols)

	if len(left.Schema()) != 2 || left.ColIndexMap() == nil {
		t.Fatal("expected valid Schema and ColIndexMap on SliceIterator")
	}

	ctx := context.Background()
	setOp := NewSetOpIterator(left, right, SetOpUnion)
	if len(setOp.Schema()) != 2 || setOp.ColIndexMap() == nil {
		t.Fatal("expected valid Schema and ColIndexMap on SetOpIterator")
	}
	if err := setOp.Open(ctx); err != nil {
		t.Fatalf("SetOp Open: %v", err)
	}
	count := 0
	for {
		_, err := setOp.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("SetOp Next: %v", err)
		}
		count++
	}
	_ = setOp.Close()
	if count != 3 {
		t.Fatalf("expected 3 rows from UNION, got %d", count)
	}

	// Cancelled context on SliceIterator
	cCtx, cancel := context.WithCancel(ctx)
	cancel()
	_ = left.Open(ctx)
	if _, err := left.Next(cCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	_ = left.Close()
}

func TestExecution_ColumnIndexMap_FormatRecord_And_Governor(t *testing.T) {
	var nilMap *ColumnIndexMap
	if nilMap.TableColumns("t") != nil || nilMap.TablePrimaryKeys("t") != nil ||
		nilMap.IsTablePKCovered("t", nil) || nilMap.IsColumnCoveredByPK("c", nil) {
		t.Fatal("expected nil ColumnIndexMap methods to return zero values")
	}

	schema := &storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Precision: 10},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}
	colMap := NewColumnIndexMap(schema, "u")
	if len(colMap.TableColumns("u")) != 2 {
		t.Fatalf("expected 2 columns for alias u, got %v", colMap.TableColumns("u"))
	}
	if len(colMap.TablePrimaryKeys("u")) != 1 {
		t.Fatalf("expected 1 PK for alias u, got %v", colMap.TablePrimaryKeys("u"))
	}
	groupSet := map[string]struct{}{"u.id": {}}
	if !colMap.IsTablePKCovered("u", groupSet) {
		t.Fatal("expected u PK to be covered")
	}
	if !colMap.IsColumnCoveredByPK("u.name", groupSet) || !colMap.IsColumnCoveredByPK("name", groupSet) {
		t.Fatal("expected u.name and unqualified name to be covered by PK")
	}

	if tup := FormatRecord(nil, schema, "u", colMap); len(tup.Values) != 0 {
		t.Fatal("expected empty tuple for nil record")
	}
	tup := FormatRecord(storage.Record{
		"id":   storage.IntValue(7),
		"name": storage.StringValue("alice"),
	}, schema, "u", nil)
	if len(tup.Values) != 2 {
		t.Fatalf("expected 2 values from FormatRecord, got %d", len(tup.Values))
	}

	if got := FormatMemMB(0); got != "0MB" {
		t.Fatalf("FormatMemMB(0) = %q, want 0MB", got)
	}
	if got := FormatMemMB(512); got != "1MB" {
		t.Fatalf("FormatMemMB(512) = %q, want 1MB", got)
	}
	if got := FormatMemMB(4 * 1024 * 1024 * 1024); got != "4096MB" {
		t.Fatalf("FormatMemMB(4GB) = %q, want 4096MB", got)
	}
}
