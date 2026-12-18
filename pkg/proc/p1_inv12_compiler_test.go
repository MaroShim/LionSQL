package proc

import (
	"testing"
)

func parseSelectProjections(t *testing.T, sql string) []Projection {
	t.Helper()
	prog, err := Parse("CREATE PROCEDURE p_inv12_test AS BEGIN " + sql + " END")
	if err != nil {
		t.Fatalf("Parse(%q) failed: %v", sql, err)
	}
	blk, ok := prog.Body.(*BlockStmt)
	if !ok || len(blk.Statements) == 0 {
		t.Fatalf("Parse(%q) produced unexpected body %T", sql, prog.Body)
	}
	sel, ok := blk.Statements[0].(*GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected *GeneralSelectStmt, got %T", blk.Statements[0])
	}
	return sel.Projections
}

func TestProc_HasAggregatesAndWindows_ASTOnly_NoLiteralFalsePositive(t *testing.T) {
	// String literals containing aggregate/window keywords must NOT trigger hasAggregates / hasWindowFunctions
	litAgg := parseSelectProjections(t, "SELECT 'COUNT(x) SUM(y) AVG(z)'")
	if hasAggregates(litAgg) {
		t.Fatalf("hasAggregates falsely matched string literal containing 'COUNT(x)'")
	}

	litWin := parseSelectProjections(t, "SELECT 'ROW_NUMBER() OVER (ORDER BY id)'")
	if hasWindowFunctions(litWin) {
		t.Fatalf("hasWindowFunctions falsely matched string literal containing ' OVER ('")
	}

	// Real AST aggregate function inside binary expression must be detected
	realAgg := parseSelectProjections(t, "SELECT COUNT(x) + 1 FROM t")
	if !hasAggregates(realAgg) {
		t.Fatalf("hasAggregates failed to detect nested COUNT(x) AST node")
	}

	// Real AST window function must be detected
	realWin := parseSelectProjections(t, "SELECT ROW_NUMBER() OVER (ORDER BY id) + 1 FROM t")
	if !hasWindowFunctions(realWin) {
		t.Fatalf("hasWindowFunctions failed to detect nested window FunctionCallExpr")
	}
}
