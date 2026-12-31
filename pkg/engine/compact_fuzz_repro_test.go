package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func newCompactTestCoord(t *testing.T) *Coordinator {
	t.Helper()
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	t.Cleanup(func() { coord.Close() })
	return coord
}

func TestCompactFuzzRepro_PGTriggerAfterDeleteOld(t *testing.T) {
	coord := newCompactTestCoord(t)
	sess := "repro_old_trg"
	stmts := []string{
		"CREATE TABLE sp_prog_3 (id INT PRIMARY KEY, v INT);",
		"CREATE TABLE sp_prog_3_del (aid INT PRIMARY KEY, old_v INT);",
		"CREATE OR REPLACE FUNCTION sp_prog_3_df() RETURNS TRIGGER AS $$ BEGIN INSERT INTO sp_prog_3_del VALUES (OLD.id, OLD.v); RETURN OLD; END; $$ LANGUAGE plpgsql;",
		"CREATE TRIGGER sp_prog_3_dtr AFTER DELETE ON sp_prog_3 FOR EACH ROW EXECUTE FUNCTION sp_prog_3_df();",
		"INSERT INTO sp_prog_3 VALUES (1, 100), (2, 200);",
		"DELETE FROM sp_prog_3 WHERE id = 1;",
	}
	for _, s := range stmts {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
	res, err := coord.ExecuteSessionSQL(sess, "SELECT aid, old_v FROM sp_prog_3_del ORDER BY aid ASC;")
	if err != nil {
		t.Fatalf("select del audit: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["aid"] != int64(1) || res.Rows[0]["old_v"] != int64(100) {
		t.Fatalf("expected [{aid:1 old_v:100}], got %+v", res.Rows)
	}
}

func TestCompactFuzzRepro_InsertSelectNull(t *testing.T) {
	coord := newCompactTestCoord(t)
	sess := "repro_ins_sel_null"
	for _, s := range []string{
		"CREATE TABLE sp_pg_3_mut (id INT PRIMARY KEY, c1 VARCHAR(50), c2 DECIMAL(18,4), c3 VARCHAR(50), c4 DECIMAL(18,4));",
		"INSERT INTO sp_pg_3_mut VALUES (3, 'O''Reilly', 1.0, NULL, -99999999.99);",
		"INSERT INTO sp_pg_3_mut (id, c1, c2, c3, c4) SELECT 104, c1, c2, c3, c4 FROM sp_pg_3_mut WHERE id = 3;",
	} {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
	res, err := coord.ExecuteSessionSQL(sess, "SELECT id, c3 FROM sp_pg_3_mut WHERE id = 104;")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["c3"] != nil {
		t.Fatalf("expected c3=<nil>, got %+v (%T)", res.Rows, res.Rows[0]["c3"])
	}
}

func TestCompactFuzzRepro_NamespaceUseAnd3Tier(t *testing.T) {
	coord := newCompactTestCoord(t)
	sess := "repro_ns"
	stmts := []string{
		"USE master;",
		"DROP TABLE IF EXISTS master.dbo.sp_ms_ns_3;",
		"CREATE TABLE master.dbo.sp_ms_ns_3 (id INT PRIMARY KEY, name NVARCHAR(20));",
		"INSERT INTO master.dbo.sp_ms_ns_3 VALUES (1, N'ns_ok');",
	}
	for _, s := range stmts {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
	res, err := coord.ExecuteSessionSQL(sess, "SELECT id, name FROM master.dbo.sp_ms_ns_3 ORDER BY id ASC;")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["name"] != "ns_ok" {
		t.Fatalf("expected [{id:1 name:ns_ok}], got %+v", res.Rows)
	}
}

func TestCompactFuzzRepro_UpdatePKAndDeleteUsing(t *testing.T) {
	coord := newCompactTestCoord(t)
	sess := "repro_pk_del"
	stmts := []string{
		"CREATE TABLE sp_pg_2_mut (id INT PRIMARY KEY, v INT);",
		"INSERT INTO sp_pg_2_mut VALUES (1, 10), (2, 20), (3, 30);",
		"UPDATE sp_pg_2_mut SET id = 127 WHERE id = 2;",
		"DELETE FROM sp_pg_2_mut USING (SELECT 127 AS k) s WHERE sp_pg_2_mut.id = s.k;",
	}
	for _, s := range stmts {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
	res, err := coord.ExecuteSessionSQL(sess, "SELECT id, v FROM sp_pg_2_mut ORDER BY id ASC;")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows after PK update + DELETE USING, got %+v", res.Rows)
	}
}
