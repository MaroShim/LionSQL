package runtime

import (
	"context"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestCoverageBoost_Runtime_HelpersAndContext(t *testing.T) {
	c := NewPlanCache()
	prog, err := proc.Compile("CREATE PROCEDURE sp_rt_cov AS BEGIN SELECT 1; END")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	c.PutByName("sp_rt_cov", prog)
	if len(c.Names()) == 0 {
		t.Fatalf("expected non-empty PlanCache.Names()")
	}

	exec := NewExecutor(c)
	exec.SetMaxConflictSpinRetries(7)
	if got := exec.MaxConflictSpinRetries(); got != 7 {
		t.Fatalf("expected MaxConflictSpinRetries=7, got %d", got)
	}
	exec.UnregisterUDF("nonexistent_udf")
	if p, _ := exec.getPreparedStmt("missing"); p != nil {
		t.Fatalf("expected missing prepared stmt")
	}

	// Context helpers.
	ctx := WithCallerUser(context.Background(), "alice")
	if CallerUserFromContext(ctx) != "alice" {
		t.Fatalf("CallerUserFromContext mismatch")
	}
	var affected int64
	ctx = WithDMLRowsAffectedOut(ctx, &affected)
	if out := DMLRowsAffectedOutFromContext(ctx); out == nil {
		t.Fatalf("expected non-nil DMLRowsAffectedOutFromContext")
	} else {
		*out = 5
	}
	if affected != 5 {
		t.Fatalf("expected affected=5, got %d", affected)
	}

	// ToStorageValue conversions.
	for _, in := range []any{nil, true, int(1), int32(2), int64(3), float32(1.5), float64(2.5), "str", []byte("b"), storage.IntValue(9)} {
		_ = ToStorageValue(in)
	}

	// storageDiv edge cases.
	if res, err := storageDiv(storage.IntValue(10), storage.IntValue(2)); err != nil || res.IVal != 5 {
		t.Fatalf("storageDiv(10,2): res=%v err=%v", res, err)
	}
	if _, err := storageDiv(storage.IntValue(10), storage.IntValue(0)); err == nil {
		t.Fatalf("expected div-by-zero error")
	}
	if res, err := storageDiv(storage.FloatValue(9.0), storage.FloatValue(2.0)); err != nil || res.FVal != 4.5 {
		t.Fatalf("storageDiv(9.0,2.0): res=%v err=%v", res, err)
	}
	if _, err := storageDiv(storage.FloatValue(9.0), storage.FloatValue(0.0)); err == nil {
		t.Fatalf("expected float div-by-zero error")
	}
	if res, err := storageDiv(storage.NullValue(storage.TypeInt), storage.IntValue(2)); err != nil || !res.IsNull {
		t.Fatalf("expected NULL on NULL dividend")
	}
}
