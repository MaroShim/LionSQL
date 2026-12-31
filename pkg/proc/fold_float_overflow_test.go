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

	// Normal integral float within int64 range should remain compact IntValue.
	lit := anyToLiteralExpr(float64(42))
	if lit == nil || lit.Val.Type != storage.TypeInt || lit.Val.IVal != 42 {
		t.Fatalf("expected IntValue(42), got %+v", lit)
	}
}
