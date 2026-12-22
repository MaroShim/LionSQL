//go:build cgo && wiredtiger

package wiredtiger

import (
	"errors"
	"testing"

	"lionsql/pkg/storage"
)

func TestWT_TxMetadata_SetReadOnly_And_Compact(t *testing.T) {
	eng := New()
	eng.SetCacheSize("64M")
	eng.SetSessionMax(32)
	eng.SetEvictionThreads(1, 2)

	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "wt_cov_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeInt},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_wt_cov_val", Columns: []string{"val"}},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	wtTx := tx.(*WTTx)

	if wtTx.SnapshotTimestamp() == 0 {
		t.Fatal("expected non-zero SnapshotTimestamp")
	}
	_ = wtTx.SnapshotLSN()
	if wtTx.CommitLSN() != 0 || wtTx.CommitTimestamp() != 0 {
		t.Fatal("expected zero CommitLSN/CommitTimestamp before Commit")
	}

	if err := wtTx.Insert("wt_cov_tbl", storage.Record{
		"id":  storage.IntValue(1),
		"val": storage.IntValue(10),
	}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := wtTx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if wtTx.CommitLSN() == 0 || wtTx.CommitTimestamp() == 0 {
		t.Fatalf("expected non-zero CommitLSN/CommitTimestamp after Commit, got lsn=%d ts=%d", wtTx.CommitLSN(), wtTx.CommitTimestamp())
	}

	// SetReadOnly dynamically blocks writes
	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx 2: %v", err)
	}
	wtTx2 := tx2.(*WTTx)
	wtTx2.SetReadOnly(true)
	if err := wtTx2.Insert("wt_cov_tbl", storage.Record{
		"id":  storage.IntValue(2),
		"val": storage.IntValue(20),
	}); !errors.Is(err, storage.ErrReadOnlyTransaction) {
		t.Fatalf("expected ErrReadOnlyTransaction after SetReadOnly(true), got %v", err)
	}
	_ = wtTx2.Rollback()

	// CompactTable on open table with secondary index
	if err := eng.CompactTable("wt_cov_tbl"); err != nil {
		t.Fatalf("CompactTable: %v", err)
	}

	// GetPartitions error paths
	if _, err := eng.GetPartitions("missing_tbl"); !errors.Is(err, storage.ErrTableNotFound) {
		t.Fatalf("expected ErrTableNotFound, got %v", err)
	}
	if _, err := eng.GetPartitions("wt_cov_tbl"); !errors.Is(err, storage.ErrTableNotPartitioned) {
		t.Fatalf("expected ErrTableNotPartitioned, got %v", err)
	}

	// GetPartitions on partitioned table
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "wt_cov_part",
		Columns: []storage.Column{
			{Name: "p", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
		Partition: &storage.PartitionDef{
			Expr:   "p",
			Column: "p",
			Func:   "COLUMN",
		},
	}); err != nil {
		t.Fatalf("CreateTable partitioned: %v", err)
	}
	pTx, _ := sess.BeginTx(storage.TxOptions{})
	_ = pTx.Insert("wt_cov_part", storage.Record{"p": storage.IntValue(2025), "id": storage.IntValue(1)})
	if err := pTx.Commit(); err != nil {
		t.Fatalf("pTx Commit: %v", err)
	}
	parts, err := eng.GetPartitions("wt_cov_part")
	if err != nil {
		t.Fatalf("GetPartitions: %v", err)
	}
	if len(parts) == 0 {
		t.Fatal("expected at least 1 partition entry")
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := eng.CompactTable("wt_cov_tbl"); err == nil {
		t.Fatal("expected CompactTable on closed engine to return error")
	}
}
