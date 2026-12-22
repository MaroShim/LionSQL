package execution_test

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"lionsql/pkg/execution"
	"lionsql/pkg/planner"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestBatch4A_JSONObjectAggAndJSONArrayAgg(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("failed to open memengine: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "kv_items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "grp", Type: storage.TypeVarChar},
			{Name: "k", Type: storage.TypeVarChar, Nullable: true},
			{Name: "v", Type: storage.TypeInt, Nullable: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("failed to create table: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("failed to begin tx: %v", err)
	}
	records := []storage.Record{
		{"id": storage.IntValue(1), "grp": storage.StringValue("a"), "k": storage.StringValue("x"), "v": storage.IntValue(10)},
		{"id": storage.IntValue(2), "grp": storage.StringValue("a"), "k": storage.StringValue("y"), "v": storage.NullValue(storage.TypeInt)},
		{"id": storage.IntValue(3), "grp": storage.StringValue("b"), "k": storage.StringValue("z"), "v": storage.IntValue(30)},
		{"id": storage.IntValue(4), "grp": storage.StringValue("c"), "k": storage.StringValue("n"), "v": storage.NullValue(storage.TypeInt)},
	}
	for _, r := range records {
		if err := tx.Insert("kv_items", r); err != nil {
			t.Fatalf("insert failed: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit failed: %v", err)
	}

	readTx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read tx failed: %v", err)
	}
	defer func() { _ = readTx.Rollback() }()

	p := planner.NewPlanner()
	q, err := p.ParseSelect(`SELECT grp, JSON_ARRAYAGG(k) AS arr, JSON_OBJECTAGG(k: v) AS obj_abs, JSON_OBJECTAGG(k: v NULL ON NULL) AS obj_null FROM kv_items GROUP BY grp ORDER BY grp`)
	if err != nil {
		t.Fatalf("ParseSelect failed: %v", err)
	}
	plan := p.BuildPlan(q, schema, 4)
	getTable := func(name string) (*storage.TableSchema, error) {
		return eng.GetTable(name)
	}
	iter, err := execution.BuildExecutorWithOptions(plan, readTx, getTable, execution.DefaultExecutorOptions())
	if err != nil {
		t.Fatalf("BuildExecutor failed: %v", err)
	}
	defer iter.Close()
	ctx := context.Background()
	if err := iter.Open(ctx); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	got := make(map[string]map[string]any)
	for {
		tup, err := iter.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next failed: %v", err)
		}
		grpVal := tup.Values[0].(string)
		got[grpVal] = map[string]any{
			"arr":      tup.Values[1],
			"obj_abs":  tup.Values[2],
			"obj_null": tup.Values[3],
		}
	}

	if len(got) != 3 {
		t.Fatalf("expected 3 groups, got %d: %#v", len(got), got)
	}

	var arrA []string
	if err := json.Unmarshal([]byte(got["a"]["arr"].(string)), &arrA); err != nil || len(arrA) != 2 {
		t.Fatalf("group a arr unexpected: %#v (%v)", got["a"]["arr"], err)
	}
	var objAbsA map[string]any
	if err := json.Unmarshal([]byte(got["a"]["obj_abs"].(string)), &objAbsA); err != nil || len(objAbsA) != 1 || objAbsA["x"] != float64(10) {
		t.Fatalf("group a obj_abs unexpected: %#v (%v)", got["a"]["obj_abs"], err)
	}
	var objNullA map[string]any
	if err := json.Unmarshal([]byte(got["a"]["obj_null"].(string)), &objNullA); err != nil || len(objNullA) != 2 || objNullA["y"] != nil {
		t.Fatalf("group a obj_null unexpected: %#v (%v)", got["a"]["obj_null"], err)
	}
	if got["c"]["obj_abs"] != nil {
		t.Fatalf("expected nil obj_abs for all-NULL group c, got %#v", got["c"]["obj_abs"])
	}
	var objNullC map[string]any
	if err := json.Unmarshal([]byte(got["c"]["obj_null"].(string)), &objNullC); err != nil || objNullC["n"] != nil {
		t.Fatalf("group c obj_null unexpected: %#v (%v)", got["c"]["obj_null"], err)
	}
}
