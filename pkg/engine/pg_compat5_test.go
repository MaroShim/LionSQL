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

	// 6. max_identifier_length read-only PG preset parameter
	t.Run("max_identifier_length", func(t *testing.T) {
		showRes, err := coord.ExecuteSessionSQL(sessID, "SHOW max_identifier_length;")
		if err != nil || len(showRes.Rows) != 1 || showRes.Rows[0]["max_identifier_length"] != "63" {
			t.Fatalf("SHOW max_identifier_length failed: err=%v rows=%+v", err, showRes.Rows)
		}
		csRes, err := coord.ExecuteSessionSQL(sessID, "SELECT current_setting('max_identifier_length') AS mil;")
		if err != nil || len(csRes.Rows) != 1 || csRes.Rows[0]["mil"] != "63" {
			t.Fatalf("current_setting('max_identifier_length') failed: err=%v rows=%+v", err, csRes.Rows)
		}
		pgSetRes, err := coord.ExecuteSessionSQL(sessID, "SELECT setting FROM pg_settings WHERE name = 'max_identifier_length';")
		if err != nil || len(pgSetRes.Rows) != 1 || pgSetRes.Rows[0]["setting"] != "63" {
			t.Fatalf("pg_settings max_identifier_length failed: err=%v rows=%+v", err, pgSetRes.Rows)
		}
	})

	// 7. format_type(oid, typmod)
	t.Run("format_type", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL(sessID, "SELECT format_type(16, -1) AS tb, format_type(23, -1) AS ti, format_type(1043, 34) AS tv, format_type(1700, 1179654) AS tn, format_type(NULL, -1) AS tnull;")
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("format_type failed: err=%v", err)
		}
		r := res.Rows[0]
		if r["tb"] != "boolean" || r["ti"] != "integer" || r["tv"] != "character varying(30)" || r["tn"] != "numeric(18,2)" || r["tnull"] != nil {
			t.Fatalf("unexpected format_type results: %+v", r)
		}
	})

	// 8. SELECT DISTINCT table.* with ORDER BY table.col (Redmine trackers query)
	t.Run("distinct_table_star_order_by", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE "t_trackers" ("id" integer PRIMARY KEY, "name" varchar(30), "position" integer);`); err != nil {
			t.Fatalf("CREATE t_trackers failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `INSERT INTO "t_trackers" ("id", "name", "position") VALUES (1, 'Bug', 2), (2, 'Feature', 1);`); err != nil {
			t.Fatalf("INSERT t_trackers failed: %v", err)
		}
		res, err := coord.ExecuteSessionSQL(sessID, `SELECT DISTINCT "t_trackers".* FROM "t_trackers" ORDER BY "t_trackers"."position" ASC;`)
		if err != nil {
			t.Fatalf("SELECT DISTINCT table.* ORDER BY table.col failed: %v", err)
		}
		if len(res.Rows) != 2 || res.Rows[0]["name"] != "Feature" || res.Rows[1]["name"] != "Bug" {
			t.Fatalf("unexpected distinct table.* rows: %+v", res.Rows)
		}
	})

	// 9. IN (SELECT DISTINCT col FROM tbl) subquery (Redmine projects_trackers)
	t.Run("in_select_distinct_subquery", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE "t_p" ("id" integer PRIMARY KEY, "name" varchar(30));`); err != nil {
			t.Fatalf("CREATE t_p failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE "t_pt" ("project_id" integer, "tracker_id" integer);`); err != nil {
			t.Fatalf("CREATE t_pt failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `INSERT INTO "t_p" ("id", "name") VALUES (1, 'P1'), (2, 'P2');`); err != nil {
			t.Fatalf("INSERT t_p failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `INSERT INTO "t_pt" ("project_id", "tracker_id") VALUES (1, 1), (1, 2);`); err != nil {
			t.Fatalf("INSERT t_pt failed: %v", err)
		}
		res, err := coord.ExecuteSessionSQL(sessID, `SELECT "t_p".* FROM "t_p" WHERE ("t_p"."id" IN (SELECT DISTINCT project_id FROM t_pt)) ORDER BY "t_p"."id" ASC;`)
		if err != nil {
			t.Fatalf("IN (SELECT DISTINCT ...) failed: %v", err)
		}
		if len(res.Rows) != 1 || res.Rows[0]["name"] != "P1" {
			t.Fatalf("unexpected IN (SELECT DISTINCT ...) rows: %+v", res.Rows)
		}
	})

	t.Run("PSQL_Dt_Visibility_And_PgAttribute_Regclass", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL(sessID, `SELECT pg_table_is_visible(16385) AS vis, pg_table_is_visible(NULL) AS vis_null, pg_get_userbyid(10) AS owner, pg_get_userbyid(NULL) AS owner_null;`)
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("pg_table_is_visible/pg_get_userbyid failed: err=%v rows=%+v", err, res)
		}
		if res.Rows[0]["vis"] != true || res.Rows[0]["vis_null"] != false || res.Rows[0]["owner"] != "postgres" || res.Rows[0]["owner_null"] != nil {
			t.Fatalf("unexpected visibility/owner result: %+v", res.Rows[0])
		}

		dtRes, err := coord.ExecuteSessionSQL(sessID, `SELECT c.relname, pg_catalog.pg_get_userbyid(c.relowner) AS owner FROM pg_catalog.pg_class c LEFT JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r','p','') AND n.nspname <> 'pg_catalog' AND pg_catalog.pg_table_is_visible(c.oid) AND c.relname = 't_p';`)
		if err != nil || len(dtRes.Rows) == 0 {
			t.Fatalf("psql \\dt query failed: err=%v res=%+v", err, dtRes)
		}
		if dtRes.Rows[0]["relname"] != "t_p" || dtRes.Rows[0]["owner"] != "postgres" {
			t.Fatalf("unexpected psql \\dt row: %+v", dtRes.Rows[0])
		}

		attrRes, err := coord.ExecuteSessionSQL(sessID, `SELECT a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod) AS typ FROM pg_attribute a WHERE a.attrelid = 't_p'::regclass AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum;`)
		if err != nil || len(attrRes.Rows) < 2 {
			t.Fatalf("pg_attribute ::regclass query failed: err=%v res=%+v", err, attrRes)
		}
		if attrRes.Rows[0]["attname"] != "id" || attrRes.Rows[1]["attname"] != "name" {
			t.Fatalf("unexpected pg_attribute ::regclass rows: %+v", attrRes.Rows)
		}
	})
}
