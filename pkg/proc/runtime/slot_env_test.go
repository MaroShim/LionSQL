package runtime

import (
	"context"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestExecutor_RunContextWithEnv_SlotsNullDefaultAndFrameReset(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	prog, err := proc.Compile(`
		CREATE PROCEDURE sp_slot_env_test @a INT, @b VARCHAR(20) = 'def_b' AS
		BEGIN
			SELECT @a AS a, @b AS b, DB_NAME() AS db;
		END
	`)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}

	exec := NewExecutor(nil)
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	slots := prog.ResolvePositionalParamSlots(1, []string{"@a"})
	env := &ProgramExecEnv{
		IsPostgres:        true,
		IdentityInsertAll: true,
		CurrentDatabase:   "salesdb",
		ParamSlots:        slots,
		ParamValues:       []storage.Value{storage.IntValue(42)},
	}
	res, err := exec.RunContextWithEnv(context.Background(), prog, "sp_slot_env_test", env, sess, storage.TxOptions{})
	if err != nil {
		t.Fatalf("RunContextWithEnv failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	if got := res.Rows[0]["a"]; got != int64(42) {
		t.Fatalf("row a = %#v, want 42", got)
	}
	if got := res.Rows[0]["b"]; got != "def_b" {
		t.Fatalf("row b (default) = %#v, want def_b", got)
	}
	if got := res.Rows[0]["db"]; got != "salesdb" {
		t.Fatalf("row db = %#v, want salesdb", got)
	}

	// Second execution with NULL and unmapped (-1) slot must not leak previous CurrentDatabase or values.
	env2 := &ProgramExecEnv{
		ParamSlots:  []int32{prog.ResolveVarSlot("@a"), -1},
		ParamValues: []storage.Value{storage.NullValue(storage.TypeInt), storage.IntValue(999)},
	}
	res2, err := exec.RunContextWithEnv(context.Background(), prog, "sp_slot_env_test", env2, sess, storage.TxOptions{})
	if err != nil {
		t.Fatalf("second RunContextWithEnv failed: %v", err)
	}
	if len(res2.Rows) != 1 {
		t.Fatalf("expected 1 row on second run, got %d", len(res2.Rows))
	}
	if res2.Rows[0]["a"] != nil {
		t.Fatalf("expected NULL for a, got %#v", res2.Rows[0]["a"])
	}
	if res2.Rows[0]["db"] == "salesdb" {
		t.Fatalf("expected CurrentDatabase reset on frame reuse, still got salesdb")
	}

	// Also verify ExecuteInTxWithEnvContext inside an explicit transaction.
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	resTx, err := exec.ExecuteInTxWithEnvContext(context.Background(), prog, env, tx, sess)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("ExecuteInTxWithEnvContext failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if len(resTx.Rows) != 1 || resTx.Rows[0]["a"] != int64(42) {
		t.Fatalf("unexpected tx result: %+v", resTx.Rows)
	}
}
