package proc

import (
	"math"
	"testing"

	"lionsql/pkg/storage"
)

func TestEvalRowExpr_BigintModuloAndDivPrecision(t *testing.T) {
	row := map[string]any{
		"c3": int64(9223372036854775806), // math.MaxInt64 - 1 (> 2^53)
		"c4": int64(math.MaxInt64),
	}

	modExpr := &BinaryExpr{
		Left:  &ColumnRefExpr{Name: "c3"},
		Op:    TokenPercent,
		Right: &LiteralExpr{Val: storage.IntValue(6)},
	}
	res, err := EvalRowExpr(modExpr, row, nil)
	if err != nil {
		t.Fatalf("EvalRowExpr mod failed: %v", err)
	}
	if res != int64(0) {
		t.Fatalf("expected 9223372036854775806 %% 6 == 0, got %v (%T)", res, res)
	}

	modMaxExpr := &BinaryExpr{
		Left:  &ColumnRefExpr{Name: "c4"},
		Op:    TokenPercent,
		Right: &LiteralExpr{Val: storage.IntValue(6)},
	}
	resMax, err := EvalRowExpr(modMaxExpr, row, nil)
	if err != nil {
		t.Fatalf("EvalRowExpr max mod failed: %v", err)
	}
	if resMax != int64(1) {
		t.Fatalf("expected 9223372036854775807 %% 6 == 1, got %v (%T)", resMax, resMax)
	}

	divExpr := &BinaryExpr{
		Left:  &ColumnRefExpr{Name: "c3"},
		Op:    TokenDiv,
		Right: &LiteralExpr{Val: storage.IntValue(6)},
	}
	resDiv, err := EvalRowExpr(divExpr, row, nil)
	if err != nil {
		t.Fatalf("EvalRowExpr div failed: %v", err)
	}
	if resDiv != int64(1537228672809129301) {
		t.Fatalf("expected 9223372036854775806 DIV 6 == 1537228672809129301, got %v (%T)", resDiv, resDiv)
	}
}
