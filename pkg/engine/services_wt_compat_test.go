//go:build cgo && wiredtiger

package engine_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/wiredtiger"
)

func startTestWTCoordinator(t *testing.T) (*engine.Coordinator, *wiredtiger.Engine, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "wt_engine_compat_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}

	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		os.RemoveAll(dir)
		t.Fatalf("wiredtiger.Open failed: %v", err)
	}

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())

	cleanup := func() {
		coord.Close()
		eng.Close()
		os.RemoveAll(dir)
	}

	return coord, eng, cleanup
}

func TestWT_Engine_WikiJS_Knex(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	// 1. Drizzle / Knex Migration tracking table
	_, err := coord.ExecuteSQL(`
		CREATE TABLE "knex_migrations" (
			"id" INT IDENTITY(1,1) PRIMARY KEY,
			"name" VARCHAR(255) NOT NULL,
			"batch" INT NOT NULL,
			"migration_time" DATETIME
		);
	`)
	if err != nil {
		t.Fatalf("CREATE TABLE knex_migrations failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`
		CREATE TABLE "knex_migrations_lock" (
			"index" INT PRIMARY KEY,
			"is_locked" INT NOT NULL
		);
	`)
	if err != nil {
		t.Fatalf("CREATE TABLE knex_migrations_lock failed: %v", err)
	}

	// 2. Core Wiki.js Tables
	_, err = coord.ExecuteSQL(`
		CREATE TABLE "wiki_users" (
			"id" INT IDENTITY(1,1) PRIMARY KEY,
			"email" VARCHAR(255) NOT NULL,
			"name" VARCHAR(255) NOT NULL,
			"providerKey" VARCHAR(50) DEFAULT 'local',
			"isActive" INT DEFAULT 1
		);
	`)
	if err != nil {
		t.Fatalf("CREATE TABLE wiki_users failed: %v", err)
	}

	// 3. Insert and verify
	_, err = coord.ExecuteSQL(`INSERT INTO "knex_migrations_lock" ("index", "is_locked") VALUES (1, 0);`)
	if err != nil {
		t.Fatalf("INSERT knex_migrations_lock failed: %v", err)
	}
	_, err = coord.ExecuteSQL(`INSERT INTO "wiki_users" ("email", "name") VALUES ('admin@wiki.js', 'Administrator');`)
	if err != nil {
		t.Fatalf("INSERT wiki_users failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT name, email, providerKey FROM "wiki_users" WHERE "email" = 'admin@wiki.js';`)
	if err != nil {
		t.Fatalf("SELECT wiki_users failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["name"] != "Administrator" {
		t.Fatalf("unexpected Wiki.js query result: %+v", res.Rows)
	}
	t.Logf("WikiJS on WiredTiger Coordinator PASSED successfully!")
}

func TestWT_Engine_Casdoor_CompositePK(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	ddl := `CREATE TABLE [provider] (
		[owner] VARCHAR(100) NOT NULL,
		[name] VARCHAR(100) NOT NULL,
		[category] VARCHAR(100) NULL,
		[addresses] VARBINARY(50) NULL,
		PRIMARY KEY (owner, name)
	);`
	if _, err := coord.ExecuteSQL(ddl); err != nil {
		t.Fatalf("CREATE TABLE with composite PK failed: %v", err)
	}

	ins1 := `INSERT INTO [provider] ([owner], [name], [category], [addresses]) VALUES ('admin', 'provider_captcha_default', 'Captcha', 0x6e756c6c);`
	if _, err := coord.ExecuteSQL(ins1); err != nil {
		t.Fatalf("ins1 failed: %v", err)
	}

	ins2 := `INSERT INTO [provider] ([owner], [name], [category], [addresses]) VALUES ('admin', 'provider_oauth_github', 'OAuth', 0x61626364);`
	if _, err := coord.ExecuteSQL(ins2); err != nil {
		t.Fatalf("ins2 failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT [owner], [name], [category] FROM [provider] WHERE [owner] = 'admin' AND [name] = 'provider_oauth_github';`)
	if err != nil {
		t.Fatalf("SELECT provider failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["category"] != "OAuth" {
		t.Fatalf("unexpected Casdoor query result: %+v", res.Rows)
	}
	t.Logf("Casdoor on WiredTiger Coordinator PASSED successfully!")
}

func TestWT_Engine_GoCD_Liquibase(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	_, err := coord.ExecuteSQL(`
		CREATE TABLE DATABASECHANGELOGLOCK (
			ID INT NOT NULL PRIMARY KEY,
			LOCKED BOOLEAN NOT NULL,
			LOCKGRANTED TIMESTAMP NULL,
			LOCKEDBY VARCHAR(255) NULL
		);
		CREATE TABLE PIPELINES (
			ID BIGINT IDENTITY(1,1) PRIMARY KEY,
			NAME VARCHAR(255) NOT NULL,
			COUNTER INT NOT NULL
		);
	`)
	if err != nil {
		t.Fatalf("CREATE GoCD tables failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`INSERT INTO DATABASECHANGELOGLOCK (ID, LOCKED) VALUES (1, false);`)
	if err != nil {
		t.Fatalf("INSERT lock failed: %v", err)
	}
	_, err = coord.ExecuteSQL(`INSERT INTO PIPELINES (NAME, COUNTER) VALUES ('my-pipeline', 1);`)
	if err != nil {
		t.Fatalf("INSERT pipeline failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT NAME, COUNTER FROM PIPELINES WHERE NAME = 'my-pipeline';`)
	if err != nil {
		t.Fatalf("SELECT pipeline failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["COUNTER"] != int64(1) {
		t.Fatalf("unexpected GoCD query result: %+v", res.Rows)
	}
	t.Logf("GoCD on WiredTiger Coordinator PASSED successfully!")
}

func TestWT_Engine_Vaultwarden_Diesel(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	_, err := coord.ExecuteSQL(`
		CREATE TABLE users (
			uuid VARCHAR(36) PRIMARY KEY,
			email VARCHAR(255) NOT NULL,
			password_hash VARCHAR(255) NOT NULL,
			security_stamp VARCHAR(255) NOT NULL
		);
		CREATE TABLE ciphers (
			uuid VARCHAR(36) PRIMARY KEY,
			user_uuid VARCHAR(36) NOT NULL,
			type INT NOT NULL,
			name VARCHAR(255) NOT NULL
		);
	`)
	if err != nil {
		t.Fatalf("CREATE Vaultwarden tables failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`INSERT INTO users VALUES ('u-1', 'admin@vault.org', 'pwd', 'stamp');`)
	if err != nil {
		t.Fatalf("INSERT user failed: %v", err)
	}
	_, err = coord.ExecuteSQL(`INSERT INTO ciphers VALUES ('c-1', 'u-1', 1, 'Server Login');`)
	if err != nil {
		t.Fatalf("INSERT cipher failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT c.name, u.email FROM ciphers c JOIN users u ON c.user_uuid = u.uuid WHERE c.uuid = 'c-1';`)
	if err != nil {
		t.Fatalf("SELECT cipher failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["name"] != "Server Login" || res.Rows[0]["email"] != "admin@vault.org" {
		t.Fatalf("unexpected Vaultwarden query result: %+v", res.Rows)
	}
	t.Logf("Vaultwarden on WiredTiger Coordinator PASSED successfully!")
}

func TestWT_Engine_Umami_Prisma(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	_, err := coord.ExecuteSQL(`
		CREATE TABLE website (
			website_id VARCHAR(36) PRIMARY KEY,
			name VARCHAR(100) NOT NULL,
			domain VARCHAR(500) NOT NULL
		);
		CREATE TABLE website_event (
			event_id VARCHAR(36) PRIMARY KEY,
			website_id VARCHAR(36) NOT NULL,
			url_path VARCHAR(500) NOT NULL
		);
	`)
	if err != nil {
		t.Fatalf("CREATE Umami tables failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`INSERT INTO website VALUES ('w-1', 'Analytics', 'example.org');`)
	if err != nil {
		t.Fatalf("INSERT website failed: %v", err)
	}
	_, err = coord.ExecuteSQL(`INSERT INTO website_event VALUES ('e-1', 'w-1', '/docs'), ('e-2', 'w-1', '/about');`)
	if err != nil {
		t.Fatalf("INSERT events failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT COUNT(*) AS total FROM website_event WHERE website_id = 'w-1';`)
	if err != nil {
		t.Fatalf("SELECT count failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["total"] != int64(2) {
		t.Fatalf("unexpected Umami count result: %+v", res.Rows)
	}
	t.Logf("Umami on WiredTiger Coordinator PASSED successfully!")
}

func TestWT_Engine_WoodpeckerAndVikunja_XORM(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	// Woodpecker repos & Vikunja tasks
	_, err := coord.ExecuteSQL(`
		CREATE TABLE wp_repos (
			id BIGINT IDENTITY(1,1) PRIMARY KEY,
			owner VARCHAR(255) NOT NULL,
			name VARCHAR(255) NOT NULL,
			is_active BOOLEAN DEFAULT true
		);
		CREATE TABLE tasks (
			id BIGINT IDENTITY(1,1) PRIMARY KEY,
			title VARCHAR(255) NOT NULL,
			done BOOLEAN DEFAULT false
		);
	`)
	if err != nil {
		t.Fatalf("CREATE WP/Vikunja tables failed: %v", err)
	}

	_, err = coord.ExecuteSQL(`INSERT INTO wp_repos (owner, name) VALUES ('lionsql', 'engine');`)
	if err != nil {
		t.Fatalf("INSERT repo failed: %v", err)
	}
	_, err = coord.ExecuteSQL(`INSERT INTO tasks (title, done) VALUES ('Verify WiredTiger Compatibility', true);`)
	if err != nil {
		t.Fatalf("INSERT task failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT title, done FROM tasks WHERE id = 1;`)
	if err != nil {
		t.Fatalf("SELECT task failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["title"] != "Verify WiredTiger Compatibility" {
		t.Fatalf("unexpected Vikunja task result: %+v", res.Rows)
	}
	t.Logf("Woodpecker & Vikunja on WiredTiger Coordinator PASSED successfully!")
}

func TestMetabasePermissionsInsertSelect_WT(t *testing.T) {
	coord, eng, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	stmts := []string{
		`BEGIN`,
		`CREATE TABLE public.permissions_group (id integer NOT NULL, name character varying(255) NOT NULL)`,
		`ALTER TABLE public.permissions_group ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (SEQUENCE NAME public.permissions_group_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1)`,
		`ALTER TABLE ONLY public.permissions_group ADD CONSTRAINT permissions_group_pkey PRIMARY KEY (id)`,
		`CREATE TABLE public.permissions (id integer NOT NULL, object character varying(254) NOT NULL, group_id integer NOT NULL)`,
		`--
-- Name: permissions_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.permissions ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.permissions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
)`,
		`ALTER TABLE ONLY public.permissions ADD CONSTRAINT permissions_group_id_object_key UNIQUE (group_id, object)`,
		`ALTER TABLE ONLY public.permissions ADD CONSTRAINT permissions_pkey PRIMARY KEY (id)`,
		`INSERT INTO public.permissions_group (name) VALUES ('All Users'), ('Administrators')`,
		`-- v43.00-006;
INSERT INTO public.permissions (group_id, object) SELECT
  admin_group.id AS group_id,
  '/' AS object
FROM (
  SELECT id
  FROM public.permissions_group
  WHERE name = 'Administrators'
) admin_group`,
		`COMMIT`,
	}
	for i, s := range stmts {
		if _, err := coord.ExecuteSessionSQL("pg-5", s); err != nil {
			if tbl, gerr := eng.GetTable("permissions_group"); gerr == nil && tbl != nil {
				t.Logf("permissions_group cols: %+v", tbl.Columns)
			}
			t.Fatalf("stmt %d failed: %v\nSQL: %s", i, err, s)
		}
		if tbl, gerr := eng.GetTable("permissions_group"); gerr == nil && tbl != nil {
			t.Logf("after stmt %d permissions_group.id identity=%v", i, tbl.Columns[0].Identity)
		}
	}
}

func TestWT_Engine_Redmine_ActiveRecord(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	sess := "wt_redmine_pg"
	cs, _ := coord.GetOrCreateSession(sess)
	cs.Dialect = engine.DialectPostgres

	stmts := []string{
		`CREATE TABLE "projects" ("id" SERIAL PRIMARY KEY, "name" VARCHAR(255) NOT NULL, "identifier" VARCHAR(100) NOT NULL)`,
		`CREATE UNIQUE INDEX "index_projects_on_identifier" ON "projects" ("identifier")`,
		`CREATE TABLE "issues" ("id" SERIAL PRIMARY KEY, "project_id" INT NOT NULL REFERENCES "projects"("id"), "subject" VARCHAR(255) NOT NULL, "status_id" INT NOT NULL DEFAULT 1)`,
		`CREATE INDEX "index_issues_on_project_id" ON "issues" ("project_id")`,
	}
	for _, s := range stmts {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("Redmine DDL failed: %v\nSQL: %s", err, s)
		}
	}

	insProj, err := coord.ExecuteSessionSQL(sess, `INSERT INTO "projects" ("name", "identifier") VALUES ('LionSQL Core', 'lionsql-core') RETURNING "id"`)
	if err != nil || len(insProj.Rows) != 1 {
		t.Fatalf("Redmine INSERT RETURNING project failed: %v (%+v)", err, insProj)
	}
	if _, err := coord.ExecuteSessionSQL(sess, fmt.Sprintf(`INSERT INTO "issues" ("project_id", "subject", "status_id") VALUES (%v, 'WiredTiger ActiveRecord check', 2)`, insProj.Rows[0]["id"])); err != nil {
		t.Fatalf("Redmine INSERT issue failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT i."subject", p."identifier" FROM "issues" i INNER JOIN "projects" p ON p."id" = i."project_id" WHERE i."status_id" = 2 ORDER BY i."id" DESC LIMIT 10`)
	if err != nil || len(res.Rows) != 1 || res.Rows[0]["identifier"] != "lionsql-core" {
		t.Fatalf("Redmine JOIN SELECT failed: %v (%+v)", err, res)
	}
}

func TestWT_Engine_Outline_Sequelize(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	sess := "wt_outline_pg"
	cs, _ := coord.GetOrCreateSession(sess)
	cs.Dialect = engine.DialectPostgres

	stmts := []string{
		`CREATE TABLE "teams" ("id" UUID PRIMARY KEY, "name" VARCHAR(128) NOT NULL, "preferences" JSONB)`,
		`CREATE TABLE "documents" ("id" UUID PRIMARY KEY, "teamId" UUID NOT NULL, "title" VARCHAR(255) NOT NULL, "text" TEXT, "searchVector" tsvector)`,
		`CREATE OR REPLACE FUNCTION documents_wt_fts_trg() RETURNS trigger AS $$
		BEGIN
			new."searchVector" := setweight(to_tsvector('english', coalesce(new.title, '')), 'A') || setweight(to_tsvector('english', coalesce(new.text, '')), 'D');
			return new;
		END
		$$ LANGUAGE plpgsql;`,
		`CREATE OR REPLACE TRIGGER documents_wt_fts_update BEFORE INSERT OR UPDATE OF title, text ON "documents" FOR EACH ROW EXECUTE PROCEDURE documents_wt_fts_trg();`,
		`INSERT INTO "teams" ("id", "name", "preferences") VALUES ('11111111-1111-1111-1111-111111111111', 'Core', '{"theme":{"mode":"dark"}}')`,
		`INSERT INTO "documents" ("id", "teamId", "title", "text") VALUES ('22222222-2222-2222-2222-222222222222', '11111111-1111-1111-1111-111111111111', 'Architecture', 'WiredTiger lock-free B-Tree engine')`,
	}
	for _, s := range stmts {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("Outline stmt failed: %v\nSQL: %s", err, s)
		}
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT d."title", t."preferences" #>> '{theme,mode}' AS mode FROM "documents" d INNER JOIN "teams" t ON t."id" = d."teamId" WHERE d."searchVector" @@ to_tsquery('english', 'wiredtiger:*') FOR NO KEY UPDATE`)
	if err != nil || len(res.Rows) != 1 || res.Rows[0]["mode"] != "dark" {
		t.Fatalf("Outline FTS/JSONB query failed: %v (%+v)", err, res)
	}
}

func TestWT_Engine_Plane_Django(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	sess := "wt_plane_pg"
	cs, _ := coord.GetOrCreateSession(sess)
	cs.Dialect = engine.DialectPostgres

	stmts := []string{
		`CREATE TABLE "workspaces" ("id" UUID PRIMARY KEY, "slug" VARCHAR(64) NOT NULL)`,
		`CREATE TABLE "plane_issues" ("id" UUID PRIMARY KEY, "workspace_id" UUID NOT NULL REFERENCES "workspaces"("id"), "name" VARCHAR(255) NOT NULL, "priority" VARCHAR(32) NOT NULL)`,
		`CREATE INDEX "idx_plane_issues_ws" ON "plane_issues" ("workspace_id")`,
		`INSERT INTO "workspaces" ("id", "slug") VALUES ('aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa', 'eng')`,
		`INSERT INTO "plane_issues" ("id", "workspace_id", "name", "priority") VALUES ('bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb', 'aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa', 'WT Django check', 'high')`,
	}
	for _, s := range stmts {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("Plane stmt failed: %v\nSQL: %s", err, s)
		}
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT DISTINCT "priority", COUNT(*) AS cnt FROM "plane_issues" WHERE "workspace_id" = 'aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa'::uuid GROUP BY "priority" ORDER BY "priority" ASC`)
	if err != nil || len(res.Rows) != 1 || fmt.Sprintf("%v", res.Rows[0]["cnt"]) != "1" {
		t.Fatalf("Plane UUID cast/GROUP BY query failed: %v (%+v)", err, res)
	}
}

func TestWT_Engine_Docmost_Kysely(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	sess := "wt_docmost_pg"
	cs, _ := coord.GetOrCreateSession(sess)
	cs.Dialect = engine.DialectPostgres

	stmts := []string{
		`CREATE TABLE "spaces" ("id" UUID PRIMARY KEY DEFAULT gen_uuid_v7(), "name" VARCHAR(128) NOT NULL)`,
		`CREATE TABLE "pages" ("id" UUID PRIMARY KEY DEFAULT gen_uuid_v7(), "spaceId" UUID NOT NULL, "slugId" VARCHAR(32) NOT NULL, "title" VARCHAR(255) NOT NULL, "deletedAt" TIMESTAMP)`,
		`CREATE UNIQUE INDEX "uq_pages_slug_active" ON "pages" ("slugId") WHERE "deletedAt" IS NULL`,
		`INSERT INTO "spaces" ("name") VALUES ('Engineering')`,
	}
	for _, s := range stmts {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("Docmost stmt failed: %v\nSQL: %s", err, s)
		}
	}
	spRes, err := coord.ExecuteSessionSQL(sess, `SELECT "id" FROM "spaces" LIMIT 1`)
	if err != nil || len(spRes.Rows) != 1 {
		t.Fatalf("Docmost select space failed: %v", err)
	}
	spaceID := fmt.Sprintf("%v", spRes.Rows[0]["id"])
	if _, err := coord.ExecuteSessionSQL(sess, fmt.Sprintf(`INSERT INTO "pages" ("spaceId", "slugId", "title", "deletedAt") VALUES ('%s', 's1', 'Old', '2025-01-01 00:00:00')`, spaceID)); err != nil {
		t.Fatalf("Docmost soft-deleted insert failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sess, fmt.Sprintf(`INSERT INTO "pages" ("spaceId", "slugId", "title", "deletedAt") VALUES ('%s', 's1', 'Active', NULL)`, spaceID)); err != nil {
		t.Fatalf("Docmost active insert with partial unique index failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sess, fmt.Sprintf(`INSERT INTO "pages" ("spaceId", "slugId", "title", "deletedAt") VALUES ('%s', 's1', 'DupActive', NULL)`, spaceID)); err == nil {
		t.Fatalf("Docmost duplicate active partial unique index should fail")
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT p."title", to_json(s) AS space FROM "pages" p LEFT JOIN "spaces" s ON s."id" = p."spaceId" WHERE p."deletedAt" IS NULL`)
	if err != nil || len(res.Rows) != 1 || !strings.Contains(fmt.Sprintf("%v", res.Rows[0]["space"]), "Engineering") {
		t.Fatalf("Docmost to_json LEFT JOIN failed: %v (%+v)", err, res)
	}
}

func TestWT_Engine_n8n_TypeORM(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()

	sess := "wt_n8n_pg"
	cs, _ := coord.GetOrCreateSession(sess)
	cs.Dialect = engine.DialectPostgres

	stmts := []string{
		`BEGIN`,
		`CREATE TABLE "n8n_user" ("id" UUID PRIMARY KEY DEFAULT gen_uuid_v7(), "email" VARCHAR(255) NOT NULL, "settings" JSONB)`,
		`ALTER TABLE "n8n_user" ADD COLUMN "role" VARCHAR(32) NOT NULL DEFAULT 'member'`,
		`INSERT INTO "n8n_user" AS "u" ("email", "settings") VALUES ('owner@n8n.local', '{"isOwner":false}')`,
		`UPDATE "n8n_user" SET "settings" = jsonb_set("settings", '{isOwner}', 'true'::jsonb, true) WHERE "email" = 'owner@n8n.local'`,
		`COMMIT`,
	}
	for _, s := range stmts {
		if _, err := coord.ExecuteSessionSQL(sess, s); err != nil {
			t.Fatalf("n8n stmt failed: %v\nSQL: %s", err, s)
		}
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT "role", json_build_object('email', "email", 'settings', "settings") AS profile FROM "n8n_user" WHERE "email" = 'owner@n8n.local'`)
	if err != nil || len(res.Rows) != 1 || res.Rows[0]["role"] != "member" || !strings.Contains(fmt.Sprintf("%v", res.Rows[0]["profile"]), "true") {
		t.Fatalf("n8n TypeORM query failed: %v (%+v)", err, res)
	}
}
