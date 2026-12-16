//go:build wiredtiger

package cdc

import (
	"fmt"
	"sync"
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/wiredtiger"
)

// TestCDC_WALHook_ConcurrentDDLDML_WiredTiger_NoDeadlock guards against the
// e.mu <-> walOrderMu AB-BA deadlock when Streamer.OnWALRecord is hooked into WiredTiger.
func TestCDC_WALHook_ConcurrentDDLDML_WiredTiger_NoDeadlock(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("wiredtiger.Open failed: %v", err)
	}
	defer eng.Close()

	streamer := NewStreamer(1000)
	defer streamer.Close()
	streamer.SetSnapshotGenerator(NewSnapshotGenerator(eng))
	eng.AddWALHook(streamer.OnWALRecord)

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

			tbl := fmt.Sprintf("wt_reg_tbl_%d", wid)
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
		t.Fatalf("concurrent WiredTiger DDL+DML with WAL hook failed: %v", e)
	}
}
