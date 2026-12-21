package runtime

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestVM_PlanCacheAndExecutorHelpers_Coverage(t *testing.T) {
	cache := NewPlanCache()
	prog := &proc.Program{
		Name:     "p_cov",
		VarSlots: map[string]int32{"x": 0},
	}
	cache.PutByName("p_cov", prog)
	if names := cache.Names(); len(names) != 1 || names[0] != "p_cov" {
		t.Fatalf("expected Names()=[p_cov], got %v", names)
	}
	cache.Invalidate("p_cov")
	if _, ok := cache.GetByName("p_cov"); ok {
		t.Fatalf("expected p_cov to be invalidated")
	}

	exec := NewExecutor(nil)
	exec.SetMaxConflictSpinRetries(7)
	if got := exec.MaxConflictSpinRetries(); got != 7 {
		t.Fatalf("expected MaxConflictSpinRetries=7, got %d", got)
	}
	exec.SetLastIdentity("t_cov", 99)
	if got, ok := exec.GetLastIdentity("t_cov"); !ok || got != 99 {
		t.Fatalf("expected GetLastIdentity=99, got %d (ok=%v)", got, ok)
	}
	exec.RegisterUDF("fn_cov", &proc.Program{Name: "fn_cov"})
	exec.UnregisterUDF("fn_cov")

	// bindParams coverage: __postgres_compat__, arithabort, __skip_row_maps__, identity, scope_identity, @ override
	frame := &VMFrame{
		prog: prog,
		regs: make([]storage.Value, 4),
		vars: make(map[string]storage.Value),
		slots: make([]storage.Value, 4),
	}
	frame.bindParams(map[string]any{
		"__postgres_compat__":     true,
		"arithabort":              "off",
		"__skip_row_maps__":       true,
		"__session_temp_tables__": map[string]string{"#t": "__tmp_1"},
		"identity":                int64(10),
		"scope_identity":          int64(20),
		"x":                       int64(1),
		"@x":                      int64(2),
	})
	if !frame.isPostgres || !frame.arithAbortOff || !frame.skipRowMaps {
		t.Fatalf("expected flags set from bindParams")
	}
	if frame.lastIdentity != 10 || frame.scopeIdentity != 20 {
		t.Fatalf("expected identity=10 scope_identity=20, got %d/%d", frame.lastIdentity, frame.scopeIdentity)
	}
	if frame.slots[0].IVal != 2 {
		t.Fatalf("expected @x=2 to override bare x=1 in slot 0, got %d", frame.slots[0].IVal)
	}
}
