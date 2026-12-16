package cdc

import (
	"context"
	"testing"
	"time"

	"lionsql/pkg/storage/memengine"
)

func TestStreamer_CloseCancelsHistoricalBridgeGoroutine(t *testing.T) {
	s := NewStreamer(16)
	// Populate >64 historical events (more than outCh buffer) or at least enough to block if unread.
	for i := int64(1); i <= 5; i++ {
		s.OnWALRecord(memengine.WALRecord{
			LSN: i,
			Ops: []memengine.WALOp{{Type: memengine.OpInsert, Table: "t", Key: "k"}},
		})
	}

	// Subscribe with fromLSN=1 and bufSize=1 so historicalEvents (5 items) blocks the bridge goroutine on outCh <- ev.
	ch, _, _ := s.Subscribe(context.Background(), 1, "", 1)

	// Give the bridge goroutine a moment to enter historical replay send.
	time.Sleep(10 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Close()
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("Streamer.Close() blocked or timed out waiting for subscriber bridge goroutine")
	}

	// Drain outCh and verify it is closed cleanly.
	deadline := time.After(time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatalf("outCh remained open after Streamer.Close(), indicating leaked bridge goroutine")
		}
	}
}
