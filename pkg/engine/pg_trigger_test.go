package engine

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestPGTrigger_ExtractAndEval(t *testing.T) {
	trgSQL := `CREATE OR REPLACE TRIGGER documents_tsvectorupdate BEFORE INSERT OR UPDATE OF title, text, "previousTitles" ON "documents" FOR EACH ROW EXECUTE PROCEDURE documents_search_trigger();`
	fnName := extractExecuteFunctionName(trgSQL)
	if fnName != "documents_search_trigger" {
		t.Fatalf("expected documents_search_trigger, got %q", fnName)
	}

	fnSQL := `CREATE OR REPLACE FUNCTION documents_search_trigger() RETURNS trigger AS $$
	BEGIN
		new."searchVector" :=
			setweight(to_tsvector('english', coalesce(new.title, '')), 'A') ||
			setweight(to_tsvector('english', coalesce(array_to_string(new."previousTitles", ' , '), '')), 'C') ||
			setweight(to_tsvector('english', substring(coalesce(new.text, ''), 1, 1000000)), 'D');
		return new;
	END
	$$ LANGUAGE plpgsql;`
	assigns := extractPGNewAssignments(fnSQL)
	if len(assigns) != 1 || assigns[0].col != "searchVector" {
		t.Fatalf("expected 1 assignment to searchVector, got %+v", assigns)
	}

	rowMap := map[string]any{
		"title":              "Architecture Guide",
		"new.title":          "Architecture Guide",
		"previousTitles":     nil,
		"new.previousTitles": nil,
		"text":               "this is a test document",
		"new.text":           "this is a test document",
	}
	val, err := proc.EvalRowExpr(assigns[0].expr, rowMap, nil)
	if err != nil {
		t.Fatalf("EvalRowExpr failed: %v", err)
	}
	if val == nil || storage.ValueFromAny(val, storage.TypeVarChar).String() == "" {
		t.Fatalf("expected non-empty searchVector, got %v", val)
	}
}
