package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

// 1. Trigger attached to table survives ALTER TABLE t RENAME TO t2 (live and after WT reopen).
func TestFuzzBatch9_1_RenameTableWithTrigger_AndReopen(t *testing.T) {
	dir := t.TempDir()
	wt := wiredtiger.New()
	if err := wt.Open(dir); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	cat := catalog.New(wt)
	if err := cat.SetPersistenceDir(dir); err != nil {
		t.Fatalf("SetPersistenceDir: %v", err)
	}
	coord := NewCoordinator(cat, wt, Config{})
	sess := "b9_ren"

	for _, q := range []string{
		"CREATE TABLE r_src (id INT PRIMARY KEY, v INT);",
		"CREATE TABLE r_log (lid INT PRIMARY KEY, val INT);",
		"CREATE OR REPLACE FUNCTION r_tf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO r_log VALUES (NEW.id, NEW.v); RETURN NEW; END; $$ LANGUAGE plpgsql;",
		"CREATE TRIGGER r_tr AFTER INSERT ON r_src FOR EACH ROW EXECUTE FUNCTION r_tf();",
		"INSERT INTO r_src VALUES (1, 10);",
		"ALTER TABLE r_src RENAME TO r_dst;",
		"INSERT INTO r_dst VALUES (2, 20);",
	} {
		execFuzzMust(t, coord, sess, q)
	}
	rLive := execFuzzMust(t, coord, sess, "SELECT lid, val FROM r_log ORDER BY lid ASC;")
	if len(rLive.Rows) != 2 || rLive.Rows[1]["lid"] != int64(2) {
		t.Fatalf("trigger stopped firing after RENAME TABLE (live): %+v", rLive.Rows)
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
	cat2 := catalog.New(wt2)
	if err := cat2.SetPersistenceDir(dir); err != nil {
		t.Fatalf("reopen SetPersistenceDir: %v", err)
	}
	coord2 := NewCoordinator(cat2, wt2, Config{})
	defer coord2.Close()

	execFuzzMust(t, coord2, sess, "INSERT INTO r_dst VALUES (3, 30);")
	rAfter := execFuzzMust(t, coord2, sess, "SELECT lid, val FROM r_log ORDER BY lid ASC;")
	if len(rAfter.Rows) != 3 || rAfter.Rows[2]["lid"] != int64(3) {
		t.Fatalf("trigger stopped firing after RENAME TABLE + reopen: %+v", rAfter.Rows)
	}
}

// 2. Underscore logical DB with custom schema (`sales_db.analytics.orders`) trigger.
func TestFuzzBatch9_2_CustomSchemaUnderscoreDB_Trigger(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b9_csch"
		for _, q := range []string{
			"CREATE DATABASE sales_db;",
			"CREATE TABLE sales_db.analytics.orders (id INT PRIMARY KEY, amt INT);",
			"CREATE TABLE sales_db.analytics.audit (aid INT PRIMARY KEY, amt INT);",
			"CREATE OR REPLACE FUNCTION a_tf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO sales_db.analytics.audit VALUES (NEW.id, NEW.amt); RETURN NEW; END; $$ LANGUAGE plpgsql;",
			"CREATE TRIGGER a_tr AFTER INSERT ON sales_db.analytics.orders FOR EACH ROW EXECUTE FUNCTION a_tf();",
			"INSERT INTO sales_db.analytics.orders VALUES (1, 777);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		ra := execFuzzMust(t, coord, sess, "SELECT aid, amt FROM sales_db.analytics.audit ORDER BY aid ASC;")
		if len(ra.Rows) != 1 || ra.Rows[0]["aid"] != int64(1) || ra.Rows[0]["amt"] != int64(777) {
			t.Fatalf("%s: custom schema trigger mismatch: %+v", name, ra.Rows)
		}
	})
}

// 3. BEFORE UPDATE trigger mutating NEW.tag alongside parent PK update and FK ON UPDATE CASCADE.
func TestFuzzBatch9_3_BeforeUpdateTrigger_WithPKUpdateAndFKCascade(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b9_bu"
		for _, q := range []string{
			"CREATE TABLE bu_p (id INT PRIMARY KEY, tag VARCHAR(20));",
			"CREATE TABLE bu_c (cid INT PRIMARY KEY, pid INT NOT NULL, CONSTRAINT fk_bu FOREIGN KEY (pid) REFERENCES bu_p(id) ON UPDATE CASCADE);",
			"CREATE OR REPLACE FUNCTION bu_tf() RETURNS TRIGGER AS $$ BEGIN NEW.tag := 'updated'; RETURN NEW; END; $$ LANGUAGE plpgsql;",
			"CREATE TRIGGER bu_tr BEFORE UPDATE ON bu_p FOR EACH ROW EXECUTE FUNCTION bu_tf();",
			"INSERT INTO bu_p VALUES (1, 'init');",
			"INSERT INTO bu_c VALUES (10, 1);",
			"UPDATE bu_p SET id = 101 WHERE id = 1;",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		rp := execFuzzMust(t, coord, sess, "SELECT id, tag FROM bu_p ORDER BY id ASC;")
		if len(rp.Rows) != 1 || rp.Rows[0]["id"] != int64(101) || rp.Rows[0]["tag"] != "updated" {
			t.Fatalf("%s: BEFORE UPDATE trigger + PK update mismatch: %+v", name, rp.Rows)
		}
		rc := execFuzzMust(t, coord, sess, "SELECT cid, pid FROM bu_c ORDER BY cid ASC;")
		if len(rc.Rows) != 1 || rc.Rows[0]["pid"] != int64(101) {
			t.Fatalf("%s: FK cascade mismatch after BEFORE UPDATE + PK move: %+v", name, rc.Rows)
		}
	})
}

// 4. Rolling back ALTER TABLE r_src RENAME TO r_dst must rebind the trigger back to r_src.
func TestFuzzBatch9_4_RenameTableWithTrigger_Rollback(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b9_ren_rb"
		for _, q := range []string{
			"CREATE TABLE rb_src (id INT PRIMARY KEY, v INT);",
			"CREATE TABLE rb_log (lid INT PRIMARY KEY, val INT);",
			"CREATE OR REPLACE FUNCTION rb_tf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO rb_log VALUES (NEW.id, NEW.v); RETURN NEW; END; $$ LANGUAGE plpgsql;",
			"CREATE TRIGGER rb_tr AFTER INSERT ON rb_src FOR EACH ROW EXECUTE FUNCTION rb_tf();",
			"BEGIN;",
			"ALTER TABLE rb_src RENAME TO rb_dst;",
			"ROLLBACK;",
			"INSERT INTO rb_src VALUES (1, 42);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		rLog := execFuzzMust(t, coord, sess, "SELECT lid, val FROM rb_log ORDER BY lid ASC;")
		if len(rLog.Rows) != 1 || rLog.Rows[0]["lid"] != int64(1) || rLog.Rows[0]["val"] != int64(42) {
			t.Fatalf("%s: trigger not rebound to rb_src after RENAME ROLLBACK: %+v", name, rLog.Rows)
		}
	})
}
