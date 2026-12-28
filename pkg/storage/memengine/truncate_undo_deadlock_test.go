package memengine

import (
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestTruncateUndo_NoSelfDeadlockAndRebuildsIndex(t *testing.T) {
	eng := New()
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "trunc_idx_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "email", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_email", TableName: "trunc_idx_tbl", Columns: []string{"email"}, Unique: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("create table: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if err := tx.Insert("trunc_idx_tbl", storage.Record{"id": storage.IntValue(1), "email": storage.StringValue("a@b.com")}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// Trigger OpTruncateTable followed by a failing OpInsert/invalid op in the same WAL record
	// so applyWALRecordLocked invokes the truncate undo closure directly.
	done := make(chan error, 1)
	go func() {
		done <- eng.ApplyWALRecord(WALRecord{
			Ops: []WALOp{
				{Type: OpTruncateTable, Table: "trunc_idx_tbl"},
				{Type: OpInsert, Table: "nonexistent_table_to_force_rollback", Key: "1"},
			},
		})
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("deadlock detected during OpTruncateTable undo")
	}

	// Verify secondary index was rebuilt and still finds the row.
	tx3, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin tx3: %v", err)
	}
	defer tx3.Rollback()
	key := storage.StringValue("a@b.com")
	cur, err := tx3.IndexScan("trunc_idx_tbl", "idx_email", &key, &key)
	if err != nil {
		t.Fatalf("index scan after truncate undo: %v", err)
	}
	defer cur.Close()
	if !cur.Next() {
		t.Fatalf("expected 1 row in secondary index after truncate undo, got 0")
	}
}
