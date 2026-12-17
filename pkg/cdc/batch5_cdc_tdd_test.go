package cdc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/storage/memengine"
)

func TestBatch5_CDC_InvalidFromLSNReturns400AndOutboxStartRollback(t *testing.T) {
	streamer := NewStreamer(10)
	defer streamer.Close()

	req := httptest.NewRequest(http.MethodGet, "/api/cdc/stream?from_lsn=abc", nil)
	rec := httptest.NewRecorder()
	streamer.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for invalid from_lsn=abc, got %d", rec.Code)
	}

	d := NewOutboxDispatcher(nil, DispatcherConfig{})
	if err := d.Start(context.Background()); err == nil {
		t.Fatalf("expected error when streamer is nil")
	}
	if d.started.Load() {
		t.Fatalf("expected d.started to be rolled back to false after Start failure")
	}
}

type memCheckpointStore struct {
	mu   sync.Mutex
	data map[string]int64
}

func (m *memCheckpointStore) SaveCheckpoint(consumerID, table string, lsn int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[consumerID+":"+table] = lsn
	return nil
}
func (m *memCheckpointStore) GetCheckpoint(consumerID, table string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data[consumerID+":"+table], nil
}
func (m *memCheckpointStore) DeleteCheckpoint(consumerID, table string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, consumerID+":"+table)
	return nil
}
func (m *memCheckpointStore) ListCheckpoints() ([]CheckpointEntry, error) { return nil, nil }
func (m *memCheckpointStore) Close() error                            { return nil }

func TestBatch5_CDC_AllTablesCheckpointKeyConsistency(t *testing.T) {
	cp := &memCheckpointStore{data: make(map[string]int64)}
	streamer := NewStreamer(10)
	streamer.SetCheckpointStore(cp)
	defer streamer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/cdc/stream?consumer_id=c1", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		streamer.ServeHTTP(rec, req)
	}()

	for i := 0; i < 100 && streamer.SubscriberCount() == 0; i++ {
		time.Sleep(time.Millisecond)
	}
	streamer.OnWALRecord(memengine.WALRecord{
		LSN: 7,
		Ops: []memengine.WALOp{{Type: memengine.OpInsert, Table: "users"}},
	})
	for i := 0; i < 100; i++ {
		cp.mu.Lock()
		v1, v2 := cp.data["c1:"], cp.data["c1:users"]
		cp.mu.Unlock()
		if v1 > 0 || v2 > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done

	if lsn, _ := cp.GetCheckpoint("c1", ""); lsn != 7 {
		t.Fatalf("expected all-tables checkpoint under key ('c1','') = 7, got %d", lsn)
	}
}
