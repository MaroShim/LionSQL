package runtime

import (
	"fmt"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestBatch4B_VDBECatchEscapeExecDynamicLimitAndNotBetween(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "b4_items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "score", Type: storage.TypeInt, Nullable: true},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_score", Columns: []string{"score"}},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	for _, r := range []storage.Record{
		{"id": storage.IntValue(1), "score": storage.IntValue(5)},
		{"id": storage.IntValue(2), "score": storage.IntValue(15)},
		{"id": storage.IntValue(3), "score": storage.IntValue(25)},
	} {
		if err := tx.Insert("b4_items", r); err != nil {
			t.Fatalf("Insert: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	exec := NewExecutor(NewPlanCache())
	exec.SetTableGetter(func(name string) (*storage.TableSchema, error) {
		return eng.GetTable(name)
	})

	runScript := func(sql string) (*ExecutionResult, error) {
		prog, err := proc.Compile(sql)
		if err != nil {
			t.Fatalf("Compile(%q): %v", sql, err)
		}
		return exec.Run(prog, "b4_test", nil, sess)
	}

	parsedRet42, err := proc.Parse("CREATE PROCEDURE p_ret_42 AS BEGIN RETURN 42; END")
	if err != nil {
		t.Fatalf("Parse p_ret_42: %v", err)
	}
	progRet42, err := proc.CompileProcedure(parsedRet42)
	if err != nil {
		t.Fatalf("CompileProcedure p_ret_42: %v", err)
	}
	exec.SetProcedureGetter(func(name string) (*proc.Program, error) {
		if name == "p_ret_42" {
			return progRet42, nil
		}
		return nil, fmt.Errorf("procedure %q not found", name)
	})

	runProc := func(sql string) (*ExecutionResult, error) {
		parsed, err := proc.Parse(sql)
		if err != nil {
			t.Fatalf("Parse(%q): %v", sql, err)
		}
		prog, err := proc.CompileProcedure(parsed)
		if err != nil {
			t.Fatalf("CompileProcedure(%q): %v", sql, err)
		}
		return exec.Run(prog, "b4_proc", nil, sess)
	}

	// 1. BREAK escaping TRY block must pop catch handler so subsequent RAISERROR propagates uncaught
	_, err = runProc(`CREATE PROCEDURE p_b4_break AS BEGIN
DECLARE @i INT = 0;
WHILE @i < 1
BEGIN
  BEGIN TRY
    BREAK;
  END TRY
  BEGIN CATCH
    SELECT 1;
  END CATCH;
  SET @i = @i + 1;
END;
RAISERROR('after_break', 16, 1);
END`)
	if err == nil {
		t.Fatalf("expected uncaught RAISERROR after BREAK escaped TRY block, got nil")
	}

	// 2. GOTO escaping TRY block must pop catch handler so subsequent RAISERROR propagates uncaught
	_, err = runProc(`CREATE PROCEDURE p_b4_goto AS BEGIN
BEGIN TRY
  GOTO escaped_lbl;
END TRY
BEGIN CATCH
  SELECT 1;
END CATCH;
escaped_lbl:
RAISERROR('after_goto', 16, 1);
END`)
	if err == nil {
		t.Fatalf("expected uncaught RAISERROR after GOTO escaped TRY block, got nil")
	}

	// 3. EXEC @rc = ('BEGIN RETURN 42; END')
	resDyn, err := runProc(`CREATE PROCEDURE p_b4_exec_dyn AS BEGIN DECLARE @rc INT = 0; EXEC @rc = ('BEGIN RETURN 42; END'); SELECT @rc AS rc; END`)
	if err != nil {
		t.Fatalf("EXEC @rc = (...) failed: %v", err)
	}
	if len(resDyn.ResultSets) == 0 || len(resDyn.ResultSets[0].Rows) != 1 || resDyn.ResultSets[0].Rows[0]["rc"] != int64(42) {
		t.Fatalf("expected rc=42, got %#v", resDyn.ResultSets)
	}

	// 4. tryPointLookup with LIMIT 0 / OFFSET 1 must return 0 rows
	resLim0, err := runScript(`SELECT id FROM b4_items WHERE id = 1 LIMIT 0;`)
	if err != nil {
		t.Fatalf("LIMIT 0 query failed: %v", err)
	}
	if len(resLim0.ResultSets) > 0 && len(resLim0.ResultSets[0].Rows) != 0 {
		t.Fatalf("expected 0 rows for WHERE id = 1 LIMIT 0, got %d", len(resLim0.ResultSets[0].Rows))
	}
	resOff1, err := runScript(`SELECT id FROM b4_items WHERE id = 1 LIMIT 1 OFFSET 1;`)
	if err != nil {
		t.Fatalf("OFFSET 1 query failed: %v", err)
	}
	if len(resOff1.ResultSets) > 0 && len(resOff1.ResultSets[0].Rows) != 0 {
		t.Fatalf("expected 0 rows for WHERE id = 1 LIMIT 1 OFFSET 1, got %d", len(resOff1.ResultSets[0].Rows))
	}

	// 5. DELETE FROM t WHERE idx_col NOT BETWEEN 10 AND 20
	if _, err := runScript(`DELETE FROM b4_items WHERE score NOT BETWEEN 10 AND 20;`); err != nil {
		t.Fatalf("DELETE NOT BETWEEN failed: %v", err)
	}
	resAfterDel, err := runScript(`SELECT id FROM b4_items;`)
	if err != nil {
		t.Fatalf("SELECT after DELETE failed: %v", err)
	}
	if len(resAfterDel.ResultSets) == 0 || len(resAfterDel.ResultSets[0].Rows) != 1 || resAfterDel.ResultSets[0].Rows[0]["id"] != int64(2) {
		t.Fatalf("expected only id=2 (score=15) remaining, got %#v", resAfterDel.ResultSets)
	}
}
