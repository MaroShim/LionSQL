package execution

import (
	"context"
	"io"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestExecution_DistinctOnAndTupleEval_Coverage(t *testing.T) {
	idxMap := newSortTestSchemaMap()
	rows := []Tuple{
		{Values: []any{storage.IntValue(1), storage.FloatValue(10.0)}, Index: idxMap},
		{Values: []any{storage.IntValue(1), storage.FloatValue(20.0)}, Index: idxMap},
		{Values: []any{storage.IntValue(2), storage.FloatValue(30.0)}, Index: idxMap},
	}

	// 1. DistinctOnIterator NextChunk, Schema, ColIndexMap
	child := &sliceTupleIter{tuples: rows, idxMap: idxMap}
	dIter := NewDistinctOnIterator(child, []string{"id"}, nil)
	if len(dIter.Schema()) != 2 || dIter.ColIndexMap() != idxMap {
		t.Fatalf("DistinctOnIterator Schema/ColIndexMap mismatch")
	}
	if err := dIter.Open(context.Background()); err != nil {
		t.Fatalf("DistinctOnIterator.Open failed: %v", err)
	}
	defer func() { _ = dIter.Close() }()

	chunk := NewChunk(10)
	if err := dIter.NextChunk(context.Background(), chunk); err != nil && err != io.EOF {
		t.Fatalf("DistinctOnIterator.NextChunk failed: %v", err)
	}
	if chunk.Len() != 2 {
		t.Fatalf("expected 2 distinct-on rows, got %d", chunk.Len())
	}

	// 2. EvalConditionTuple, EvalTupleBoolExpr, FilterIterator.ColumnRawType
	fIter := NewFilterIterator(&sliceTupleIter{tuples: rows, idxMap: idxMap}, "id = 2")
	_ = fIter.ColumnRawType("id")
	if ok := EvalConditionTuple(rows[2], "id = 2"); !ok {
		t.Fatalf("expected EvalConditionTuple(id=2) == true")
	}
	e1 := proc.NewParser(proc.NewLexer("id > 1")).ParseExpr()
	if ok := EvalTupleBoolExpr(rows[0], e1); ok {
		t.Fatalf("expected EvalTupleBoolExpr(id>1) == false")
	}
	e2 := proc.NewParser(proc.NewLexer("amount >= 30 AND id = 2")).ParseExpr()
	if ok := EvalTupleBoolExpr(rows[2], e2); !ok {
		t.Fatalf("expected EvalTupleBoolExpr(amount>=30 AND id=2) == true")
	}
}
