package engine

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/catalog/virtual"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage/memengine"
)

func TestUmami_PrismaCanConnectQuery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	// 1. Prisma schema-engine can-connect-to-database query
	q := "SELECT EXISTS(SELECT 1 FROM pg_namespace WHERE nspname = 'public'), version(), current_setting('server_version_num')::integer as numeric_version;"
	res, err := coord.ExecuteSQL(q)
	if err != nil {
		t.Fatalf("ExecuteSQL failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	row := res.Rows[0]
	t.Logf("Result row: %+v", row)

	if exists, ok := row["exists"]; !ok || exists != true {
		t.Errorf("expected exists=true, got %v", row["exists"])
	}
	if ver, ok := row["version"]; !ok || ver == nil {
		t.Errorf("expected version to be populated, got %v", row["version"])
	}
	if numVer, ok := row["numeric_version"]; !ok || numVer != int64(150000) {
		t.Errorf("expected numeric_version=150000 (int64), got %v (%T)", row["numeric_version"], row["numeric_version"])
	}
}

func TestUmami_PrismaTableNamespaceQuery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	_, err := coord.ExecuteSQL("CREATE TABLE _prisma_migrations (id VARCHAR(36) PRIMARY KEY);")
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	q := `SELECT tbl.relname AS table_name, namespace.nspname AS table_namespace
FROM pg_class AS tbl
INNER JOIN pg_namespace AS namespace ON namespace.oid = tbl.relnamespace
WHERE tbl.relkind = 'r' AND namespace.nspname = ANY ( '{"public"}' );`

	whereStr := `tbl.relkind = 'r' AND namespace.nspname = ANY ( '{"public"}' )`
	p := proc.NewParser(proc.NewLexer(whereStr))
	expr := p.ParseExpr()
	t.Logf("expr: %v, errors: %v", expr, p.Errors())
	rec := map[string]any{"relkind": "r", "nspname": "public"}
	t.Logf("proc.EvalBoolExpr: %v", proc.EvalBoolExpr(expr, rec, nil))

	t.Logf("IsVirtualCatalogJoinQuery: %v", virtual.IsVirtualCatalogJoinQuery(q))

	res, err := coord.ExecuteSQL(q)
	if err != nil {
		t.Fatalf("ExecuteSQL failed: %v", err)
	}
	t.Logf("Rows count: %d, rows: %+v", len(res.Rows), res.Rows)
	if len(res.Rows) == 0 {
		t.Fatalf("expected at least 1 row for _prisma_migrations, got 0")
	}
	found := false
	for _, r := range res.Rows {
		if r["table_name"] == "_prisma_migrations" {
			found = true
			if r["table_namespace"] != "public" {
				t.Errorf("expected table_namespace=public, got %v", r["table_namespace"])
			}
		}
	}
	if !found {
		t.Errorf("_prisma_migrations not found in rows")
	}
}

func TestUmami_CountDerivedTableQuery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	_, err := coord.ExecuteSQL(`CREATE TABLE website (
		website_id VARCHAR(36) PRIMARY KEY,
		name VARCHAR(100),
		domain VARCHAR(100),
		user_id VARCHAR(36),
		deleted_at VARCHAR(50)
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`INSERT INTO website (website_id, name, domain, user_id, deleted_at) VALUES ('w1', 'Test', 'test.com', 'u1', NULL);`)
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	q := `SELECT COUNT(*) AS "_count$_all" FROM (SELECT "public"."website"."website_id" FROM "public"."website" WHERE ("public"."website"."user_id" = 'u1' AND "public"."website"."deleted_at" IS NULL) OFFSET 0) AS "sub"`
	res, err := coord.ExecuteSQL(q)
	if err != nil {
		t.Fatalf("ExecuteSQL failed: %v", err)
	}
	t.Logf("Columns: %+v, Rows: %+v", res.Columns, res.Rows)
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	row := res.Rows[0]
	val, ok := row["_count$_all"]
	if !ok {
		t.Fatalf("missing _count$_all in row: %+v", row)
	}
	t.Logf("val: %v (%T)", val, val)
	if val != int64(1) {
		t.Errorf("expected _count$_all to be int64(1), got %v (%T)", val, val)
	}
}

func TestUmami_Migration05_UpdateFromSubquery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	_, err := coord.ExecuteSQL(`CREATE TABLE website_event (
		event_id VARCHAR(36) PRIMARY KEY,
		website_id VARCHAR(36),
		session_id VARCHAR(36),
		created_at TIMESTAMP,
		url_path VARCHAR(500),
		visit_id VARCHAR(36)
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`INSERT INTO website_event (event_id, website_id, session_id, created_at, url_path, visit_id) VALUES ('e1', 'w1', 's1', '2026-11-30 10:00:00', '/', NULL);`)
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	q := `UPDATE "website_event" we
SET visit_id = a.uuid
FROM (SELECT DISTINCT
        s.session_id,
        s.visit_time,
        gen_random_uuid() uuid
    FROM (SELECT DISTINCT session_id,
            date_trunc('hour', created_at) visit_time
        FROM "website_event") s) a
WHERE we.session_id = a.session_id 
    and date_trunc('hour', we.created_at) = a.visit_time;`

	res, err := coord.ExecuteSQL(q)
	if err != nil {
		t.Fatalf("UPDATE FROM failed: %v", err)
	}
	if res.RowsAffected != 1 {
		t.Fatalf("expected 1 row affected, got %d", res.RowsAffected)
	}

	checkRes, err := coord.ExecuteSQL(`SELECT event_id, visit_id FROM website_event WHERE event_id = 'e1';`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(checkRes.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(checkRes.Rows))
	}
	visitID, ok := checkRes.Rows[0]["visit_id"].(string)
	if !ok || len(visitID) == 0 {
		t.Fatalf("expected non-empty visit_id, got %v", checkRes.Rows[0]["visit_id"])
	}
}

func TestUpdateFrom_PostgresGrammarVariants(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	_, err := coord.ExecuteSQL(`CREATE TABLE target_tab (id INT PRIMARY KEY, name VARCHAR(100), score INT);`)
	if err != nil {
		t.Fatalf("CREATE TABLE target_tab: %v", err)
	}
	_, err = coord.ExecuteSQL(`CREATE TABLE aux_tab (id INT PRIMARY KEY, bonus INT);`)
	if err != nil {
		t.Fatalf("CREATE TABLE aux_tab: %v", err)
	}

	_, _ = coord.ExecuteSQL(`INSERT INTO target_tab VALUES (1, 'Alice', 10), (2, 'Bob', 20);`)
	_, _ = coord.ExecuteSQL(`INSERT INTO aux_tab VALUES (1, 5), (2, 15);`)

	// 1. Standard Postgres UPDATE target AS alias SET col = aux.bonus FROM aux_tab aux WHERE alias.id = aux.id
	res, err := coord.ExecuteSQL(`UPDATE target_tab AS t SET score = t.score + a.bonus FROM aux_tab a WHERE t.id = a.id;`)
	if err != nil {
		t.Fatalf("UPDATE target AS alias failed: %v", err)
	}
	if res.RowsAffected != 2 {
		t.Fatalf("expected 2 rows affected, got %d", res.RowsAffected)
	}

	chk, err := coord.ExecuteSQL(`SELECT id, score FROM target_tab WHERE id = 1;`)
	if err != nil || len(chk.Rows) == 0 || chk.Rows[0]["score"] != int64(15) {
		t.Fatalf("expected Alice score 15, got %v", chk.Rows)
	}

	// 2. Comma-separated tables and subqueries in FROM: UPDATE t SET ... FROM aux_tab a, (SELECT ...) sub WHERE ...
	res, err = coord.ExecuteSQL(`UPDATE target_tab t
SET name = sub.new_name, score = sub.new_score
FROM aux_tab a, (SELECT 1 AS target_id, 'Alice-Updated' AS new_name, 100 AS new_score) sub
WHERE t.id = a.id AND a.id = sub.target_id;`)
	if err != nil {
		t.Fatalf("UPDATE with comma-separated derived table failed: %v", err)
	}
	if res.RowsAffected != 1 {
		t.Fatalf("expected 1 row affected, got %d", res.RowsAffected)
	}

	chk2, err := coord.ExecuteSQL(`SELECT name, score FROM target_tab WHERE id = 1;`)
	if err != nil || len(chk2.Rows) == 0 || chk2.Rows[0]["name"] != "Alice-Updated" || chk2.Rows[0]["score"] != int64(100) {
		t.Fatalf("expected Alice-Updated and score 100, got %v", chk2.Rows)
	}
}

func TestUmami_Migration14_JSONBMinusOperator(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	_, err := coord.ExecuteSQL(`CREATE TABLE report (
		report_id VARCHAR(36) PRIMARY KEY,
		user_id VARCHAR(36),
		website_id VARCHAR(36),
		type VARCHAR(50),
		name VARCHAR(200),
		description VARCHAR(500),
		parameters TEXT,
		created_at TIMESTAMP,
		updated_at TIMESTAMP
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE report failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`INSERT INTO report VALUES (
		'r1',
		'u1',
		'w1',
		'funnel',
		'Funnel 1',
		'desc',
		'{"websiteId":"w1","dateRange":"30d","urls":["/a","/b"],"keepMe":"yes"}',
		'2026-11-30 00:00:00',
		NULL
	);`)
	if err != nil {
		t.Fatalf("INSERT INTO report failed: %v", err)
	}

	// Umami Migration 14: UPDATE "report" SET parameters = parameters - 'websiteId' - 'dateRange' - 'urls' WHERE type = 'funnel';
	res, err := coord.ExecuteSQL(`UPDATE "report" SET parameters = parameters - 'websiteId' - 'dateRange' - 'urls' WHERE type = 'funnel';`)
	if err != nil {
		t.Fatalf("UPDATE report with jsonb minus failed: %v", err)
	}
	if res.RowsAffected != 1 {
		t.Fatalf("expected 1 row affected, got %d", res.RowsAffected)
	}

	chk, err := coord.ExecuteSQL(`SELECT parameters FROM report WHERE report_id = 'r1';`)
	if err != nil || len(chk.Rows) == 0 {
		t.Fatalf("SELECT report failed: %v", err)
	}
	paramStr := chk.Rows[0]["parameters"].(string)
	if strings.Contains(paramStr, "websiteId") || strings.Contains(paramStr, "dateRange") || strings.Contains(paramStr, "urls") {
		t.Fatalf("expected deleted keys to be removed, got: %s", paramStr)
	}
	if !strings.Contains(paramStr, "keepMe") {
		t.Fatalf("expected keepMe to be preserved, got: %s", paramStr)
	}

	// Test JSON contains operator @>
	selContains, err := coord.ExecuteSQL(`SELECT report_id FROM report WHERE parameters @> '{"keepMe":"yes"}';`)
	if err != nil {
		t.Fatalf("SELECT with @> failed: %v", err)
	}
	if len(selContains.Rows) != 1 {
		t.Fatalf("expected 1 row matching @>, got %d", len(selContains.Rows))
	}

	selNoMatch, err := coord.ExecuteSQL(`SELECT report_id FROM report WHERE parameters @> '{"keepMe":"no"}';`)
	if err != nil {
		t.Fatalf("SELECT with non-matching @> failed: %v", err)
	}
	if len(selNoMatch.Rows) != 0 {
		t.Fatalf("expected 0 rows matching @>, got %d", len(selNoMatch.Rows))
	}

	// Umami Migration 14: Subquery in SET expression with @> in WHERE
	updateSubquery := `UPDATE "report"
SET parameters = jsonb_set(
    parameters,
    '{steps}',
    (
      SELECT jsonb_agg(
               CASE
                 WHEN step->>'type' = 'url'
                 THEN jsonb_set(step, '{type}', '"path"')
                 ELSE step
               END
             )
      FROM jsonb_array_elements(parameters->'steps') step
    )
)
WHERE type = 'funnel'
    and parameters @> '{"steps":[{"type":"url"}]}';`
	_, err = coord.ExecuteSQL(updateSubquery)
	if err != nil {
		t.Fatalf("UPDATE with subquery in SET failed: %v", err)
	}

	// Umami Migration 14: INSERT with CROSS JOIN LATERAL jsonb_array_elements
	insertLateral := `INSERT INTO "report" (report_id, user_id, website_id, type, name, description, parameters, created_at, updated_at)
SELECT gen_random_uuid(),
    user_id,
    website_id,
    'goal',
    concat(name, ' - ', elem ->> 'value'),
    description,
    jsonb_build_object(
           'type', CASE WHEN elem ->> 'type' = 'url' THEN 'path'
                        ELSE elem ->> 'type' END,
           'value', elem ->> 'value'
       ) AS parameters,
    created_at,
    updated_at
FROM "report"
CROSS JOIN LATERAL jsonb_array_elements(parameters -> 'goals') elem
WHERE type = 'goal'
    and elem ->> 'type' IN ('event', 'url');`
	resLat, errLat := coord.ExecuteSQL(insertLateral)
	if errLat != nil {
		t.Fatalf("INSERT CROSS JOIN LATERAL failed: %v", errLat)
	}
	_ = resLat

	// Umami Migration 14: DELETE with JSONB ? operator
	deleteOp := `DELETE FROM "report" WHERE type = 'goal' and parameters ? 'goals';`
	_, err = coord.ExecuteSQL(deleteOp)
	if err != nil {
		t.Fatalf("DELETE with ? operator failed: %v", err)
	}

	// Umami Migration 24: UPDATE with SUBSTRING(... FROM 1 FOR 8) and EXISTS
	_, err = coord.ExecuteSQL(`CREATE TABLE "user" (
		user_id VARCHAR(36) PRIMARY KEY,
		username VARCHAR(255),
		deleted_at TIMESTAMP
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE user failed: %v", err)
	}
	m24 := `UPDATE "user" AS d
SET "username" = CONCAT(LEFT(d."username", 246), '-', SUBSTRING(MD5(d."user_id"::text) FROM 1 FOR 8))
WHERE d."deleted_at" IS NOT NULL
  AND EXISTS (
    SELECT 1
    FROM "user" AS a
    WHERE a."deleted_at" IS NULL
      AND a."user_id" <> d."user_id"
      AND a."username" <> LOWER(a."username")
      AND LOWER(a."username") = LOWER(d."username")
  );`
	_, err = coord.ExecuteSQL(m24)
	if err != nil {
		t.Fatalf("Migration 24 UPDATE failed: %v", err)
	}
}

func TestUmami_PrismaTeamFindManyQuery(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	_, err := coord.ExecuteSQL(`CREATE TABLE team (
		team_id VARCHAR(36) PRIMARY KEY,
		name VARCHAR(100),
		logo_url VARCHAR(500),
		deleted_at TIMESTAMP
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE team failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`CREATE TABLE team_user (
		team_user_id VARCHAR(36) PRIMARY KEY,
		team_id VARCHAR(36),
		user_id VARCHAR(36)
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE team_user failed: %v", err)
	}

	q := `SELECT "public"."team"."team_id", "public"."team"."name", "public"."team"."logo_url"
FROM "public"."team"
WHERE ("public"."team"."deleted_at" IS NULL AND EXISTS(
    SELECT "t0"."team_id"
    FROM "public"."team_user" AS "t0"
    WHERE ("t0"."user_id" = '41e2b680-648e-4b09-bcd7-3e2b10c06264'
      AND ("public"."team"."team_id") = ("t0"."team_id")
      AND "t0"."team_id" IS NOT NULL)
)) OFFSET 0;`

	res, err := coord.ExecuteSQL(q)
	if err != nil {
		t.Fatalf("Prisma team query failed: %v", err)
	}
	if len(res.Rows) != 0 {
		t.Fatalf("expected 0 rows, got %d", len(res.Rows))
	}

	// Insert matching team and team_user
	_, err = coord.ExecuteSQL(`INSERT INTO team (team_id, name, logo_url, deleted_at) VALUES ('team-1', 'My Team', NULL, NULL);`)
	if err != nil {
		t.Fatalf("INSERT INTO team failed: %v", err)
	}
	_, err = coord.ExecuteSQL(`INSERT INTO team_user (team_user_id, team_id, user_id) VALUES ('tu-1', 'team-1', '41e2b680-648e-4b09-bcd7-3e2b10c06264');`)
	if err != nil {
		t.Fatalf("INSERT INTO team_user failed: %v", err)
	}

	res, err = coord.ExecuteSQL(q)
	if err != nil {
		t.Fatalf("Prisma team query with data failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	if res.Rows[0]["name"] != "My Team" {
		t.Fatalf("expected name 'My Team', got %v", res.Rows[0]["name"])
	}
}

func TestUmami_PrismaTeamUserAggregateQuery(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	_, err := coord.ExecuteSQL(`CREATE TABLE team (
		team_id VARCHAR(36) PRIMARY KEY,
		name VARCHAR(100),
		access_code VARCHAR(50),
		logo_url VARCHAR(500),
		two_factor_required BOOLEAN,
		created_at TIMESTAMP,
		updated_at TIMESTAMP,
		deleted_at TIMESTAMP
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE team failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`CREATE TABLE website (
		website_id VARCHAR(36) PRIMARY KEY,
		name VARCHAR(100),
		team_id VARCHAR(36),
		deleted_at TIMESTAMP
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE website failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`CREATE TABLE "user" (
		user_id VARCHAR(36) PRIMARY KEY,
		username VARCHAR(100),
		deleted_at TIMESTAMP
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE user failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`CREATE TABLE team_user (
		team_user_id VARCHAR(36) PRIMARY KEY,
		team_id VARCHAR(36),
		user_id VARCHAR(36)
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE team_user failed: %v", err)
	}

	q := `SELECT "public"."team"."team_id", "public"."team"."name", "public"."team"."access_code", "public"."team"."logo_url", "public"."team"."two_factor_required", "public"."team"."created_at", "public"."team"."updated_at", "public"."team"."deleted_at", COALESCE("aggr_selection_0_Website"."_aggr_count_websites", 0) AS "_aggr_count_websites", COALESCE("aggr_selection_1_TeamUser"."_aggr_count_members", 0) AS "_aggr_count_members"
FROM "public"."team"
LEFT JOIN (
    SELECT "public"."website"."team_id", COUNT(*) AS "_aggr_count_websites"
    FROM "public"."website"
    WHERE "public"."website"."deleted_at" IS NULL
    GROUP BY "public"."website"."team_id"
) AS "aggr_selection_0_Website" ON ("public"."team"."team_id" = "aggr_selection_0_Website"."team_id")
LEFT JOIN (
    SELECT "public"."team_user"."team_id", COUNT(*) AS "_aggr_count_members"
    FROM "public"."team_user"
    LEFT JOIN "public"."user" AS "j0" ON ("j0"."user_id") = ("public"."team_user"."user_id")
    WHERE ("j0"."deleted_at" IS NULL AND ("j0"."user_id" IS NOT NULL))
    GROUP BY "public"."team_user"."team_id"
) AS "aggr_selection_1_TeamUser" ON ("public"."team"."team_id" = "aggr_selection_1_TeamUser"."team_id")
WHERE ("public"."team"."deleted_at" IS NULL AND EXISTS(
    SELECT "t1"."team_id"
    FROM "public"."team_user" AS "t1"
    WHERE ("t1"."user_id" = '41e2b680-648e-4b09-bcd7-3e2b10c06264' AND ("public"."team"."team_id") = ("t1"."team_id") AND "t1"."team_id" IS NOT NULL)
))
ORDER BY "public"."team"."team_id" ASC LIMIT 20 OFFSET 0;`

	res, err := coord.ExecuteSQL(q)
	if err != nil {
		t.Fatalf("Aggregate team query failed: %v", err)
	}
	if len(res.Rows) != 0 {
		t.Fatalf("expected 0 rows, got %d", len(res.Rows))
	}
}

func TestUmami_StatisticsChartQuery(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	_, err := coord.ExecuteSQL(`CREATE TABLE website_event (
		event_id VARCHAR(36) PRIMARY KEY,
		website_id VARCHAR(36),
		session_id VARCHAR(36),
		created_at TIMESTAMP,
		event_type INT
	);`)
	if err != nil {
		t.Fatalf("CREATE TABLE website_event failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`INSERT INTO website_event VALUES
		('e1', 'a8f17a12-68ee-44cb-8059-989fe3ef7fb0', 's1', '2026-11-29 08:30:00', 1),
		('e2', 'a8f17a12-68ee-44cb-8059-989fe3ef7fb0', 's2', '2026-11-29 08:45:00', 1),
		('e3', 'a8f17a12-68ee-44cb-8059-989fe3ef7fb0', 's1', '2026-11-30 02:15:00', 1);`)
	if err != nil {
		t.Fatalf("INSERT INTO website_event failed: %v", err)
	}

	chartQuery := `select
      concat(extract(dow from (website_event.created_at at time zone 'Asia/Seoul')), ':', to_char((website_event.created_at at time zone 'Asia/Seoul'), 'HH24')) as time,
      count(distinct website_event.session_id) as value
    from website_event
    where website_event.website_id = 'a8f17a12-68ee-44cb-8059-989fe3ef7fb0'::uuid
      and website_event.created_at between '2026-11-29 06:00:00' and '2026-11-30 06:59:59.999'
      and website_event.event_type NOT IN (2, 5)
    group by time
    order by 1;`

	res, err := coord.ExecuteSQL(chartQuery)
	if err != nil {
		t.Fatalf("Statistics chart query failed: %v", err)
	}
	if len(res.Rows) == 0 {
		t.Fatalf("expected rows from chart query, got 0")
	}
	t.Logf("Chart query result: %+v", res.Rows)
}



