//go:build cgo && wiredtiger

package wiredtiger

import (
	"sync"
	"testing"

	"lionsql/pkg/storage"
)

func TestWTTx_SyncAndClearTableTracking_NoClosedRace(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	defer eng.Close()

	sch := &storage.TableSchema{
		Name: "wt_race_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}
	if err := eng.CreateTable(sch); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	for i := 0; i < 40; i++ {
		sess, err := eng.NewSession()
		if err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		tx, err := sess.BeginTx(storage.TxOptions{})
		if err != nil {
			_ = sess.Close()
			t.Fatalf("BeginTx: %v", err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			syncWTTxGeneration(tx, "wt_race_tbl", uint64(i+2))
			clearWTTxTableTracking(tx, "wt_race_tbl")
		}()
		go func() {
			defer wg.Done()
			_ = tx.Rollback()
		}()
		wg.Wait()
		_ = sess.Close()
	}
}
