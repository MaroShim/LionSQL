package runtime

import (
	"strconv"
	"testing"

	"lionsql/pkg/proc"
)

func TestSpUnprepareDeletesEntry(t *testing.T) {
	exec := NewExecutor(nil)
	exec.savePreparedStmt("1", &proc.Program{}, []string{"@a"})
	if len(exec.prepStmts) != 1 {
		t.Fatalf("expected 1 prepared stmt, got %d", len(exec.prepStmts))
	}
	exec.deletePreparedStmt("1")
	if len(exec.prepStmts) != 0 {
		t.Fatalf("expected prepared stmt map to be empty after delete, got %d", len(exec.prepStmts))
	}
}

func TestDynamicSQLCallDepthAndPrepLimit(t *testing.T) {
	exec := NewExecutor(nil)
	if _, err := exec.executeInTxChild(t.Context(), &proc.Program{}, nil, nil, nil, nil, 64); err == nil {
		t.Fatal("expected executeInTxChild at callDepth=64 to fail")
	}

	for i := 0; i < maxPreparedStmts; i++ {
		if err := exec.trySavePreparedStmt(strconv.Itoa(i), &proc.Program{}, nil); err != nil {
			t.Fatalf("unexpected error before cap at %d: %v", i, err)
		}
	}
	if err := exec.trySavePreparedStmt("overflow", &proc.Program{}, nil); err == nil {
		t.Fatal("expected trySavePreparedStmt beyond maxPreparedStmts to fail")
	}
}
