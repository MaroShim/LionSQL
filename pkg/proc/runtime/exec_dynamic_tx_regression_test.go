package runtime

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestOpExecDynamic_PropagatesActiveTxAndTranCount(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "dyn_tx_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	exec := NewExecutor(NewPlanCache())
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	// Seed a transaction, run a child program that rolls back and opens a fresh ActiveTx,
	// and verify executeInTxChild returns the new ActiveTx/TranCount that OpExecDynamic adopts.
	parentTx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if err := parentTx.Insert("dyn_tx_tbl", storage.Record{"id": storage.IntValue(1)}); err != nil {
		t.Fatalf("insert 1: %v", err)
	}

	childProg, err := proc.Compile("CREATE PROCEDURE sp_child_rb AS BEGIN ROLLBACK TRANSACTION; END")
	if err != nil {
		t.Fatalf("Compile child: %v", err)
	}
	res, err := exec.executeInTxChild(t.Context(), childProg, nil, parentTx, sess, nil, 1)
	if err != nil {
		t.Fatalf("executeInTxChild: %v", err)
	}
	if res == nil {
		t.Fatalf("expected non-nil result")
	}
	if res.ActiveTx == parentTx {
		t.Fatalf("expected child ROLLBACK not to leave parentTx as ActiveTx")
	}
	if res.TranCount != 0 {
		t.Fatalf("expected TranCount=0 after child ROLLBACK, got %d", res.TranCount)
	}
	if res.ActiveTx != nil {
		_ = res.ActiveTx.Rollback()
	}

	rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx verify: %v", err)
	}
	defer rtx.Rollback()
	if _, err := rtx.Get("dyn_tx_tbl", storage.IntValue(1)); err == nil {
		t.Fatalf("expected row 1 to be rolled back")
	}
}
