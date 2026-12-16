package cdc

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
)

// TestCDC_WALHook_ConcurrentDDLDML_NoDeadlock verifies that attaching Streamer.OnWALRecord
// with SnapshotGenerator to memengine never deadlocks under concurrent CreateTable/Insert/DropTable.
func TestCDC_WALHook_ConcurrentDDLDML_NoDeadlock(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	streamer := NewStreamer(1000)
	defer streamer.Close()
	streamer.SetSnapshotGenerator(NewSnapshotGenerator(eng))
	eng.SetWALHook(streamer.OnWALRecord)

	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			sess, err := eng.NewSession()
			if err != nil {
				errCh <- err
				return
			}
			defer sess.Close()

			tbl := fmt.Sprintf("reg_tbl_%d", wid)
			if err := eng.CreateTable(&storage.TableSchema{
				Name: tbl,
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
					{Name: "val", Type: storage.TypeVarChar},
				},
			}); err != nil {
				errCh <- err
				return
			}

			tx, err := sess.BeginTx(storage.TxOptions{})
			if err != nil {
				errCh <- err
				return
			}
			for i := 1; i <= 20; i++ {
				if err := tx.Insert(tbl, storage.Record{
					"id":  storage.IntValue(int64(i)),
					"val": storage.StringValue(fmt.Sprintf("v-%d", i)),
				}); err != nil {
					_ = tx.Rollback()
					errCh <- err
					return
				}
			}
			if err := tx.Commit(); err != nil {
				errCh <- err
				return
			}
			if err := eng.DropTable(tbl); err != nil {
				errCh <- err
				return
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent DDL+DML with WAL hook failed: %v", e)
	}
}

// TestCDC_LazyRawTupleDecode_Arrow verifies that live WALOps carrying only binary V2 tuple
// bytes (op.Record == nil && op.Schema == nil) are lazily decoded when streamed over Arrow IPC.
func TestCDC_LazyRawTupleDecode_Arrow(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	tblSchema := &storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "amount", Type: storage.TypeFloat},
			{Name: "status", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(tblSchema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	streamer := NewStreamer(100)
	defer streamer.Close()
	streamer.SetSnapshotGenerator(NewSnapshotGenerator(eng))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, "/api/cdc/stream?table=orders&format=arrow&snapshot=never&from_lsn=0", nil).WithContext(ctx)
	rec := newSafeRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		streamer.ServeHTTP(rec, req)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if streamer.SubscriberCount() == 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if streamer.SubscriberCount() != 1 {
		t.Fatalf("expected 1 subscriber, got %d", streamer.SubscriberCount())
	}

	rawBytes, err := storage.EncodeTuple(tblSchema, storage.Record{
		"id":     storage.IntValue(42),
		"amount": storage.FloatValue(77.25),
		"status": storage.StringValue("LAZY_OK"),
	})
	if err != nil {
		t.Fatalf("EncodeRow failed: %v", err)
	}

	// Emit WALRecord with only binary Data (Schema == nil, Record == nil), matching memengine/wt tx.Commit
	streamer.OnWALRecord(memengine.WALRecord{
		LSN:       10,
		Timestamp: time.Now().UnixNano(),
		Ops: []memengine.WALOp{
			{
				Type:  memengine.OpInsert,
				Table: "orders",
				Key:   "42",
				Data:  rawBytes,
			},
		},
	})

	var gotID int64
	var gotAmt float64
	var gotStatus string
	var decoded bool

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw := rec.Bytes()
		if len(raw) > 0 {
			if rdr, err := ipc.NewReader(bytes.NewReader(raw)); err == nil {
				for rdr.Next() {
					b := rdr.RecordBatch()
					if b.NumRows() > 0 {
						gotID = b.Column(4).(*array.Int64).Value(0)
						gotAmt = b.Column(5).(*array.Float64).Value(0)
						gotStatus = b.Column(6).(*array.String).Value(0)
						decoded = true
					}
				}
				rdr.Release()
				if decoded {
					break
				}
			}
		}
		time.Sleep(2 * time.Millisecond)
	}

	cancel()
	<-done

	if !decoded {
		t.Fatalf("timed out waiting for lazy-decoded Arrow batch")
	}
	if gotID != 42 || gotAmt != 77.25 || gotStatus != "LAZY_OK" {
		t.Fatalf("unexpected decoded values: id=%d amt=%v status=%q", gotID, gotAmt, gotStatus)
	}
}
