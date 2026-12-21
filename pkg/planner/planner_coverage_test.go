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
}
