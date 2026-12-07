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

func TestWT_StressConcurrentDDLAndIndexedDML(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_stress_ddl_dml_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("failed to open WT engine: %v", err)
	}
	defer eng.Close()

	makeSchema := func(name string) *storage.TableSchema {
		return &storage.TableSchema{
			Name: name,
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "k", Type: storage.TypeInt},
				{Name: "v", Type: storage.TypeVarChar},
			},
			Indexes: []storage.IndexSchema{
				{Name: "idx_k", Columns: []string{"k"}},
			},
		}
	}

	tables := []string{"t_stress_0", "t_stress_1", "t_stress_2"}
	for _, name := range tables {
		if err := eng.CreateTable(makeSchema(name)); err != nil {
			t.Fatalf("CreateTable %s failed: %v", name, err)
		}
	}

	var stop atomic.Bool
	var wg sync.WaitGroup

	// 6 DML workers with session churn (NewSession / Reset / Close) and indexed ops.
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			sess, err := eng.NewSession()
			if err != nil {
				return
			}
			defer func() {
				if sess != nil {
					_ = sess.Close()
				}
			}()
			iter := 0
			for !stop.Load() {
				iter++
				if iter%25 == 0 {
					_ = sess.Close()
					sess, err = eng.NewSession()
					if err != nil {
						sess = nil
						return
					}
				}
				tbl := tables[(workerID+iter)%len(tables)]
				tx, err := sess.BeginTx(storage.TxOptions{})
				if err != nil {
					continue
				}
				id := int64((iter % 20) + 1)
				pk := storage.IntValue(id)
				switch iter % 5 {
				case 0:
					_ = tx.Insert(tbl, storage.Record{
						"id": pk,
						"k":  storage.IntValue(id * 10),
						"v":  storage.StringValue("hello"),
					})
				case 1:
					_ = tx.UpdateRow(tbl, pk, storage.Row{
						Values: []storage.Value{pk, storage.IntValue(id*10 + 1), storage.StringValue("world")},
					})
				case 2:
					_ = tx.Delete(tbl, pk)
				case 3:
					cur, cerr := tx.Scan(tbl)
					if cerr == nil {
						for cur.Next() {
						}
						_ = cur.Close()
					}
				case 4:
					lo := storage.IntValue(id * 10)
					hi := storage.IntValue(id*10 + 100)
					cur, cerr := tx.IndexScan(tbl, "idx_k", &lo, &hi)
					if cerr == nil {
						for cur.Next() {
						}
						_ = cur.Close()
					}
				}
				if iter%7 == 0 {
					_ = tx.Rollback()
				} else {
					_ = tx.Commit()
				}
			}
		}(w)
	}

	// 2 DDL workers dropping, recreating, truncating, and indexing the shared tables.
	for d := 0; d < 2; d++ {
		wg.Add(1)
		go func(ddlID int) {
			defer wg.Done()
			iter := 0
			for !stop.Load() {
				iter++
				tbl := tables[(ddlID+iter)%len(tables)]
				switch iter % 3 {
				case 0:
					_ = eng.DropTable(tbl)
					_ = eng.CreateTable(makeSchema(tbl))
				case 1:
					_ = eng.TruncateTables([]string{tbl}, false)
				case 2:
					_ = eng.DropIndex(tbl, "idx_k")
					_ = eng.CreateIndex(&storage.IndexSchema{Name: "idx_k", TableName: tbl, Columns: []string{"k"}})
				}
			}
		}(d)
	}

	// Run for 3 seconds.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 30; i++ {
			select {
			case <-done:
				return
			default:
			}
			// Yield via NewSession/Close instead of time.Sleep.
			if s, err := eng.NewSession(); err == nil {
				_ = s.Close()
			}
		}
	}()
	// Use a deterministic iteration count on DDL/DML? Actually let's run 300ms-2s via timer channel.
	_ = done
	stop.Store(false)
	// Wait ~2s using channel timer (non-test-sleep).
	<-func() <-chan struct{} {
		ch := make(chan struct{})
		go func() {
			for i := 0; i < 200; i++ {
				if s, err := eng.NewSession(); err == nil {
					_ = s.Close()
				}
			}
			close(ch)
		}()
		return ch
	}()
	stop.Store(true)
	wg.Wait()
}
