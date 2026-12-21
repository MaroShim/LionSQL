package planner

import (
	"testing"

	"lionsql/pkg/ast"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestBoundAST_StringAndBoundType_Coverage(t *testing.T) {
	col := &BoundColumnRef{Name: "id", TableName: "t", DataType: storage.TypeInt}
	lit := &BoundLiteral{Val: storage.IntValue(42)}
	bin := &BoundBinaryExpr{Left: col, Op: ast.TokenPlus, Right: lit, ResultType: storage.TypeInt}
	un := &BoundUnaryExpr{Op: ast.TokenMinus, Expr: col, ResultType: storage.TypeInt}
	fn := &BoundFunctionCall{Name: "ABS", Args: []BoundExpr{un}, ReturnType: storage.TypeInt}
	sub := &BoundSubqueryExpr{ResultType: storage.TypeInt}
	ex := &BoundExistsExpr{Not: true}
	inSub := &BoundInSubqueryExpr{Expr: col, Not: false, ResultType: storage.TypeBool}
	inList := &BoundInListExpr{Expr: col, List: []BoundExpr{lit}, Not: true, ResultType: storage.TypeBool}
	qCmp := &BoundQuantifiedComparisonExpr{Expr: col, Op: ast.TokenEq, Quantifier: ast.TokenAll, ResultType: storage.TypeBool}
	gen := &BoundGenericExpr{Inner: &ast.LiteralExpr{Val: storage.IntValue(1)}, ResultType: storage.TypeInt}

	exprs := []BoundExpr{col, lit, bin, un, fn, sub, ex, inSub, inList, qCmp, gen}
	for _, e := range exprs {
		if e.String() == "" {
			t.Errorf("expected non-empty String() for %T", e)
		}
		_ = e.BoundType()
	}

	// Nil-safe branches on String()
	if (&BoundBinaryExpr{}).String() == "" || (&BoundUnaryExpr{}).String() == "" {
		t.Errorf("expected non-empty String() on empty binary/unary")
	}
	if (&BoundExistsExpr{}).String() == "" || (&BoundInSubqueryExpr{Not: true}).String() == "" || (&BoundQuantifiedComparisonExpr{Quantifier: ast.TokenSome}).String() == "" {
		t.Errorf("expected non-empty String() on empty subquery/exists/quantified")
	}

	// bounds.go helpers: compareBoundStrings & hasColRef
	if compareBoundStrings("10", "2") <= 0 {
		t.Errorf("expected numeric compareBoundStrings(10, 2) > 0")
	}
	if compareBoundStrings("b", "a") <= 0 {
		t.Errorf("expected string compareBoundStrings(b, a) > 0")
	}
	if !hasColRef(&proc.ColumnRefExpr{Name: "x"}) || hasColRef(&proc.LiteralExpr{Val: storage.IntValue(1)}) {
		t.Errorf("hasColRef mismatch")
	}

	// explain.go: ParseExplainOptions, FormatPostgresPlanJSON
	opts, inner, err := ParseExplainOptions("EXPLAIN (ANALYZE, FORMAT JSON) SELECT 1")
	if err != nil || !opts.Analyze || opts.Format != "JSON" || inner != "SELECT 1" {
		t.Errorf("ParseExplainOptions unexpected: opts=%+v inner=%q err=%v", opts, inner, err)
	}
	pn := &PlanNode{
		Type:          NodeSort,
		EstimatedRows: 10,
		ActualRows:    5,
		Children:      []*PlanNode{{Type: NodeLimit, EstimatedRows: 10, ActualRows: 5}},
	}
	if js, err := FormatPostgresPlanJSON(pn, true); err != nil || js == "" {
		t.Errorf("FormatPostgresPlanJSON failed: %v", err)
	}

	// planner.go & bounds.go: Clone, FromAST, ParseCTEs, SplitProjections, ParseWindowDef, IsStaticInList, ParseIndexInListWithVars
	if cloned := pn.Clone(); cloned == nil || cloned.Type != NodeSort {
		t.Errorf("PlanNode.Clone mismatch")
	}
	if projs := SplitProjections("a, SUM(b) AS total, 'x,y'"); len(projs) != 3 {
		t.Errorf("SplitProjections expected 3, got %d (%v)", len(projs), projs)
	}
	if wd, ok := ParseWindowDef("ROW_NUMBER() OVER (PARTITION BY dept ORDER BY salary DESC) AS rn"); !ok || wd == nil {
		t.Errorf("ParseWindowDef failed: ok=%v wd=%+v", ok, wd)
	}
	if ctes, mainQ := ParseCTEs("WITH c1 AS (SELECT 1) SELECT * FROM c1"); len(ctes) != 1 || mainQ == "" {
		t.Errorf("ParseCTEs failed: ctes=%v mainQ=%q", ctes, mainQ)
	}
	inExpr := proc.NewParser(proc.NewLexer("id IN (1, 2, 3)")).ParseExpr().(*proc.InExpr)
	if !IsStaticInList(inExpr) {
		t.Errorf("IsStaticInList expected true")
	}
	sch := &storage.TableSchema{Name: "t", Columns: []storage.Column{{Name: "id", Type: storage.TypeInt}}}
	if vals, ok := ParseIndexInListWithVars("id IN (1, @x)", sch, map[string]any{"@x": int64(2)}); !ok || len(vals) != 2 {
		t.Errorf("ParseIndexInListWithVars failed: vals=%v ok=%v", vals, ok)
	}
	selStmt, err := proc.ParseSQL("SELECT id FROM t WHERE id = 1")
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	if qi := FromAST(selStmt.(*proc.GeneralSelectStmt)); qi == nil {
		t.Errorf("FromAST returned nil")
	} else if qiClone := qi.Clone(); qiClone == nil {
		t.Errorf("QueryInfo.Clone returned nil")
	}
}
