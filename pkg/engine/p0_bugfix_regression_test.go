package engine

import (
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestReapIdleClientSessions_TempTableDDL_NoSelfDeadlock(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	coord := NewCoordinator(catalog.New(eng), eng, DefaultConfig())
	defer coord.Close()

	sessID := "idle_temp_ddl_sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE #idle_tmp (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("CREATE TABLE #idle_tmp failed: %v", err)
	}

	cs := coord.GetSession(sessID)
	if cs == nil {
		t.Fatal("expected session to exist")
	}
	cs.Mu.Lock()
	cs.lastUsedAt = time.Now().Add(-10 * time.Minute)
	cs.Mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		coord.ReapIdleClientSessions(1 * time.Second)
	}()

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("ReapIdleClientSessions deadlocked on cs.Mu while rolling back #temp DDL")
	}

	if cs.Tx() != nil {
		t.Fatal("expected idle transaction to be rolled back")
	}
}

func TestTransactionalDDL_AlterDropColumn_RollbackPreservesOrdinals(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	coord := NewCoordinator(catalog.New(eng), eng, DefaultConfig())
	defer coord.Close()

	sessID := "tx_drop_col_ord"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE ord_tbl (a INT PRIMARY KEY, b VARCHAR(50), c INT)"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO ord_tbl (a, b, c) VALUES (1, 'beta', 99)"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ALTER TABLE ord_tbl DROP COLUMN b"); err != nil {
		t.Fatalf("ALTER TABLE DROP COLUMN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, "SELECT a, b, c FROM ord_tbl WHERE a = 1")
	if err != nil {
		t.Fatalf("SELECT after ROLLBACK failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["b"] != "beta" || res.Rows[0]["c"] != int64(99) {
		t.Fatalf("column ordinals corrupted after DROP COLUMN rollback: got %+v", res.Rows)
	}
}

func TestTransactionalDDL_CreateDropTempTable_RollbackNoLeak(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	coord := NewCoordinator(catalog.New(eng), eng, DefaultConfig())
	defer coord.Close()

	sessID := "tx_temp_leak"
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE #t_leak (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("CREATE TABLE #t_leak failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP TABLE #t_leak"); err != nil {
		t.Fatalf("DROP TABLE #t_leak failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK failed: %v", err)
	}

	tables, _ := eng.ListTables()
	for _, tbl := range tables {
		if len(tbl.Name) >= 7 && tbl.Name[:7] == "__temp_" {
			t.Fatalf("leaked physical temp table after CREATE+DROP+ROLLBACK: %s", tbl.Name)
		}
	}
}

func TestTransactionalDDL_CreateIndex_NonDefaultDB_RollbackDropsIndex(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	coord := NewCoordinator(catalog.New(eng), eng, DefaultConfig())
	defer coord.Close()

	sessID := "tx_idx_db"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE DATABASE SalesDB"); err != nil {
		t.Fatalf("CREATE DATABASE SalesDB failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "USE SalesDB"); err != nil {
		t.Fatalf("USE SalesDB failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE orders (id INT PRIMARY KEY, code VARCHAR(20))"); err != nil {
		t.Fatalf("CREATE TABLE orders failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE INDEX idx_orders_code ON orders (code)"); err != nil {
		t.Fatalf("CREATE INDEX failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK failed: %v", err)
	}

	sch, err := eng.GetTable("__db_salesdb_dbo_orders")
	if err != nil {
		t.Fatalf("GetTable failed: %v", err)
	}
	if len(sch.Indexes) != 0 {
		t.Fatalf("expected 0 indexes after ROLLBACK in non-default DB, got %+v", sch.Indexes)
	}
}
