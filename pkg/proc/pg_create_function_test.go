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
