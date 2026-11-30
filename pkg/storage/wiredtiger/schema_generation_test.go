//go:build cgo && wiredtiger

package wiredtiger

import (
	"errors"
	"sync"
	"testing"

	"lionsql/pkg/storage"
)

// TestFault_WT_CreateIndex_vs_Concurrent_Insert verifies that if a transaction
// writes to a table while or after a concurrent CREATE INDEX executes, the engine
// either updates the new index atomically or rejects the transaction with ErrSerializationFailure,
// preventing partial/unindexed orphan rows ([Invariant 10], [Invariant 15]).
func TestFault_WT_CreateIndex_vs_Concurrent_Insert(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "amount", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	// 1. Seed 10 initial rows
	sess0, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess0.Close()

	tx0, err := sess0.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 10; i++ {
		rec := storage.Record{
			"id":     storage.IntValue(int64(i)),
			"amount": storage.IntValue(int64(i * 100)),
		}
		if err := tx0.Insert("orders", rec); err != nil {
			t.Fatalf("Insert %d failed: %v", i, err)
		}
	}
	if err := tx0.Commit(); err != nil {
		t.Fatalf("Commit seed failed: %v", err)
	}

	// 2. Start Tx1, which reads and then writes id: 998 using the schema without indexes
	sess1, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess1.Close()

	tx1, err := sess1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Tx1 caches the initial schema (0 indexes)
	if _, err := tx1.Get("orders", storage.IntValue(1)); err != nil {
		t.Fatalf("tx1 Get failed: %v", err)
	}

	// Tx1 writes row 998 (uncommitted)
	rec998 := storage.Record{
		"id":     storage.IntValue(998),
		"amount": storage.IntValue(99800),
	}
	if err := tx1.Insert("orders", rec998); err != nil {
		t.Fatalf("tx1 Insert 998 failed: %v", err)
	}

	// 3. Concurrently, CREATE INDEX executes
	idxSchema := &storage.IndexSchema{
		Name:      "ix_orders_amount",
		TableName: "orders",
		Columns:   []string{"amount"},
	}
	if err := eng.CreateIndex(idxSchema); err != nil {
		t.Fatalf("CreateIndex failed: %v", err)
	}

	// 4. Now Tx1 tries to commit
	// Because Tx1 inserted row 998 BEFORE ix_orders_amount existed, row 998 is NOT in the index.
	// Therefore, Tx1 MUST NOT be allowed to commit successfully without the index;
	// it must fail with ErrSerializationFailure to prevent silent index corruption!
	err = tx1.Commit()
	if err == nil {
		// If it committed, check if row 998 is actually in the index
		sessCheck, err := eng.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		defer sessCheck.Close()
		txCheck, err := sessCheck.BeginTx(storage.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer txCheck.Rollback()

		cur, err := txCheck.IndexScan("orders", "ix_orders_amount", nil, nil)
		if err != nil {
			t.Fatalf("IndexScan failed: %v", err)
		}
		defer cur.Close()

		found998 := false
		for cur.Next() {
			row, err := cur.Row()
			if err != nil {
				t.Fatalf("Row failed: %v", err)
			}
			if len(row.Values) > 0 && row.Values[0].Equal(storage.IntValue(998)) {
				found998 = true
			}
		}

		if !found998 {
			t.Fatalf("FATAL: tx1 committed successfully, but row 998 is MISSING from index ix_orders_amount! Index corruption detected.")
		}
	} else if !errors.Is(err, storage.ErrSerializationFailure) {
		t.Fatalf("expected ErrSerializationFailure on concurrent schema change, got: %v", err)
	}

	// Verify table vs index parity after cleanup
	sessV, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sessV.Close()
	txV, err := sessV.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer txV.Rollback()

	tableCur, err := txV.Scan("orders")
	if err != nil {
		t.Fatal(err)
	}
	defer tableCur.Close()
	tableCount := 0
	for tableCur.Next() {
		tableCount++
	}

	idxCur, err := txV.IndexScan("orders", "ix_orders_amount", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer idxCur.Close()
	idxCount := 0
	for idxCur.Next() {
		idxCount++
	}

	if tableCount != idxCount {
		t.Fatalf("Parity mismatch: table has %d rows, index has %d rows", tableCount, idxCount)
	}
}

// TestFault_WT_CreateIndex_Fresh_Insert verifies that if a transaction cached
// a schema before CREATE INDEX, but did not write yet, it refreshes its cached schema
// on first write, populates the new index, and commits successfully ([Invariant 15]).
func TestFault_WT_CreateIndex_Fresh_Insert(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "amount", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	// Start Tx1 and perform a read, caching the 0-index schema
	sess1, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess1.Close()

	tx1, err := sess1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := tx1.Get("orders", storage.IntValue(1)); err != nil && !errors.Is(err, storage.ErrKeyNotFound) {
		t.Fatalf("tx1 Get failed: %v", err)
	}

	// Concurrently create an index
	idxSchema := &storage.IndexSchema{
		Name:      "ix_orders_amount",
		TableName: "orders",
		Columns:   []string{"amount"},
	}
	if err := eng.CreateIndex(idxSchema); err != nil {
		t.Fatalf("CreateIndex failed: %v", err)
	}

	// Now Tx1 performs its first write AFTER CreateIndex
	rec := storage.Record{
		"id":     storage.IntValue(100),
		"amount": storage.IntValue(5000),
	}
	if err := tx1.Insert("orders", rec); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	if err := tx1.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Verify row 100 is present in the index
	sess2, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()

	tx2, err := sess2.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback()

	cur, err := tx2.IndexScan("orders", "ix_orders_amount", nil, nil)
	if err != nil {
		t.Fatalf("IndexScan failed: %v", err)
	}
	defer cur.Close()

	found := false
	for cur.Next() {
		r, err := cur.Row()
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Values) > 0 && r.Values[0].Equal(storage.IntValue(100)) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected row 100 in index scan, but was missing!")
	}
}

// TestFault_WT_DropTable_vs_Concurrent_Write verifies that an active transaction
// that cached a table fails with ErrTableNotFound or ErrSerializationFailure if the table is dropped concurrently.
func TestFault_WT_DropTable_vs_Concurrent_Write(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess1, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess1.Close()

	tx1, err := sess1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Cache schema in transaction
	wttx := tx1.(*WTTx)
	wttx.mu.Lock()
	if _, err := wttx.getTableLocked("items"); err != nil {
		wttx.mu.Unlock()
		t.Fatalf("getTableLocked failed: %v", err)
	}
	wttx.mu.Unlock()

	// Concurrently drop the table
	if err := eng.DropTable("items"); err != nil {
		t.Fatalf("DropTable failed: %v", err)
	}

	// Insert on the dropped table must fail closed with ErrTableNotFound
	err = tx1.Insert("items", storage.Record{"id": storage.IntValue(1), "name": storage.StringValue("box")})
	if err == nil {
		t.Fatalf("expected error on insert after table drop, got nil")
	}
	if !errors.Is(err, storage.ErrTableNotFound) && !errors.Is(err, storage.ErrSerializationFailure) {
		t.Fatalf("expected ErrTableNotFound or ErrSerializationFailure, got: %v", err)
	}
}

// TestFault_WT_AlterTable_vs_Concurrent_Write verifies that an active transaction
// that wrote to a table fails with ErrSerializationFailure if the table is altered concurrently.
func TestFault_WT_AlterTable_vs_Concurrent_Write(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "products",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "price", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess1, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess1.Close()

	tx1, err := sess1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Write a row
	if err := tx1.Insert("products", storage.Record{"id": storage.IntValue(1), "price": storage.IntValue(100)}); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Concurrently add a column
	newCol := &storage.Column{Name: "desc", Type: storage.TypeVarChar}
	if err := eng.AddColumn("products", newCol); err != nil {
		t.Fatalf("AddColumn failed: %v", err)
	}

	// Commit must fail closed
	err = tx1.Commit()
	if err == nil {
		t.Fatalf("expected error on commit after column add, got nil")
	}
	if !errors.Is(err, storage.ErrSerializationFailure) {
		t.Fatalf("expected ErrSerializationFailure, got: %v", err)
	}
}

// TestWiredTiger_DDL_Commit_BarrierRace runs concurrent goroutines for DDL (CreateIndex/AddColumn)
// and transaction Commit() synchronized via channel barriers, verifying that the TOCTOU latch
// guarantees strict atomicity: either Commit() completes before DDL begins (and DDL indexes the row),
// or Commit() fails closed with ErrSerializationFailure ([Invariant 10], [Invariant 15]).
func TestWiredTiger_DDL_Commit_BarrierRace(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	for iter := 0; iter < 10; iter++ {
		tblName := "race_tbl"
		schema := &storage.TableSchema{
			Name: tblName,
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "val", Type: storage.TypeInt},
			},
		}
		if err := eng.CreateTable(schema); err != nil {
			t.Fatalf("iter %d CreateTable failed: %v", iter, err)
		}

		sess1, err := eng.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		tx1, err := sess1.BeginTx(storage.TxOptions{})
		if err != nil {
			t.Fatal(err)
		}

		// Insert row into table before DDL
		if err := tx1.Insert(tblName, storage.Record{"id": storage.IntValue(42), "val": storage.IntValue(1042)}); err != nil {
			t.Fatalf("Insert failed: %v", err)
		}

		barrier := make(chan struct{})
		var commitErr error
		var ddlErr error

		var wg sync.WaitGroup
		wg.Add(2)

		// Goroutine 1: Commit()
		go func() {
			defer wg.Done()
			<-barrier
			commitErr = tx1.Commit()
		}()

		// Goroutine 2: CreateIndex()
		go func() {
			defer wg.Done()
			<-barrier
			ddlErr = eng.CreateIndex(&storage.IndexSchema{
				Name:      "ix_race_val",
				TableName: tblName,
				Columns:   []string{"val"},
			})
		}()

		close(barrier)
		wg.Wait()
		sess1.Close()

		if ddlErr != nil {
			t.Fatalf("iter %d CreateIndex failed: %v", iter, ddlErr)
		}

		// Atomicity assertion:
		// If Commit succeeded, the row MUST be in the newly created index.
		// If Commit failed, it MUST be ErrSerializationFailure.
		if commitErr != nil {
			if !errors.Is(commitErr, storage.ErrSerializationFailure) {
				t.Fatalf("iter %d: expected ErrSerializationFailure on commit conflict, got: %v", iter, commitErr)
			}
		} else {
			// Row must be indexed properly
			vSess, err := eng.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			vTx, err := vSess.BeginTx(storage.TxOptions{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			cur, err := vTx.IndexScan(tblName, "ix_race_val", nil, nil)
			if err != nil {
				t.Fatalf("iter %d: IndexScan failed: %v", iter, err)
			}
			foundRow := false
			for cur.Next() {
				row, err := cur.Row()
				if err == nil && len(row.Values) > 0 && row.Values[0].Equal(storage.IntValue(42)) {
					foundRow = true
					break
				}
			}
			cur.Close()
			_ = vTx.Rollback()
			vSess.Close()

			if !foundRow {
				t.Fatalf("iter %d: FATAL: Commit() returned success but row 42 was MISSING from index ix_race_val! TOCTOU corruption occurred.", iter)
			}
		}

		// Clean up table for next iteration
		if err := eng.DropTable(tblName); err != nil {
			t.Fatalf("iter %d: DropTable failed: %v", iter, err)
		}
	}
}
