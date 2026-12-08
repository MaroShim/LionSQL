package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPlane_UUIDCastAndIndexSeek(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE "users" ("id" UUID PRIMARY KEY, "email" VARCHAR(255))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "users" ("id", "email") VALUES ('27c0a153-459d-4e9f-b110-346c53e6ec3a', 'user@example.com')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 1. Scalar ::uuid cast normalization (32-char hex without hyphens -> canonical 8-4-4-4-12)
	castRes, err := coord.ExecuteSQL(`SELECT '27c0a153459d4e9fb110346c53e6ec3a'::uuid AS u`)
	if err != nil {
		t.Fatalf("scalar ::uuid failed: %v", err)
	}
	if len(castRes.Rows) != 1 || castRes.Rows[0]["u"] != "27c0a153-459d-4e9f-b110-346c53e6ec3a" {
		t.Fatalf("expected canonical UUID, got %+v", castRes.Rows)
	}

	// 2. Primary key index lookup with 32-char hex ::uuid cast (Django/psycopg pattern)
	res, err := coord.ExecuteSQL(`SELECT "users"."id", "users"."email" FROM "users" WHERE "users"."id" = '27c0a153459d4e9fb110346c53e6ec3a'::uuid LIMIT 21`)
	if err != nil {
		t.Fatalf("UUID index lookup failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["email"] != "user@example.com" {
		t.Fatalf("expected 1 row for user@example.com, got %+v", res.Rows)
	}

	// 3. Secondary unique index lookup on VARCHAR column with ::uuid cast (Plane profiles.user_id)
	if _, err := coord.ExecuteSQL(`CREATE TABLE "profiles" ("id" VARCHAR(64) PRIMARY KEY, "user_id" VARCHAR(64))`); err != nil {
		t.Fatalf("CREATE TABLE profiles failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE UNIQUE INDEX "uq_profiles_user_id" ON "profiles" ("user_id")`); err != nil {
		t.Fatalf("CREATE UNIQUE INDEX failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "profiles" ("id", "user_id") VALUES ('p1', '27c0a153-459d-4e9f-b110-346c53e6ec3a')`); err != nil {
		t.Fatalf("INSERT profiles failed: %v", err)
	}
	profRes, err := coord.ExecuteSQL(`SELECT "user_id" FROM "profiles" WHERE "user_id" = '27c0a153459d4e9fb110346c53e6ec3a'::uuid`)
	if err != nil {
		t.Fatalf("profiles ::uuid lookup failed: %v", err)
	}
	if len(profRes.Rows) != 1 || profRes.Rows[0]["user_id"] != "27c0a153-459d-4e9f-b110-346c53e6ec3a" {
		t.Fatalf("expected 1 profile row, got %+v", profRes.Rows)
	}
}

func TestCI_SumInt64OverflowThenCancelParity(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_sum (id INT PRIMARY KEY, c1 BIGINT)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	inserts := []string{
		`INSERT INTO t_sum VALUES (1, -9223372036854775807)`,
		`INSERT INTO t_sum VALUES (2, 9223372036854775806)`,
		`INSERT INTO t_sum VALUES (4, -9223372036854775807)`,
		`INSERT INTO t_sum VALUES (5, 9223372036854775807)`,
		`INSERT INTO t_sum VALUES (7, 9223372036854775807)`,
		`INSERT INTO t_sum VALUES (9, -1)`,
		`INSERT INTO t_sum VALUES (10, -9223372036854775808)`,
	}
	for _, sql := range inserts {
		if _, err := coord.ExecuteSQL(sql); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
	}

	resA, errA := coord.ExecuteSQL(`SELECT t1.id, SUM(t1.c1) OVER (ORDER BY t1.id ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS running_total FROM t_sum t1 WHERE t1.c1 IS NOT NULL ORDER BY t1.id ASC`)
	resB, errB := coord.ExecuteSQL(`SELECT t1.id, (SELECT COALESCE(SUM(t2.c1), 0) FROM t_sum t2 WHERE t2.id <= t1.id AND t2.c1 IS NOT NULL) AS running_total FROM t_sum t1 WHERE t1.c1 IS NOT NULL ORDER BY t1.id ASC`)
	if errA != nil || errB != nil {
		t.Fatalf("unexpected error: errA=%v errB=%v", errA, errB)
	}
	if len(resA.Rows) != len(resB.Rows) || len(resA.Rows) != 7 {
		t.Fatalf("row count mismatch: A=%d B=%d", len(resA.Rows), len(resB.Rows))
	}
	for i := range resA.Rows {
		if resA.Rows[i]["running_total"] != resB.Rows[i]["running_total"] {
			t.Fatalf("row[%d] mismatch: A=%v vs B=%v", i, resA.Rows[i]["running_total"], resB.Rows[i]["running_total"])
		}
	}
}

func TestPlane_InsertReturningUUIDFKAndSubquery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	ddls := []string{
		`CREATE TABLE "projects" ("id" UUID PRIMARY KEY, "name" VARCHAR(64))`,
		`CREATE TABLE "project_identifiers" ("id" INT IDENTITY(1,1) PRIMARY KEY, "project_id" UUID NOT NULL REFERENCES "projects"("id"), "name" VARCHAR(32))`,
		`CREATE TABLE "widgets" ("id" UUID PRIMARY KEY, "key" VARCHAR(64))`,
		`CREATE TABLE "dashboard_widgets" ("id" UUID PRIMARY KEY, "widget_id" UUID NOT NULL)`,
	}
	for _, ddl := range ddls {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Fatalf("DDL failed (%s): %v", ddl, err)
		}
	}

	if _, err := coord.ExecuteSQL(`INSERT INTO "projects" ("id", "name") VALUES ('dbe6a8e114544174ae9ffbc902dd9de4'::uuid, 'maro')`); err != nil {
		t.Fatalf("INSERT projects failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "project_identifiers" ("project_id", "name") VALUES ('dbe6a8e114544174ae9ffbc902dd9de4'::uuid, 'MARO') RETURNING "project_identifiers"."id"`); err != nil {
		t.Fatalf("INSERT project_identifiers RETURNING failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "widgets" ("id", "key") VALUES ('11111111-2222-3333-4444-555555555555', 'overview_stats')`); err != nil {
		t.Fatalf("INSERT widgets failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "dashboard_widgets" ("id", "widget_id") VALUES ('aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee'::uuid, (SELECT U0."id" FROM "widgets" U0 WHERE U0."key" = 'overview_stats'))`); err != nil {
		t.Fatalf("INSERT dashboard_widgets with scalar subquery failed: %v", err)
	}
}

func TestPlane_SelectDistinctAliasedOrderBy(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE "issues" ("id" VARCHAR(64) PRIMARY KEY, "created_at" VARCHAR(64), "name" VARCHAR(64))`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "issues" VALUES ('i1', '2026-12-08T09:00:00Z', 'first issue')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT COUNT(*) AS cnt FROM (SELECT DISTINCT "issues"."created_at" AS "col1", "issues"."id" AS "col6" FROM "issues" ORDER BY "issues"."created_at" DESC NULLS LAST LIMIT 101) subquery`)
	if err != nil {
		t.Fatalf("SELECT DISTINCT aliased ORDER BY failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["cnt"] != int64(1) {
		t.Fatalf("expected cnt=1, got %+v", res.Rows)
	}
}

func TestPlane_IssueListCompositeDistinctGroupByQuery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	ddls := []string{
		`CREATE TABLE "workspaces" ("id" UUID PRIMARY KEY, "slug" VARCHAR(64))`,
		`CREATE TABLE "projects" ("id" UUID PRIMARY KEY, "archived_at" TIMESTAMPTZ)`,
		`CREATE TABLE "states" ("id" UUID PRIMARY KEY, "is_triage" BOOLEAN)`,
		`CREATE TABLE "modules" ("id" UUID PRIMARY KEY, "archived_at" TIMESTAMPTZ)`,
		`CREATE TABLE "issues" ("created_at" TIMESTAMPTZ, "id" UUID PRIMARY KEY, "project_id" UUID, "workspace_id" UUID, "parent_id" UUID, "state_id" UUID, "name" VARCHAR(128), "deleted_at" TIMESTAMPTZ, "archived_at" TIMESTAMPTZ, "is_draft" BOOLEAN)`,
		`CREATE TABLE "inbox_issues" ("id" UUID PRIMARY KEY, "issue_id" UUID, "status" INT)`,
		`CREATE TABLE "cycle_issues" ("id" UUID PRIMARY KEY, "issue_id" UUID, "cycle_id" UUID)`,
		`CREATE TABLE "issue_assignees" ("id" UUID PRIMARY KEY, "issue_id" UUID, "assignee_id" UUID)`,
		`CREATE TABLE "issue_labels" ("id" UUID PRIMARY KEY, "issue_id" UUID, "label_id" UUID)`,
		`CREATE TABLE "module_issues" ("id" UUID PRIMARY KEY, "issue_id" UUID, "module_id" UUID)`,
		`CREATE TABLE "issue_links" ("id" UUID PRIMARY KEY, "issue_id" UUID, "deleted_at" TIMESTAMPTZ)`,
		`CREATE TABLE "issue_attachments" ("id" UUID PRIMARY KEY, "issue_id" UUID, "deleted_at" TIMESTAMPTZ)`,
	}
	for _, ddl := range ddls {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Fatalf("DDL failed (%s): %v", ddl, err)
		}
	}

	inserts := []string{
		`INSERT INTO "workspaces" VALUES ('8597e781-4bae-41dc-8f5b-488195aef9fd', 'maro')`,
		`INSERT INTO "projects" VALUES ('8156b7d0-71c1-48c8-935d-2d7fb390e5bb', NULL)`,
		`INSERT INTO "states" VALUES ('11111111-1111-1111-1111-111111111111', false)`,
		`INSERT INTO "issues" VALUES ('2026-12-08T09:43:00Z', '22222222-2222-2222-2222-222222222222', '8156b7d0-71c1-48c8-935d-2d7fb390e5bb', '8597e781-4bae-41dc-8f5b-488195aef9fd', NULL, '11111111-1111-1111-1111-111111111111', 'first issue', NULL, NULL, false)`,
		`INSERT INTO "issue_assignees" VALUES ('33333333-3333-3333-3333-333333333333', '22222222-2222-2222-2222-222222222222', '27c0a153-459d-4e9f-b110-346c53e6ec3a')`,
	}
	for _, dml := range inserts {
		if _, err := coord.ExecuteSQL(dml); err != nil {
			t.Fatalf("INSERT failed (%s): %v", dml, err)
		}
	}

	query := `SELECT COUNT(*) AS cnt FROM (
		SELECT DISTINCT
			"issues"."created_at" AS "col1",
			"issues"."id" AS "col2",
			"issues"."name" AS "col3",
			"cycle_issues"."cycle_id" AS "cycle_id",
			(SELECT Count(U0."id") AS "count" FROM "issue_links" U0 WHERE (U0."deleted_at" IS NULL AND U0."issue_id" = ("issues"."id"))) AS "link_count",
			(SELECT Count(U0."id") AS "count" FROM "issue_attachments" U0 WHERE (U0."deleted_at" IS NULL AND U0."issue_id" = ("issues"."id"))) AS "attachment_count",
			(SELECT Count(U0."id") AS "count" FROM "issues" U0 LEFT OUTER JOIN "inbox_issues" U1 ON (U0."id" = U1."issue_id") INNER JOIN "states" U2 ON (U0."state_id" = U2."id") INNER JOIN "projects" U3 ON (U0."project_id" = U3."id") WHERE ((U1."status" = 1 OR U1."status" = -1 OR U1."status" = 2 OR U1."id" IS NULL) AND U0."deleted_at" IS NULL AND NOT U2."is_triage" AND NOT (U0."archived_at" IS NOT NULL) AND NOT (U3."archived_at" IS NOT NULL) AND NOT (U0."is_draft") AND U0."parent_id" = ("issues"."id"))) AS "sub_issues_count",
			COALESCE(ARRAY_AGG(DISTINCT "issue_assignees"."assignee_id") FILTER (WHERE NOT ("issue_assignees"."assignee_id" IS NULL)), '{}'::uuid[]) AS "assignee_ids",
			COALESCE(ARRAY_AGG(DISTINCT "issue_labels"."label_id") FILTER (WHERE NOT ("issue_labels"."label_id" IS NULL)), '{}'::uuid[]) AS "label_ids",
			COALESCE(ARRAY_AGG(DISTINCT "module_issues"."module_id") FILTER (WHERE (NOT ("module_issues"."module_id" IS NULL) AND "modules"."archived_at" IS NULL)), '{}'::uuid[]) AS "module_ids"
		FROM "issues"
		LEFT OUTER JOIN "inbox_issues" ON ("issues"."id" = "inbox_issues"."issue_id")
		INNER JOIN "states" ON ("issues"."state_id" = "states"."id")
		INNER JOIN "projects" ON ("issues"."project_id" = "projects"."id")
		INNER JOIN "workspaces" ON ("issues"."workspace_id" = "workspaces"."id")
		LEFT OUTER JOIN "cycle_issues" ON ("issues"."id" = "cycle_issues"."issue_id")
		LEFT OUTER JOIN "issue_assignees" ON ("issues"."id" = "issue_assignees"."issue_id")
		LEFT OUTER JOIN "issue_labels" ON ("issues"."id" = "issue_labels"."issue_id")
		LEFT OUTER JOIN "module_issues" ON ("issues"."id" = "module_issues"."issue_id")
		LEFT OUTER JOIN "modules" ON ("module_issues"."module_id" = "modules"."id")
		WHERE (("inbox_issues"."status" = 1 OR "inbox_issues"."status" = -1 OR "inbox_issues"."status" = 2 OR "inbox_issues"."id" IS NULL)
			AND "issues"."deleted_at" IS NULL
			AND NOT "states"."is_triage"
			AND NOT ("issues"."archived_at" IS NOT NULL)
			AND NOT ("projects"."archived_at" IS NOT NULL)
			AND NOT ("issues"."is_draft")
			AND "issues"."project_id" = '8156b7d071c148c8935d2d7fb390e5bb'::uuid
			AND "workspaces"."slug" = 'maro')
		GROUP BY 2, 4
		ORDER BY "issues"."created_at" DESC NULLS LAST
		LIMIT 101
	) subquery`
	res, err := coord.ExecuteSQL(query)
	if err != nil {
		t.Fatalf("Plane issue list composite query failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["cnt"] != int64(1) {
		t.Fatalf("expected cnt=1, got %+v", res.Rows)
	}
}
