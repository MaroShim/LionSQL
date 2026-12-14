package engine

import (
	"fmt"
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

		// Alias and ordinal ORDER BY matching DISTINCT ON must succeed
		if resAlias, err := coord.ExecuteSQL("SELECT DISTINCT ON (grp) grp AS g, val FROM edge_items ORDER BY g ASC, val DESC;"); err != nil || len(resAlias.Rows) != 2 {
			t.Fatalf("expected alias ORDER BY DISTINCT ON to return 2 rows, got res=%v err=%v", resAlias, err)
		}
		if resOrd, err := coord.ExecuteSQL("SELECT DISTINCT ON (grp) grp, val FROM edge_items ORDER BY 1 ASC, 2 DESC;"); err != nil || len(resOrd.Rows) != 2 {
			t.Fatalf("expected ordinal ORDER BY DISTINCT ON to return 2 rows, got res=%v err=%v", resOrd, err)
		}
		// DISTINCT ON without ORDER BY must succeed
		if resNoOB, err := coord.ExecuteSQL("SELECT DISTINCT ON (grp) grp, val FROM edge_items;"); err != nil || len(resNoOB.Rows) != 2 {
			t.Fatalf("expected DISTINCT ON without ORDER BY to return 2 rows, got res=%v err=%v", resNoOB, err)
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

		// Coexistence of unfiltered & filtered window aggregates, 0-match behavior, and AVG/MIN/MAX + ROWS frame
		res2, err := coord.ExecuteSQL(`SELECT id,
			COUNT(*) OVER (PARTITION BY grp) AS total_cnt,
			COUNT(*) FILTER (WHERE val > 999) OVER (PARTITION BY grp) AS zero_cnt,
			SUM(val) FILTER (WHERE val > 999) OVER (PARTITION BY grp) AS null_sum,
			AVG(val) FILTER (WHERE val >= 10) OVER (PARTITION BY grp) AS avg_ge10,
			MIN(val) FILTER (WHERE val > 10) OVER (PARTITION BY grp) AS min_gt10,
			MAX(val) FILTER (WHERE val <= 30) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) AS max_le30_frame
			FROM edge_items ORDER BY id;`)
		if err != nil {
			t.Fatalf("Window FILTER coexistence/frame query failed: %v", err)
		}
		if len(res2.Rows) < 2 {
			t.Fatalf("expected at least 2 rows, got %d", len(res2.Rows))
		}
		r0 := res2.Rows[0]
		if r0["total_cnt"] != int64(2) || r0["zero_cnt"] != int64(0) || r0["null_sum"] != nil || r0["avg_ge10"] != float64(20) || r0["min_gt10"] != int64(30) || r0["max_le30_frame"] != int64(10) {
			t.Fatalf("unexpected row 0 window FILTER values: %v", r0)
		}
		r1 := res2.Rows[1]
		if r1["max_le30_frame"] != int64(30) {
			t.Fatalf("expected row 1 max_le30_frame=30, got %v", r1)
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

	t.Run("AuditCompletion_TimeZoneParseStatActivityAndCatalogFuncs", func(t *testing.T) {
		// 1. TSQL-FUNC-AT-TIME-ZONE (IANA + Windows Timezone)
		tzRes, err := coord.ExecuteSQL("SELECT ('2026-12-14 00:00:00' AT TIME ZONE 'Korea Standard Time') AS kst, ('2026-12-14 00:00:00' AT TIME ZONE 'Asia/Seoul') AS iana;")
		if err != nil || len(tzRes.Rows) != 1 {
			t.Fatalf("AT TIME ZONE failed: res=%v err=%v", tzRes, err)
		}
		if fmt.Sprintf("%v", tzRes.Rows[0]["kst"]) != fmt.Sprintf("%v", tzRes.Rows[0]["iana"]) {
			t.Fatalf("expected Windows 'Korea Standard Time' to match IANA 'Asia/Seoul': %v", tzRes.Rows[0])
		}

		// 2. TSQL-FUNC-PARSE
		parseRes, err := coord.ExecuteSQL("SELECT PARSE('123.45' AS DECIMAL(10,2) USING 'en-US') AS p, TRY_PARSE('not_a_number' AS INT) AS tp;")
		if err != nil || len(parseRes.Rows) != 1 {
			t.Fatalf("PARSE/TRY_PARSE failed: res=%v err=%v", parseRes, err)
		}
		if parseRes.Rows[0]["tp"] != nil {
			t.Fatalf("expected TRY_PARSE invalid to return nil, got %v", parseRes.Rows[0]["tp"])
		}

		// 3. FEAT-PG-STAT-ACTIVITY-AND-SETTINGS-1
		actRes, err := coord.ExecuteSQL("SELECT datname, usename, state, backend_type FROM pg_stat_activity;")
		if err != nil || len(actRes.Rows) == 0 || actRes.Rows[0]["state"] != "active" {
			t.Fatalf("pg_stat_activity failed: res=%v err=%v", actRes, err)
		}

		// 4. FEAT-PG-CATALOG-FUNCTIONS-1 (pg_get_expr scalar)
		exprRes, err := coord.ExecuteSQL("SELECT pg_get_expr(NULL, 0) AS ex;")
		if err != nil || len(exprRes.Rows) != 1 || exprRes.Rows[0]["ex"] != nil {
			t.Fatalf("pg_get_expr(NULL, 0) failed: res=%v err=%v", exprRes, err)
		}
	})

	t.Run("JSONBOperatorsAndBuilders", func(t *testing.T) {
		if _, err := coord.ExecuteSQL("CREATE TABLE jsonb_ops_t (id INT PRIMARY KEY, doc JSONB);"); err != nil {
			t.Fatalf("CREATE TABLE jsonb_ops_t failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`INSERT INTO jsonb_ops_t VALUES (1, '{"user":{"name":"alice","roles":["admin","dev"]},"active":true}'), (2, NULL);`); err != nil {
			t.Fatalf("INSERT jsonb_ops_t failed: %v", err)
		}

		res, err := coord.ExecuteSQL(`SELECT id,
			doc->'user'->>'name' AS uname,
			doc#>'{user,roles,1}' AS role1_json,
			doc#>>'{user,roles,0}' AS role0_txt,
			doc ? 'active' AS has_active,
			doc ?| ARRAY['missing','active'] AS has_any,
			doc ?& ARRAY['user','active'] AS has_all,
			doc @> '{"active":true}' AS contains_active,
			jsonb_typeof(doc->'user') AS jtype,
			jsonb_array_length(doc#>'{user,roles}') AS rlen,
			jsonb_build_object('k', 1) AS built_obj,
			jsonb_build_array('a', 2) AS built_arr
			FROM jsonb_ops_t ORDER BY id;`)
		if err != nil || len(res.Rows) != 2 {
			t.Fatalf("JSONB operators query failed: res=%v err=%v", res, err)
		}
		r1 := res.Rows[0]
		if r1["uname"] != "alice" || r1["role0_txt"] != "admin" || r1["has_active"] != true || r1["has_any"] != true || r1["has_all"] != true || r1["contains_active"] != true || r1["jtype"] != "object" || r1["rlen"] != int64(2) {
			t.Fatalf("unexpected JSONB row 1: %+v", r1)
		}
		// NULL propagation on row 2
		r2 := res.Rows[1]
		if r2["has_active"] != nil || r2["contains_active"] != nil || r2["role0_txt"] != nil {
			t.Fatalf("expected NULL propagation on row 2 JSONB ops, got %+v", r2)
		}
	})
}
