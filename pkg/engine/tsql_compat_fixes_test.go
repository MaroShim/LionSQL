package engine_test

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func newTestCoord(t *testing.T) (*engine.Coordinator, func()) {
	t.Helper()
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	return coord, func() {
		coord.Close()
		eng.Close()
	}
}

func TestTSQL_Bug1_DatepartAndDateFormats(t *testing.T) {
	coord, cleanup := newTestCoord(t)
	defer cleanup()

	// 1. DATEADD with ns (nanosecond) in UPDATE expression (must not treat ns as column)
	if _, err := coord.ExecuteSessionSQL("s1", `
		CREATE TABLE t_dt (id INT PRIMARY KEY, c DATETIME, d DATETIME);
		INSERT INTO t_dt (id, c) VALUES (1, '2022-07-18 10:00:00');
		UPDATE t_dt SET d = DATEADD(ns, 300, c);
	`); err != nil {
		t.Fatalf("DATEADD(ns, ...) failed: %v", err)
	}

	// 2. DATEPART with MM-DD-YYYY format ('07-18-2022')
	resDP, err := coord.ExecuteSessionSQL("s1", `SELECT DATEPART(dd, '07-18-2022') AS d;`)
	if err != nil || len(resDP.Rows) != 1 || resDP.Rows[0]["d"] != int64(18) {
		t.Fatalf("DATEPART(dd, '07-18-2022') failed: err=%v rows=%+v", err, resDP)
	}

	// 3. YYYYMMDD compact format & single-digit YYYY-M-D format
	if _, err := coord.ExecuteSessionSQL("s1", `SELECT CAST('20211212' AS DATETIME) AS dt1, CAST('2011-12-4 10:04:23' AS DATETIME) AS dt2;`); err != nil {
		t.Fatalf("YYYYMMDD / YYYY-M-D CAST failed: %v", err)
	}

	// 4. DATENAME(TZOFFSET, '') -> T-SQL empty string date defaults to 1900-01-01 (+00:00)
	resTZ, err := coord.ExecuteSessionSQL("s1", `SELECT DATENAME(TZOFFSET, '') AS tz;`)
	if err != nil || len(resTZ.Rows) != 1 {
		t.Fatalf("DATENAME(TZOFFSET, '') failed: err=%v rows=%+v", err, resTZ)
	}
}

func TestTSQL_Bug2_TriggerQualifiedUpdateSet(t *testing.T) {
	coord, cleanup := newTestCoord(t)
	defer cleanup()

	if _, err := coord.ExecuteSessionSQL("s2", `
		CREATE TABLE t_trig (a INT PRIMARY KEY, b INT);
		INSERT INTO t_trig (a, b) VALUES (1, 7);
		CREATE TRIGGER tr_upd ON t_trig AFTER UPDATE AS
		BEGIN
			UPDATE t_trig SET t_trig.b = t_trig.b + 2 FROM inserted AS i WHERE t_trig.a = i.a;
		END;
	`); err != nil {
		t.Fatalf("trigger setup failed: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL("s2", `UPDATE t_trig SET b = 100 WHERE a = 1;`); err != nil {
		t.Fatalf("UPDATE firing trigger with qualified SET failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL("s2", `SELECT b FROM t_trig WHERE a = 1;`)
	if err != nil || len(res.Rows) != 1 || res.Rows[0]["b"] != int64(102) {
		t.Fatalf("expected b=102 after trigger, got err=%v rows=%+v", err, res)
	}
}

func TestTSQL_Bug3_SemicolonlessInsertBatch(t *testing.T) {
	coord, cleanup := newTestCoord(t)
	defer cleanup()

	if _, err := coord.ExecuteSessionSQL("s3", `
		CREATE TABLE t_ins_sel (v FLOAT);
		CREATE TABLE t_ins_val (id INT PRIMARY KEY, name VARCHAR(50));
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL("s3", "INSERT t_ins_sel SELECT 1.5\nINSERT t_ins_sel SELECT 2.5"); err != nil {
		t.Fatalf("semicolon-less INSERT SELECT batch failed: %v", err)
	}
	res1, err := coord.ExecuteSessionSQL("s3", `SELECT COUNT(*) AS cnt FROM t_ins_sel;`)
	if err != nil || len(res1.Rows) != 1 || res1.Rows[0]["cnt"] != int64(2) {
		t.Fatalf("expected 2 rows in t_ins_sel, got err=%v rows=%+v", err, res1)
	}

	if _, err := coord.ExecuteSessionSQL("s3", "INSERT t_ins_val (id, name) VALUES (1, N'A')\nINSERT t_ins_val (id, name) VALUES (2, N'B')"); err != nil {
		t.Fatalf("semicolon-less INSERT VALUES batch failed: %v", err)
	}
	res2, err := coord.ExecuteSessionSQL("s3", `SELECT COUNT(*) AS cnt FROM t_ins_val;`)
	if err != nil || len(res2.Rows) != 1 || res2.Rows[0]["cnt"] != int64(2) {
		t.Fatalf("expected 2 rows in t_ins_val, got err=%v rows=%+v", err, res2)
	}
}

func TestTSQL_Bug4_VarbinaryTrailingZeroEquality(t *testing.T) {
	coord, cleanup := newTestCoord(t)
	defer cleanup()

	res, err := coord.ExecuteSessionSQL("s4", `
		IF CAST(0x0100 AS varbinary) = CAST(0x01 AS varbinary)
			SELECT 1 AS eq
		ELSE
			SELECT 0 AS eq
	`)
	if err != nil || len(res.Rows) != 1 || res.Rows[0]["eq"] != int64(0) {
		t.Fatalf("expected 0x0100 != 0x01 (eq=0), got err=%v rows=%+v", err, res)
	}
}

func TestTSQL_Bug5_SemicolonlessSelectAndDateFormat(t *testing.T) {
	coord, cleanup := newTestCoord(t)
	defer cleanup()

	// 1. Semicolon-less consecutive SELECT statements
	res, err := coord.ExecuteSessionSQL("s5", "SELECT 1 AS a\nSELECT 2 AS b")
	if err != nil || res.Next == nil || len(res.Next.Rows) != 1 || res.Next.Rows[0]["b"] != int64(2) {
		t.Fatalf("expected semicolon-less SELECT batch to return b=2 in Next, got err=%v res=%+v", err, res)
	}

	// 2. Semicolon-less UPDATE with multiline SET followed by SELECT
	if _, err := coord.ExecuteSessionSQL("s5", "CREATE TABLE t_upd5 (id INT PRIMARY KEY, v INT); INSERT INTO t_upd5 VALUES (1, 10);"); err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	resUpd, err := coord.ExecuteSessionSQL("s5", "UPDATE t_upd5\nSET v = 42\nWHERE id = 1\nSELECT v FROM t_upd5 WHERE id = 1")
	if err != nil || len(resUpd.Rows) != 1 || resUpd.Rows[0]["v"] != int64(42) {
		t.Fatalf("expected multiline UPDATE + SELECT to return v=42, got err=%v res=%+v", err, resUpd)
	}

	// 3. CONVERT(NVARCHAR(10), CAST(... AS DATE)) style 0 -> YYYY-MM-DD
	resDate, err := coord.ExecuteSessionSQL("s5", "SELECT CONVERT(NVARCHAR(10), CAST('2023-02-03 19:08:35.527' AS DATE)) AS d")
	if err != nil || len(resDate.Rows) != 1 || resDate.Rows[0]["d"] != "2023-02-03" {
		t.Fatalf("expected 2023-02-03, got err=%v res=%+v", err, resDate)
	}

	// 4. Scalar UDF returning DATE without +0000 UTC leak
	if _, err := coord.ExecuteSessionSQL("s5", "CREATE FUNCTION fn_ret_date() RETURNS DATE AS BEGIN RETURN (SELECT TRY_CAST('1990-01-01' AS DATE)); END"); err != nil {
		t.Fatalf("create function failed: %v", err)
	}
	resFn, err := coord.ExecuteSessionSQL("s5", "SELECT fn_ret_date() AS d")
	if err != nil || len(resFn.Rows) != 1 {
		t.Fatalf("fn_ret_date failed: %v", err)
	}
	if s, ok := resFn.Rows[0]["d"].(string); ok && s != "1990-01-01" {
		t.Fatalf("expected 1990-01-01 without Go time.Time.String() leak, got %q", s)
	}
}
