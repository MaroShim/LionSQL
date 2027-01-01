package engine

import (
	"testing"

	"lionsql/pkg/proc"
)

func TestAdversarialV0993_PGTriggerAndNamespace(t *testing.T) {
	// 1. rewritePGTriggerInsertValues must reject mixed OLD. and NEW. (prevents corrupting OLD values).
	if rw, ok := rewritePGTriggerInsertValues("INSERT INTO audit(old_v, new_v) VALUES (OLD.v, NEW.v)"); ok {
		t.Fatalf("expected OLD+NEW rewrite to be rejected, got: %s", rw)
	}

	// 2. stripPGQualifier must skip double-quoted identifiers and SQL comments.
	got, found := stripPGQualifier(`"NEW.col", /* NEW.x */ NEW.id -- NEW.y`, "NEW.")
	if !found {
		t.Fatalf("expected NEW.id to be rewritten")
	}
	want := `"NEW.col", /* NEW.x */ id -- NEW.y`
	if got != want {
		t.Fatalf("stripPGQualifier mismatch:\n got: %s\nwant: %s", got, want)
	}

	// 3. Multi-statement dollar-quoted PG function body without BEGIN..END must not silently truncate.
	fn, err := proc.ParseFunction("CREATE FUNCTION f_multi(x INT) RETURNS INT AS $$ DECLARE @a INT = 1; RETURN x + @a; $$ LANGUAGE plpgsql;")
	if err != nil {
		t.Fatalf("ParseFunction failed: %v", err)
	}
	if blk, ok := fn.Body.(*proc.BlockStmt); !ok || len(blk.Statements) != 0 {
		t.Fatalf("expected empty fallback stub for unparseable multi-statement dollar body, got %T (%+v)", fn.Body, fn.Body)
	}
}
