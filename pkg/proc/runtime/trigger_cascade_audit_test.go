package runtime_test

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestTrigger_InsertFailure_RollsBackInsertedRow(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	err := eng.CreateTable(&storage.TableSchema{
		Name: "items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
	})
	if err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	session, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer session.Close()

	// Create trigger that throws error
	trgSQL := `
CREATE TRIGGER trg_items_reject
ON items
AFTER INSERT
AS
BEGIN
    THROW 50001, 'Trigger intentionally rejected insert', 1;
END
`
	trgStmt, err := proc.ParseTrigger(trgSQL)
	if err != nil {
		t.Fatalf("ParseTrigger failed: %v", err)
	}
	trgProg, err := proc.CompileTrigger(trgStmt)
	if err != nil {
		t.Fatalf("CompileTrigger failed: %v", err)
	}

	cache := runtime.NewPlanCache()
	executor := runtime.NewExecutor(cache)
	executor.RegisterTrigger(trgStmt.Name, trgStmt.Table, trgStmt.Events[0], trgProg)

	// Procedure that performs the insert
	insertProcSQL := `
CREATE PROCEDURE sp_InsertItem
AS
BEGIN
    INSERT INTO items (id, name) VALUES (101, 'Book');
END
`
	insertStmt, err := proc.Parse(insertProcSQL)
	if err != nil {
		t.Fatalf("Parse insert proc failed: %v", err)
	}
	insertProg, err := proc.CompileProcedure(insertStmt)
	if err != nil {
		t.Fatalf("Compile insert proc failed: %v", err)
	}

	// Begin an explicit transaction
	tx, err := session.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	defer tx.Rollback()

	_, _, err = executor.RunInTx(insertProg, nil, tx, nil)
	if err == nil {
		t.Fatalf("expected trigger error on insert, got nil")
	}

	// The inserted row must NOT exist in the transaction workspace!
	rec, err := tx.Get("items", storage.IntValue(101))
	if err == nil && rec != nil {
		t.Fatalf("Atomicity violation: row id=101 was found in tx workspace after trigger failure!")
	}
}

func TestTrigger_PseudoTable_NotLeakedToChildProc(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	err := eng.CreateTable(&storage.TableSchema{
		Name: "items2",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	session, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer session.Close()

	cache := runtime.NewPlanCache()
	executor := runtime.NewExecutor(cache)

	// Register helper stored proc that queries "inserted" table
	helperSQL := `
CREATE PROCEDURE sp_helper
AS
BEGIN
    DECLARE @X INT;
    SET @X = (SELECT id FROM inserted);
END
`
	helperStmt, err := proc.Parse(helperSQL)
	if err != nil {
		t.Fatalf("Parse helper proc failed: %v", err)
	}
	helperProg, err := proc.CompileProcedure(helperStmt)
	if err != nil {
		t.Fatalf("Compile helper proc failed: %v", err)
	}
	cache.PutByName(helperStmt.Name, helperProg)

	// Trigger that calls sp_helper
	trgSQL := `
CREATE TRIGGER trg_call_helper
ON items2
AFTER INSERT
AS
BEGIN
    EXEC sp_helper;
END
`
	trgStmt, err := proc.ParseTrigger(trgSQL)
	if err != nil {
		t.Fatalf("ParseTrigger failed: %v", err)
	}
	trgProg, err := proc.CompileTrigger(trgStmt)
	if err != nil {
		t.Fatalf("CompileTrigger failed: %v", err)
	}
	executor.RegisterTrigger(trgStmt.Name, trgStmt.Table, trgStmt.Events[0], trgProg)

	insertProcSQL := `
CREATE PROCEDURE sp_DoInsert
AS
BEGIN
    INSERT INTO items2 (id) VALUES (1);
END
`
	insertStmt, err := proc.Parse(insertProcSQL)
	if err != nil {
		t.Fatalf("Parse insert proc failed: %v", err)
	}
	insertProg, err := proc.CompileProcedure(insertStmt)
	if err != nil {
		t.Fatalf("Compile insert proc failed: %v", err)
	}

	tx, err := session.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	defer tx.Rollback()

	// Executing insert triggers trg_call_helper -> EXEC sp_helper.
	// In sp_helper, "inserted" pseudo-table must NOT be found (table not found error).
	_, _, err = executor.RunInTx(insertProg, nil, tx, nil)
	if err == nil {
		t.Fatalf("expected error: 'inserted' pseudo-table leaked to child procedure sp_helper, but query succeeded!")
	}
}
