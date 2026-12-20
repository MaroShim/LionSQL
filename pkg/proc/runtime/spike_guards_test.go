package runtime

import (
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
