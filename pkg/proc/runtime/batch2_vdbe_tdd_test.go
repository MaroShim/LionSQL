package runtime

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestBatch2_VDBE_NegativeJumpTargetReturnsError(t *testing.T) {
	prog := &proc.Program{
		Name: "p_bad_jump",
		Constants: []storage.Value{
			storage.IntValue(1),
			storage.IntValue(2),
		},
		Instructions: []proc.Instruction{
			{Op: proc.OpLoadConst, A: 0, B: 0},
			{Op: proc.OpLoadConst, A: 1, B: 1},
			{Op: proc.OpJumpIfLtInt, A: 0, B: 1, C: -1},
			{Op: proc.OpReturn},
		},
	}

	eng := memengine.New()
	defer eng.Close()
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	vm := NewExecutor(nil)
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("VDBE panicked on invalid jump target instead of returning error: %v", r)
		}
	}()
	if _, err := vm.Run(prog, "", nil, sess); err == nil {
		t.Fatalf("expected error for invalid jump target -1, got nil")
	}
}
