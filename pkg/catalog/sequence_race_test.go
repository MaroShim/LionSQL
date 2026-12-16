package catalog

import (
	"math"
	"sync"
	"testing"
)

func TestCatalog_ListSequencesLocked_NoRaceWithNext(t *testing.T) {
	cat := New(nil)
	seq := &SequenceDef{
		Name:      "seq_race",
		StartWith: 1,
		Increment: 1,
		MinValue:  1,
		MaxValue:  math.MaxInt64,
	}
	if err := cat.RegisterSequence(seq); err != nil {
		t.Fatalf("RegisterSequence: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_, _ = seq.Next()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			cat.mu.RLock()
			_ = cat.listSequencesLocked()
			cat.mu.RUnlock()
		}
	}()
	wg.Wait()
}

func TestSequenceDef_Next_NegativeMaxValueNoUnderflow(t *testing.T) {
	seq := &SequenceDef{
		Name:      "seq_neg",
		StartWith: math.MinInt64 + 1,
		Increment: 10,
		MinValue:  math.MinInt64,
		MaxValue:  math.MinInt64 + 5,
		HasNext:   true,
		Current:   math.MinInt64 + 1,
	}
	if _, err := seq.Next(); err == nil {
		t.Fatalf("expected ErrSequenceExhausted when exceeding negative MaxValue, got nil (Current=%d)", seq.Current)
	}
}
