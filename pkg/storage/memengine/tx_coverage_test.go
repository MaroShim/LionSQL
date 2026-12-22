package memengine

import (
	"errors"
	"testing"

	"lionsql/pkg/storage"
)

func TestMemEngine_Tx_BatchInsertRows_And_IndexScanDesc(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	schema := &storage.TableSchema{
		Name: "tx_cov_items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "score", Type: storage.TypeInt},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_score", Columns: []string{"score"}},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	if memSess, ok := sess.(*Session); ok {
		if memSess.Engine() != eng {
			t.Fatal("expected Session.Engine() to return eng")
		}
		if err := memSess.Reset(); err != nil {
			t.Fatalf("Session.Reset: %v", err)
		}
	}

	// ReadOnly BatchInsertRows should fail (non-empty) and no-op on empty
	roTx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx ReadOnly: %v", err)
	}
	if err := roTx.BatchInsertRows("tx_cov_items", nil); err != nil {
		t.Fatalf("empty BatchInsertRows: %v", err)
	}
	if err := roTx.BatchInsertRows("tx_cov_items", []storage.Row{
		{Values: []storage.Value{storage.IntValue(1), storage.IntValue(10)}},
	}); !errors.Is(err, storage.ErrReadOnlyTransaction) {
		t.Fatalf("expected ErrReadOnlyTransaction, got %v", err)
	}
	_ = roTx.Rollback()

	// Insert rows via BatchInsertRows
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if memTx, ok := tx.(*Transaction); ok {
		if memTx.IsClosed() {
			t.Fatal("expected IsClosed() == false before commit")
		}
		if _, err := memTx.GetTable("tx_cov_items"); err != nil {
			t.Fatalf("Transaction.GetTable: %v", err)
		}
	}
	rows := []storage.Row{
		{Values: []storage.Value{storage.IntValue(1), storage.IntValue(10)}},
		{Values: []storage.Value{storage.IntValue(2), storage.IntValue(30)}},
		{Values: []storage.Value{storage.IntValue(3), storage.IntValue(20)}},
	}
	if err := tx.BatchInsertRows("tx_cov_items", rows); err != nil {
		t.Fatalf("BatchInsertRows: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if memTx, ok := tx.(*Transaction); ok {
		if !memTx.IsClosed() {
			t.Fatal("expected IsClosed() == true after commit")
		}
		if err := memTx.BatchInsertRows("tx_cov_items", rows); !errors.Is(err, storage.ErrTxClosed) {
			t.Fatalf("expected ErrTxClosed on closed BatchInsertRows, got %v", err)
		}
		if _, err := memTx.IndexScanDesc("tx_cov_items", "idx_score", nil, nil); !errors.Is(err, storage.ErrTxClosed) {
			t.Fatalf("expected ErrTxClosed on closed IndexScanDesc, got %v", err)
		}
	}

	// IndexScanDesc on committed data
	rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = rtx.Rollback() }()

	if _, err := rtx.IndexScanDesc("missing_tbl", "idx_score", nil, nil); err == nil {
		t.Fatal("expected error for missing table")
	}
	if _, err := rtx.IndexScanDesc("tx_cov_items", "missing_idx", nil, nil); !errors.Is(err, storage.ErrIndexNotFound) {
		t.Fatalf("expected ErrIndexNotFound, got %v", err)
	}

	low := storage.IntValue(10)
	high := storage.IntValue(30)
	cur, err := rtx.IndexScanDesc("tx_cov_items", "idx_score", &low, &high)
	if err != nil {
		t.Fatalf("IndexScanDesc: %v", err)
	}
	defer func() { _ = cur.Close() }()

	var scores []int64
	for cur.Next() {
		rec, err := cur.Record()
		if err != nil {
			t.Fatalf("Record: %v", err)
		}
		scores = append(scores, rec["score"].IVal)
	}
	if len(scores) != 3 || scores[0] != 30 || scores[1] != 20 || scores[2] != 10 {
		t.Fatalf("expected descending scores [30 20 10], got %v", scores)
	}
}

func TestMemEngine_Tx_Validate_Savepoint_And_SetReadOnly(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "tx_cov_val",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "v", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess1, _ := eng.NewSession()
	sess2, _ := eng.NewSession()
	defer func() {
		_ = sess1.Close()
		_ = sess2.Close()
	}()

	// Seed row 1
	initTx, _ := sess1.BeginTx(storage.TxOptions{})
	_ = initTx.Insert("tx_cov_val", storage.Record{"id": storage.IntValue(1), "v": storage.IntValue(100)})
	if err := initTx.Commit(); err != nil {
		t.Fatalf("seed Commit: %v", err)
	}

	// Validate on clean write, OCC conflict, and ReleaseSavepoint
	tx1, _ := sess1.BeginTx(storage.TxOptions{})
	tx2, _ := sess2.BeginTx(storage.TxOptions{})

	if err := tx1.(*Transaction).Validate(); err != nil {
		t.Fatalf("empty Validate: %v", err)
	}
	if _, err := tx1.Get("tx_cov_val", storage.IntValue(1)); err != nil {
		t.Fatalf("tx1 Get: %v", err)
	}

	// tx2 updates and commits first -> bumps row version before tx1 updates & validates
	if err := tx2.Update("tx_cov_val", storage.IntValue(1), storage.Record{"v": storage.IntValue(300)}); err != nil {
		t.Fatalf("tx2 Update: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("tx2 Commit: %v", err)
	}

	// tx1 updates key 1 after tx2 bumped its version -> Validate catches OCC conflict
	_ = tx1.Update("tx_cov_val", storage.IntValue(1), storage.Record{"v": storage.IntValue(200)})
	if err := tx1.(*Transaction).Validate(); err == nil {
		t.Fatal("expected Validate to fail on OCC write-write conflict")
	}
	_ = tx1.Rollback()
	if err := tx1.(*Transaction).Validate(); !errors.Is(err, storage.ErrTxClosed) {
		t.Fatalf("expected ErrTxClosed on closed Validate, got %v", err)
	}

	// Savepoint + ReleaseSavepoint + SetReadOnly
	spTx, _ := sess1.BeginTx(storage.TxOptions{})
	if err := spTx.ReleaseSavepoint("nope"); !errors.Is(err, storage.ErrSavepointNotFound) {
		t.Fatalf("expected ErrSavepointNotFound, got %v", err)
	}
	_ = spTx.Savepoint("sp1")
	_ = spTx.Savepoint("sp2")
	if err := spTx.ReleaseSavepoint("sp1"); err != nil {
		t.Fatalf("ReleaseSavepoint(sp1): %v", err)
	}
	if err := spTx.ReleaseSavepoint("sp2"); !errors.Is(err, storage.ErrSavepointNotFound) {
		t.Fatalf("expected sp2 to be released with sp1, got %v", err)
	}
	spTx.(*Transaction).SetReadOnly(true)
	if err := spTx.Insert("tx_cov_val", storage.Record{"id": storage.IntValue(2), "v": storage.IntValue(1)}); !errors.Is(err, storage.ErrReadOnlyTransaction) {
		t.Fatalf("expected ErrReadOnlyTransaction after SetReadOnly(true), got %v", err)
	}
	_ = spTx.Rollback()
	if err := spTx.ReleaseSavepoint("sp1"); !errors.Is(err, storage.ErrTxClosed) {
		t.Fatalf("expected ErrTxClosed on closed ReleaseSavepoint, got %v", err)
	}
}
