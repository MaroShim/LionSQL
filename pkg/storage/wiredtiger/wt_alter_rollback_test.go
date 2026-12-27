//go:build cgo && wiredtiger

package wiredtiger_test

import (
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/wiredtiger"
)

func setupWTAlterRollbackDB(t *testing.T) (*wiredtiger.Engine, *storage.TableSchema) {
	t.Helper()
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	origSchema := &storage.TableSchema{
		Name: "alter_rb_t",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "mid", Type: storage.TypeVarChar},
			{Name: "tail", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(origSchema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := int64(1); i <= 5; i++ {
		if err := tx.Insert("alter_rb_t", storage.Record{
			"id":   storage.IntValue(i),
			"mid":  storage.StringValue("val_" + storage.IntValue(i).String()),
			"tail": storage.IntValue(i * 100),
		}); err != nil {
			t.Fatalf("seed insert %d failed: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("seed commit failed: %v", err)
	}
	snap := origSchema.Clone()
	return eng, &snap
}

func dropMidColumn(sch *storage.TableSchema) error {
	sch.Columns = []storage.Column{
		sch.Columns[0],
		sch.Columns[2],
	}
	return nil
}

func TestWT_AlterTable_DropColumn_RollbackToSavepoint(t *testing.T) {
	eng, origSchema := setupWTAlterRollbackDB(t)

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := tx.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint failed: %v", err)
	}

	if err := eng.AlterTableInTx(tx, "alter_rb_t", dropMidColumn); err != nil {
		t.Fatalf("AlterTableInTx DROP COLUMN failed: %v", err)
	}

	if err := tx.RollbackTo("sp1"); err != nil {
		t.Fatalf("RollbackTo sp1 failed: %v", err)
	}
	// Restore original schema metadata (just like Coordinator's DDL rollback action).
	if err := eng.RestoreTableSchemaInTx(tx, "alter_rb_t", origSchema); err != nil {
		t.Fatalf("RestoreTableSchemaInTx failed: %v", err)
	}

	// Verify all original rows decode cleanly with all 3 original columns intact!
	for i := int64(1); i <= 5; i++ {
		rec, err := tx.Get("alter_rb_t", storage.IntValue(i))
		if err != nil {
			t.Fatalf("tx.Get(%d) after RollbackTo failed: %v", i, err)
		}
		if len(rec) != 3 {
			t.Fatalf("expected 3 columns for pk=%d after RollbackTo, got %d: %+v", i, len(rec), rec)
		}
		wantMid := "val_" + storage.IntValue(i).String()
		if got, ok := rec.Get("mid"); !ok || got.String() != wantMid {
			t.Fatalf("pk=%d mid mismatch: got %v (ok=%v), want %q", i, got, ok, wantMid)
		}
		if got, ok := rec.Get("tail"); !ok || got.IVal != i*100 {
			t.Fatalf("pk=%d tail mismatch: got %v (ok=%v), want %d", i, got, ok, i*100)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit after RollbackTo failed: %v", err)
	}
}
