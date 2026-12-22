package execution

import (
	"context"
	"math"
	"testing"

	"lionsql/pkg/storage"
)

func TestBatch3A_AggregateAndWindow_Float64MaxInt64NoWrap(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "t_agg_3a",
		Columns: []storage.Column{
			{Name: "grp", Type: storage.TypeInt},
			{Name: "v", Type: storage.TypeFloat},
		},
	}
	idx := NewColumnIndexMap(schema, "")
	tuples := []Tuple{
		{Index: idx, Values: []any{int64(1), float64(9223372036854775808.0)}},
	}

	child := &sliceIter{tuples: tuples, schema: []string{"grp", "v"}}
	agg := NewAggregateIterator(child, []string{"grp"}, []string{"grp", "SUM(v) AS s", "AVG(v) AS a"}, "")
	if err := agg.Open(context.Background()); err != nil {
		t.Fatalf("agg.Open: %v", err)
	}
	defer agg.Close()
	tup, err := agg.Next(context.Background())
	if err != nil {
		t.Fatalf("agg.Next: %v", err)
	}
	for _, col := range []string{"s", "a"} {
		val := tup.Get(col)
		if iv, ok := val.(int64); ok && iv == math.MinInt64 {
			t.Fatalf("aggregate %q wrapped 9223372036854775808.0 to math.MinInt64", col)
		}
	}
}
