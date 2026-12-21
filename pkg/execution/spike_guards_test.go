package execution

import (
	"context"
	"math"
	"testing"

	"lionsql/pkg/storage"
)

func TestParseMemSizeOverflow(t *testing.T) {
	const maxWorkMem = int64(1024 * 1024 * 1024)
	for _, s := range []string{"99999999999GB", "99999999999.5GB"} {
		got, err := ParseMemSize(s)
		if err != nil {
			t.Fatalf("unexpected error for ParseMemSize(%q): %v", s, err)
		}
		if got != maxWorkMem {
			t.Fatalf("expected ParseMemSize(%q) to clamp to %d, got %d", s, maxWorkMem, got)
		}
	}
	got, err := ParseMemSize("64MB")
	if err != nil || got != 64*1024*1024 {
		t.Fatalf("unexpected ParseMemSize('64MB'): got=%d, err=%v", got, err)
	}
}

func TestApplyTopLimitPercentOverflow(t *testing.T) {
	rows := []map[string]any{{"a": 1}, {"a": 2}, {"a": 3}}
	vals := [][]any{{1}, {2}, {3}}
	outRows, outVals := ApplyTopLimit(rows, vals, []string{"a"}, math.MaxInt64, true, false, "")
	if len(outRows) != 3 || len(outVals) != 3 {
		t.Fatalf("expected all 3 rows without panic, got %d/%d", len(outRows), len(outVals))
	}
}

func TestColumnRawTypePropagation(t *testing.T) {
	scan := &SeqScanIterator{
		schema: &storage.TableSchema{
			Name:    "t",
			Columns: []storage.Column{{Name: "c5", Type: storage.TypeInt, RawType: "INT"}},
		},
	}
	sortIter := &SortIterator{child: scan}
	projIter := &ProjectionIterator{child: sortIter}
	joinIter := &HashJoinIterator{left: projIter}
	if !isTsqlInt32Column(joinIter, "c5", nil) {
		t.Fatal("expected isTsqlInt32Column to propagate through SortIterator -> ProjectionIterator -> HashJoinIterator")
	}

	gatherIter := &GatherIterator{schema: scan.schema}
	if !isTsqlInt32Column(gatherIter, "c5", nil) {
		t.Fatal("expected isTsqlInt32Column to resolve on GatherIterator")
	}
}

func TestSpikeGuards_Batch3_SortTopNAndGroupingSets(t *testing.T) {
	// 1. AggregateIterator SetWorkMem & maxGroupingSets
	agg := &AggregateIterator{}
	agg.SetWorkMem(8 * 1024 * 1024)
	if agg.workMem != 8*1024*1024 {
		t.Fatalf("expected AggregateIterator workMem=8MB, got %d", agg.workMem)
	}
	tooManySets := make([][]string, maxGroupingSets+1)
	agg.SetGroupingSets(tooManySets)
	if err := agg.Open(context.Background()); err == nil {
		t.Fatal("expected AggregateIterator.Open to fail when grouping sets exceed maxGroupingSets")
	}

	// 2. SortIterator Top-N enforces work_mem budget
	idxMap := newSortTestSchemaMap()
	rows := []Tuple{
		{Values: []any{storage.IntValue(1), storage.FloatValue(1.0)}, Index: idxMap},
		{Values: []any{storage.IntValue(2), storage.FloatValue(2.0)}, Index: idxMap},
		{Values: []any{storage.IntValue(3), storage.FloatValue(3.0)}, Index: idxMap},
	}
	child := &sliceTupleIter{tuples: rows, idxMap: idxMap}
	sortIt := NewSortIterator(child, "amount DESC")
	sortIt.SetLimit(3)
	sortIt.SetWorkMem(10) // tiny budget to force failure
	if err := sortIt.Open(context.Background()); err == nil {
		t.Fatal("expected SortIterator Top-N to fail when curMem exceeds tiny workMem")
	}

	// 3. SetOpIterator SetWorkMem & toFloat64Fast float32/*storage.Value coverage
	sOp := &SetOpIterator{workMem: DefaultWorkMem}
	sOp.SetWorkMem(4 * 1024 * 1024)
	if sOp.workMem != 4*1024*1024 {
		t.Fatalf("expected SetOpIterator workMem=4MB, got %d", sOp.workMem)
	}
	sv := storage.RealValue(2.5)
	if f, ok := toFloat64Fast(float32(1.5)); !ok || f != 1.5 {
		t.Fatalf("expected toFloat64Fast(float32(1.5))=1.5, got %v/%v", f, ok)
	}
	if f, ok := toFloat64Fast(&sv); !ok || f != 2.5 {
		t.Fatalf("expected toFloat64Fast(&sv)=2.5, got %v/%v", f, ok)
	}
}
