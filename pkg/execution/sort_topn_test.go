package execution

import (
	"context"
	"io"
	"math"
	"os"
	"testing"

	"lionsql/pkg/storage"
)

type sliceTupleIter struct {
	tuples []Tuple
	idxMap *ColumnIndexMap
	pos    int
}

func (it *sliceTupleIter) Open(ctx context.Context) error {
	it.pos = 0
	return nil
}

func (it *sliceTupleIter) Next(ctx context.Context) (Tuple, error) {
	if it.pos >= len(it.tuples) {
		return Tuple{}, io.EOF
	}
	t := it.tuples[it.pos]
	it.pos++
	return t, nil
}

func (it *sliceTupleIter) Close() error                { return nil }
func (it *sliceTupleIter) ColIndexMap() *ColumnIndexMap { return it.idxMap }
func (it *sliceTupleIter) Schema() []string              { return []string{"id", "amount"} }

func newSortTestSchemaMap() *ColumnIndexMap {
	sch := &storage.TableSchema{
		Name: "t",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt},
			{Name: "amount", Type: storage.TypeFloat},
		},
	}
	return NewColumnIndexMap(sch, "")
}

func TestSortIterator_TopN_SingleFloatKey(t *testing.T) {
	idxMap := newSortTestSchemaMap()
	rows := []Tuple{
		{Values: []any{storage.IntValue(1), storage.FloatValue(10.5)}, Index: idxMap},
		{Values: []any{storage.IntValue(2), storage.NullValue(storage.TypeFloat)}, Index: idxMap},
		{Values: []any{storage.IntValue(3), storage.FloatValue(99.25)}, Index: idxMap},
		{Values: []any{storage.IntValue(4), storage.FloatValue(-3.5)}, Index: idxMap},
		{Values: []any{storage.IntValue(5), storage.FloatValue(42.0)}, Index: idxMap},
		{Values: []any{storage.IntValue(6), storage.FloatValue(math.NaN())}, Index: idxMap},
	}

	child := &sliceTupleIter{tuples: rows, idxMap: idxMap}
	sortIt := NewSortIterator(child, "amount DESC NULLS LAST")
	sortIt.SetLimit(3)
	if err := sortIt.Open(context.Background()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = sortIt.Close() }()

	if !sortIt.singleFloatKey {
		t.Fatalf("expected singleFloatKey=true for float64 sort column")
	}

	var gotIDs []int64
	for {
		tup, err := sortIt.Next(context.Background())
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next failed: %v", err)
		}
		v, _ := tup.GetIdx(0)
		gotIDs = append(gotIDs, v.(storage.Value).IVal)
	}
	if len(gotIDs) != 3 {
		t.Fatalf("expected 3 rows, got %d (%v)", len(gotIDs), gotIDs)
	}
	if gotIDs[0] != 6 && gotIDs[0] != 3 {
		t.Fatalf("unexpected top row id: %v", gotIDs)
	}

	// ASC NULLS FIRST LIMIT 2 (singleFloatKey ASC)
	childAsc := &sliceTupleIter{tuples: rows, idxMap: idxMap}
	sortAsc := NewSortIterator(childAsc, "amount ASC NULLS FIRST")
	sortAsc.SetLimit(2)
	if err := sortAsc.Open(context.Background()); err != nil {
		t.Fatalf("Open ASC failed: %v", err)
	}
	defer func() { _ = sortAsc.Close() }()
	firstAsc, err := sortAsc.Next(context.Background())
	if err != nil {
		t.Fatalf("Next ASC failed: %v", err)
	}
	if v, _ := firstAsc.GetIdx(0); v.(storage.Value).IVal != 2 {
		t.Fatalf("expected NULL row (id=2) first with NULLS FIRST, got id=%d", v.(storage.Value).IVal)
	}

	// Expression Top-N (hasExpr == true) deferred EstimateTupleSize path
	childExpr := &sliceTupleIter{tuples: rows[:5], idxMap: idxMap}
	sortExpr := NewSortIterator(childExpr, "amount + 1 DESC")
	sortExpr.SetLimit(2)
	if err := sortExpr.Open(context.Background()); err != nil {
		t.Fatalf("Open expr Top-N failed: %v", err)
	}
	defer func() { _ = sortExpr.Close() }()
	if !sortExpr.hasExpr {
		t.Fatalf("expected hasExpr=true for 'amount + 1 DESC'")
	}
	topExpr, err := sortExpr.Next(context.Background())
	if err != nil {
		t.Fatalf("Next expr Top-N failed: %v", err)
	}
	if v, _ := topExpr.GetIdx(0); v.(storage.Value).IVal != 3 {
		t.Fatalf("expected id=3 (amount=99.25) first, got id=%d", v.(storage.Value).IVal)
	}
}

func TestSortIterator_CompactSpillRuns_OddBatchRemainder(t *testing.T) {
	idxMap := newSortTestSchemaMap()
	tmpDir := t.TempDir()
	child := &sliceTupleIter{idxMap: idxMap}
	sortIt := NewSortIterator(child, "amount ASC")
	sortIt.SetTempDir(tmpDir)
	sortIt.childIndexMap = idxMap
	if sortIt.Schema() == nil || sortIt.ColIndexMap() == nil {
		t.Fatalf("expected Schema and ColIndexMap to delegate to child")
	}

	// Create 5 spill runs and compact with fanIn=2 so the 5th run hits len(batch)==1 remainder path
	for i := 0; i < 5; i++ {
		sortIt.tuples = []Tuple{
			{Values: []any{storage.IntValue(int64(10 - i)), storage.FloatValue(float64(10 - i))}, Index: idxMap},
		}
		if err := sortIt.spillRun(); err != nil {
			t.Fatalf("spillRun %d failed: %v", i, err)
		}
	}
	if err := sortIt.compactSpillRuns(2); err != nil {
		t.Fatalf("compactSpillRuns failed: %v", err)
	}
	if len(sortIt.runFiles) != 2 {
		t.Fatalf("expected 2 compacted run files after fanIn=2 pass on 5 runs, got %d", len(sortIt.runFiles))
	}
	for _, p := range sortIt.runFiles {
		_ = os.Remove(p)
	}
}

func BenchmarkSortTopN_Float100k(b *testing.B) {
	idxMap := newSortTestSchemaMap()
	const n = 100000
	rows := make([]Tuple, n)
	for i := 0; i < n; i++ {
		rows[i] = Tuple{
			Values: []any{
				storage.IntValue(int64(i)),
				storage.FloatValue(float64((i*7919)%100000) / 100.0),
			},
			Index: idxMap,
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		child := &sliceTupleIter{tuples: rows, idxMap: idxMap}
		sortIt := NewSortIterator(child, "amount DESC")
		sortIt.SetLimit(50)
		if err := sortIt.Open(context.Background()); err != nil {
			b.Fatalf("Open failed: %v", err)
		}
		for {
			if _, err := sortIt.Next(context.Background()); err == io.EOF {
				break
			} else if err != nil {
				b.Fatalf("Next failed: %v", err)
			}
		}
		_ = sortIt.Close()
	}
}
