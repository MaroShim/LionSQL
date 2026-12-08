package proc

import "testing"

func TestParseCreateFunction_PGLanguageBeforeAs(t *testing.T) {
	sql := `CREATE FUNCTION atlases_search_trigger() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
begin
  return new;
end
$$;`
	rawStmt, err := ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	stmt, ok := rawStmt.(*CreateFunctionStmt)
	if !ok || stmt.Name != "atlases_search_trigger" {
		t.Fatalf("unexpected CreateFunctionStmt: %T %+v", rawStmt, rawStmt)
	}
}

func TestParseCreateIndex_Concurrently(t *testing.T) {
	sql := `CREATE INDEX CONCURRENTLY "subscriptions_event_document_id" ON "subscriptions" ("event", "documentId") WHERE "deletedAt" IS NULL`
	stmt, err := NewParser(NewLexer(sql)).ParseCreateIndex()
	if err != nil {
		t.Fatalf("ParseCreateIndex CONCURRENTLY failed: %v", err)
	}
	if stmt.Name != "subscriptions_event_document_id" || stmt.Table != "subscriptions" || len(stmt.Columns) != 2 {
		t.Fatalf("unexpected CreateIndexStmt: %+v", stmt)
	}
}

func TestParseDerivedSubquery_RoundTripString(t *testing.T) {
	sql := `SELECT "group_permission".* FROM (SELECT "group_permission"."id" FROM "group_permissions" AS "group_permission" WHERE ("group_permission"."deletedAt" IS NULL AND (NOT EXISTS (SELECT 1 FROM group_permissions AS sourced WHERE sourced."documentId" = "group_permission"."documentId") AND "group_permission"."groupId" IN (NULL))) AND ( SELECT "group"."id" FROM "groups" AS "group" INNER JOIN "group_users" AS "groupUsers" ON "group"."id" = "groupUsers"."groupId" WHERE ("group"."id" = "group_permission"."groupId") LIMIT 1 ) IS NOT NULL) AS "group_permission"`
	raw, err := ParseSQL(sql)
	if err != nil {
		t.Fatalf("initial ParseSQL failed: %v", err)
	}
	roundTrip := raw.String()
	if _, err := ParseSQL(roundTrip); err != nil {
		t.Fatalf("round-trip ParseSQL failed: %v\nroundTrip=%s", err, roundTrip)
	}
}
