package engine

import (
	"context"
	"sync"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestAutoAnalyzer_CloseWaitsForInFlightGoroutines(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	aa := NewAutoAnalyzer(coord, AutoAnalyzeConfig{
		Enabled:      true,
		MinThreshold: 1,
		ScaleFactor:  0.1,
	})

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				aa.RecordMutation("nonexistent_tbl", 1)
			}
		}()
	}
	wg.Wait()
	aa.Close()
}

func TestClientSession_IsCancelRequested_NoRace(t *testing.T) {
	cs := &ClientSession{ID: "cancel-race"}
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	cs.SetCancel(cancel)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			cs.CancelQuery()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_ = cs.IsCancelRequested()
			_ = cs.GetQueryContext()
		}
	}()
	wg.Wait()
}
