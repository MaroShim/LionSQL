package runtime

import (
	"strings"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestVDBE_VM_RegisterBounds_NoPanic(t *testing.T) {
	e := NewExecutor(nil)

	// Program declares only 2 registers, but instruction writes to register 50
	prog := &proc.Program{
		NumRegisters: 2,
		Constants:    []storage.Value{storage.IntValue(42)},
		Instructions: []proc.Instruction{
			{Op: proc.OpLoadConst, A: 50, B: 0},
			{Op: proc.OpReturn, A: 50},
		},
	}

	frame := e.newFrame(prog, nil)
	defer e.releaseFrame(frame)

	res, err := frame.Execute(0)
	if err != nil {
		t.Fatalf("Expected execution to succeed with auto-bounded registers, got err: %v", err)
	}
	if res != int64(42) {
		t.Fatalf("Expected return value 42, got %v", res)
	}
}

func TestVDBE_VM_MaxRegistersLimit(t *testing.T) {
	e := NewExecutor(nil)

	// Huge declared register count must be capped at MaxRegistersPerFrame (65536)
	prog := &proc.Program{
		NumRegisters: 2_000_000,
		Instructions: []proc.Instruction{
			{Op: proc.OpHalt},
		},
	}

	frame := e.newFrame(prog, nil)
	defer e.releaseFrame(frame)

	if len(frame.regs) > 65536+8 {
		t.Fatalf("Frame registers exceeded MaxRegistersPerFrame: got %d", len(frame.regs))
	}
}

func TestVDBE_VM_InvalidJumpTarget_NoPanic(t *testing.T) {
	e := NewExecutor(nil)

	// Invalid negative jump target
	prog := &proc.Program{
		NumRegisters: 4,
		Instructions: []proc.Instruction{
			{Op: proc.OpJump, B: -5},
		},
	}

	frame := e.newFrame(prog, nil)
	defer e.releaseFrame(frame)

	_, err := frame.Execute(0)
	if err == nil {
		t.Fatalf("Expected error on invalid jump target, got nil")
	}
	if !strings.Contains(err.Error(), "invalid jump target") && !strings.Contains(err.Error(), "panic") {
		t.Fatalf("Expected invalid jump target or panic recovery message, got: %v", err)
	}
}
