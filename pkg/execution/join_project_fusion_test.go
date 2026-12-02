package execution_test

import (
	"context"
	"io"
	"testing"

	"lionsql/pkg/execution"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func setupJoinFusionTestData(t *testing.T) (storage.Session, *storage.TableSchema, *storage.TableSchema) {
	t.Helper()
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	ordersSchema := &storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "user_id", Type: storage.TypeInt},
			{Name: "amount", Type: storage.TypeInt},
		},
	}
	usersSchema := &storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(ordersSchema); err != nil {
		t.Fatalf("create orders failed: %v", err)
	}
	if err := eng.CreateTable(usersSchema); err != nil {
		t.Fatalf("create users failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("begin tx failed: %v", err)
	}
	for _, r := range []storage.Row{
		{Values: []storage.Value{storage.IntValue(1), storage.IntValue(10), storage.IntValue(100)}},
		{Values: []storage.Value{storage.IntValue(2), storage.IntValue(20), storage.IntValue(200)}},
		{Values: []storage.Value{storage.IntValue(3), storage.IntValue(999), storage.IntValue(300)}},
		{Values: []storage.Value{storage.IntValue(4), storage.IntValue(10), storage.IntValue(400)}},
	} {
		if err := tx.InsertRow("orders", r); err != nil {
			t.Fatalf("insert order failed: %v", err)
		}
	}
	for _, r := range []storage.Row{
		{Values: []storage.Value{storage.IntValue(10), storage.StringValue("Alice")}},
		{Values: []storage.Value{storage.IntValue(20), storage.StringValue("Bob")}},
	} {
		if err := tx.InsertRow("users", r); err != nil {
			t.Fatalf("insert user failed: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit failed: %v", err)
	}
	return sess, ordersSchema, usersSchema
}

func TestIndexNLJProjectFusion_InnerPK(t *testing.T) {
	sess, ordersSchema, usersSchema := setupJoinFusionTestData(t)
	tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read tx failed: %v", err)
	}
	defer tx.Rollback()

	ctx := context.Background()
	scan := execution.NewSeqScanIterator(tx, "orders", "o", ordersSchema)
	pkIdx := &storage.IndexSchema{Name: "__pk__", TableName: "users", Columns: []string{"id"}, Unique: true}
	inlj := execution.NewIndexNestedLoopJoinIterator(scan, tx, "users", "u", pkIdx, usersSchema, "o.user_id", "INNER")
	proj := execution.NewProjectionIterator(inlj, []string{"u.name AS user_name", "o.amount", "o.id"})

	if err := proj.Open(ctx); err != nil {
		t.Fatalf("proj.Open failed: %v", err)
	}
	defer proj.Close()

	wantSchema := []string{"user_name", "amount", "id"}
	gotSchema := proj.Schema()
	if len(gotSchema) != len(wantSchema) {
		t.Fatalf("schema mismatch: got %v, want %v", gotSchema, wantSchema)
	}
	for i := range wantSchema {
		if gotSchema[i] != wantSchema[i] {
			t.Fatalf("schema[%d] = %q, want %q", i, gotSchema[i], wantSchema[i])
		}
	}

	var rows [][]any
	for {
		tup, err := proj.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("proj.Next failed: %v", err)
		}
		tup.Materialize()
		rows = append(rows, tup.Values)
	}

	if len(rows) != 3 {
		t.Fatalf("expected 3 joined rows, got %d: %v", len(rows), rows)
	}
	want := [][]any{
		{"Alice", int64(100), int64(1)},
		{"Bob", int64(200), int64(2)},
		{"Alice", int64(400), int64(4)},
	}
	for i := range want {
		for j := range want[i] {
			if rows[i][j] != want[i][j] {
				t.Fatalf("row[%d][%d] = %v (%T), want %v (%T)", i, j, rows[i][j], rows[i][j], want[i][j], want[i][j])
			}
		}
	}
}

func TestIndexNLJProjectFusion_FallbackOnExprAndFilter(t *testing.T) {
	sess, ordersSchema, usersSchema := setupJoinFusionTestData(t)
	tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read tx failed: %v", err)
	}
	defer tx.Rollback()

	ctx := context.Background()
	scan := execution.NewSeqScanIterator(tx, "orders", "o", ordersSchema)
	pkIdx := &storage.IndexSchema{Name: "__pk__", TableName: "users", Columns: []string{"id"}, Unique: true}
	inlj := execution.NewIndexNestedLoopJoinIterator(scan, tx, "users", "u", pkIdx, usersSchema, "o.user_id", "INNER")
	inlj.SetFilter("u.name = 'Alice'")
	proj := execution.NewProjectionIterator(inlj, []string{"u.name", "o.amount + 1 AS amt_plus"})

	if err := proj.Open(ctx); err != nil {
		t.Fatalf("proj.Open failed: %v", err)
	}
	defer proj.Close()

	var rows [][]any
	for {
		tup, err := proj.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("proj.Next failed: %v", err)
		}
		tup.Materialize()
		rows = append(rows, tup.Values)
	}

	if len(rows) != 2 {
		t.Fatalf("expected 2 filtered rows, got %d: %v", len(rows), rows)
	}
	if rows[0][0] != "Alice" || rows[0][1] != int64(101) || rows[1][0] != "Alice" || rows[1][1] != int64(401) {
		t.Fatalf("unexpected fallback rows: %v", rows)
	}
}
