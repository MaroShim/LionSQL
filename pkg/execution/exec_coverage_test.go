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

func TestExecution_SetOpAllModes_Instrument_And_TupleJSON(t *testing.T) {
	ctx := context.Background()
	cols := []string{"id"}
	mkSides := func() (*SliceIterator, *SliceIterator) {
		return NewSliceIterator([]map[string]any{{"id": int64(1)}, {"id": int64(2)}, {"id": int64(2)}}, cols),
			NewSliceIterator([]map[string]any{{"id": int64(2)}, {"id": int64(3)}}, cols)
	}

	for _, tc := range []struct {
		op   SetOpType
		want int
	}{
		{SetOpUnionAll, 5},
		{SetOpIntersect, 1},
		{SetOpExcept, 1},
	} {
		l, r := mkSides()
		it := NewSetOpIterator(l, r, tc.op)
		if err := it.Open(ctx); err != nil {
			t.Fatalf("Open %v: %v", tc.op, err)
		}
		got := 0
		for {
			_, err := it.Next(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("Next %v: %v", tc.op, err)
			}
			got++
		}
		_ = it.Close()
		if got != tc.want {
			t.Fatalf("%v got %d rows, want %d", tc.op, got, tc.want)
		}
	}

	// InstrumentedIterator
	child := NewSliceIterator([]map[string]any{{"id": int64(42)}}, cols)
	inst := NewInstrumentedIterator(child, nil)
	if inst.Underlying() != child || inst.PlanNode() != nil {
		t.Fatal("unexpected InstrumentedIterator Underlying/PlanNode")
	}
	if err := inst.Open(ctx); err != nil {
		t.Fatalf("Instrumented Open: %v", err)
	}
	tup, err := inst.Next(ctx)
	if err != nil {
		t.Fatalf("Instrumented Next: %v", err)
	}
	_ = inst.Schema()
	_ = inst.ColIndexMap()
	_ = inst.Close()

	// Tuple MarshalJSON / UnmarshalJSON / CloneTuple
	raw, err := tup.MarshalJSON()
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	var decoded Tuple
	if err := decoded.UnmarshalJSON(raw); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if cloned := CloneTuple(decoded); len(cloned.Values) != len(decoded.Values) {
		t.Fatalf("CloneTuple length mismatch: %d vs %d", len(cloned.Values), len(decoded.Values))
	}

	// IndexScanIterator configuration helpers
	idxScan := &IndexScanIterator{}
	idxScan.SetArena(nil)
	idxScan.SetSessionVars(map[string]any{"@x": int64(1)})
	idxScan.SetFilterCond("id = 1")
	idxScan.SetFilterCond("id IN (SELECT id FROM t)")
}

func TestExecution_ExternalSortSpill_And_HashJoinVariants(t *testing.T) {
	ctx := context.Background()
	rows := make([]map[string]any, 60)
	for i := 0; i < 60; i++ {
		rows[i] = map[string]any{"id": int64((i * 17) % 60), "payload": "spill_payload_string_0123456789"}
	}
	child := NewSliceIterator(rows, []string{"id", "payload"})
	sortIt := NewSortIterator(child, "id DESC")
	sortIt.workMem = 128
	sortIt.tempDir = t.TempDir()

	if err := sortIt.Open(ctx); err != nil {
		t.Fatalf("Sort Open: %v", err)
	}
	var sorted []int64
	for {
		tup, err := sortIt.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Sort Next: %v", err)
		}
		sorted = append(sorted, tup.Values[0].(int64))
	}
	_ = sortIt.Close()
	if len(sorted) != 60 || sorted[0] < sorted[59] {
		t.Fatalf("unexpected external sort output: len=%d first=%d last=%d", len(sorted), sorted[0], sorted[59])
	}

	// HashJoin RIGHT, FULL, SEMI, ANTI
	for _, jt := range []string{"RIGHT", "FULL", "SEMI", "ANTI"} {
		l := NewSliceIterator([]map[string]any{{"id": int64(1)}, {"id": int64(2)}}, []string{"id"})
		r := NewSliceIterator([]map[string]any{{"id": int64(2)}, {"id": int64(3)}}, []string{"id"})
		hj := NewHashJoinIterator(l, r, jt, "id", "id")
		if err := hj.Open(ctx); err != nil {
			t.Fatalf("HashJoin(%s) Open: %v", jt, err)
		}
		cnt := 0
		for {
			_, err := hj.Next(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("HashJoin(%s) Next: %v", jt, err)
			}
			cnt++
		}
		_ = hj.Close()
		if cnt == 0 {
			t.Fatalf("HashJoin(%s) expected >0 rows", jt)
		}
	}
}
