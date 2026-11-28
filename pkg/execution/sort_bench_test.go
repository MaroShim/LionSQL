package execution_test

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"testing"

	"lionsql/pkg/execution"
)

func BenchmarkSort_10k_Quicksort(b *testing.B) {
	n := 10000
	schema := []string{"id", "val", "category"}
	r := rand.New(rand.NewSource(42))
	baseTuples := make([]execution.Tuple, n)
	for i := 0; i < n; i++ {
		baseTuples[i] = execution.NewTupleFromMap(map[string]any{
			"id":       int64(i + 1),
			"val":      float64(r.Intn(100000)),
			"category": fmt.Sprintf("cat-%d", r.Intn(10)),
		}, schema)
	}

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		b.StopTimer()
		tuplesCopy := make([]execution.Tuple, n)
		copy(tuplesCopy, baseTuples)
		mock := &mockTupleIterator{schema: schema, tuples: tuplesCopy}
		sortIter := execution.NewSortIterator(mock, "val ASC")
		sortIter.SetWorkMem(64 * 1024 * 1024) // in-memory quicksort
		ctx := context.Background()
		b.StartTimer()

		if err := sortIter.Open(ctx); err != nil {
			b.Fatalf("Open failed: %v", err)
		}
		for {
			_, err := sortIter.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatalf("Next failed: %v", err)
			}
		}
		_ = sortIter.Close()
	}
}

func BenchmarkSort_100k_Quicksort(b *testing.B) {
	n := 100000
	schema := []string{"id", "val", "category"}
	r := rand.New(rand.NewSource(42))
	baseTuples := make([]execution.Tuple, n)
	for i := 0; i < n; i++ {
		baseTuples[i] = execution.NewTupleFromMap(map[string]any{
			"id":       int64(i + 1),
			"val":      float64(r.Intn(1000000)),
			"category": fmt.Sprintf("cat-%d", r.Intn(20)),
		}, schema)
	}

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		b.StopTimer()
		tuplesCopy := make([]execution.Tuple, n)
		copy(tuplesCopy, baseTuples)
		mock := &mockTupleIterator{schema: schema, tuples: tuplesCopy}
		sortIter := execution.NewSortIterator(mock, "val ASC")
		sortIter.SetWorkMem(256 * 1024 * 1024) // in-memory quicksort
		ctx := context.Background()
		b.StartTimer()

		if err := sortIter.Open(ctx); err != nil {
			b.Fatalf("Open failed: %v", err)
		}
		for {
			_, err := sortIter.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatalf("Next failed: %v", err)
			}
		}
		_ = sortIter.Close()
	}
}
