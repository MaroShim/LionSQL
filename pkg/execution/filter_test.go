package execution

import (
	"context"
	"io"
	"testing"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

type filterTestMockIter struct {
	cmap   *ColumnIndexMap
	tuples []Tuple
	pos    int
}

func (m *filterTestMockIter) Open(ctx context.Context) error {
	m.pos = 0
	return nil
}

func (m *filterTestMockIter) Next(ctx context.Context) (Tuple, error) {
	if m.pos >= len(m.tuples) {
		return Tuple{}, io.EOF
	}
	t := m.tuples[m.pos]
	m.pos++
	return t, nil
}

func (m *filterTestMockIter) Close() error                 { return nil }
func (m *filterTestMockIter) ColIndexMap() *ColumnIndexMap { return m.cmap }
func (m *filterTestMockIter) Schema() []string { return m.cmap.Columns() }

func collectFilterRows(t *testing.T, f *FilterIterator) []Tuple {
	t.Helper()
	ctx := context.Background()
	if err := f.Open(ctx); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer f.Close()

	var out []Tuple
	for {
		row, err := f.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next failed: %v", err)
		}
		out = append(out, row)
	}
	return out
}

func TestFilterIterator_ASTSlotBinding_BasicAndQualified(t *testing.T) {
	cmap := NewColumnIndexMapFromCols([]string{"id", "t.val", "name"})
	// Emitted tuples intentionally omit Index so only O(1) TupleSlot binding can resolve columns.
	mock := &filterTestMockIter{
		cmap: cmap,
		tuples: []Tuple{
			{Values: []any{int64(1), int64(5), "alice"}},
			{Values: []any{int64(2), int64(25), "bob"}},
			{Values: []any{int64(3), int64(30), "charlie"}},
		},
	}

	f := NewFilterIterator(mock, "id >= 2 AND t.val > 20 AND [name] = 'bob'")
	rows := collectFilterRows(t, f)
	if len(rows) != 1 {
		t.Fatalf("expected 1 matched row via bound TupleSlot, got %d", len(rows))
	}
	if rows[0].Values[0] != int64(2) {
		t.Fatalf("expected id=2, got %v", rows[0].Values[0])
	}

	// Verify AST leaf nodes were rewritten to *planner.BoundColumnRef with expected slots.
	andOuter, ok := f.parsed.(*proc.BinaryExpr)
	if !ok {
		t.Fatalf("expected *proc.BinaryExpr root, got %T", f.parsed)
	}
	eqName, ok := andOuter.Right.(*proc.BinaryExpr)
	if !ok {
		t.Fatalf("expected *proc.BinaryExpr on right, got %T", andOuter.Right)
	}
	refName, ok := eqName.Left.(*planner.BoundColumnRef)
	if !ok || refName.TupleSlot != 2 {
		t.Fatalf("expected BoundColumnRef{TupleSlot: 2} for [name], got %#v", eqName.Left)
	}
}

func TestFilterIterator_ASTSlotBinding_UnresolvedFallback(t *testing.T) {
	cmap := NewColumnIndexMapFromCols([]string{"id"})
	mock := &filterTestMockIter{
		cmap: cmap,
		tuples: []Tuple{
			{Values: []any{int64(1)}, Index: cmap},
		},
	}

	// "outer_col" is not in child's ColIndexMap; it must remain *proc.ColumnRefExpr.
	f := NewFilterIterator(mock, "id = 1 AND outer_col IS NULL")
	if err := f.Open(context.Background()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer f.Close()

	root, ok := f.parsed.(*proc.BinaryExpr)
	if !ok {
		t.Fatalf("expected *proc.BinaryExpr root, got %T", f.parsed)
	}
	eqID, ok := root.Left.(*proc.BinaryExpr)
	if !ok {
		t.Fatalf("expected *proc.BinaryExpr on left, got %T", root.Left)
	}
	if b, ok := eqID.Left.(*planner.BoundColumnRef); !ok || b.TupleSlot != 0 {
		t.Fatalf("expected id bound to slot 0, got %#v", eqID.Left)
	}
	isNullOuter, ok := root.Right.(*proc.IsNullExpr)
	if !ok {
		t.Fatalf("expected *proc.IsNullExpr on right, got %T", root.Right)
	}
	if _, ok := isNullOuter.Expr.(*proc.ColumnRefExpr); !ok {
		t.Fatalf("expected unresolved outer_col to remain *proc.ColumnRefExpr, got %T", isNullOuter.Expr)
	}
}

func TestFilterIterator_ASTSlotBinding_ReOpenRebinds(t *testing.T) {
	cmap1 := NewColumnIndexMapFromCols([]string{"val", "other"})
	mock1 := &filterTestMockIter{
		cmap:   cmap1,
		tuples: []Tuple{{Values: []any{int64(50), "x"}}},
	}

	f := NewFilterIterator(mock1, "val > 10")
	rows1 := collectFilterRows(t, f)
	if len(rows1) != 1 {
		t.Fatalf("first Open expected 1 row, got %d", len(rows1))
	}

	// Swap child with a different column layout ("val" moved from slot 0 to slot 2) and re-open.
	cmap2 := NewColumnIndexMapFromCols([]string{"a", "b", "val"})
	f.child = &filterTestMockIter{
		cmap:   cmap2,
		tuples: []Tuple{{Values: []any{"a", "b", int64(50)}}},
	}
	rows2 := collectFilterRows(t, f)
	if len(rows2) != 1 {
		t.Fatalf("second Open expected 1 row after rebind, got %d", len(rows2))
	}
	bin, ok := f.parsed.(*proc.BinaryExpr)
	if !ok {
		t.Fatalf("expected *proc.BinaryExpr, got %T", f.parsed)
	}
	bRef, ok := bin.Left.(*planner.BoundColumnRef)
	if !ok || bRef.TupleSlot != 2 {
		t.Fatalf("expected val rebound to slot 2, got %#v", bin.Left)
	}
}

func TestFilterIterator_ASTSlotBinding_ComplexExprTypes(t *testing.T) {
	cmap := NewColumnIndexMapFromCols([]string{"a", "b", "c", "d"})
	mock := &filterTestMockIter{
		cmap: cmap,
		tuples: []Tuple{
			{Values: []any{int64(15), int64(2), "hi", int64(10)}, Index: cmap},
			{Values: []any{int64(5), int64(2), "hi", int64(10)}, Index: cmap},
		},
	}

	cond := "(a BETWEEN 10 AND 20) AND (b IN (1, 2, 3)) AND (CASE WHEN d > 5 THEN UPPER(c) ELSE '' END) = 'HI' AND NOT (b IS NULL)"
	f := NewFilterIterator(mock, cond)
	rows := collectFilterRows(t, f)
	if len(rows) != 1 || rows[0].Values[0] != int64(15) {
		t.Fatalf("expected 1 row matching complex expression via TupleSlot, got %d", len(rows))
	}
}

func BenchmarkFilterIterator_ASTSlotBinding(b *testing.B) {
	cmap := NewColumnIndexMapFromCols([]string{"c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7"})
	tuples := make([]Tuple, 1000)
	for i := range tuples {
		tuples[i] = Tuple{
			Values: []any{
				int64(i), int64(i * 2), int64(i % 10), "row",
				storage.Value{Type: storage.TypeInt, IVal: int64(i)},
				int64(1), int64(2), int64(3),
			},
			Index: cmap,
		}
	}
	mock := &filterTestMockIter{cmap: cmap, tuples: tuples}
	f := NewFilterIterator(mock, "c0 >= 100 AND c1 < 1500 AND c2 = 3 AND c5 = 1 AND c6 = 2")

	ctx := context.Background()
	var chunk Chunk
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := f.Open(ctx); err != nil {
			b.Fatal(err)
		}
		for {
			err := f.NextChunk(ctx, &chunk)
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatal(err)
			}
		}
		_ = f.Close()
	}
}
