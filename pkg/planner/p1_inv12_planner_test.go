package planner

import (
	"strings"
	"testing"
)

func TestPlanner_Decorrelate_CommaAndParensContextAware(t *testing.T) {
	// 1. removeClause must NOT strip '()' inside string literals
	where := "(note = '()' AND t.id = 1)"
	start := strings.Index(where, "t.id = 1")
	got := removeClause(where, start, start+len("t.id = 1"))
	if !strings.Contains(got, "'()'") {
		t.Fatalf("removeClause corrupted string literal '()': got %q", got)
	}

	// 2. parseInnerSelectWithProj must not reject comma inside derived/parenthesized FROM expression
	_, tbl, _, _, ok := parseInnerSelectWithProj("SELECT a FROM (SELECT 1, 2) sub WHERE a = 1")
	if !ok || tbl == "" {
		t.Fatalf("parseInnerSelectWithProj falsely rejected comma inside parenthesized FROM: ok=%v tbl=%q", ok, tbl)
	}
}
