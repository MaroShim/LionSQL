package engine

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestRewriteViewsAsCTE_QuoteAndWithSafety(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if err := cat.CreateView(&catalog.View{
		Name:        "__db_sales_dbo_v_orders",
		Database:    "sales",
		Schema:      "dbo",
		DisplayName: "v_orders",
		Query:       "SELECT 1 AS id",
	}); err != nil {
		t.Fatalf("RegisterView failed: %v", err)
	}

	// Literal mentioning the 3-tier view name must NOT trigger rewriting.
	if out, ok := coord.rewriteViewsAsCTEForSession(`SELECT 'sales.dbo.v_orders' AS label`, nil); ok || out != `SELECT 'sales.dbo.v_orders' AS label` {
		t.Fatalf("string literal falsely rewritten: ok=%v out=%q", ok, out)
	}

	// Prefix collision (v_orders2) must NOT match v_orders.
	if out, ok := coord.rewriteViewsAsCTEForSession(`SELECT * FROM sales.dbo.v_orders2`, nil); ok {
		t.Fatalf("prefix collision falsely rewritten: out=%q", out)
	}

	// Existing WITH clause must merge CTEs instead of producing invalid `WITH ... WITH ...`.
	out, ok := coord.rewriteViewsAsCTEForSession(`WITH c AS (SELECT 2 AS x) SELECT * FROM sales.dbo.v_orders JOIN c ON 1=1`, nil)
	if !ok {
		t.Fatal("expected view rewrite to match")
	}
	if strings.Count(strings.ToUpper(out), "WITH ") != 1 {
		t.Fatalf("expected single merged WITH clause, got: %q", out)
	}
}
