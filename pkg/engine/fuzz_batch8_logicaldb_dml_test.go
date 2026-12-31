package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

// 1. Non-default logical DB (`app_db`) PROCEDURE doing INSERT, UPDATE, DELETE, JOIN, and nested EXEC.
func TestFuzzBatch8_1_LogicalDB_ProcDMLJoinAndNestedExec(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b8_proc"
		for _, q := range []string{
			"CREATE DATABASE app_db;",
			"USE app_db;",
			"CREATE TABLE users (id INT PRIMARY KEY, name VARCHAR(20));",
			"CREATE TABLE orders (oid INT PRIMARY KEY, uid INT NOT NULL, amt INT NOT NULL);",
			"CREATE PROCEDURE p_seed_user @id INT, @name VARCHAR(20) AS BEGIN INSERT INTO users VALUES (@id, @name); END;",
			"CREATE PROCEDURE p_add_order @oid INT, @uid INT, @amt INT AS BEGIN INSERT INTO orders VALUES (@oid, @uid, @amt); UPDATE orders SET amt = amt + 5 WHERE oid = @oid; END;",
			"CREATE PROCEDURE p_workflow @uid INT, @name VARCHAR(20) AS BEGIN EXEC p_seed_user @id = @uid, @name = @name; EXEC p_add_order @oid = 100, @uid = @uid, @amt = 50; SELECT u.name, o.amt FROM users u INNER JOIN orders o ON u.id = o.uid WHERE u.id = @uid; END;",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		r := execFuzzMust(t, coord, sess, "EXEC p_workflow @uid = 1, @name = 'alice';")
		if len(r.Rows) != 1 || r.Rows[0]["name"] != "alice" || r.Rows[0]["amt"] != int64(55) {
			t.Fatalf("%s: nested procedure workflow in app_db mismatch: %+v", name, r.Rows)
		}
	})
}

// 2. Underscore logical DB (`sales_db`) SAVEPOINT + DDL rollback + WiredTiger disk reopen.
func TestFuzzBatch8_2_UnderscoreLogicalDB_SavepointDDLReopen_WT(t *testing.T) {
	dir := t.TempDir()
	wt := wiredtiger.New()
	if err := wt.Open(dir); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	coord := NewCoordinator(catalog.New(wt), wt, Config{})
	sess := "b8_sp"

	for _, q := range []string{
		"CREATE DATABASE sales_db;",
		"USE sales_db;",
		"CREATE TABLE sp_items (id INT PRIMARY KEY, qty INT NOT NULL);",
		"INSERT INTO sp_items VALUES (1, 10), (2, 20);",
		"BEGIN;",
		"INSERT INTO sp_items VALUES (3, 30);",
		"SAVEPOINT sp1;",
		"UPDATE sp_items SET qty = 999 WHERE id = 1;",
		"ALTER TABLE sp_items ADD COLUMN tmp_col INT;",
		"ROLLBACK TO SAVEPOINT sp1;",
		"COMMIT;",
	} {
		execFuzzMust(t, coord, sess, q)
	}
	coord.Close()
	if err := wt.Close(); err != nil {
		t.Fatalf("close WT: %v", err)
	}

	wt2 := wiredtiger.New()
	if err := wt2.Open(dir); err != nil {
		t.Fatalf("reopen WT: %v", err)
	}
	defer wt2.Close()
	coord2 := NewCoordinator(catalog.New(wt2), wt2, Config{})
	defer coord2.Close()

	execFuzzMust(t, coord2, sess, "USE sales_db;")
	r := execFuzzMust(t, coord2, sess, "SELECT id, qty FROM sp_items ORDER BY id ASC;")
	if len(r.Rows) != 3 || r.Rows[0]["qty"] != int64(10) || r.Rows[2]["id"] != int64(3) {
		t.Fatalf("sales_db reopen after savepoint+DDL mismatch: %+v", r.Rows)
	}
	if _, err := coord2.ExecuteSessionSQL(sess, "SELECT tmp_col FROM sp_items;"); err == nil {
		t.Fatalf("expected rolled-back column tmp_col not to exist after reopen")
	}
}

// 3. PG AFTER INSERT (multi-row) and AFTER UPDATE triggers.
func TestFuzzBatch8_3_PGTrigger_MultiRowInsertAndAfterUpdate(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b8_trg"
		for _, q := range []string{
			"CREATE TABLE t_ev (id INT PRIMARY KEY, v INT);",
			"CREATE TABLE t_ev_log (lid INT IDENTITY(1,1) PRIMARY KEY, ref_id INT, v INT);",
			"CREATE OR REPLACE FUNCTION t_ev_if() RETURNS TRIGGER AS $$ BEGIN INSERT INTO t_ev_log (ref_id, v) VALUES (NEW.id, NEW.v); RETURN NEW; END; $$ LANGUAGE plpgsql;",
			"CREATE TRIGGER t_ev_itr AFTER INSERT ON t_ev FOR EACH ROW EXECUTE FUNCTION t_ev_if();",
			"CREATE TRIGGER t_ev_utr AFTER UPDATE ON t_ev FOR EACH ROW EXECUTE FUNCTION t_ev_if();",
			"INSERT INTO t_ev VALUES (1, 10), (2, 20), (3, 30);",
			"UPDATE t_ev SET v = 25 WHERE id = 2;",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		rLog := execFuzzMust(t, coord, sess, "SELECT ref_id, v FROM t_ev_log ORDER BY lid ASC;")
		if len(rLog.Rows) != 4 || rLog.Rows[3]["ref_id"] != int64(2) || rLog.Rows[3]["v"] != int64(25) {
			t.Fatalf("%s: multi-row AFTER INSERT + AFTER UPDATE trigger log mismatch: %+v", name, rLog.Rows)
		}
	})
}
