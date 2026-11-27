package cdc

import (
	"context"
	"testing"
	"time"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestStreamer_BufferSaturation_DroppedCountTracked verifies that when a slow subscriber's
// buffer is saturated, the dropped events are explicitly tracked via DroppedCount() rather than
// silently vanishing without diagnostics ([AUDIT-CDC-SUBSCRIBER-BUFFER-SATURATION-1], [RULE:ExplicitError]).
func TestStreamer_BufferSaturation_DroppedCountTracked(t *testing.T) {
	streamer := NewStreamer(100)
	defer streamer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Subscribe with a tiny buffer (buffer size 1)
	_, cancelSub, err := streamer.Subscribe(ctx, -1, "users", 1)
	if err != nil {
		t.Fatalf("failed to subscribe: %v", err)
	}
	defer cancelSub()

	// Generate 10 WAL records for table 'users'
	for i := 1; i <= 10; i++ {
		walRec := memengine.WALRecord{
			LSN:       int64(i),
			Timestamp: time.Now().UnixNano(),
			Ops: []memengine.WALOp{
				{
					Type:   memengine.OpInsert,
					Table:  "users",
					Key:    "k",
					Record: storage.Record{"id": storage.IntValue(int64(i))},
				},
			},
		}
		streamer.OnWALRecord(walRec)
	}

	// Wait briefly for worker ingestion
	time.Sleep(20 * time.Millisecond)

	// Since buffer is 1 and no one is draining outCh, events 2..10 must be counted as dropped!
	dropped := streamer.DroppedCount()
	if dropped <= 0 {
		t.Fatalf("expected non-zero DroppedCount on buffer saturation, got: %d (silent drop violation)", dropped)
	}
}
