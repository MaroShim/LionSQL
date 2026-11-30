package ast

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestAST_NodeBasics(t *testing.T) {
	// LiteralExpr
	lit := &LiteralExpr{Val: storage.IntValue(42)}
	if lit.String() != "42" {
		t.Fatalf("expected '42', got %q", lit.String())
	}

	strLit := &LiteralExpr{Val: storage.StringValue("hello'world")}
	if strLit.String() != "'hello''world'" {
		t.Fatalf("expected escaped string, got %q", strLit.String())
	}

	// VariableExpr
	v := &VariableExpr{Name: "@counter"}
	if v.String() != "@counter" {
		t.Fatalf("expected '@counter', got %q", v.String())
	}

	// ColumnRefExpr
	col := &ColumnRefExpr{Name: "price", ColIdx: 1}
	if col.String() != "price" {
		t.Fatalf("expected 'price', got %q", col.String())
	}

	// BinaryExpr
	bin := &BinaryExpr{
		Left:  col,
		Op:    TokenGt,
		Right: lit,
	}
	if bin.String() != "price > 42" {
		t.Fatalf("expected 'price > 42', got %q", bin.String())
	}

	// ContainsWindowFunction
	if ContainsWindowFunction(bin) {
		t.Fatalf("expected false for simple binary expression")
	}

	winFn := &FunctionCallExpr{
		Name:    "ROW_NUMBER",
		HasOver: true,
	}
	if !ContainsWindowFunction(winFn) {
		t.Fatalf("expected true for window function")
	}

	winBin := &BinaryExpr{
		Left:  winFn,
		Op:    TokenEq,
		Right: lit,
	}
	if !ContainsWindowFunction(winBin) {
		t.Fatalf("expected true for expression containing window function")
	}
}

func TestAST_TokenTypes(t *testing.T) {
	if TokenPlus.String() != "+" {
		t.Fatalf("expected '+', got %q", TokenPlus.String())
	}
	if TokenEq.String() != "=" {
		t.Fatalf("expected '=', got %q", TokenEq.String())
	}
	if TokenAnd.String() != "AND" {
		t.Fatalf("expected 'AND', got %q", TokenAnd.String())
	}

	op, isCompound := IsCompoundAssign(TokenPlusAssign)
	if !isCompound || op != TokenPlus {
		t.Fatalf("expected (+, true), got (%v, %v)", op, isCompound)
	}

	_, isCompound = IsCompoundAssign(TokenPlus)
	if isCompound {
		t.Fatalf("expected false for non-compound assign")
	}
}
