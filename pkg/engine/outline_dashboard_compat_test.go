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
