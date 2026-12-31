package engine

import (
	"testing"
)

func TestFuzzRepro_PGFunction(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()
	sess := "repro_pgfn"

	if _, err := coord.ExecuteSessionSQL(sess, "CREATE OR REPLACE FUNCTION fn_prog_inc_3(x INT) RETURNS INT AS $$ BEGIN RETURN x + 10; END; $$ LANGUAGE plpgsql;"); err != nil {
		t.Fatalf("create function: %v", err)
	}
	res, err := coord.ExecuteSessionSQL(sess, "SELECT fn_prog_inc_3(1), fn_prog_inc_3(42);")
	if err != nil {
		t.Fatalf("select function: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %+v", res.Rows)
	}
	t.Logf("PGFunction row: %+v", res.Rows[0])
	if got := res.Rows[0][res.Columns[0]]; got != int64(11) {
		t.Errorf("fn_prog_inc_3(1): got %v (%T), want 11", got, got)
	}
	if got := res.Rows[0][res.Columns[1]]; got != int64(52) {
		t.Errorf("fn_prog_inc_3(42): got %v (%T), want 52", got, got)
	}
}

func TestFuzzRepro_PGTrigger(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()
	sess := "repro_pgtrg"

	stmts := []string{
		"CREATE TABLE sp_prog_3 (id INT PRIMARY KEY, v INT);",
		"CREATE TABLE sp_prog_3_audit (aid INT PRIMARY KEY, ref_id INT, new_v INT);",
		"CREATE OR REPLACE FUNCTION sp_prog_3_tf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO sp_prog_3_audit VALUES (NEW.id, NEW.id, NEW.v); RETURN NEW; END; $$ LANGUAGE plpgsql;",
		"CREATE TRIGGER sp_prog_3_tr AFTER INSERT ON sp_prog_3 FOR EACH ROW EXECUTE FUNCTION sp_prog_3_tf();",
		"INSERT INTO sp_prog_3 VALUES (1, 100), (2, 200);",
	}
	for _, s := range stmts {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
	res, err := coord.ExecuteSessionSQL(sess, "SELECT aid, ref_id, new_v FROM sp_prog_3_audit ORDER BY aid ASC;")
	if err != nil {
		t.Fatalf("select audit: %v", err)
	}
	t.Logf("PGTrigger audit rows: %+v", res.Rows)
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 audit rows, got %d: %+v", len(res.Rows), res.Rows)
	}
}

func TestFuzzRepro_MSSQLCursor(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()
	sess := "repro_cur"

	for _, s := range []string{
		"CREATE TABLE sp_ms_prog_0 (id INT PRIMARY KEY, v INT);",
		"INSERT INTO sp_ms_prog_0 VALUES (1, 10), (2, 20), (3, 30);",
	} {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("setup %q: %v", s, err)
		}
	}
	batch := "DECLARE @s INT = 0, @v INT; DECLARE cur CURSOR FOR SELECT v FROM sp_ms_prog_0 ORDER BY id; OPEN cur; FETCH NEXT FROM cur INTO @v; WHILE @@FETCH_STATUS = 0 BEGIN SET @s = @s + @v; FETCH NEXT FROM cur INTO @v; END; CLOSE cur; DEALLOCATE cur; SELECT @s AS total;"
	res, err := coord.ExecuteSessionSQL(sess, batch)
	if err != nil {
		t.Fatalf("cursor batch: %v", err)
	}
	t.Logf("MSSQLCursor rows: %+v (cols=%v)", res.Rows, res.Columns)
	if len(res.Rows) != 1 || res.Rows[0]["total"] != int64(60) {
		t.Fatalf("expected total=60, got %+v", res.Rows)
	}
}
