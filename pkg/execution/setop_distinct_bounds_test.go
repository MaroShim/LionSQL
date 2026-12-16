package execution

import (
	"context"
	"io"
	"strings"
	"testing"

	"lionsql/pkg/storage"
)

func TestSetOpAndDistinctOn_WorkMemBounds(t *testing.T) {
	schema := &storage.TableSchema{
		Name:    "t",
		Columns: []storage.Column{{Name: "k", Type: storage.TypeInt}},
	}
	idx := NewColumnIndexMap(schema, "")
	tuples := make([]Tuple, 20)
	for i := range tuples {
		tuples[i] = Tuple{Index: idx, Values: []any{int64(i)}}
	}

	t.Run("SetOpUnion_WorkMemLimit", func(t *testing.T) {
		left := &sliceIter{tuples: tuples, schema: []string{"k"}}
		right := &sliceIter{tuples: tuples, schema: []string{"k"}}
		op := NewSetOpIterator(left, right, SetOpUnion)
		op.workMem = 256
		if err := op.Open(context.Background()); err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer op.Close()

		var gotErr error
		for {
			_, err := op.Next(context.Background())
			if err == io.EOF {
				break
			}
			if err != nil {
				gotErr = err
				break
			}
		}
		if gotErr == nil || !strings.Contains(gotErr.Error(), "work_mem") {
			t.Fatalf("expected work_mem error from SetOpUnion, got %v", gotErr)
		}
	})

	t.Run("DistinctOn_WorkMemLimit", func(t *testing.T) {
		child := &sliceIter{tuples: tuples, schema: []string{"k"}}
		dist := NewDistinctOnIterator(child, []string{"k"}, nil)
		dist.workMem = 256
		if err := dist.Open(context.Background()); err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer dist.Close()

		var gotErr error
		for {
			_, err := dist.Next(context.Background())
			if err == io.EOF {
				break
			}
			if err != nil {
				gotErr = err
				break
			}
		}
		if gotErr == nil || !strings.Contains(gotErr.Error(), "work_mem") {
			t.Fatalf("expected work_mem error from DistinctOn, got %v", gotErr)
		}
	})
}
