package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestOutline_ParenthesizedJoinAndJSONPath(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	ddls := []string{
		`CREATE TABLE "collections" ("id" VARCHAR(64) PRIMARY KEY, "permission" VARCHAR(32), "teamId" VARCHAR(64), "ownerId" VARCHAR(64), "deletedAt" VARCHAR(64))`,
		`CREATE TABLE "user_permissions" ("id" VARCHAR(64) PRIMARY KEY, "collectionId" VARCHAR(64), "userId" VARCHAR(64))`,
		`CREATE TABLE "group_permissions" ("id" VARCHAR(64) PRIMARY KEY, "collectionId" VARCHAR(64), "groupId" VARCHAR(64), "deletedAt" VARCHAR(64))`,
		`CREATE TABLE "groups" ("id" VARCHAR(64) PRIMARY KEY, "deletedAt" VARCHAR(64))`,
		`CREATE TABLE "group_users" ("id" VARCHAR(64) PRIMARY KEY, "groupId" VARCHAR(64), "userId" VARCHAR(64))`,
		`CREATE TABLE "documents" ("id" VARCHAR(64) PRIMARY KEY, "deletedAt" VARCHAR(64), "publishedAt" VARCHAR(64), "sourceMetadata" JSONB, "template" BOOLEAN)`,
	}
	for _, ddl := range ddls {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Fatalf("DDL failed: %v", err)
		}
	}

	if _, err := coord.ExecuteSQL(`INSERT INTO "collections" VALUES ('col1', 'read', 'team1', NULL, NULL)`); err != nil {
		t.Fatalf("INSERT collections failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "documents" VALUES ('doc1', NULL, '2026-01-01', '{"other":1}', false), ('doc2', NULL, '2026-01-01', '{"trial":"yes"}', false)`); err != nil {
		t.Fatalf("INSERT documents failed: %v", err)
	}

	// 1. Outline collection access query with parenthesized nested JOIN
	qJoin := `SELECT "collection"."id" FROM "collections" AS "collection" LEFT OUTER JOIN "user_permissions" AS "memberships" ON "collection"."id" = "memberships"."collectionId" AND "memberships"."userId" = 'u1' LEFT OUTER JOIN ( "group_permissions" AS "groupMemberships" INNER JOIN "groups" AS "groupMemberships->group" ON "groupMemberships"."groupId" = "groupMemberships->group"."id" AND ("groupMemberships->group"."deletedAt" IS NULL) INNER JOIN "group_users" AS "groupMemberships->group->groupUsers" ON "groupMemberships->group"."id" = "groupMemberships->group->groupUsers"."groupId" AND "groupMemberships->group->groupUsers"."userId" = 'u1' ) ON "collection"."id" = "groupMemberships"."collectionId" AND ("groupMemberships"."deletedAt" IS NULL) WHERE ("collection"."deletedAt" IS NULL AND (("collection"."permission" IN ('read', 'read_write', 'admin') OR "memberships"."id" IS NOT NULL OR "groupMemberships"."id" IS NOT NULL) AND "collection"."teamId" = 'team1' AND ("collection"."ownerId" IS NULL OR "collection"."ownerId" = 'u1')));`
	resJ, err := coord.ExecuteSQL(qJoin)
	if err != nil {
		t.Fatalf("parenthesized JOIN failed: %v", err)
	}
	if len(resJ.Rows) != 1 {
		t.Fatalf("expected 1 collection row, got %d: %+v", len(resJ.Rows), resJ.Rows)
	}

	// 2. Outline checkUpdates query with #>>
	qJSON := `SELECT count(*) AS "count" FROM "documents" AS "document" WHERE ("document"."deletedAt" IS NULL AND ("document"."publishedAt" IS NOT NULL AND ("document"."sourceMetadata"#>>'{trial}') IS NULL AND "document"."template" = false));`
	resD, err := coord.ExecuteSQL(qJSON)
	if err != nil {
		t.Fatalf("#>> query failed: %v", err)
	}
	if len(resD.Rows) != 1 || resD.Rows[0]["count"] != int64(1) {
		t.Fatalf("expected count=1, got %+v", resD.Rows)
	}
}

func TestOutline_DerivedColumnWithDotInJoinOn(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	ddls := []string{
		`CREATE TABLE "group_permissions" ("id" VARCHAR(64) PRIMARY KEY, "groupId" VARCHAR(64), "documentId" VARCHAR(64), "deletedAt" VARCHAR(64))`,
		`CREATE TABLE "groups" ("id" VARCHAR(64) PRIMARY KEY, "name" VARCHAR(64), "deletedAt" VARCHAR(64))`,
		`CREATE TABLE "group_users" ("id" VARCHAR(64) PRIMARY KEY, "groupId" VARCHAR(64), "userId" VARCHAR(64))`,
	}
	for _, ddl := range ddls {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Fatalf("DDL failed: %v", err)
		}
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "groups" VALUES ('g1', 'devs', NULL)`); err != nil {
		t.Fatalf("INSERT groups: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "group_permissions" VALUES ('gp1', 'g1', 'doc1', NULL)`); err != nil {
		t.Fatalf("INSERT group_permissions: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "group_users" VALUES ('gu1', 'g1', 'u1')`); err != nil {
		t.Fatalf("INSERT group_users: %v", err)
	}

	sql := `SELECT "group_permission".*, "group->groupUsers"."userId" AS "group.groupUsers.userId" FROM (SELECT "group_permission"."id", "group_permission"."groupId", "group"."id" AS "group.id", "group"."name" AS "group.name" FROM "group_permissions" AS "group_permission" INNER JOIN "groups" AS "group" ON "group_permission"."groupId" = "group"."id" AND ("group"."deletedAt" IS NULL) WHERE ("group_permission"."deletedAt" IS NULL AND "group_permission"."documentId" IN ('doc1'))) AS "group_permission" INNER JOIN "group_users" AS "group->groupUsers" ON "group.id" = "group->groupUsers"."groupId" AND "group->groupUsers"."userId" = 'u1';`
	res, err := coord.ExecuteSQL(sql)
	if err != nil {
		t.Fatalf("derived column with dot in JOIN ON failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["group.id"] != "g1" {
		t.Fatalf("unexpected rows: %+v", res.Rows)
	}
}

func TestOutline_ForNoKeyUpdate(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE "collections" ("id" VARCHAR(64) PRIMARY KEY, "deletedAt" VARCHAR(64))`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "collections" VALUES ('c1', NULL)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	res, err := coord.ExecuteSQL(`SELECT "id" FROM "collections" AS "collection" WHERE ("collection"."deletedAt" IS NULL AND "collection"."id" = 'c1') FOR NO KEY UPDATE;`)
	if err != nil {
		t.Fatalf("FOR NO KEY UPDATE failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["id"] != "c1" {
		t.Fatalf("unexpected rows: %+v", res.Rows)
	}
}

func TestOutline_DerivedNotExistsSubquery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	ddls := []string{
		`CREATE TABLE "group_permissions" ("id" VARCHAR(64) PRIMARY KEY, "permission" VARCHAR(32), "collectionId" VARCHAR(64), "documentId" VARCHAR(64), "sourceId" VARCHAR(64), "groupId" VARCHAR(64), "deletedAt" VARCHAR(64), "createdAt" VARCHAR(64))`,
		`CREATE TABLE "documents" ("id" VARCHAR(64) PRIMARY KEY, "deletedAt" VARCHAR(64), "archivedAt" VARCHAR(64))`,
		`CREATE TABLE "groups" ("id" VARCHAR(64) PRIMARY KEY, "deletedAt" VARCHAR(64))`,
		`CREATE TABLE "group_users" ("id" VARCHAR(64) PRIMARY KEY, "groupId" VARCHAR(64), "userId" VARCHAR(64))`,
	}
	for _, ddl := range ddls {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Fatalf("DDL failed: %v", err)
		}
	}

	sql := `SELECT "group_permission".*, "group->groupUsers"."userId" AS "group.groupUsers.userId" FROM (SELECT "group_permission"."id", "group_permission"."groupId", "group"."id" AS "group.id" FROM "group_permissions" AS "group_permission" INNER JOIN "documents" AS "document" ON "group_permission"."documentId" = "document"."id" AND ("document"."deletedAt" IS NULL AND "document"."archivedAt" IS NULL) INNER JOIN "groups" AS "group" ON "group_permission"."groupId" = "group"."id" AND ("group"."deletedAt" IS NULL) WHERE ("group_permission"."deletedAt" IS NULL AND (NOT EXISTS (
          SELECT 1 FROM group_permissions AS sourced
          WHERE sourced."documentId" = "group_permission"."documentId"
            AND sourced."groupId" = "group_permission"."groupId"
            AND sourced."sourceId" IS NOT NULL
            AND sourced."deletedAt" IS NULL
        ) AND "group_permission"."groupId" IN (NULL) AND "group_permission"."documentId" IS NOT NULL AND "group_permission"."sourceId" IS NULL)) AND ( SELECT "group"."id" FROM "groups" AS "group" INNER JOIN "group_users" AS "groupUsers" ON "group"."id" = "groupUsers"."groupId" AND "groupUsers"."userId" = 'u1' WHERE (("group"."deletedAt" IS NULL) AND "group"."id" = "group_permission"."groupId") LIMIT 1 ) IS NOT NULL ORDER BY "group_permission"."createdAt" DESC, "group_permission"."id" ASC LIMIT 11 OFFSET 0) AS "group_permission" INNER JOIN "group_users" AS "group->groupUsers" ON "group.id" = "group->groupUsers"."groupId" AND "group->groupUsers"."userId" = 'u1';`
	if _, err := coord.ExecuteSQL(sql); err != nil {
		t.Fatalf("derived NOT EXISTS query failed: %v", err)
	}
}

func TestOutline_DerivedWildcardWithLeftJoins(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	ddls := []string{
		`CREATE TABLE "documents" ("id" VARCHAR(64) PRIMARY KEY, "title" VARCHAR(64), "createdById" VARCHAR(64), "collectionId" VARCHAR(64), "createdAt" VARCHAR(64), "updatedAt" VARCHAR(64))`,
		`CREATE TABLE "users" ("id" VARCHAR(64) PRIMARY KEY, "name" VARCHAR(64), "createdAt" VARCHAR(64), "updatedAt" VARCHAR(64))`,
		`CREATE TABLE "collections" ("id" VARCHAR(64) PRIMARY KEY, "name" VARCHAR(64), "createdAt" VARCHAR(64), "updatedAt" VARCHAR(64))`,
		`CREATE TABLE "user_permissions" ("id" VARCHAR(64) PRIMARY KEY, "collectionId" VARCHAR(64), "createdAt" VARCHAR(64), "updatedAt" VARCHAR(64))`,
	}
	for _, ddl := range ddls {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Fatalf("DDL failed: %v", err)
		}
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "users" VALUES ('u1', 'maro', '2026-01-01', '2026-01-01')`); err != nil {
		t.Fatalf("INSERT users: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "documents" VALUES ('doc1', 'hello', 'u1', NULL, '2026-02-02', '2026-02-02')`); err != nil {
		t.Fatalf("INSERT documents: %v", err)
	}

	sql := `SELECT "document".*, "createdBy"."id" AS "createdBy.id", "collection"."id" AS "collection.id", "collection->memberships"."id" AS "collection.memberships.id", "collection->memberships"."createdAt" AS "collection.memberships.createdAt", "collection->memberships"."updatedAt" AS "collection.memberships.updatedAt" FROM (SELECT "document"."id", "document"."title", "document"."createdById", "document"."collectionId", "document"."createdAt", "document"."updatedAt" FROM "documents" AS "document") AS "document" LEFT OUTER JOIN "users" AS "createdBy" ON "document"."createdById" = "createdBy"."id" LEFT OUTER JOIN "collections" AS "collection" ON "document"."collectionId" = "collection"."id" LEFT OUTER JOIN "user_permissions" AS "collection->memberships" ON "collection"."id" = "collection->memberships"."collectionId";`
	res, err := coord.ExecuteSQL(sql)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	if _, hasAlias := res.Rows[0]["collection.memberships.id"]; !hasAlias {
		t.Fatalf("expected dotted alias 'collection.memberships.id' in columns %v", res.Columns)
	}
	if res.Rows[0]["id"] != "doc1" {
		t.Fatalf("expected document id 'doc1', got %v (row=%+v)", res.Rows[0]["id"], res.Rows[0])
	}
	if res.Rows[0]["createdAt"] != "2026-02-02" {
		t.Fatalf("expected document createdAt '2026-02-02', got %v (row=%+v)", res.Rows[0]["createdAt"], res.Rows[0])
	}
}

func TestOutline_FullTextSearchTriggerAndQuery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	stmts := []string{
		`CREATE TABLE "documents" (
			"id" VARCHAR(64) PRIMARY KEY,
			"title" VARCHAR(255),
			"text" TEXT,
			"previousTitles" TEXT[],
			"popularityScore" DOUBLE PRECISION,
			"searchVector" tsvector,
			"updatedAt" VARCHAR(64)
		)`,
		`CREATE OR REPLACE FUNCTION documents_search_trigger() RETURNS trigger AS $$
		BEGIN
			new."searchVector" :=
				setweight(to_tsvector('english', coalesce(new.title, '')), 'A') ||
				setweight(to_tsvector('english', coalesce(array_to_string(new."previousTitles", ' , '), '')), 'C') ||
				setweight(to_tsvector('english', substring(coalesce(new.text, ''), 1, 1000000)), 'D');
			return new;
		END
		$$ LANGUAGE plpgsql;`,
		`CREATE OR REPLACE TRIGGER documents_tsvectorupdate BEFORE INSERT OR UPDATE OF title, text, "previousTitles" ON "documents" FOR EACH ROW EXECUTE PROCEDURE documents_search_trigger();`,
		`INSERT INTO "documents" ("id", "title", "text", "popularityScore", "updatedAt") VALUES ('d1', 'Architecture Guide', 'this is a test document', 1.0, '2026-12-08')`,
		`INSERT INTO "documents" ("id", "title", "text", "popularityScore", "updatedAt") VALUES ('d2', 'Unrelated Notes', 'nothing matching here', 0.0, '2026-12-08')`,
	}
	for _, sql := range stmts {
		if _, err := coord.ExecuteSQL(sql); err != nil {
			t.Fatalf("setup SQL failed (%s): %v", sql, err)
		}
	}

	searchSQL := `SELECT "id", ts_rank("searchVector", to_tsquery('english', 'test:*')) * (1 + 0.25 * LN(1 + COALESCE("popularityScore", 0))) AS "searchRanking"
		FROM "documents" AS "document"
		WHERE "searchVector" @@ to_tsquery('english', 'test:*')
		ORDER BY "searchRanking" DESC, "document"."updatedAt" DESC LIMIT 26 OFFSET 0;`
	res, err := coord.ExecuteSQL(searchSQL)
	if err != nil {
		t.Fatalf("Outline FTS search query failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["id"] != "d1" {
		t.Fatalf("expected 1 matching row d1, got %+v", res.Rows)
	}

	// Update title and verify BEFORE UPDATE trigger refreshes searchVector
	if _, err := coord.ExecuteSQL(`UPDATE "documents" SET "title" = 'Updated Searchable Title' WHERE "id" = 'd2'`); err != nil {
		t.Fatalf("UPDATE documents failed: %v", err)
	}
	res2, err := coord.ExecuteSQL(`SELECT "id" FROM "documents" WHERE "searchVector" @@ to_tsquery('english', 'search:*')`)
	if err != nil {
		t.Fatalf("post-update FTS query failed: %v", err)
	}
	if len(res2.Rows) != 1 || res2.Rows[0]["id"] != "d2" {
		t.Fatalf("expected updated d2 to match 'search:*', got %+v", res2.Rows)
	}
}
