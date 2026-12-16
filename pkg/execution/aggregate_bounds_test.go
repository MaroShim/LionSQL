package execution

import (
	"context"
	"io"
	"strings"
	"testing"

	"lionsql/pkg/storage"
)

type sliceIter struct {
	tuples []Tuple
	idx    int
	schema []string
}

func (s *sliceIter) Open(context.Context) error { s.idx = 0; return nil }
func (s *sliceIter) Next(context.Context) (Tuple, error) {
	if s.idx >= len(s.tuples) {
		return Tuple{}, io.EOF
	}
	t := s.tuples[s.idx]
	s.idx++
	return t, nil
}
func (s *sliceIter) Close() error                { return nil }
func (s *sliceIter) Schema() []string            { return s.schema }
func (s *sliceIter) ColIndexMap() *ColumnIndexMap { return nil }

func TestAggregateIterator_WorkMemGroupLimit(t *testing.T) {
	schema := &storage.TableSchema{
		Name:    "t",
		Columns: []storage.Column{{Name: "k", Type: storage.TypeInt}},
	}
	idx := NewColumnIndexMap(schema, "")
	tuples := make([]Tuple, 20)
	for i := range tuples {
		tuples[i] = Tuple{Index: idx, Values: []any{int64(i)}}
	}

	child := &sliceIter{tuples: tuples, schema: []string{"k"}}
	agg := NewAggregateIterator(child, []string{"k"}, []string{"k", "COUNT(*)"}, "")
	agg.workMem = 1024 // 1024 / 128 = 8 groups max

	err := agg.Open(context.Background())
	if err == nil || !strings.Contains(err.Error(), "work_mem") {
		t.Fatalf("expected work_mem group limit error, got %v", err)
	}
}
