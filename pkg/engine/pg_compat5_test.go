package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPGCompat5(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	sessID := "pg-compat5-sess"
	if _, err := coord.GetOrCreateSession(sessID); err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE items (id INT PRIMARY KEY, val INT, dt TEXT);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO items VALUES (1, 10, '2026-03-15 14:30:45'), (2, NULL, '2026-03-16 09:00:00');"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 1. FROM current_schema / FROM to_regclass
	t.Run("FROM_current_schema_and_to_regclass", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL(sessID, "SELECT * FROM current_schema();")
		if err != nil || len(res.Rows) != 1 || res.Rows[0]["current_schema"] != "public" {
			t.Fatalf("SELECT * FROM current_schema() failed: err=%v rows=%+v", err, res)
		}
		res, err = coord.ExecuteSessionSQL(sessID, "SELECT current_schema AS s FROM current_schema;")
		if err != nil || len(res.Rows) != 1 || res.Rows[0]["s"] != "public" {
			t.Fatalf("SELECT current_schema AS s FROM current_schema failed: err=%v rows=%+v", err, res)
		}
		res, err = coord.ExecuteSessionSQL(sessID, "SELECT * FROM to_regclass('items');")
		if err != nil || len(res.Rows) != 1 || res.Rows[0]["to_regclass"] != "items" {
			t.Fatalf("SELECT * FROM to_regclass('items') failed: err=%v rows=%+v", err, res)
		}
		res, err = coord.ExecuteSessionSQL(sessID, "SELECT * FROM pg_catalog.to_regclass('no_such_tbl');")
		if err != nil || len(res.Rows) != 1 || res.Rows[0]["to_regclass"] != nil {
			t.Fatalf("SELECT * FROM pg_catalog.to_regclass('no_such_tbl') failed: err=%v rows=%+v", err, res)
		}
	})

	// 2. IS [NOT] DISTINCT FROM
	t.Run("IS_DISTINCT_FROM", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL(sessID, "SELECT NULL IS DISTINCT FROM NULL AS d1, NULL IS NOT DISTINCT FROM NULL AS d2, 1 IS DISTINCT FROM NULL AS d3, 1 IS NOT DISTINCT FROM 1 AS d4, 1 IS DISTINCT FROM 2 AS d5;")
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("scalar IS DISTINCT FROM failed: err=%v", err)
		}
		r := res.Rows[0]
		if r["d1"] != false || r["d2"] != true || r["d3"] != true || r["d4"] != true || r["d5"] != true {
			t.Fatalf("unexpected IS DISTINCT FROM scalar results: %+v", r)
		}

		res, err = coord.ExecuteSessionSQL(sessID, "SELECT id FROM items WHERE val IS NOT DISTINCT FROM NULL ORDER BY id;")
		if err != nil || len(res.Rows) != 1 || res.Rows[0]["id"] != int64(2) {
			t.Fatalf("WHERE val IS NOT DISTINCT FROM NULL failed: err=%v rows=%+v", err, res)
		}
		res, err = coord.ExecuteSessionSQL(sessID, "SELECT id FROM items WHERE val IS DISTINCT FROM 10 ORDER BY id;")
		if err != nil || len(res.Rows) != 1 || res.Rows[0]["id"] != int64(2) {
			t.Fatalf("WHERE val IS DISTINCT FROM 10 failed: err=%v rows=%+v", err, res)
		}
	})

	// 3. Typed literals
	t.Run("Typed_Literals", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL(sessID, "SELECT DATE '2026-03-15' AS d, INT '42' AS i, BOOL 'true' AS b, NUMERIC '12.34' AS n, TIME '12:30:00' AS tm;")
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("typed literals failed: err=%v", err)
		}
		r := res.Rows[0]
		if r["i"] != int64(42) || r["b"] != true {
			t.Fatalf("unexpected typed literal values: %+v", r)
		}
		if r["d"] == nil || r["tm"] == nil || r["n"] == nil {
			t.Fatalf("expected non-nil typed literals, got %+v", r)
		}
	})

	// 4. EXTRACT(... FROM ...)
	t.Run("EXTRACT_FROM", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL(sessID, "SELECT EXTRACT(YEAR FROM DATE '2026-03-15') AS yr, EXTRACT(MONTH FROM TIMESTAMP '2026-03-15 14:30:45') AS mo, EXTRACT(ISODOW FROM DATE '2026-03-15') AS isodow;")
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("EXTRACT FROM failed: err=%v", err)
		}
		r := res.Rows[0]
		if r["yr"] != int64(2026) || r["mo"] != int64(3) || r["isodow"] != int64(7) {
			t.Fatalf("unexpected EXTRACT FROM results: %+v", r)
		}
		res, err = coord.ExecuteSessionSQL(sessID, "SELECT EXTRACT(HOUR FROM dt) AS hr FROM items WHERE id = 1;")
		if err != nil || len(res.Rows) != 1 || res.Rows[0]["hr"] != int64(14) {
			t.Fatalf("EXTRACT(HOUR FROM dt) failed: err=%v rows=%+v", err, res)
		}
	})

	// 5. pg_typeof(expr)
	t.Run("pg_typeof", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL(sessID, "SELECT pg_typeof(1) AS t_int, pg_typeof('hello') AS t_txt, pg_typeof(true) AS t_bool, pg_typeof(DATE '2026-03-15') AS t_date, pg_typeof(NULL) AS t_null;")
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("pg_typeof failed: err=%v", err)
		}
		r := res.Rows[0]
		if r["t_int"] != "integer" || r["t_txt"] != "text" || r["t_bool"] != "boolean" || r["t_date"] != "date" || r["t_null"] != "unknown" {
			t.Fatalf("unexpected pg_typeof results: %+v", r)
		}
	})
}
