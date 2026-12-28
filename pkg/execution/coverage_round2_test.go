package execution

import (
	"context"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestCoverageRound2_Execution_EvalDistinctAndHelpers(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "w_r2",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "grp", Type: storage.TypeVarChar},
			{Name: "val", Type: storage.TypeInt},
		},
	}
	idx := NewColumnIndexMap(schema, "")
	tup := Tuple{Index: idx, Values: []any{int64(1), "g1", int64(10)}}

	p := proc.NewParser(proc.NewLexer("id = 1"))
	binExpr := p.ParseExpr()
	if binExpr == nil {
		t.Fatalf("failed to parse id = 1")
	}
	if !EvalTupleBoolExpr(tup, binExpr) {
		t.Fatalf("expected EvalTupleBoolExpr true")
	}
	if !EvalTupleBoolExprWithSubquery(tup, binExpr, nil) {
		t.Fatalf("expected EvalTupleBoolExprWithSubquery true")
	}
	if !EvalTupleBoolExprWithContext(tup, binExpr, nil, nil) {
		t.Fatalf("expected EvalTupleBoolExprWithContext true")
	}

	if !isUnaryOp("-") || isUnaryOp("=") {
		t.Fatalf("isUnaryOp mismatch")
	}
	_ = parseExprOrLiteral("42")
	_ = parseExprOrLiteral("'abc'")
	_ = parseExprOrLiteral("val")

	// DistinctOn iterator Schema / ColIndexMap / NextChunk.
	memIt := &testTupleIter{
		schema: schema,
		idx:    idx,
		rows: []Tuple{
			{Index: idx, Values: []any{int64(1), "g1", int64(10)}},
			{Index: idx, Values: []any{int64(2), "g1", int64(20)}},
			{Index: idx, Values: []any{int64(3), "g2", int64(30)}},
		},
	}
	dIt := NewDistinctOnIterator(memIt, []string{"grp"}, nil)
	if err := dIt.Open(context.Background()); err != nil {
		t.Fatalf("DistinctOn Open: %v", err)
	}
	defer dIt.Close()
	if dIt.Schema() == nil || dIt.ColIndexMap() == nil {
		t.Fatalf("expected non-nil Schema and ColIndexMap")
	}
	chunk := &Chunk{Tuples: make([]Tuple, 0, 8)}
	if err := dIt.NextChunk(context.Background(), chunk); err != nil {
		t.Fatalf("DistinctOn NextChunk: %v", err)
	}
	if len(chunk.Tuples) != 2 {
		t.Fatalf("expected 2 distinct groups, got %d", len(chunk.Tuples))
	}
}

type testTupleIter struct {
	schema *storage.TableSchema
	idx    *ColumnIndexMap
	rows   []Tuple
	pos    int
}

func (m *testTupleIter) Open(context.Context) error          { m.pos = 0; return nil }
func (m *testTupleIter) Close() error                        { return nil }
func (m *testTupleIter) Schema() []string                    { return []string{"id", "grp", "val"} }
func (m *testTupleIter) ColIndexMap() *ColumnIndexMap        { return m.idx }
func (m *testTupleIter) Next(context.Context) (Tuple, error) {
	if m.pos >= len(m.rows) {
		return Tuple{}, nil
	}
	r := m.rows[m.pos]
	m.pos++
	return r, nil
}
func (m *testTupleIter) NextChunk(_ context.Context, chunk *Chunk) error {
	chunk.Tuples = chunk.Tuples[:0]
	for m.pos < len(m.rows) {
		chunk.Tuples = append(chunk.Tuples, m.rows[m.pos])
		m.pos++
	}
	return nil
}
