package runtime

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestBatch2_VDBE_SavepointWithoutTx_ExecDynamicWithoutExecutor_SpPrepareDefault(t *testing.T) {
	t.Run("savepoint_without_tx_no_panic", func(t *testing.T) {
		prog, err := proc.Compile("CREATE PROCEDURE p_sp_no_tx AS BEGIN SAVE TRANSACTION sp1; END")
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		exec := NewExecutor(NewPlanCache())
		if _, err := exec.ExecuteInTx(prog, nil, nil, nil); err == nil {
			t.Fatalf("expected error for SAVEPOINT without active transaction")
		}
	})

	t.Run("exec_dynamic_without_executor_no_panic", func(t *testing.T) {
		prog, err := proc.Compile("CREATE PROCEDURE p_exec_dyn AS BEGIN DECLARE @s VARCHAR(20); SET @s = 'SELECT 1'; EXEC(@s); END")
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		frame := &VMFrame{
			prog: prog,
			regs: make([]storage.Value, 16),
		}
		if _, err := frame.Execute(0); err == nil {
			t.Fatalf("expected error for OpExecDynamic with nil executor")
		}
	})

	t.Run("sp_prepare_default_arg_no_panic", func(t *testing.T) {
		prog, err := proc.Compile("CREATE PROCEDURE p_sp_prep_def AS BEGIN DECLARE @h INT; EXEC sp_prepare @h OUT, DEFAULT, 'SELECT 1'; END")
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		exec := NewExecutor(NewPlanCache())
		if _, err := exec.ExecuteInTx(prog, nil, nil, nil); err != nil {
			t.Fatalf("ExecuteInTx failed: %v", err)
		}
	})
}
