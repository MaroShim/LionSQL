package engine

import (
	"strings"
	"testing"
	"time"
)

func TestPG_EdgeAndMismatchSuite(t *testing.T) {
	coord, cleanup := setupTestCoord(t)
	defer cleanup()

	for _, sql := range []string{
		"CREATE TABLE edge_tbl (id INT PRIMARY KEY, name VARCHAR(50));",
		"CREATE TABLE edge_items (id INT PRIMARY KEY, grp VARCHAR(20), val INT);",
		"INSERT INTO edge_items VALUES (1, 'A', 10), (2, 'A', 30), (3, 'B', 20), (4, 'B', 50);",
	} {
		if _, err := coord.ExecuteSQL(sql); err != nil {
			t.Fatalf("setup SQL %q failed: %v", sql, err)
		}
	}

	t.Run("TimestampMinusInterval", func(t *testing.T) {
		res, err := coord.ExecuteSQL("SELECT TIMESTAMP '2026-12-02 00:00:00' - INTERVAL '1 day' AS prev_day;")
		if err != nil {
			t.Fatalf("TIMESTAMP - INTERVAL failed: %v", err)
		}
		if len(res.Rows) != 1 {
			t.Fatalf("expected 1 row, got %d", len(res.Rows))
		}
		tm, ok := res.Rows[0]["prev_day"].(time.Time)
		if !ok {
			t.Fatalf("expected time.Time, got %T (%v)", res.Rows[0]["prev_day"], res.Rows[0]["prev_day"])
		}
		if tm.Format("2006-01-02 15:04:05") != "2026-12-01 00:00:00" {
			t.Fatalf("expected 2026-12-01 00:00:00, got %s", tm.Format("2006-01-02 15:04:05"))
		}

		res2, err := coord.ExecuteSQL("SELECT DATE '2026-12-02' + INTERVAL '2 days' AS next_day;")
		if err != nil {
			t.Fatalf("DATE + INTERVAL failed: %v", err)
		}
		tm2, ok := res2.Rows[0]["next_day"].(time.Time)
		if !ok || tm2.Format("2006-01-02") != "2026-12-04" {
			t.Fatalf("expected 2026-12-04, got %T (%v)", res2.Rows[0]["next_day"], res2.Rows[0]["next_day"])
		}
	})

	t.Run("FromPgClass_CurrentSchemaAndToRegclass", func(t *testing.T) {
		res, err := coord.ExecuteSQL("SELECT current_schema() AS cur_schema, to_regclass('edge_tbl') AS regcls, relname FROM pg_class WHERE relname = 'edge_tbl';")
		if err != nil {
			t.Fatalf("SELECT from pg_class failed: %v", err)
		}
		if len(res.Rows) != 1 {
			t.Fatalf("expected 1 row from pg_class, got %d (%v)", len(res.Rows), res.Rows)
		}
		if res.Rows[0]["cur_schema"] != "public" {
			t.Fatalf("expected cur_schema='public', got %v", res.Rows[0]["cur_schema"])
		}
		if res.Rows[0]["regcls"] != "edge_tbl" {
			t.Fatalf("expected regcls='edge_tbl', got %v", res.Rows[0]["regcls"])
		}
	})

	t.Run("StringAggInlineOrderBy", func(t *testing.T) {
		res, err := coord.ExecuteSQL("SELECT STRING_AGG(id::text, ',' ORDER BY id) AS asc_ids, STRING_AGG(id::text, ',' ORDER BY id DESC) AS desc_ids FROM edge_items WHERE grp = 'A';")
		if err != nil {
			t.Fatalf("STRING_AGG inline ORDER BY failed: %v", err)
		}
		if len(res.Rows) != 1 {
			t.Fatalf("expected 1 row, got %d", len(res.Rows))
		}
		if res.Rows[0]["asc_ids"] != "1,2" {
			t.Fatalf("expected asc_ids='1,2', got %v", res.Rows[0]["asc_ids"])
		}
		if res.Rows[0]["desc_ids"] != "2,1" {
			t.Fatalf("expected desc_ids='2,1', got %v", res.Rows[0]["desc_ids"])
		}
	})

	t.Run("DistinctOn", func(t *testing.T) {
		res, err := coord.ExecuteSQL("SELECT DISTINCT ON (grp) grp, val FROM edge_items ORDER BY grp ASC, val DESC;")
		if err != nil {
			t.Fatalf("SELECT DISTINCT ON failed: %v", err)
		}
		if len(res.Rows) != 2 {
			t.Fatalf("expected 2 rows (one per grp), got %d (%v)", len(res.Rows), res.Rows)
		}
		if res.Rows[0]["grp"] != "A" || res.Rows[0]["val"] != int64(30) {
			t.Fatalf("expected row 0 = (A, 30), got %v", res.Rows[0])
		}
		if res.Rows[1]["grp"] != "B" || res.Rows[1]["val"] != int64(50) {
			t.Fatalf("expected row 1 = (B, 50), got %v", res.Rows[1])
		}

		// Initial ORDER BY mismatch must fail with SQLSTATE 42P10
		if _, err := coord.ExecuteSQL("SELECT DISTINCT ON (grp) grp, val FROM edge_items ORDER BY val DESC;"); err == nil || !strings.Contains(err.Error(), "42P10") {
			t.Fatalf("expected SQLSTATE 42P10 for DISTINCT ON / ORDER BY mismatch, got: %v", err)
		}
	})

	t.Run("WindowAggregateFilterClause", func(t *testing.T) {
		res, err := coord.ExecuteSQL("SELECT id, grp, COUNT(*) FILTER (WHERE val > 10) OVER (PARTITION BY grp) AS cnt_gt10, SUM(val) FILTER (WHERE val > 10) OVER (ORDER BY id) AS run_sum_gt10 FROM edge_items ORDER BY id;")
		if err != nil {
			t.Fatalf("Window FILTER (WHERE ...) failed: %v", err)
		}
		if len(res.Rows) == 0 {
			t.Fatalf("expected non-empty rows for window FILTER")
		}
		// edge_items has (1,'A',10), (2,'A',30), ... -> for grp='A', only val=30 > 10 so cnt_gt10=1.
		if res.Rows[0]["grp"] != "A" || res.Rows[0]["cnt_gt10"] != int64(1) || res.Rows[0]["run_sum_gt10"] != nil {
			t.Fatalf("expected row 0 = (grp=A, cnt_gt10=1, run_sum_gt10=nil), got %v", res.Rows[0])
		}
		if len(res.Rows) > 1 && res.Rows[1]["grp"] == "A" && res.Rows[1]["run_sum_gt10"] != int64(30) {
			t.Fatalf("expected row 1 run_sum_gt10=30, got %v", res.Rows[1])
		}
	})

	t.Run("IsDistinctFrom", func(t *testing.T) {
		res, err := coord.ExecuteSQL("SELECT 1 IS DISTINCT FROM NULL AS a, NULL IS NOT DISTINCT FROM NULL AS b, 1 IS DISTINCT FROM 1 AS c;")
		if err != nil {
			t.Fatalf("IS DISTINCT FROM failed: %v", err)
		}
		if res.Rows[0]["a"] != true || res.Rows[0]["b"] != true || res.Rows[0]["c"] != false {
			t.Fatalf("unexpected IS DISTINCT FROM results: %v", res.Rows[0])
		}
	})

	t.Run("PostgresCurrentSchema", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("pg-test-schema", "SELECT current_schema() AS cs, current_schemas(true) AS css;")
		if err != nil {
			t.Fatalf("PG current_schema() failed: %v", err)
		}
		if len(res.Rows) != 1 || res.Rows[0]["cs"] != "public" || res.Rows[0]["css"] != "{public}" {
			t.Fatalf("expected PG current_schema='public', current_schemas='{public}', got %v", res.Rows)
		}
		tdsRes, err := coord.ExecuteSessionSQL("tds-test-schema", "SELECT * FROM current_schema();")
		if err != nil {
			t.Fatalf("TDS current_schema() failed: %v", err)
		}
		if len(tdsRes.Rows) != 1 || tdsRes.Rows[0]["current_schema"] != "dbo" {
			t.Fatalf("expected TDS current_schema='dbo', got %v", tdsRes.Rows)
		}
	})
}
