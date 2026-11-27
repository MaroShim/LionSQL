package execution

import (
	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"testing"
)

// TestEval_DecimalModulo_PrecisionAndZeroGuard verifies that Decimal modulo operations (% / TokenPercent)
// calculate exact remainder without returning silent nil or failing, and fail-closed on division by zero ([AUDIT-LIKE-BRACKET-DECIMAL-MODULO-FAILSAFE-1]).
func TestEval_DecimalModulo_PrecisionAndZeroGuard(t *testing.T) {
	// 1. Exact decimal modulo: 10.5 % 3.0 = 1.5
	d10_5, err := storage.ParseDecimal("10.5")
	if err != nil {
		t.Fatalf("ParseDecimal 10.5 failed: %v", err)
	}
	d3_0, err := storage.ParseDecimal("3.0")
	if err != nil {
		t.Fatalf("ParseDecimal 3.0 failed: %v", err)
	}

	binExpr := &proc.BinaryExpr{
		Left:  &proc.LiteralExpr{Val: storage.DecimalValueFromDecimal(d10_5)},
		Op:    proc.TokenPercent,
		Right: &proc.LiteralExpr{Val: storage.DecimalValueFromDecimal(d3_0)},
	}

	res, ok := evalTupleBinaryExprWithContext(Tuple{}, binExpr, nil, nil)
	if !ok {
		t.Fatalf("evalTupleBinaryExprWithContext failed (returned ok=false) for Decimal %%")
	}
	decRes, isDec := res.(storage.Decimal)
	if !isDec {
		t.Fatalf("expected storage.Decimal result, got %T: %v", res, res)
	}
	if decRes.String() != "1.5" {
		t.Fatalf("expected 10.5 %% 3.0 = 1.5, got %s", decRes.String())
	}

	// 2. Decimal modulo by zero: 10.5 % 0.0 must return error
	d0_0, _ := storage.ParseDecimal("0.0")
	zeroExpr := &proc.BinaryExpr{
		Left:  &proc.LiteralExpr{Val: storage.DecimalValueFromDecimal(d10_5)},
		Op:    proc.TokenPercent,
		Right: &proc.LiteralExpr{Val: storage.DecimalValueFromDecimal(d0_0)},
	}

	resZero, okZero := evalTupleBinaryExprWithContext(Tuple{}, zeroExpr, nil, nil)
	if !okZero {
		t.Fatalf("expected okZero=true with error result, got okZero=false")
	}
	if _, isErr := resZero.(error); !isErr {
		t.Fatalf("expected division by zero error, got %v", resZero)
	}
}
