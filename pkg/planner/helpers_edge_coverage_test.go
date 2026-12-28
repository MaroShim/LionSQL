package planner

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestTokenToOpString_And_Flip(t *testing.T) {
	cases := []struct {
		tok  proc.TokenType
		want string
	}{
		{proc.TokenEq, "="},
		{proc.TokenNeq, "!="},
		{proc.TokenLt, "<"},
		{proc.TokenLte, "<="},
		{proc.TokenGt, ">"},
		{proc.TokenGte, ">="},
		{proc.TokenLike, "LIKE"},
		{proc.TokenIdent, "="},
	}
	for _, tc := range cases {
		if got := tokenToOpString(tc.tok); got != tc.want {
			t.Fatalf("tokenToOpString(%v) = %q, want %q", tc.tok, got, tc.want)
		}
	}
	if flipComparisonOp("<") != ">" || flipComparisonOp("<=") != ">=" || flipComparisonOp(">") != "<" || flipComparisonOp(">=") != "<=" {
		t.Fatal("flipComparisonOp mismatch")
	}
}

func TestLookupAndResolveBoundVarValue(t *testing.T) {
	vars := map[string]any{
		"@id":   int64(7),
		"name":  "alice",
		"@null": nil,
		"@snum": storage.StringValue("123"),
		"@sv":   storage.NullValue(storage.TypeInt),
	}

	if v, ok := lookupBoundVar("@ID", vars); !ok || v.(int64) != 7 {
		t.Fatalf("case-insensitive @ID lookup failed: %v, %v", v, ok)
	}
	varsUpper := map[string]any{"@ID": int64(9)}
	if v, ok := lookupBoundVar("@id", varsUpper); !ok || v.(int64) != 9 {
		t.Fatalf("case-insensitive uppercase key @ID lookup failed: %v, %v", v, ok)
	}
	if v, ok := lookupBoundVar("@name", vars); !ok || v.(string) != "alice" {
		t.Fatalf("bare name lookup failed: %v, %v", v, ok)
	}
	if _, ok := lookupBoundVar("id", vars); ok {
		t.Fatal("non-@ variable name should not match")
	}
	if _, ok := lookupBoundVar("@missing", vars); ok {
		t.Fatal("missing variable should not match")
	}

	if got, ok := resolveBoundVarValue("@ID", storage.TypeFloat, vars); !ok || got.Type != storage.TypeFloat || got.FVal != 7 {
		t.Fatalf("expected int64->float coercion, got %+v ok=%v", got, ok)
	}
	if got, ok := resolveBoundVarValue("@null", storage.TypeInt, vars); !ok || !got.IsNull {
		t.Fatalf("expected NULL value, got %+v ok=%v", got, ok)
	}
	if got, ok := resolveBoundVarValue("@snum", storage.TypeInt, vars); !ok || got.IVal != 123 {
		t.Fatalf("expected string storage.Value parsed to int 123, got %+v ok=%v", got, ok)
	}
	if got, ok := resolveBoundVarValue("@sv", storage.TypeInt, vars); !ok || !got.IsNull {
		t.Fatalf("expected null storage.Value, got %+v ok=%v", got, ok)
	}
}

func TestValidatorPredicateHelpers(t *testing.T) {
	if !isNegativeLiteral(&proc.UnaryExpr{Op: proc.TokenMinus, Expr: &proc.LiteralExpr{Val: storage.IntValue(5)}}) {
		t.Fatal("expected -5 to be negative literal")
	}
	if isNegativeLiteral(&proc.LiteralExpr{Val: storage.IntValue(5)}) {
		t.Fatal("expected 5 not to be negative literal")
	}
	if !isNonNumericStringLiteral(&proc.LiteralExpr{Val: storage.StringValue("abc")}) {
		t.Fatal("expected 'abc' to be non-numeric string literal")
	}
	if isNonNumericStringLiteral(&proc.LiteralExpr{Val: storage.StringValue("42")}) {
		t.Fatal("expected '42' not to be non-numeric string literal")
	}
	if !isSimpleBetweenBound(&proc.LiteralExpr{Val: storage.IntValue(1)}) {
		t.Fatal("expected literal to be simple BETWEEN bound")
	}
	if !hasColRef(&proc.BinaryExpr{Op: proc.TokenPlus, Left: &proc.ColumnRefExpr{Name: "a"}, Right: &proc.LiteralExpr{Val: storage.IntValue(1)}}) {
		t.Fatal("expected hasColRef to find column a")
	}
	if hasColRef(&proc.LiteralExpr{Val: storage.IntValue(1)}) {
		t.Fatal("expected hasColRef to return false for literal")
	}
}
