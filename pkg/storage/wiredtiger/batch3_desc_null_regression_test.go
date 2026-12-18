//go:build wiredtiger

package wiredtiger

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestBatch3_WT_DescIndexScan_UpperBoundExcludesNull(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "t_desc_null",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "v", Type: storage.TypeInt, Nullable: true},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_v", Columns: []string{"v"}},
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
	rows := []storage.Row{
		{Values: []storage.Value{storage.IntValue(1), storage.NullValue(storage.TypeInt)}},
		{Values: []storage.Value{storage.IntValue(2), storage.IntValue(5)}},
		{Values: []storage.Value{storage.IntValue(3), storage.IntValue(10)}},
		{Values: []storage.Value{storage.IntValue(4), storage.IntValue(15)}},
	}
	for _, r := range rows {
		if err := tx.InsertRow("t_desc_null", r); err != nil {
			t.Fatalf("InsertRow failed: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx(ReadOnly) failed: %v", err)
	}
	defer rtx.Rollback()

	cur, err := rtx.IndexScanDesc("t_desc_null", "idx_v", nil, &storage.Value{Type: storage.TypeInt, IVal: 10})
	if err != nil {
		t.Fatalf("IndexScanDesc failed: %v", err)
	}
	defer cur.Close()

	var ids []int64
	for cur.Next() {
		r, err := cur.Row()
		if err != nil {
			t.Fatalf("cur.Row failed: %v", err)
		}
		ids = append(ids, r.Values[0].IVal)
	}
	if len(ids) != 2 || ids[0] != 3 || ids[1] != 2 {
		t.Fatalf("expected descending ids [3 2] (excluding NULL row 1), got %v", ids)
	}
}
