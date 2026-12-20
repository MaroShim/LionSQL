package execution

import (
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
