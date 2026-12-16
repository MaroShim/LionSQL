package cdc

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
)

func (r *safeRecorder) Bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.Body.Bytes()
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func TestStreamer_ArrowValidationErrors(t *testing.T) {
	eng := setupTestStorageEngineWithData(t, 1)
	defer eng.Close()

	streamer := NewStreamer(100)
	defer streamer.Close()
	streamer.SetSnapshotGenerator(NewSnapshotGenerator(eng))

	// Missing table parameter -> 400 Bad Request
	req1 := httptest.NewRequest(http.MethodGet, "/api/cdc/stream?format=arrow", nil)
	rec1 := httptest.NewRecorder()
	streamer.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request when table is omitted, got %d", rec1.Code)
	}

	// Unknown table -> 404 Not Found
	req2 := httptest.NewRequest(http.MethodGet, "/api/cdc/stream?format=arrow&table=no_such_table", nil)
	rec2 := httptest.NewRecorder()
	streamer.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotFound {
		t.Fatalf("expected 404 Not Found for unknown table, got %d", rec2.Code)
	}
}

func TestStreamer_ArrowSnapshotAndLiveStream(t *testing.T) {
	eng := setupTestStorageEngineWithData(t, 3)
	defer eng.Close()

	streamer := NewStreamer(100)
	defer streamer.Close()
	streamer.SetSnapshotGenerator(NewSnapshotGenerator(eng))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Negotiate Arrow format via Accept header
	req := httptest.NewRequest(http.MethodGet, "/api/cdc/stream?table=orders&from_lsn=0", nil).WithContext(ctx)
	req.Header.Set("Accept", ArrowMIMEType)
	rec := newSafeRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		streamer.ServeHTTP(rec, req)
	}()

	// Wait deterministically for initial snapshot IPC batch + subscriber registration
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if streamer.SubscriberCount() == 1 && len(rec.Bytes()) > 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if streamer.SubscriberCount() != 1 {
		t.Fatalf("expected 1 active subscriber, got %d", streamer.SubscriberCount())
	}

	// Emit a live INSERT and DELETE after snapshot
	liveLSN := eng.CurrentLSN() + 10
	streamer.OnWALRecord(memengine.WALRecord{
		LSN:       liveLSN,
		Timestamp: time.Now().UnixNano(),
		Ops: []memengine.WALOp{
			{
				Type:  memengine.OpInsert,
				Table: "orders",
				Key:   "99",
				Record: storage.Record{
					"id":          storage.Value{Type: storage.TypeInt, IVal: 99},
					"customer_id": storage.Value{Type: storage.TypeInt, IVal: 500},
					"amount":      storage.Value{Type: storage.TypeFloat, FVal: 123.45},
					"status":      storage.Value{Type: storage.TypeVarChar, SVal: "PAID"},
				},
			},
			{
				Type:  memengine.OpDelete,
				Table: "orders",
				Key:   "1",
			},
		},
	})

	// Wait deterministically until total decoded rows == 5 (3 snapshot + 2 live)
	var decodedOps []uint8
	var decodedIDs []int64
	var decodedIDNulls []bool

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		raw := rec.Bytes()
		if len(raw) > 0 {
			if rdr, err := ipc.NewReader(bytes.NewReader(raw)); err == nil {
				ops := make([]uint8, 0, 5)
				ids := make([]int64, 0, 5)
				nulls := make([]bool, 0, 5)
				for rdr.Next() {
					b := rdr.RecordBatch()
					opCol := b.Column(2).(*array.Uint8)
					idCol := b.Column(4).(*array.Int64)
					for i := 0; i < int(b.NumRows()); i++ {
						ops = append(ops, opCol.Value(i))
						nulls = append(nulls, idCol.IsNull(i))
						if !idCol.IsNull(i) {
							ids = append(ids, idCol.Value(i))
						} else {
							ids = append(ids, 0)
						}
					}
				}
				rdr.Release()
				if len(ops) >= 5 {
					decodedOps = ops
					decodedIDs = ids
					decodedIDNulls = nulls
					break
				}
			}
		}
		time.Sleep(2 * time.Millisecond)
	}

	cancel()
	<-done

	if ct := rec.Header().Get("Content-Type"); ct != ArrowMIMEType {
		t.Fatalf("expected Content-Type %q, got %q", ArrowMIMEType, ct)
	}
	if len(decodedOps) != 5 {
		t.Fatalf("expected 5 total Arrow rows (3 snapshot + 2 live), got %d", len(decodedOps))
	}
	for i := 0; i < 3; i++ {
		if decodedOps[i] != ArrowOpSnapshot {
			t.Fatalf("row %d expected ArrowOpSnapshot (%d), got %d", i, ArrowOpSnapshot, decodedOps[i])
		}
	}
	if decodedOps[3] != ArrowOpInsert || decodedIDs[3] != 99 || decodedIDNulls[3] {
		t.Fatalf("row 3 expected INSERT id=99, got op=%d id=%d null=%v", decodedOps[3], decodedIDs[3], decodedIDNulls[3])
	}
	if decodedOps[4] != ArrowOpDelete || !decodedIDNulls[4] {
		t.Fatalf("row 4 expected DELETE with null id, got op=%d null=%v", decodedOps[4], decodedIDNulls[4])
	}
}
