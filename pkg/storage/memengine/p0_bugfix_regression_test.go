package memengine

import (
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestMemengine_ScanPartitions_NonPartitioned_NoSelfDeadlock(t *testing.T) {
	eng := New()
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "plain_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	wtx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := wtx.Insert("plain_tbl", storage.Record{
		"id":  storage.IntValue(1),
		"val": storage.StringValue("ok"),
	}); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}
	if err := wtx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx read failed: %v", err)
	}
	defer rtx.Rollback()

	type scanResult struct {
		cur storage.Cursor
		err error
	}
	ch := make(chan scanResult, 1)
	go func() {
		c, e := rtx.(*Transaction).ScanPartitions("plain_tbl", []string{"p0"})
		ch <- scanResult{cur: c, err: e}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("ScanPartitions failed: %v", res.err)
		}
		defer res.cur.Close()
		count := 0
		for res.cur.Next() {
			count++
		}
		if count != 1 {
			t.Fatalf("expected 1 row, got %d", count)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("ScanPartitions on non-partitioned table deadlocked on tx.mu")
	}
}
