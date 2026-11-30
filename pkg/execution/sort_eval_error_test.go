package execution_test

import (
	"context"
	"strings"
	"testing"

	"lionsql/pkg/execution"
	"lionsql/pkg/storage"
)

// TestFault_OrderBy_Expr_Evaluation_Error verifies T8 from Core DBMS Technical Audit:
// When an ORDER BY expression encounters an arithmetic evaluation error (e.g. division by zero),
// SortIterator.Open() must fail closed and return an explicit error instead of swallowing it ([RULE:ExplicitError]).
func TestFault_OrderBy_Expr_Evaluation_Error(t *testing.T) {
	colMap := execution.NewColumnIndexMapFromCols([]string{"id", "divisor"})

	// Child produces 3 tuples: id=1 divisor=2, id=2 divisor=0 (triggers div-by-zero), id=3 divisor=5
	tuples := []execution.Tuple{
		{
			Values: []any{int64(1), int64(2)},
			Index:  colMap,
		},
		{
			Values: []any{int64(2), int64(0)},
			Index:  colMap,
		},
		{
			Values: []any{int64(3), int64(5)},
			Index:  colMap,
		},
	}

	mock := &mockTupleIterator{
		tuples: tuples,
		schema: []string{"id", "divisor"},
	}

	sortIter := execution.NewSortIterator(mock, "100 / divisor")

	ctx := context.Background()
	err := sortIter.Open(ctx)
	if err == nil {
		t.Fatalf("[T8 DEFECT] SortIterator.Open() succeeded on division by zero! Expected explicit arithmetic error.")
	}

	if !strings.Contains(strings.ToLower(err.Error()), "zero") && !strings.Contains(strings.ToLower(err.Error()), "div") {
		t.Fatalf("[T8 DEFECT] SortIterator.Open() returned unexpected error: %v", err)
	}

	t.Logf("[T8 PASS] Successfully caught arithmetic error during ORDER BY pre-evaluation: %v", err)
}

// TestFault_OrderBy_Expr_PreEvaluation_Correctness verifies that pre-evaluated expressions sort correctly.
func TestFault_OrderBy_Expr_PreEvaluation_Correctness(t *testing.T) {
	colMap := execution.NewColumnIndexMapFromCols([]string{"id", "val"})

	tuples := []execution.Tuple{
		{Values: []any{int64(1), int64(10)}, Index: colMap},
		{Values: []any{int64(2), int64(30)}, Index: colMap},
		{Values: []any{int64(3), int64(20)}, Index: colMap},
	}

	mock := &mockTupleIterator{
		tuples: tuples,
		schema: []string{"id", "val"},
	}

	// ORDER BY val * 2 DESC => 60 (id 2), 40 (id 3), 20 (id 1)
	sortIter := execution.NewSortIterator(mock, "val * 2 DESC")

	ctx := context.Background()
	if err := sortIter.Open(ctx); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer sortIter.Close()

	var sortedIDs []int64
	for {
		tup, err := sortIter.Next(ctx)
		if err != nil {
			break
		}
		idVal, _ := tup.GetIdx(0)
		if sVal, ok := idVal.(storage.Value); ok {
			sortedIDs = append(sortedIDs, sVal.IVal)
		} else if iVal, ok := idVal.(int64); ok {
			sortedIDs = append(sortedIDs, iVal)
		}
	}

	if len(sortedIDs) != 3 || sortedIDs[0] != 2 || sortedIDs[1] != 3 || sortedIDs[2] != 1 {
		t.Fatalf("Unexpected sort order: got %v, expected [2, 3, 1]", sortedIDs)
	}
}
