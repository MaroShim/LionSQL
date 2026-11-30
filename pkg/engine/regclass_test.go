package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestToRegclass(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	sessID := "regclass-test-sess"
	if _, err := coord.GetOrCreateSession(sessID); err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}

	// 1. Create a table
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE pgbench_accounts (aid INT PRIMARY KEY, abalance INT);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	// 2. Query to_regclass on existing table
	res, err := coord.ExecuteSessionSQL(sessID, "SELECT to_regclass('pgbench_accounts');")
	if err != nil {
		t.Fatalf("SELECT to_regclass('pgbench_accounts') failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	if val := res.Rows[0]["to_regclass"]; val != "pgbench_accounts" {
		t.Fatalf("expected 'pgbench_accounts', got %v", val)
	}

	// 3. Query to_regclass with schema qualification
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT to_regclass('public.pgbench_accounts');")
	if err != nil {
		t.Fatalf("SELECT to_regclass with schema failed: %v", err)
	}
	if val := res.Rows[0]["to_regclass"]; val != "pgbench_accounts" {
		t.Fatalf("expected 'pgbench_accounts', got %v", val)
	}

	// 4. Query to_regclass on non-existent table (MUST return NULL, not error!)
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT to_regclass('non_existent_table');")
	if err != nil {
		t.Fatalf("SELECT to_regclass on non-existent table returned error: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	if val := res.Rows[0]["to_regclass"]; val != nil {
		t.Fatalf("expected NULL for non-existent table, got %v", val)
	}

	// 5. Query pg_catalog.to_regclass
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT pg_catalog.to_regclass('pgbench_accounts');")
	if err != nil {
		t.Fatalf("SELECT pg_catalog.to_regclass failed: %v", err)
	}
	if val := res.Rows[0]["to_regclass"]; val != "pgbench_accounts" {
		t.Fatalf("expected 'pgbench_accounts', got %v", val)
	}

	// 6. Query to_regclass on virtual system table
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT to_regclass('pg_class');")
	if err != nil {
		t.Fatalf("SELECT to_regclass('pg_class') failed: %v", err)
	}
	if val := res.Rows[0]["to_regclass"]; val == nil {
		t.Fatalf("expected virtual table to be resolved, got NULL")
	}

	// 7. Boolean condition check (used by pgbench and migrations)
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT to_regclass('pgbench_accounts') IS NOT NULL AS exists_acc, to_regclass('foo') IS NOT NULL AS exists_foo;")
	if err != nil {
		t.Fatalf("SELECT boolean check failed: %v", err)
	}
	if res.Rows[0]["exists_acc"] != true {
		t.Fatalf("expected exists_acc=true, got %v", res.Rows[0]["exists_acc"])
	}
	if res.Rows[0]["exists_foo"] != false {
		t.Fatalf("expected exists_foo=false, got %v", res.Rows[0]["exists_foo"])
	}
}
