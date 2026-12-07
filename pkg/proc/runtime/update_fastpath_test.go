package runtime

import (
	"math"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func setupUpdateFastPathEngine(t *testing.T) (storage.Engine, *Executor) {
	t.Helper()
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("memengine.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	err := eng.CreateTable(&storage.TableSchema{
		Name: "accounts",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "bal", Type: storage.TypeInt, Nullable: true},
			{Name: "note", Type: storage.TypeVarChar, Nullable: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	_ = tx.Insert("accounts", storage.Record{
		"id":   storage.IntValue(1),
		"bal":  storage.IntValue(100),
		"note": storage.StringValue("init"),
	})
	_ = tx.Insert("accounts", storage.Record{
		"id":   storage.IntValue(2),
		"bal":  storage.NullValue(storage.TypeInt),
		"note": storage.StringValue("null_bal"),
	})
	_ = tx.Insert("accounts", storage.Record{
		"id":   storage.IntValue(3),
		"bal":  storage.IntValue(math.MaxInt64),
		"note": storage.StringValue("max"),
	})
	if err := tx.Commit(); err != nil {
		t.Fatalf("seed Commit failed: %v", err)
	}
	_ = sess.Close()

	exec := NewExecutor(NewPlanCache())
	exec.SetTableGetter(eng.GetTable)
	return eng, exec
}

func TestExecUpdateWhere_ZeroMapFastPath_ArithmeticNullSchemaAndOverflow(t *testing.T) {
	eng, exec := setupUpdateFastPathEngine(t)

	// Test both compiled OpUpdate and OpUpdateWhere (which hits execUpdateWhere + FastUpdate).
	sqlSrc := `UPDATE accounts SET bal = bal + @delta, note = @note WHERE id = @id;`
	compiledProg, err := proc.Compile(sqlSrc)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}

	prog := &proc.Program{Name: "sp_upd"}
	var compiledDML *proc.DMLData
	for i := range compiledProg.Instructions {
		if compiledProg.Instructions[i].Op == proc.OpUpdate || compiledProg.Instructions[i].Op == proc.OpUpdateWhere {
			compiledDML = compiledProg.AuxData[compiledProg.Instructions[i].Aux].(*proc.DMLData)
			break
		}
	}
	if compiledDML == nil {
		t.Fatalf("expected DMLData in compiled program")
	}
	// Construct OpUpdateWhere using the compiled Assignments + WhereExpr to exercise execUpdateWhere.
	whereExpr := compiledDML.WhereExpr
	if whereExpr == nil && compiledDML.WhereCol != "" && compiledDML.WhereVal != nil {
		whereExpr = &proc.BinaryExpr{
			Left:  &proc.ColumnRefExpr{Name: compiledDML.WhereCol},
			Op:    proc.TokenEq,
			Right: compiledDML.WhereVal,
		}
	}
	auxIdx := prog.AddAux(&proc.DMLData{
		Table:       compiledDML.Table,
		Assignments: compiledDML.Assignments,
		WhereExpr:   whereExpr,
	})
	prog.Instructions = []proc.Instruction{
		{Op: proc.OpUpdateWhere, Aux: auxIdx},
		{Op: proc.OpHalt},
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	// 1. Normal arithmetic + direct string update.
	res, err := exec.Run(prog, "sp_upd", map[string]any{"@id": int64(1), "@delta": int64(25), "@note": "ok1"}, sess)
	if err != nil {
		t.Fatalf("Run 1 failed: %v", err)
	}
	if res.RowsAffected != 1 {
		t.Fatalf("expected RowsAffected=1, got %d", res.RowsAffected)
	}

	// Verify FastUpdate plan was cached and marked Supported.
	var cachedDML *proc.DMLData
	for i := range prog.Instructions {
		if prog.Instructions[i].Op == proc.OpUpdateWhere {
			cachedDML = prog.AuxData[prog.Instructions[i].Aux].(*proc.DMLData)
			break
		}
	}
	if cachedDML == nil {
		t.Fatalf("expected OpUpdateWhere instruction in prog (got %d insts)", len(prog.Instructions))
	}
	if cachedDML.FastUpdate.Load() == nil || !cachedDML.FastUpdate.Load().Supported {
		t.Fatalf("expected FastUpdate plan to be cached and Supported=true (plan=%+v, where=%T, assign0=%T)",
			cachedDML.FastUpdate.Load(), cachedDML.WhereExpr, cachedDML.Assignments[0].Value)
	}

	// Verify updated row values.
	tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx read failed: %v", err)
	}
	row1, err := tx.GetRow("accounts", storage.IntValue(1))
	_ = tx.Rollback()
	if err != nil {
		t.Fatalf("GetRow(1) failed: %v", err)
	}
	if row1.Values[1].IVal != 125 || row1.Values[2].SVal != "ok1" {
		t.Fatalf("unexpected row1 values: %+v", row1.Values)
	}

	// 2. SQL NULL propagation: NULL + 10 == NULL.
	if _, err := exec.Run(prog, "sp_upd", map[string]any{"@id": int64(2), "@delta": int64(10), "@note": "still_null"}, sess); err != nil {
		t.Fatalf("Run NULL propagation failed: %v", err)
	}
	tx, _ = sess.BeginTx(storage.TxOptions{ReadOnly: true})
	row2, err := tx.GetRow("accounts", storage.IntValue(2))
	_ = tx.Rollback()
	if err != nil {
		t.Fatalf("GetRow(2) failed: %v", err)
	}
	if !row2.Values[1].IsNull || row2.Values[2].SVal != "still_null" {
		t.Fatalf("expected bal=NULL and note='still_null', got %+v", row2.Values)
	}

	// 3. Missing PK returns 0 rows affected without error.
	resMiss, err := exec.Run(prog, "sp_upd", map[string]any{"@id": int64(999), "@delta": int64(5), "@note": "miss"}, sess)
	if err != nil {
		t.Fatalf("Run missing PK failed: %v", err)
	}
	if resMiss.RowsAffected != 0 {
		t.Fatalf("expected RowsAffected=0 for missing PK, got %d", resMiss.RowsAffected)
	}

	// 4. Schema generation bump invalidates old FastUpdate plan and rebuilds cleanly.
	if err := eng.AddColumn("accounts", &storage.Column{Name: "extra", Type: storage.TypeInt, Nullable: true}); err != nil {
		t.Fatalf("AddColumn failed: %v", err)
	}
	oldPlan := cachedDML.FastUpdate.Load()
	if _, err := exec.Run(prog, "sp_upd", map[string]any{"@id": int64(1), "@delta": int64(-5), "@note": "after_ddl"}, sess); err != nil {
		t.Fatalf("Run after AddColumn failed: %v", err)
	}
	newPlan := cachedDML.FastUpdate.Load()
	if newPlan == oldPlan || (newPlan.SchemaGen == oldPlan.SchemaGen && newPlan.NumCols == oldPlan.NumCols) {
		t.Fatalf("expected FastUpdate plan to rebuild after AddColumn schema bump")
	}
	tx, _ = sess.BeginTx(storage.TxOptions{ReadOnly: true})
	row1After, err := tx.GetRow("accounts", storage.IntValue(1))
	_ = tx.Rollback()
	if err != nil {
		t.Fatalf("GetRow(1) after DDL failed: %v", err)
	}
	if row1After.Values[1].IVal != 120 || row1After.Values[2].SVal != "after_ddl" {
		t.Fatalf("unexpected row1After values: %+v", row1After.Values)
	}

	// 5. Overflow falls back to standard path and returns overflow error without corrupting row.
	if _, err := exec.Run(prog, "sp_upd", map[string]any{"@id": int64(3), "@delta": int64(1), "@note": "ovf"}, sess); err == nil {
		t.Fatalf("expected arithmetic overflow error for MaxInt64 + 1")
	}
}
