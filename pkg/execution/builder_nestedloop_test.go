package execution

import (
	"context"
	"io"
	"testing"

	"lionsql/pkg/planner"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestBuildExecutor_NestedLoopFallback_PreservesInnerFilterCond(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	_ = eng.CreateTable(&storage.TableSchema{
		Name: "nl_outer",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	})
	_ = eng.CreateTable(&storage.TableSchema{
		Name: "nl_inner",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "outer_id", Type: storage.TypeInt},
			{Name: "active", Type: storage.TypeInt},
		},
	})

	sess, _ := eng.NewSession()
	defer sess.Close()
	tx, _ := sess.BeginTx(storage.TxOptions{})
	_ = tx.Insert("nl_outer", storage.Record{"id": storage.IntValue(1)})
	_ = tx.Insert("nl_inner", storage.Record{"id": storage.IntValue(10), "outer_id": storage.IntValue(1), "active": storage.IntValue(0)})
	_ = tx.Insert("nl_inner", storage.Record{"id": storage.IntValue(11), "outer_id": storage.IntValue(1), "active": storage.IntValue(1)})
	_ = tx.Commit()

	readTx, _ := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	defer readTx.Rollback()

	// NodeNestedLoop with unindexed inner table -> triggers HashJoin fallback, must apply FilterCond ("active = 1")
	plan := &planner.PlanNode{
		Type:     planner.NodeNestedLoop,
		JoinType: "INNER",
		JoinCond: "nl_outer.id = nl_inner.outer_id",
		Children: []*planner.PlanNode{
			{Type: planner.NodeTableScan, Relation: "nl_outer"},
			{Type: planner.NodeTableScan, Relation: "nl_inner", FilterCond: "active = 1"},
		},
	}

	exec, err := BuildExecutorWithOptions(plan, readTx, eng.GetTable, DefaultExecutorOptions())
	if err != nil {
		t.Fatalf("BuildExecutorWithOptions: %v", err)
	}
	ctx := context.Background()
	if err := exec.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer exec.Close()

	var count int
	for {
		_, err := exec.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		count++
	}
	if count != 1 {
		t.Fatalf("expected 1 row matching inner FilterCond active=1, got %d", count)
	}
}
