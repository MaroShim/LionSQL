package engine

import (
	"bytes"
	"testing"

	"lionsql/pkg/backup"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

// 1. After BACKUP -> RESTORE: VIEW, SYNONYM, SEQUENCE, DEFAULT, and CHECK must all stay live.
func TestFuzzBatch6_1_Restore_ViewSynonymSequenceDefaultCheck(t *testing.T) {
	srcEng := memengine.New()
	srcCat := catalog.New(srcEng)
	srcCoord := NewCoordinator(srcCat, srcEng, Config{})
	defer srcCoord.Close()

	sess := "b6_obj"
	for _, q := range []string{
		"CREATE SEQUENCE b6_seq START WITH 10 INCREMENT BY 5;",
		"CREATE TABLE b6_t (id INT PRIMARY KEY, amt INT CHECK (amt >= 0), tag VARCHAR(20) DEFAULT 'def');",
		"INSERT INTO b6_t (id, amt) VALUES (1, 100), (2, 200);",
		"CREATE VIEW b6_v AS SELECT id, amt, tag FROM b6_t WHERE amt >= 150;",
		"CREATE SYNONYM b6_syn FOR b6_t;",
	} {
		execFuzzMust(t, srcCoord, sess, q)
	}

	var buf bytes.Buffer
	if _, err := backup.CreateBackup(&buf, srcEng, srcCat); err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}

	dstEng := memengine.New()
	dstCat := catalog.New(dstEng)
	if _, err := backup.RestoreBackup(&buf, dstEng, dstCat, backup.RestoreOptions{}); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	dstCoord := NewCoordinator(dstCat, dstEng, Config{})
	defer dstCoord.Close()

	// VIEW
	rv := execFuzzMust(t, dstCoord, sess, "SELECT id, amt, tag FROM b6_v ORDER BY id ASC;")
	if len(rv.Rows) != 1 || rv.Rows[0]["id"] != int64(2) || rv.Rows[0]["tag"] != "def" {
		t.Fatalf("restored VIEW mismatch: %+v", rv.Rows)
	}
	// SYNONYM
	rs := execFuzzMust(t, dstCoord, sess, "SELECT COUNT(*) AS cnt FROM b6_syn;")
	if len(rs.Rows) != 1 || rs.Rows[0]["cnt"] != int64(2) {
		t.Fatalf("restored SYNONYM mismatch: %+v", rs.Rows)
	}
	// SEQUENCE
	rseq := execFuzzMust(t, dstCoord, sess, "SELECT NEXT VALUE FOR b6_seq AS n;")
	if len(rseq.Rows) != 1 || rseq.Rows[0]["n"] != int64(10) {
		t.Fatalf("restored SEQUENCE mismatch: %+v", rseq.Rows)
	}
	// DEFAULT on new insert
	execFuzzMust(t, dstCoord, sess, "INSERT INTO b6_t (id, amt) VALUES (3, 50);")
	rd := execFuzzMust(t, dstCoord, sess, "SELECT tag FROM b6_t WHERE id = 3;")
	if len(rd.Rows) != 1 || rd.Rows[0]["tag"] != "def" {
		t.Fatalf("restored DEFAULT mismatch: %+v", rd.Rows)
	}
	// CHECK violation rejected
	if _, err := dstCoord.ExecuteSessionSQL(sess, "INSERT INTO b6_t (id, amt) VALUES (4, -1);"); err == nil {
		t.Fatalf("expected restored CHECK constraint to reject amt=-1")
	}
}

// 2. Dropped TRIGGER and FUNCTION must NOT resurrect on WiredTiger reopen.
func TestFuzzBatch6_2_DropTriggerAndFunction_NoResurrectOnReopen(t *testing.T) {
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
	sess := "b6_drop"

	for _, q := range []string{
		"CREATE TABLE b6_dt (id INT PRIMARY KEY, v INT);",
		"CREATE TABLE b6_dlog (lid INT PRIMARY KEY, val INT);",
		"CREATE OR REPLACE FUNCTION b6_df(x INT) RETURNS INT AS $$ BEGIN RETURN x + 1; END; $$ LANGUAGE plpgsql;",
		"CREATE OR REPLACE FUNCTION b6_dtf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO b6_dlog VALUES (NEW.id, NEW.v); RETURN NEW; END; $$ LANGUAGE plpgsql;",
		"CREATE TRIGGER b6_dtr AFTER INSERT ON b6_dt FOR EACH ROW EXECUTE FUNCTION b6_dtf();",
		"DROP TRIGGER b6_dtr;",
		"DROP FUNCTION b6_df;",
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
	cat2 := catalog.New(wt2)
	if err := cat2.SetPersistenceDir(dir); err != nil {
		t.Fatalf("reopen SetPersistenceDir: %v", err)
	}
	coord2 := NewCoordinator(cat2, wt2, Config{})
	defer coord2.Close()

	// Dropped trigger must NOT fire on new insert.
	execFuzzMust(t, coord2, sess, "INSERT INTO b6_dt VALUES (1, 99);")
	rLog := execFuzzMust(t, coord2, sess, "SELECT COUNT(*) AS cnt FROM b6_dlog;")
	if len(rLog.Rows) != 1 || rLog.Rows[0]["cnt"] != int64(0) {
		t.Fatalf("dropped trigger resurrected after reopen! log=%+v", rLog.Rows)
	}
	// Dropped function must NOT be callable.
	if _, err := coord2.ExecuteSessionSQL(sess, "SELECT b6_df(5);"); err == nil {
		t.Fatalf("dropped function resurrected after reopen!")
	}
}

// 3. Non-default logical DB table trigger must still fire after BACKUP -> RESTORE.
func TestFuzzBatch6_3_Restore_LogicalDBTriggerFires(t *testing.T) {
	srcEng := memengine.New()
	srcCat := catalog.New(srcEng)
	srcCoord := NewCoordinator(srcCat, srcEng, Config{})
	defer srcCoord.Close()

	sess := "b6_ldb"
	for _, q := range []string{
		"CREATE DATABASE salesdb;",
		"USE salesdb;",
		"CREATE TABLE s_orders (id INT PRIMARY KEY, amt INT);",
		"CREATE TABLE s_audit (aid INT PRIMARY KEY, amt INT);",
		"CREATE OR REPLACE FUNCTION s_tf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO s_audit VALUES (NEW.id, NEW.amt); RETURN NEW; END; $$ LANGUAGE plpgsql;",
		"CREATE TRIGGER s_tr AFTER INSERT ON s_orders FOR EACH ROW EXECUTE FUNCTION s_tf();",
		"INSERT INTO s_orders VALUES (1, 100);",
	} {
		execFuzzMust(t, srcCoord, sess, q)
	}

	var buf bytes.Buffer
	if _, err := backup.CreateBackup(&buf, srcEng, srcCat); err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}

	dstEng := memengine.New()
	dstCat := catalog.New(dstEng)
	if _, err := backup.RestoreBackup(&buf, dstEng, dstCat, backup.RestoreOptions{}); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	dstCoord := NewCoordinator(dstCat, dstEng, Config{})
	defer dstCoord.Close()

	execFuzzMust(t, dstCoord, sess, "USE salesdb;")
	execFuzzMust(t, dstCoord, sess, "INSERT INTO s_orders VALUES (2, 200);")
	ra := execFuzzMust(t, dstCoord, sess, "SELECT aid, amt FROM s_audit ORDER BY aid ASC;")
	if len(ra.Rows) != 2 || ra.Rows[1]["aid"] != int64(2) || ra.Rows[1]["amt"] != int64(200) {
		t.Fatalf("logical DB trigger did not fire after restore: %+v", ra.Rows)
	}
}
