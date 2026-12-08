package engine

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestDocmost_CreateFunctionUnnamedParamAndUnaccent(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sql := `CREATE OR REPLACE FUNCTION f_unaccent(text) RETURNS text
    AS $$
      SELECT unaccent('unaccent', $1);
    $$ LANGUAGE sql IMMUTABLE PARALLEL SAFE STRICT;`
	if _, err := coord.ExecuteSQL(sql); err != nil {
		t.Fatalf("CREATE FUNCTION f_unaccent(text) failed: %v", err)
	}
	res, err := coord.ExecuteSQL(`SELECT unaccent('unaccent', 'hello') AS u`)
	if err != nil {
		t.Fatalf("unaccent failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["u"] != "hello" {
		t.Fatalf("expected u='hello', got %+v", res.Rows)
	}
}

func TestDocmost_GenUUIDv7DefaultAndInsert(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE "space_members" ("id" UUID DEFAULT gen_uuid_v7() PRIMARY KEY, "role" VARCHAR(32))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "space_members" ("role") VALUES ('writer')`); err != nil {
		t.Fatalf("first INSERT failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "space_members" ("role") VALUES ('admin')`); err != nil {
		t.Fatalf("second INSERT failed (duplicate gen_uuid_v7 default?): %v", err)
	}
	res, err := coord.ExecuteSQL(`SELECT "id", "role" FROM "space_members"`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 2 || res.Rows[0]["id"] == res.Rows[1]["id"] || res.Rows[0]["id"] == "gen_uuid_v7()" {
		t.Fatalf("expected 2 distinct generated UUIDv7 rows, got %+v", res.Rows)
	}

	// Verify RETURNING id from DEFAULT gen_uuid_v7() works seamlessly as FK reference (Docmost workspace -> groups)
	if _, err := coord.ExecuteSQL(`CREATE TABLE "workspaces" ("id" UUID DEFAULT gen_uuid_v7() PRIMARY KEY, "name" VARCHAR(64))`); err != nil {
		t.Fatalf("CREATE TABLE workspaces failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE "groups" ("id" UUID DEFAULT gen_uuid_v7() PRIMARY KEY, "name" VARCHAR(64), "workspace_id" UUID REFERENCES "workspaces"("id"))`); err != nil {
		t.Fatalf("CREATE TABLE groups failed: %v", err)
	}
	wsRes, err := coord.ExecuteSQL(`INSERT INTO "workspaces" ("name") VALUES ('maro') RETURNING "id"`)
	if err != nil || len(wsRes.Rows) != 1 {
		t.Fatalf("INSERT workspaces RETURNING failed: %v", err)
	}
	wsID := wsRes.Rows[0]["id"].(string)
	if _, err := coord.ExecuteSQL(`INSERT INTO "groups" ("name", "workspace_id") VALUES ('Everyone', '` + wsID + `') RETURNING *`); err != nil {
		t.Fatalf("INSERT groups with workspace_id FK failed: %v", err)
	}
}

func TestDocmost_PartialUniqueIndex(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE "spaces" ("id" UUID DEFAULT gen_uuid_v7() PRIMARY KEY, "name" VARCHAR(64), "creator_id" UUID, "is_personal" BOOLEAN DEFAULT false, "deleted_at" TIMESTAMP NULL)`); err != nil {
		t.Fatalf("CREATE TABLE spaces failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE UNIQUE INDEX "spaces_personal_creator_unique" ON "spaces" ("creator_id") WHERE ("is_personal" = true AND "deleted_at" IS NULL)`); err != nil {
		t.Fatalf("CREATE UNIQUE INDEX failed: %v", err)
	}

	creatorID := "01a25523-cd62-7098-843c-e9005705d204"
	// 1. Personal space succeeds
	if _, err := coord.ExecuteSQL(`INSERT INTO "spaces" ("name", "creator_id", "is_personal") VALUES ('Personal', '` + creatorID + `', true)`); err != nil {
		t.Fatalf("insert personal space failed: %v", err)
	}
	// 2. Second active personal space for same creator must fail
	if _, err := coord.ExecuteSQL(`INSERT INTO "spaces" ("name", "creator_id", "is_personal") VALUES ('Personal2', '` + creatorID + `', true)`); err == nil {
		t.Fatalf("expected duplicate personal space to violate partial unique index")
	}
	// 3. Non-personal space for same creator MUST succeed
	if _, err := coord.ExecuteSQL(`INSERT INTO "spaces" ("name", "creator_id", "is_personal") VALUES ('babo', '` + creatorID + `', false)`); err != nil {
		t.Fatalf("insert non-personal space failed: %v", err)
	}
	// 4. Another non-personal space for same creator MUST also succeed
	if _, err := coord.ExecuteSQL(`INSERT INTO "spaces" ("name", "creator_id", "is_personal") VALUES ('team2', '` + creatorID + `', false)`); err != nil {
		t.Fatalf("insert second non-personal space failed: %v", err)
	}
	// 5. Soft-deleting personal space removes it from partial index, allowing a new personal space
	if _, err := coord.ExecuteSQL(`UPDATE "spaces" SET "deleted_at" = '2026-12-08T10:00:00Z' WHERE "name" = 'Personal'`); err != nil {
		t.Fatalf("soft-delete personal space failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "spaces" ("name", "creator_id", "is_personal") VALUES ('PersonalNew', '` + creatorID + `', true)`); err != nil {
		t.Fatalf("insert new personal space after soft-delete failed: %v", err)
	}
}

func TestDocmost_ToJsonRowAliasAndFavoritesQuery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	ddls := []string{
		`CREATE TABLE "users" ("id" UUID PRIMARY KEY, "name" VARCHAR(64), "avatar_url" VARCHAR(255))`,
		`CREATE TABLE "spaces" ("id" UUID PRIMARY KEY, "name" VARCHAR(64), "slug" VARCHAR(64), "logo" VARCHAR(64), "archived_at" TIMESTAMP NULL, "deleted_at" TIMESTAMP NULL)`,
		`CREATE TABLE "space_members" ("id" UUID PRIMARY KEY, "space_id" UUID, "user_id" UUID, "group_id" UUID)`,
		`CREATE TABLE "group_users" ("id" UUID PRIMARY KEY, "group_id" UUID, "user_id" UUID)`,
		`CREATE TABLE "pages" ("id" UUID PRIMARY KEY, "slug_id" VARCHAR(32), "title" VARCHAR(255), "icon" VARCHAR(32), "is_base" BOOLEAN, "parent_page_id" UUID, "space_id" UUID, "deleted_at" TIMESTAMP NULL)`,
		`CREATE TABLE "templates" ("id" UUID PRIMARY KEY, "title" VARCHAR(255), "space_id" UUID, "deleted_at" TIMESTAMP NULL)`,
		`CREATE TABLE "favorites" ("id" UUID PRIMARY KEY, "type" VARCHAR(32), "user_id" UUID, "workspace_id" UUID, "space_id" UUID, "page_id" UUID, "template_id" UUID)`,
	}
	for _, ddl := range ddls {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Fatalf("DDL failed: %v", err)
		}
	}

	uID := "01a25523-cd62-7098-843c-e9005705d204"
	sID := "01a25523-cd64-739d-86ed-1647f9ac5cef"
	if _, err := coord.ExecuteSQL(`INSERT INTO "users" ("id", "name", "avatar_url") VALUES ('` + uID + `', 'maro', NULL)`); err != nil {
		t.Fatalf("insert user failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "spaces" ("id", "name", "slug") VALUES ('` + sID + `', 'General', 'general')`); err != nil {
		t.Fatalf("insert space failed: %v", err)
	}

	// 1. Direct to_json(obj) with 0 rows
	res0, err := coord.ExecuteSQL(`SELECT to_json(obj) FROM (SELECT users.id, users.name, users.avatar_url FROM users WHERE users.id = NULL) AS obj`)
	if err != nil {
		t.Fatalf("to_json(obj) 0-row failed: %v", err)
	}
	if len(res0.Rows) != 0 {
		t.Fatalf("expected 0 rows, got %+v", res0.Rows)
	}

	// 2. Direct to_json(obj) with 1 row
	res1, err := coord.ExecuteSQL(`SELECT to_json(obj) AS j FROM (SELECT users.id, users.name FROM users WHERE users.id = '` + uID + `') AS obj`)
	if err != nil {
		t.Fatalf("to_json(obj) 1-row failed: %v", err)
	}
	if len(res1.Rows) != 1 || res1.Rows[0]["j"] == nil || !strings.Contains(res1.Rows[0]["j"].(string), `"name":"maro"`) {
		t.Fatalf("expected 1 json row containing name=maro, got %+v", res1.Rows)
	}

	pID := "01a25523-cd64-739d-86ed-1647f9ac5aa1"
	fID := "01a25523-cd64-739d-86ed-1647f9ac5bb2"
	if _, err := coord.ExecuteSQL(`INSERT INTO "pages" ("id", "slug_id", "title", "icon", "is_base", "space_id") VALUES ('` + pID + `', 'abc', 'Home', 'doc', true, '` + sID + `')`); err != nil {
		t.Fatalf("insert page failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "favorites" ("id", "type", "user_id", "workspace_id", "space_id", "page_id") VALUES ('` + fID + `', 'page', '` + uID + `', '` + sID + `', '` + sID + `', '` + pID + `')`); err != nil {
		t.Fatalf("insert favorite failed: %v", err)
	}

	// 3a. Favorites query with 0 matching rows (tests validation + subquery resolution)
	favNoJoinSQL := `select "favorites".*, (select to_json(obj) from (select "spaces"."id", "spaces"."name", "spaces"."slug", "spaces"."logo", "spaces"."archived_at" from "spaces" where "spaces"."id" = "favorites"."space_id") as obj) as "space" from "favorites" where "favorites"."user_id" = '00000000-0000-0000-0000-000000000000' and "favorites"."workspace_id" = '` + sID + `' and (("favorites"."type" = 'space' and "favorites"."space_id" in (select "spaces"."id" from "spaces" where "spaces"."deleted_at" is null and "spaces"."id" in (select "spaces"."id" from "space_members" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "user_id" = '` + uID + `' and "spaces"."deleted_at" is null union select "spaces"."id" from "space_members" inner join "group_users" on "group_users"."group_id" = "space_members"."group_id" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "group_users"."user_id" = '` + uID + `' and "spaces"."deleted_at" is null))) or ("favorites"."type" = 'page' and exists (select 1 as "one" from "pages" where "pages"."id" = "favorites"."page_id" and "pages"."deleted_at" is null and "pages"."space_id" in (select "spaces"."id" from "spaces" where "spaces"."deleted_at" is null and "spaces"."id" in (select "spaces"."id" from "space_members" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "user_id" = '` + uID + `' and "spaces"."deleted_at" is null union select "spaces"."id" from "space_members" inner join "group_users" on "group_users"."group_id" = "space_members"."group_id" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "group_users"."user_id" = '` + uID + `' and "spaces"."deleted_at" is null)))) or ("favorites"."type" = 'template' and exists (select 1 as "one" from "templates" where "templates"."id" = "favorites"."template_id" and "templates"."deleted_at" is null and ("templates"."space_id" is null or "templates"."space_id" in (select "spaces"."id" from "spaces" where "spaces"."deleted_at" is null and "spaces"."id" in (select "spaces"."id" from "space_members" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "user_id" = '` + uID + `' and "spaces"."deleted_at" is null union select "spaces"."id" from "space_members" inner join "group_users" on "group_users"."group_id" = "space_members"."group_id" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "group_users"."user_id" = '` + uID + `' and "spaces"."deleted_at" is null)))))) order by "favorites"."id" desc limit 20`
	if _, err := coord.ExecuteSQL(favNoJoinSQL); err != nil {
		t.Fatalf("favNoJoinSQL failed: %v", err)
	}

	// 3b. Favorites query with nested to_json(obj) + INNER JOIN + nested UNION IN + EXISTS
	favSQL := `select "favorites".*, (select to_json(obj) from (select "pages"."id", "pages"."slug_id", "pages"."title", "pages"."icon", "pages"."is_base", "pages"."space_id" from "pages" where "pages"."id" = "favorites"."page_id" and "favorites"."type" = 'page') as obj) as "page", (select to_json(obj) from (select "spaces"."id", "spaces"."name", "spaces"."slug", "spaces"."logo", "spaces"."archived_at" from "spaces" inner join "pages" on "pages"."space_id" = "spaces"."id" where "pages"."id" = "favorites"."page_id") as obj) as "space" from "favorites" where "favorites"."user_id" = '` + uID + `' and "favorites"."workspace_id" = '` + sID + `' and (("favorites"."type" = 'space' and "favorites"."space_id" in (select "spaces"."id" from "spaces" where "spaces"."deleted_at" is null and "spaces"."id" in (select "spaces"."id" from "space_members" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "user_id" = '` + uID + `' and "spaces"."deleted_at" is null union select "spaces"."id" from "space_members" inner join "group_users" on "group_users"."group_id" = "space_members"."group_id" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "group_users"."user_id" = '` + uID + `' and "spaces"."deleted_at" is null))) or ("favorites"."type" = 'page' and exists (select 1 as "one" from "pages" where "pages"."id" = "favorites"."page_id" and "pages"."deleted_at" is null and "pages"."space_id" in (select "spaces"."id" from "spaces" where "spaces"."deleted_at" is null and "spaces"."id" in (select "spaces"."id" from "space_members" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "user_id" = '` + uID + `' and "spaces"."deleted_at" is null union select "spaces"."id" from "space_members" inner join "group_users" on "group_users"."group_id" = "space_members"."group_id" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "group_users"."user_id" = '` + uID + `' and "spaces"."deleted_at" is null)))) or ("favorites"."type" = 'template' and exists (select 1 as "one" from "templates" where "templates"."id" = "favorites"."template_id" and "templates"."deleted_at" is null and ("templates"."space_id" is null or "templates"."space_id" in (select "spaces"."id" from "spaces" where "spaces"."deleted_at" is null and "spaces"."id" in (select "spaces"."id" from "space_members" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "user_id" = '` + uID + `' and "spaces"."deleted_at" is null union select "spaces"."id" from "space_members" inner join "group_users" on "group_users"."group_id" = "space_members"."group_id" inner join "spaces" on "spaces"."id" = "space_members"."space_id" where "group_users"."user_id" = '` + uID + `' and "spaces"."deleted_at" is null)))))) order by "favorites"."id" desc limit 20`
	if _, err := coord.ExecuteSQL(favSQL); err != nil {
		t.Fatalf("favorites query failed: %v", err)
	}

	// 4. array_agg(... ORDER BY ... NULLS LAST) and [1] array subscripting
	resAgg0, err := coord.ExecuteSQL(`SELECT COALESCE(array_agg(title), '{}') AS c, (array_agg(title))[1] AS t0 FROM pages`)
	if err != nil {
		t.Fatalf("coalesce array_agg failed: %v", err)
	}
	t.Logf("resAgg0=%+v", resAgg0.Rows)
	resAgg1, err := coord.ExecuteSQL(`SELECT (array_agg(title ORDER BY title DESC NULLS LAST))[1] AS t1 FROM pages`)
	if err != nil {
		t.Fatalf("array_agg [1] failed: %v", err)
	}
	t.Logf("resAgg1=%+v", resAgg1.Rows)
	resAgg, err := coord.ExecuteSQL(`SELECT bool_and(id IS NOT NULL) AS "canAccess", (array_agg(title ORDER BY title DESC NULLS LAST))[1] = 'Home' AS "canEdit" FROM pages`)
	if err != nil {
		t.Fatalf("array_agg ORDER BY NULLS LAST with [1] failed: %v", err)
	}
	if len(resAgg.Rows) != 1 || resAgg.Rows[0]["canAccess"] != true || resAgg.Rows[0]["canEdit"] != true {
		t.Fatalf("expected canAccess=true, canEdit=true, got %+v", resAgg.Rows)
	}

	// 5. WITH RECURSIVE ancestors + bool_and + (array_agg(...))[1] = 'writer'
	if _, err := coord.ExecuteSQL(`CREATE TABLE "page_access" ("id" UUID PRIMARY KEY, "page_id" UUID)`); err != nil {
		t.Fatalf("CREATE TABLE page_access failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE "page_permissions" ("id" UUID PRIMARY KEY, "page_access_id" UUID, "user_id" UUID, "group_id" UUID, "role" VARCHAR(32))`); err != nil {
		t.Fatalf("CREATE TABLE page_permissions failed: %v", err)
	}
	ancSQL := `WITH RECURSIVE ancestors AS (
            SELECT id AS ancestor_id, parent_page_id, 0 AS depth
            FROM pages
            WHERE id = '` + pID + `'::uuid
            UNION ALL
            SELECT p.id, p.parent_page_id, a.depth + 1
            FROM pages p
            JOIN ancestors a ON a.parent_page_id = p.id
          )
          SELECT
            bool_and(pp.id IS NOT NULL) AS "canAccess",
            -- nearest restricted ancestor's highest role wins (DESC: 'writer' > 'reader', NULLS LAST: no-permission after real roles)
            (array_agg(pp.role ORDER BY a.depth ASC, pp.role DESC NULLS LAST))[1] = 'writer' AS "canEdit"
          FROM ancestors a
          JOIN page_access pa ON pa.page_id = a.ancestor_id
          LEFT JOIN page_permissions pp ON pp.page_access_id = pa.id
            AND (
              pp.user_id = '` + uID + `'::uuid
              OR pp.group_id IN (
                SELECT gu.group_id FROM group_users gu WHERE gu.user_id = '` + uID + `'::uuid
              )
            )`
	if _, err := coord.ExecuteSQL(ancSQL); err != nil {
		t.Fatalf("WITH RECURSIVE ancestors failed: %v", err)
	}
	// Also test 0-row base query (e.g. non-existent UUID or 1::uuid during PGWire Describe)
	ancZeroSQL := strings.ReplaceAll(ancSQL, pID, "00000000-0000-0000-0000-000000000000")
	if _, err := coord.ExecuteSQL(ancZeroSQL); err != nil {
		t.Fatalf("WITH RECURSIVE ancestors (0-row base) failed: %v", err)
	}

	// 6. POST /api/workspace/public: scalar subquery with coalesce(json_agg(agg), '[]')
	if _, err := coord.ExecuteSQL(`CREATE TABLE "workspaces_pub" ("id" UUID PRIMARY KEY, "name" VARCHAR(64), "logo" VARCHAR(64), "hostname" VARCHAR(64), "enforce_sso" BOOLEAN, "license_key" VARCHAR(64), "plan" VARCHAR(32), "settings" JSONB)`); err != nil {
		t.Fatalf("CREATE TABLE workspaces_pub failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE "auth_providers" ("id" UUID PRIMARY KEY, "name" VARCHAR(64), "type" VARCHAR(32), "is_enabled" BOOLEAN, "workspace_id" UUID)`); err != nil {
		t.Fatalf("CREATE TABLE auth_providers failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "workspaces_pub" ("id", "name") VALUES ('` + sID + `', 'maro')`); err != nil {
		t.Fatalf("INSERT workspaces_pub failed: %v", err)
	}
	pubSQL := `select "id", "name", "logo", "hostname", "enforce_sso", "license_key", "plan", "settings", (select coalesce(json_agg(agg), '[]') from (select "auth_providers"."id", "auth_providers"."name", "auth_providers"."type" from "auth_providers" where "auth_providers"."is_enabled" = true and "workspace_id" = '` + sID + `') as agg) as "auth_providers" from "workspaces_pub" where "id" = '` + sID + `'`
	resPub, err := coord.ExecuteSQL(pubSQL)
	if err != nil {
		t.Fatalf("workspace/public query failed: %v", err)
	}
	if len(resPub.Rows) != 1 || resPub.Rows[0]["auth_providers"] != "[]" {
		t.Fatalf("expected auth_providers='[]', got %+v", resPub.Rows)
	}
	// Ensure PointLookup fast-path rejects scalar subquery projections
	if cand := ParsePointLookupCandidate(pubSQL); cand != nil {
		t.Fatalf("expected ParsePointLookupCandidate to return nil for scalar subquery projection, got %+v", cand)
	}

	// 7. Quoted recursive CTE ("all_ancestors") used in /api/pages/recent and /api/shares/for-page
	if _, err := coord.ExecuteSQL(`CREATE TABLE "shares" ("id" UUID PRIMARY KEY, "page_id" UUID, "key" VARCHAR(64), "include_sub_pages" BOOLEAN, "search_indexing" BOOLEAN, "creator_id" UUID, "space_id" UUID, "workspace_id" UUID, "created_at" TIMESTAMP)`); err != nil {
		t.Fatalf("CREATE TABLE shares failed: %v", err)
	}
	quotedRecSQL := `with recursive "all_ancestors" as (select "pages"."id" as "page_id", "pages"."id" as "ancestor_id", "pages"."parent_page_id" from "pages" where "pages"."id" = '` + pID + `' union all select "all_ancestors"."page_id", "pages"."id" as "ancestor_id", "pages"."parent_page_id" from "pages" inner join "all_ancestors" on "all_ancestors"."parent_page_id" = "pages"."id") select "pages"."id" from "pages" where "pages"."id" = '` + pID + `' and not exists (select "page_access"."page_id" from "all_ancestors" inner join "page_access" on "page_access"."page_id" = "all_ancestors"."ancestor_id" where "all_ancestors"."page_id" = "pages"."id")`
	if _, err := coord.ExecuteSQL(quotedRecSQL); err != nil {
		t.Fatalf("quoted recursive CTE all_ancestors failed: %v", err)
	}

	// 8. ts_headline('english', substring(...), to_tsquery(...), 'MinWords=9, MaxWords=10, MaxFragments=3')
	resHL, err := coord.ExecuteSQL(`SELECT ts_headline('english', 'Hello from LionSQL search test document', to_tsquery('english', f_unaccent('search:*')), 'MinWords=9, MaxWords=10, MaxFragments=3') AS highlight`)
	if err != nil {
		t.Fatalf("ts_headline failed: %v", err)
	}
	if len(resHL.Rows) != 1 || !strings.Contains(resHL.Rows[0]["highlight"].(string), "<b>search</b>") {
		t.Fatalf("expected highlighted '<b>search</b>', got %+v", resHL.Rows)
	}
}
