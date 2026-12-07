package execution

import (
	"context"
	"testing"
)

func TestSortIterator_MSSQL_CompositeSortCollationTieBreak(t *testing.T) {
	cols := []string{"id", "c1", "c2"}
	idxMap := NewColumnIndexMapFromCols(cols)
	rows := []Tuple{
		{Index: idxMap, Values: []any{int64(1), "alpha", int64(20)}},
		{Index: idxMap, Values: []any{int64(2), "ALPHA", int64(10)}},
	}

	child := &mockIterator{
		schema: cols,
		tuples: rows,
	}
	sortIter := NewSortIterator(child, "c1 ASC, c2 DESC, id ASC")
	// T-SQL / MSSQL mode: caseSensitive = false (CI / PAD SPACE)

	ctx := context.Background()
	if err := sortIter.Open(ctx); err != nil {
		t.Fatalf("SortIterator.Open failed: %v", err)
	}
	defer sortIter.Close()

	first, err := sortIter.Next(ctx)
	if err != nil {
		t.Fatalf("SortIterator.Next(0) failed: %v", err)
	}
	second, err := sortIter.Next(ctx)
	if err != nil {
		t.Fatalf("SortIterator.Next(1) failed: %v", err)
	}

	// Under MSSQL CI_AS, "alpha" == "ALPHA", so c2 DESC must decide: id=1 (c2=20) before id=2 (c2=10).
	if gotID, _ := first.GetIdx(0); gotID != int64(1) {
		t.Fatalf("expected first row id=1 (c2=20), got id=%v (row=%v)", gotID, first.Values)
	}
	if gotID, _ := second.GetIdx(0); gotID != int64(2) {
		t.Fatalf("expected second row id=2 (c2=10), got id=%v (row=%v)", gotID, second.Values)
	}
}
