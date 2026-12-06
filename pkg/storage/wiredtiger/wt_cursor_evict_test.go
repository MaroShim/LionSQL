//go:build cgo && wiredtiger

package wiredtiger

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"lionsql/pkg/storage"
)

// TestWT_EvictCursors_DefersCloseDuringActiveTx verifies that evictCursors does not
// invoke C.go_wt_cursor_close on a session's WT_SESSION* from a foreign goroutine
// while the session has an active transaction (s.activeTx == true).
func TestWT_EvictCursors_DefersCloseDuringActiveTx(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_evict_defer_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("failed to open WT engine: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "t_evict",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sessIface, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	sess := sessIface.(*WTSession)
	defer sess.Close()

	// Populate cursorPool with a cached cursor while idle, then start an activeTx.
	cur, err := sess.acquireCursor("table:t_evict")
	if err != nil {
		t.Fatalf("acquireCursor failed: %v", err)
	}
	sess.releaseCursor("table:t_evict", cur)

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}

	// Simulate foreign DDL goroutine calling evictCursors while tx is active.
	sess.evictCursors("t_evict")

	sess.mu.Lock()
	pendingCount := len(sess.toClose)
	sess.mu.Unlock()
	if pendingCount == 0 {
		_ = tx.Rollback()
		t.Fatalf("expected evictCursors to defer cursor close into s.toClose while activeTx=true, got pendingCount=0")
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
}

// TestWT_ConcurrentDropTableAndUpdateRow_NoCursorRace stresses concurrent DML (UpdateRow)
// and DDL (CreateTable/DropTable) across multiple sessions under -race to verify zero
// cross-thread WT_SESSION/WT_CURSOR corruption.
func TestWT_ConcurrentDropTableAndUpdateRow_NoCursorRace(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_concurrent_drop_update_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("failed to open WT engine: %v", err)
	}
	defer eng.Close()

	accSchema := &storage.TableSchema{
		Name: "accounts",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "bal", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(accSchema); err != nil {
		t.Fatalf("CreateTable accounts failed: %v", err)
	}

	seedSess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	seedTx, err := seedSess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 1; i <= 20; i++ {
		rec := storage.Record{"id": storage.IntValue(int64(i)), "bal": storage.IntValue(1000)}
		if err := seedTx.Insert("accounts", rec); err != nil {
			t.Fatalf("Insert failed: %v", err)
		}
	}
	if err := seedTx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	_ = seedSess.Close()

	var stop atomic.Bool
	var wg sync.WaitGroup

	// 4 DML workers continuously updating accounts.
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			sess, err := eng.NewSession()
			if err != nil {
				t.Errorf("worker %d NewSession failed: %v", workerID, err)
				return
			}
			defer sess.Close()
			iter := 0
			for !stop.Load() {
				iter++
				tx, err := sess.BeginTx(storage.TxOptions{})
				if err != nil {
					continue
				}
				pk := storage.IntValue(int64((workerID*5 + (iter % 5)) + 1))
				row := storage.Row{Values: []storage.Value{pk, storage.IntValue(int64(1000 + iter))}}
				if err := tx.UpdateRow("accounts", pk, row); err != nil {
					_ = tx.Rollback()
					continue
				}
				_ = tx.Commit()
			}
		}(w)
	}

	// 1 DDL worker continuously creating and dropping tables (triggering evictAllCursors).
	ddlSchema := &storage.TableSchema{
		Name: "crash_ddl_r1",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "v", Type: storage.TypeVarChar},
		},
	}
	for i := 0; i < 40; i++ {
		_ = eng.CreateTable(ddlSchema)
		if s, err := eng.NewSession(); err == nil {
			if tx, err := s.BeginTx(storage.TxOptions{}); err == nil {
				_ = tx.Insert("crash_ddl_r1", storage.Record{
					"id": storage.IntValue(1),
					"v":  storage.StringValue(fmt.Sprintf("v-%d", i)),
				})
				_ = tx.Commit()
			}
			_ = s.Close()
		}
		_ = eng.DropTable("crash_ddl_r1")
	}

	stop.Store(true)
	wg.Wait()
}
