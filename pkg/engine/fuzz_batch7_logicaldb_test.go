package engine

import (
	"testing"
)

// 1. Logical database name containing underscores (`sales_db`) must resolve trigger targets properly.
func TestFuzzBatch7_1_UnderscoreLogicalDB_TriggerResolution(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b7_udb"
		for _, q := range []string{
			"CREATE DATABASE sales_db;",
			"USE sales_db;",
			"CREATE TABLE u_orders (id INT PRIMARY KEY, amt INT);",
			"CREATE TABLE u_audit (aid INT PRIMARY KEY, amt INT);",
			"CREATE OR REPLACE FUNCTION u_tf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO u_audit VALUES (NEW.id, NEW.amt); RETURN NEW; END; $$ LANGUAGE plpgsql;",
			"CREATE TRIGGER u_tr AFTER INSERT ON u_orders FOR EACH ROW EXECUTE FUNCTION u_tf();",
			"INSERT INTO u_orders VALUES (1, 500);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		ra := execFuzzMust(t, coord, sess, "SELECT aid, amt FROM u_audit ORDER BY aid ASC;")
		if len(ra.Rows) != 1 || ra.Rows[0]["aid"] != int64(1) || ra.Rows[0]["amt"] != int64(500) {
			t.Fatalf("%s: sales_db trigger audit mismatch: %+v", name, ra.Rows)
		}
	})
}

// 2. Non-default logical DB: BEFORE trigger, PROCEDURE, UDF, VIEW all work seamlessly.
func TestFuzzBatch7_2_LogicalDB_BeforeTriggerProcUDFView(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b7_objs"
		for _, q := range []string{
			"CREATE DATABASE app_db;",
			"USE app_db;",
			"CREATE TABLE items (id INT PRIMARY KEY, price INT, tag VARCHAR(20));",
			"CREATE OR REPLACE FUNCTION items_bf() RETURNS TRIGGER AS $$ BEGIN NEW.tag := 'tagged'; RETURN NEW; END; $$ LANGUAGE plpgsql;",
			"CREATE TRIGGER items_btr BEFORE INSERT ON items FOR EACH ROW EXECUTE FUNCTION items_bf();",
			"CREATE VIEW v_items AS SELECT id, price, tag FROM items WHERE price >= 10;",
			"CREATE PROCEDURE p_cnt AS BEGIN SET NOCOUNT ON; SELECT COUNT(*) AS cnt FROM items; END;",
			"CREATE OR REPLACE FUNCTION f_double(x INT) RETURNS INT AS $$ BEGIN RETURN x * 2; END; $$ LANGUAGE plpgsql;",
			"INSERT INTO items (id, price, tag) VALUES (1, 20, 'raw'), (2, 5, 'raw');",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		rv := execFuzzMust(t, coord, sess, "SELECT id, tag FROM v_items ORDER BY id ASC;")
		if len(rv.Rows) != 1 || rv.Rows[0]["id"] != int64(1) || rv.Rows[0]["tag"] != "tagged" {
			t.Fatalf("%s: BEFORE trigger / VIEW in app_db mismatch: %+v", name, rv.Rows)
		}
		rp := execFuzzMust(t, coord, sess, "EXEC p_cnt;")
		if len(rp.Rows) != 1 || rp.Rows[0]["cnt"] != int64(2) {
			t.Fatalf("%s: PROCEDURE in app_db mismatch: %+v", name, rp.Rows)
		}
		rf := execFuzzMust(t, coord, sess, "SELECT f_double(6) AS d;")
		if len(rf.Rows) != 1 || rf.Rows[0]["d"] != int64(12) {
			t.Fatalf("%s: UDF in app_db mismatch: %+v", name, rf.Rows)
		}
	})
}

// 3. DROP DATABASE sales_db must not affect same-named tables in auth_db.
func TestFuzzBatch7_3_DropLogicalDB_IsolatesSiblingDB(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b7_dropdb"
		for _, q := range []string{
			"CREATE DATABASE sales_db;",
			"CREATE DATABASE auth_db;",
			"CREATE TABLE sales_db.dbo.users (id INT PRIMARY KEY, role VARCHAR(20));",
			"CREATE TABLE auth_db.dbo.users (id INT PRIMARY KEY, role VARCHAR(20));",
			"INSERT INTO sales_db.dbo.users VALUES (1, 'buyer');",
			"INSERT INTO auth_db.dbo.users VALUES (1, 'admin');",
			"DROP DATABASE sales_db;",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "SELECT * FROM sales_db.dbo.users;"); err == nil {
			t.Fatalf("%s: expected dropped sales_db.dbo.users to fail", name)
		}
		ra := execFuzzMust(t, coord, sess, "SELECT id, role FROM auth_db.dbo.users ORDER BY id ASC;")
		if len(ra.Rows) != 1 || ra.Rows[0]["role"] != "admin" {
			t.Fatalf("%s: auth_db.dbo.users corrupted after DROP DATABASE sales_db: %+v", name, ra.Rows)
		}
	})
}
