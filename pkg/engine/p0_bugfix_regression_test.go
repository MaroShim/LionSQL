package engine

import (
	"strings"
	"testing"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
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

func TestPointLookupFastPath_EnforcesRBAC(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	authSvc := auth.NewAuthService(auth.Config{})
	_, _ = authSvc.CreateLogin("bob", "pw")
	_, _ = authSvc.CreateUser("bob", "bob")
	_ = authSvc.DenyTable("bob", "secrets", auth.PrivSelect)

	coord := NewCoordinator(catalog.New(eng), eng, DefaultConfig())
	coord.SetAuthService(authSvc, true)
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("admin_sess", "CREATE TABLE secrets (id INT PRIMARY KEY, val VARCHAR(50))"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("admin_sess", "INSERT INTO secrets (id, val) VALUES (1, 'top-secret')"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	cs, _ := coord.GetOrCreateSession("bob_sess")
	cs.User = "bob"

	// 1. Direct ExecutePointLookup must enforce RBAC
	if res, err := coord.ExecutePointLookup("bob_sess", "secrets", storage.IntValue(1), []string{"*"}); err == nil {
		t.Fatalf("ExecutePointLookup bypassed RBAC DENY SELECT: got %+v", res)
	}

	// 2. Autocommit SQL fast-path SELECT * FROM secrets WHERE id = 1 must enforce RBAC
	if res, err := coord.ExecuteSessionSQL("bob_sess", "SELECT * FROM secrets WHERE id = 1"); err == nil {
		t.Fatalf("SELECT point lookup fast-path bypassed RBAC DENY SELECT: got %+v", res)
	}
}

func TestPreparedDMLPlan_BlockedOnReadOnlyReplica(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	coord := NewCoordinator(catalog.New(eng), eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("s1", "CREATE TABLE ro_dml_tbl (id INT PRIMARY KEY, val INT)"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s1", "INSERT INTO ro_dml_tbl (id, val) VALUES (1, 10)"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	plan, err := coord.PrepareDMLPlan("UPDATE ro_dml_tbl SET val = $1 WHERE id = $2")
	if err != nil || plan == nil {
		t.Fatalf("PrepareDMLPlan failed: err=%v plan=%+v", err, plan)
	}

	cs, _ := coord.GetOrCreateSession("s1")
	cs.TxMgr.SetReadOnly(true)
	_, err = coord.ExecutePreparedDMLPlan("s1", plan, []storage.Value{storage.IntValue(99), storage.IntValue(1)}, nil)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "read-only") {
		t.Fatalf("expected read-only error on ExecutePreparedDMLPlan, got %v", err)
	}
}

func TestPKLookupBypass_RespectsInTxDropTable(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	coord := NewCoordinator(catalog.New(eng), eng, DefaultConfig())
	defer coord.Close()

	sessID := "pk_drop_shadow"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE drop_pk_tbl (id INT PRIMARY KEY, name VARCHAR(50))"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO drop_pk_tbl (id, name) VALUES (1, 'alive')"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// Warm pkBypassCache
	if res, err := coord.ExecuteSessionSQL(sessID, "SELECT id, name FROM drop_pk_tbl WHERE id = 1"); err != nil || len(res.Rows) != 1 {
		t.Fatalf("warmup SELECT failed: err=%v res=%+v", err, res)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP TABLE drop_pk_tbl"); err != nil {
		t.Fatalf("DROP TABLE failed: %v", err)
	}
	if res, err := coord.ExecuteSessionSQL(sessID, "SELECT id, name FROM drop_pk_tbl WHERE id = 1"); err == nil {
		t.Fatalf("expected error selecting from in-tx dropped table, got rows=%+v", res.Rows)
	}
	_, _ = coord.ExecuteSessionSQL(sessID, "ROLLBACK")
}
