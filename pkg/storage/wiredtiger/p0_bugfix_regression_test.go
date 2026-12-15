//go:build wiredtiger

package wiredtiger

import (
	"fmt"
	"testing"

	"lionsql/pkg/storage"
)

func TestWTTx_Rollback_DoesNotPolluteKnownPartitions(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "part_rb_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "region", Type: storage.TypeVarChar},
		},
		Partition: &storage.PartitionDef{
			Expr:   "region",
			Column: "region",
			Func:   "COLUMN",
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

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 0; i < 5; i++ {
		if err := tx.Insert("part_rb_tbl", storage.Record{
			"id":     storage.IntValue(int64(i + 1)),
			"region": storage.StringValue(fmt.Sprintf("ghost_%d", i)),
		}); err != nil {
			t.Fatalf("Insert %d failed: %v", i, err)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}

	eng.partitionKeysMu.Lock()
	parts := eng.partitionKeys["part_rb_tbl"]
	n := len(parts)
	eng.partitionKeysMu.Unlock()
	if n != 0 {
		t.Fatalf("expected 0 partitionKeys after rollback, got %d (%v)", n, parts)
	}
}

func TestWT_SecondaryIndex_CGoPointerSafety(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "idx_cgo_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "email", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_email", Columns: []string{"email"}, Unique: true},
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

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 0; i < 20; i++ {
		if err := tx.Insert("idx_cgo_tbl", storage.Record{
			"id":    storage.IntValue(int64(i + 1)),
			"email": storage.StringValue(fmt.Sprintf("user%02d@example.com", i)),
		}); err != nil {
			t.Fatalf("Insert %d failed: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx read failed: %v", err)
	}
	defer rtx.Rollback()

	cur, err := rtx.IndexScan("idx_cgo_tbl", "idx_email", nil, nil)
	if err != nil {
		t.Fatalf("IndexScan failed: %v", err)
	}
	cnt := 0
	for cur.Next() {
		cnt++
	}
	cur.Close()
	if cnt != 20 {
		t.Fatalf("expected 20 rows from IndexScan, got %d", cnt)
	}

	curDesc, err := rtx.IndexScanDesc("idx_cgo_tbl", "idx_email", nil, nil)
	if err != nil {
		t.Fatalf("IndexScanDesc failed: %v", err)
	}
	cntDesc := 0
	for curDesc.Next() {
		cntDesc++
	}
	curDesc.Close()
	if cntDesc != 20 {
		t.Fatalf("expected 20 rows from IndexScanDesc, got %d", cntDesc)
	}
}
