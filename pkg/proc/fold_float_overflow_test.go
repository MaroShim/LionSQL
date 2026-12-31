package proc

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestAnyToLiteralExpr_LargeFloatDoesNotClampToMaxInt64(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   float64
	}{
		{"pos_1e20", 1e20},
		{"neg_1e20", -1e20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lit := anyToLiteralExpr(tc.in)
			if lit == nil {
				t.Fatalf("expected non-nil *LiteralExpr")
			}
			if lit.Val.Type != storage.TypeFloat || lit.Val.FVal != tc.in {
				t.Fatalf("expected FloatValue(%g), got type=%v iVal=%d fVal=%g",
					tc.in, lit.Val.Type, lit.Val.IVal, lit.Val.FVal)
			}
		})
	}

	// Normal integral float within int64 range should remain compact IntValue when hint is unknown.
	lit := anyToLiteralExpr(float64(42))
	if lit == nil || lit.Val.Type != storage.TypeInt || lit.Val.IVal != 42 {
		t.Fatalf("expected IntValue(42), got %+v", lit)
	}
}

func TestFoldConstants_PreservesLiteralTypesWithHint(t *testing.T) {
	// Unary minus on FLOAT 42.0 must stay TypeFloat (not demote to TypeInt).
	folded := FoldConstants(&UnaryExpr{
		Op:   TokenMinus,
		Expr: &LiteralExpr{Val: storage.FloatValue(42)},
	})
	lit, ok := folded.(*LiteralExpr)
	if !ok || lit.Val.Type != storage.TypeFloat || lit.Val.FVal != -42 {
		t.Fatalf("expected FloatValue(-42), got %+v", folded)
	}

	// Binary arithmetic with FLOAT operand must stay TypeFloat.
	bin := FoldConstants(&BinaryExpr{
		Op:    TokenPlus,
		Left:  &LiteralExpr{Val: storage.FloatValue(10)},
		Right: &LiteralExpr{Val: storage.IntValue(5)},
	})
	blit, ok := bin.(*LiteralExpr)
	if !ok || blit.Val.Type != storage.TypeFloat || blit.Val.FVal != 15 {
		t.Fatalf("expected FloatValue(15), got %+v", bin)
	}

	// JSON/Binary hints preserved through anyToLiteralExprWithType.
	jlit := anyToLiteralExprWithType(`{"a":1}`, storage.TypeJSON)
	if jlit.Val.Type != storage.TypeJSON {
		t.Fatalf("expected TypeJSON, got %v", jlit.Val.Type)
	}
	rlit := anyToLiteralExprWithType(float64(3.5), storage.TypeReal)
	if rlit.Val.Type != storage.TypeReal {
		t.Fatalf("expected TypeReal, got %v", rlit.Val.Type)
	}
}
