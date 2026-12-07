//go:build cgo && wiredtiger

package wiredtiger

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"lionsql/pkg/storage"
)

func TestWiredTiger_DropRecreate_ConcurrentNoEBUSY(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = eng.Close() }()

	const workers = 4
	const iters = 25

	var wg sync.WaitGroup
	errCh := make(chan error, workers*iters)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			tblName := fmt.Sprintf("gen_drop_t_%d", wid)
			for i := 0; i < iters; i++ {
				schema := &storage.TableSchema{
					Name: tblName,
					Columns: []storage.Column{
						{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
						{Name: "code", Type: storage.TypeInt},
					},
					Indexes: []storage.IndexSchema{
						{Name: fmt.Sprintf("idx_%d_code", wid), TableName: tblName, Columns: []string{"code"}, Unique: true},
					},
				}
				if err := eng.CreateTable(schema); err != nil {
					errCh <- fmt.Errorf("w%d iter%d CreateTable: %w", wid, i, err)
					return
				}

				sess, err := eng.NewSession()
				if err != nil {
					errCh <- fmt.Errorf("w%d iter%d NewSession: %w", wid, i, err)
					return
				}
				tx, err := sess.BeginTx(storage.TxOptions{})
				if err != nil {
					_ = sess.Close()
					errCh <- fmt.Errorf("w%d iter%d BeginTx: %w", wid, i, err)
					return
				}
				rec := storage.Record{
					"id":   storage.IntValue(int64(i + 1)),
					"code": storage.IntValue(int64(i + 1000)),
				}
				if err := tx.Insert(tblName, rec); err != nil {
					_ = tx.Rollback()
					_ = sess.Close()
					errCh <- fmt.Errorf("w%d iter%d Insert: %w", wid, i, err)
					return
				}
				if err := tx.Commit(); err != nil {
					_ = sess.Close()
					errCh <- fmt.Errorf("w%d iter%d Commit: %w", wid, i, err)
					return
				}
				_ = sess.Close()

				if err := eng.DropTable(tblName); err != nil {
					errCh <- fmt.Errorf("w%d iter%d DropTable: %w", wid, i, err)
					return
				}
			}
		}(w)
	}

	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
}

func TestWiredTiger_StartupOrphanTableGC(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	schema := &storage.TableSchema{
		Name: "orphan_seed_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Simulate an unreferenced orphan .wt file left after a crash.
	orphanPath := filepath.Join(dir, "stale_orphan__g99.wt")
	if err := os.WriteFile(orphanPath, []byte("orphan"), 0644); err != nil {
		t.Fatalf("WriteFile orphan failed: %v", err)
	}

	eng2 := New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	defer func() { _ = eng2.Close() }()

	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Fatalf("expected orphan file %s to be garbage-collected on startup, stat err=%v", orphanPath, err)
	}
	if _, err := eng2.GetTable("orphan_seed_tbl"); err != nil {
		t.Fatalf("expected active table orphan_seed_tbl to remain intact: %v", err)
	}
}
