package proc

import (
	"strings"
	"testing"
)

func TestParser_DeepExprNesting_Bounded(t *testing.T) {
	deep := strings.Repeat("(", 160) + "1" + strings.Repeat(")", 160)
	p := NewParser(NewLexer(deep))
	_ = p.ParseExpr()
	if len(p.Errors()) == 0 {
		t.Fatal("expected recursion depth error for 160 nested parens")
	}
}

func TestParseDropIndex_QualifiedQuotedIdentifiers(t *testing.T) {
	stmt1, err := NewParser(NewLexer(`DROP INDEX "public"."IDX_shared_credentials_1"`)).ParseDropIndex()
	if err != nil {
		t.Fatalf("ParseDropIndex failed: %v", err)
	}
	if stmt1.Name != "IDX_shared_credentials_1" {
		t.Fatalf("expected index name IDX_shared_credentials_1, got %q", stmt1.Name)
	}

	stmt2, err := NewParser(NewLexer(`DROP INDEX IF EXISTS "shared_credentials"."IDX_123" ON "public"."shared_credentials" CASCADE`)).ParseDropIndex()
	if err != nil {
		t.Fatalf("ParseDropIndex with ON failed: %v", err)
	}
	if !stmt2.IfExists || !stmt2.Cascade || stmt2.Name != "IDX_123" || stmt2.Table != "shared_credentials" {
		t.Fatalf("unexpected DropIndexStmt: %+v", stmt2)
	}
}
