package execution

import (
	"testing"

	"lionsql/pkg/proc"
)

func TestGather_ProbeJoinMatches_LeftJoinFilterRejectsStillEmitsNullPaddedRow(t *testing.T) {
	filterExpr, ok := proc.ParseExpr("status = 'active'")
	if !ok || filterExpr == nil {
		t.Fatal("failed to parse join filter")
	}

	leftColMap := NewColumnIndexMapFromCols([]string{"id", "name"})
	rightColMap := NewColumnIndexMapFromCols([]string{"b_id", "status"})
	joinColMap := NewColumnIndexMapFromCols([]string{"id", "name", "b_id", "status"})

	leftTuple := Tuple{
		Index:  leftColMap,
		Values: []any{int64(1), "Alice"},
	}
	rightTuple := Tuple{
		Index:  rightColMap,
		Values: []any{int64(1), "inactive"},
	}

	cfg := &ParallelJoinConfig{
		JoinType:         "LEFT",
		BuildRight:       true,
		ProbeKeyIdx:      0,
		BuildColsCount:   2,
		JoinColMap:       joinColMap,
		ParsedJoinFilter: filterExpr,
		IntHashTable: map[int64][]hashMatch{
			1: {{tuple: rightTuple}},
		},
	}

	g := &GatherIterator{parallelJoin: cfg}
	var results []Tuple
	if err := g.probeJoinMatches(leftTuple, nil, func(out Tuple) error {
		results = append(results, out)
		return nil
	}); err != nil {
		t.Fatalf("probeJoinMatches failed: %v", err)
	}

	if len(results) != 1 {
		t.Fatalf("expected 1 NULL-padded LEFT JOIN row when filter rejects hash match, got %d", len(results))
	}
	if results[0].Values[2] != nil || results[0].Values[3] != nil {
		t.Fatalf("expected nil right-side columns, got %+v", results[0].Values)
	}
}
