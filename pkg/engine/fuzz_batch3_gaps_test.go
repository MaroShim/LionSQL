package engine

import (
	"testing"
)

// 1. Multi-row PK shift (`UPDATE t SET id = id + 100`) and mid-statement collision atomicity
func TestFuzzBatch3_1_MultiRowPKShiftAndConflictRollback(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b3_mpk"
		for _, q := range []string{
			"CREATE TABLE mpk_t (id INT PRIMARY KEY, v VARCHAR(20));",
			"CREATE INDEX idx_mpk_v ON mpk_t (v);",
			"INSERT INTO mpk_t VALUES (1, 'a'), (2, 'b'), (3, 'c');",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		execFuzzMust(t, coord, sess, "UPDATE mpk_t SET id = id + 100;")
		r := execFuzzMust(t, coord, sess, "SELECT id, v FROM mpk_t ORDER BY id ASC;")
		if len(r.Rows) != 3 || r.Rows[0]["id"] != int64(101) || r.Rows[1]["id"] != int64(102) || r.Rows[2]["id"] != int64(103) {
			t.Fatalf("%s: multi-row PK shift mismatch: %+v", name, r.Rows)
		}

		// Force a duplicate-key conflict in the middle of a multi-row UPDATE: must fail atomically.
		execFuzzMust(t, coord, sess, "INSERT INTO mpk_t VALUES (104, 'd');")
		if _, err := coord.ExecuteSessionSQL(sess, "UPDATE mpk_t SET id = 104 WHERE id <= 103;"); err == nil {
			t.Fatalf("%s: expected duplicate key error on colliding multi-row PK update", name)
		}
		rAfter := execFuzzMust(t, coord, sess, "SELECT id FROM mpk_t ORDER BY id ASC;")
		if len(rAfter.Rows) != 4 || rAfter.Rows[0]["id"] != int64(101) || rAfter.Rows[3]["id"] != int64(104) {
			t.Fatalf("%s: colliding multi-row PK update was not atomic: %+v", name, rAfter.Rows)
		}
	})
}

// 2. Self-referencing FK (`emp.mgr_id -> emp.id`) x UPDATE PK with ON UPDATE CASCADE
func TestFuzzBatch3_2_SelfReferencingFK_PKUpdate(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b3_self"
		for _, q := range []string{
			"CREATE TABLE emp_sf (id INT PRIMARY KEY, mgr_id INT, name VARCHAR(20), CONSTRAINT fk_emp_mgr FOREIGN KEY (mgr_id) REFERENCES emp_sf(id) ON UPDATE CASCADE ON DELETE SET NULL);",
			"INSERT INTO emp_sf VALUES (1, NULL, 'CEO'), (2, 1, 'VP'), (3, 2, 'Eng');",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		execFuzzMust(t, coord, sess, "UPDATE emp_sf SET id = 10 WHERE id = 1;")
		r := execFuzzMust(t, coord, sess, "SELECT id, mgr_id, name FROM emp_sf ORDER BY id ASC;")
		if len(r.Rows) != 3 {
			t.Fatalf("%s: self-ref FK PK update lost rows: %+v", name, r.Rows)
		}
		if r.Rows[0]["id"] != int64(2) || r.Rows[0]["mgr_id"] != int64(10) {
			t.Fatalf("%s: VP mgr_id did not cascade to 10: %+v", name, r.Rows)
		}
		if r.Rows[2]["id"] != int64(10) || r.Rows[2]["mgr_id"] != nil {
			t.Fatalf("%s: CEO row mismatch after self-ref PK update: %+v", name, r.Rows)
		}
	})
}

// 3. 3-level FK chain (`gp -> p -> c`) with ON UPDATE CASCADE + SAVEPOINT rollback
func TestFuzzBatch3_3_ThreeLevelFKChain_SavepointRollback(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b3_3fk"
		for _, q := range []string{
			"CREATE TABLE fk3_gp (id INT PRIMARY KEY);",
			"CREATE TABLE fk3_p (pid INT PRIMARY KEY, gpid INT NOT NULL, CONSTRAINT fk_p_gp FOREIGN KEY (gpid) REFERENCES fk3_gp(id) ON UPDATE CASCADE);",
			"CREATE TABLE fk3_c (cid INT PRIMARY KEY, pid INT NOT NULL, CONSTRAINT fk_c_p FOREIGN KEY (pid) REFERENCES fk3_p(pid) ON UPDATE CASCADE);",
			"INSERT INTO fk3_gp VALUES (1);",
			"INSERT INTO fk3_p VALUES (10, 1);",
			"INSERT INTO fk3_c VALUES (100, 10);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		execFuzzMust(t, coord, sess, "BEGIN;")
		execFuzzMust(t, coord, sess, "SAVEPOINT sp1;")
		execFuzzMust(t, coord, sess, "UPDATE fk3_gp SET id = 99 WHERE id = 1;")
		rp := execFuzzMust(t, coord, sess, "SELECT gpid FROM fk3_p WHERE pid = 10;")
		if len(rp.Rows) != 1 || rp.Rows[0]["gpid"] != int64(99) {
			t.Fatalf("%s: 3-level FK update did not propagate to parent: %+v", name, rp.Rows)
		}
		execFuzzMust(t, coord, sess, "ROLLBACK TO SAVEPOINT sp1;")
		execFuzzMust(t, coord, sess, "COMMIT;")

		rgp := execFuzzMust(t, coord, sess, "SELECT id FROM fk3_gp ORDER BY id ASC;")
		rp2 := execFuzzMust(t, coord, sess, "SELECT pid, gpid FROM fk3_p ORDER BY pid ASC;")
		if len(rgp.Rows) != 1 || rgp.Rows[0]["id"] != int64(1) || len(rp2.Rows) != 1 || rp2.Rows[0]["gpid"] != int64(1) {
			t.Fatalf("%s: 3-level FK savepoint rollback mismatch: gp=%+v p=%+v", name, rgp.Rows, rp2.Rows)
		}
	})
}

// 4. Composite FK (pa, pb) -> (ca, cb) + ON DELETE SET NULL
func TestFuzzBatch3_4_CompositeFK_AndSetNull(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b3_cfk"
		for _, q := range []string{
			"CREATE TABLE cfk_p (a INT NOT NULL, b INT NOT NULL, PRIMARY KEY (a, b));",
			"CREATE TABLE cfk_c (id INT PRIMARY KEY, pa INT, pb INT, CONSTRAINT fk_cfk FOREIGN KEY (pa, pb) REFERENCES cfk_p(a, b) ON DELETE SET NULL);",
			"INSERT INTO cfk_p VALUES (1, 10), (2, 20);",
			"INSERT INTO cfk_c VALUES (1, 1, 10), (2, 2, 20);",
			"DELETE FROM cfk_p WHERE a = 1 AND b = 10;",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		rc := execFuzzMust(t, coord, sess, "SELECT id, pa, pb FROM cfk_c ORDER BY id ASC;")
		if len(rc.Rows) != 2 || rc.Rows[0]["pa"] != nil || rc.Rows[0]["pb"] != nil || rc.Rows[1]["pa"] != int64(2) {
			t.Fatalf("%s: composite FK ON DELETE SET NULL mismatch: %+v", name, rc.Rows)
		}
	})
}

// 5. Non-default logical databases (db1, db2) with same-named tables, cross-DB join, PK update
func TestFuzzBatch3_5_LogicalDatabases_CrossDBJoin_PKUpdate(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b3_ldb"
		for _, q := range []string{
			"CREATE DATABASE salesdb;",
			"CREATE DATABASE authdb;",
			"CREATE TABLE salesdb.dbo.users (id INT PRIMARY KEY, tier VARCHAR(10));",
			"CREATE TABLE authdb.dbo.users (id INT PRIMARY KEY, email VARCHAR(40));",
			"INSERT INTO salesdb.dbo.users VALUES (1, 'gold'), (2, 'silver');",
			"INSERT INTO authdb.dbo.users VALUES (1, 'a@x.com'), (2, 'b@x.com');",
			"UPDATE salesdb.dbo.users SET id = 10 WHERE id = 1;",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		rs := execFuzzMust(t, coord, sess, "SELECT id, tier FROM salesdb.dbo.users ORDER BY id ASC;")
		if len(rs.Rows) != 2 || rs.Rows[0]["id"] != int64(2) || rs.Rows[1]["id"] != int64(10) {
			t.Fatalf("%s: salesdb.dbo.users mismatch after PK update: %+v", name, rs.Rows)
		}
		ra := execFuzzMust(t, coord, sess, "SELECT id, email FROM authdb.dbo.users ORDER BY id ASC;")
		if len(ra.Rows) != 2 || ra.Rows[0]["id"] != int64(1) {
			t.Fatalf("%s: authdb.dbo.users leaked mutation from salesdb: %+v", name, ra.Rows)
		}
	})
}

// 6. Identity + TRUNCATE + Trigger preservation
func TestFuzzBatch3_6_Truncate_Identity_And_Trigger(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b3_trig_tr"
		for _, q := range []string{
			"CREATE TABLE tt_src (id INT IDENTITY(1,1) PRIMARY KEY, v INT);",
			"CREATE TABLE tt_log (lid INT PRIMARY KEY, val INT);",
			"CREATE OR REPLACE FUNCTION tt_fn() RETURNS TRIGGER AS $$ BEGIN INSERT INTO tt_log VALUES (NEW.id, NEW.v); RETURN NEW; END; $$ LANGUAGE plpgsql;",
			"CREATE TRIGGER tt_tr AFTER INSERT ON tt_src FOR EACH ROW EXECUTE FUNCTION tt_fn();",
			"INSERT INTO tt_src (v) VALUES (10), (20);",
			"TRUNCATE TABLE tt_src;",
			"TRUNCATE TABLE tt_log;",
			"INSERT INTO tt_src (v) VALUES (30);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		rLog := execFuzzMust(t, coord, sess, "SELECT lid, val FROM tt_log ORDER BY lid ASC;")
		if len(rLog.Rows) != 1 || rLog.Rows[0]["lid"] != int64(1) || rLog.Rows[0]["val"] != int64(30) {
			t.Fatalf("%s: expected identity reset to 1 and trigger fired with val=30, got %+v", name, rLog.Rows)
		}
	})
}
