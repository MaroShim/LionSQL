package runtime

import (
	"context"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestRuntime_ExtractAmbientDMLKey_And_Hooks(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	_ = eng.CreateTable(&storage.TableSchema{
		Name: "acct",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "bal", Type: storage.TypeInt},
		},
	})

	exec := NewExecutor(nil)
	exec.SetTableGetter(func(name string) (*storage.TableSchema, error) {
		return eng.GetTable(name)
	})
	rlq := storage.NewRowLockQueue()
	exec.SetRowLockQueue(rlq)
	exec.SetConflictRetryHook(func(ConflictRetryEvent) {})

	// 1. Nil program
	if _, _, ok := exec.extractAmbientDMLKey(nil, nil, nil); ok {
		t.Fatalf("expected false for nil program")
	}

	// 2. Program with literal WHERE PK
	progLit, err := proc.Compile(`UPDATE acct SET bal = 10 WHERE id = 7`)
	if err != nil {
		t.Fatalf("compile literal: %v", err)
	}
	tbl, pk, ok := exec.extractAmbientDMLKey(progLit, nil, nil)
	if !ok || tbl != "acct" || string(pk) != "7" {
		t.Fatalf("literal extract = (%q, %q, %v), want (acct, 7, true)", tbl, string(pk), ok)
	}

	// 3. Stored proc with @id parameter via paramMap AND ProgramExecEnv
	progParam, err := proc.Compile(`
		CREATE PROCEDURE sp_upd_acct @id INT AS
		BEGIN
			UPDATE acct SET bal = bal + 1 WHERE id = @id;
		END
	`)
	if err != nil {
		t.Fatalf("compile proc: %v", err)
	}
	tbl, pk, ok = exec.extractAmbientDMLKey(progParam, map[string]any{"@id": int64(42)}, nil)
	if !ok || tbl != "acct" || string(pk) != "42" {
		t.Fatalf("paramMap extract = (%q, %q, %v), want (acct, 42, true)", tbl, string(pk), ok)
	}

	env := &ProgramExecEnv{
		ParamSlots:  []int32{progParam.ResolveVarSlot("@id")},
		ParamValues: []storage.Value{storage.IntValue(99)},
	}
	tbl, pk, ok = exec.extractAmbientDMLKey(progParam, nil, env)
	if !ok || tbl != "acct" || string(pk) != "99" {
		t.Fatalf("env extract = (%q, %q, %v), want (acct, 99, true)", tbl, string(pk), ok)
	}

	// NULL param should not extract a key
	envNull := &ProgramExecEnv{
		ParamSlots:  []int32{progParam.ResolveVarSlot("@id")},
		ParamValues: []storage.Value{storage.NullValue(storage.TypeInt)},
	}
	if _, _, ok := exec.extractAmbientDMLKey(progParam, nil, envNull); ok {
		t.Fatalf("expected false for NULL PK param")
	}

	// RunContextWithEnv with hot RowLockQueue to cover AcquireIfContended + MarkHot path
	rlq.MarkHot("acct", []byte("99"))
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	if _, err := exec.RunContextWithEnv(context.Background(), progParam, "sp_upd_acct", env, sess, storage.TxOptions{}); err != nil {
		t.Fatalf("RunContextWithEnv with hot queue: %v", err)
	}

	// Context helpers
	ctx := WithTableResolver(context.Background(), func(s string) string { return s })
	tt := map[string][]map[string]any{"tmp": {{"a": 1}}}
	ctx = WithTransientTables(ctx, tt)
	if got := TransientTablesFromContext(ctx); len(got["tmp"]) != 1 {
		t.Fatalf("TransientTablesFromContext mismatch: %+v", got)
	}
	if got := TransientTablesFromContext(context.Background()); got != nil {
		t.Fatalf("expected nil transient tables on plain context")
	}
}

func TestRuntime_ExecInsertSelect_ExecInsertExec_And_Truncate(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	_ = eng.CreateTable(&storage.TableSchema{
		Name: "dst_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeVarChar},
		},
	})

	cache := NewPlanCache()
	exec := NewExecutor(cache)
	exec.SetTableGetter(func(name string) (*storage.TableSchema, error) {
		return eng.GetTable(name)
	})
	exec.SetQueryExecutor(func(ctx context.Context, query string, tx storage.Transaction, vars map[string]storage.Value) ([]map[string]any, []string, error) {
		return []map[string]any{
			{"id": int64(1), "val": "one"},
			{"id": int64(2), "val": "two"},
		}, []string{"id", "val"}, nil
	})

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	// 1. INSERT INTO ... SELECT via VDBE
	progInsSel, err := proc.Compile(`INSERT INTO dst_tbl (id, val) SELECT 1, 'one'`)
	if err != nil {
		t.Fatalf("compile INSERT SELECT: %v", err)
	}
	res, err := exec.Run(progInsSel, "ins_sel", nil, sess)
	if err != nil {
		t.Fatalf("Run INSERT SELECT: %v", err)
	}
	if res.RowsAffected != 2 {
		t.Fatalf("RowsAffected = %d, want 2", res.RowsAffected)
	}

	// 2. execTruncate inside an active transaction
	txTrunc, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx for truncate: %v", err)
	}
	fTrunc := exec.newFrame(&proc.Program{}, txTrunc)
	if err := fTrunc.execTruncate("dst_tbl"); err != nil {
		exec.releaseFrame(fTrunc)
		_ = txTrunc.Rollback()
		t.Fatalf("execTruncate: %v", err)
	}
	exec.releaseFrame(fTrunc)
	if err := txTrunc.Commit(); err != nil {
		t.Fatalf("Commit truncate: %v", err)
	}

	// 3. INSERT INTO ... EXEC sp_src via VDBE
	progSrc, err := proc.Compile(`CREATE PROCEDURE sp_src AS BEGIN SELECT 10 AS id, 'ten' AS val; END`)
	if err != nil {
		t.Fatalf("compile sp_src: %v", err)
	}
	cache.PutByName("sp_src", progSrc)

	progInsExec, err := proc.Compile(`INSERT INTO dst_tbl (id, val) EXEC sp_src`)
	if err != nil {
		t.Fatalf("compile INSERT EXEC: %v", err)
	}
	resExec, err := exec.Run(progInsExec, "ins_exec", nil, sess)
	if err != nil {
		t.Fatalf("Run INSERT EXEC: %v", err)
	}
	if resExec.RowsAffected != 1 {
		t.Fatalf("INSERT EXEC RowsAffected = %d, want 1", resExec.RowsAffected)
	}

	// 4. Direct execTruncate nil-tx error guard
	f := exec.newFrame(&proc.Program{}, nil)
	defer exec.releaseFrame(f)
	if err := f.execTruncate("dst_tbl"); err == nil {
		t.Fatalf("expected error on execTruncate with nil tx")
	}
}
