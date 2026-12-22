package execution_test

import (
	"context"
	"io"
	"testing"

	"lionsql/pkg/execution"
	"lionsql/pkg/planner"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func runWindowQuery(t *testing.T, eng *memengine.Engine, schema *storage.TableSchema, sql string, sessionVars map[string]any) []map[string]any {
	t.Helper()
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	p := planner.NewPlanner()
	q, err := p.ParseSelect(sql)
	if err != nil {
		t.Fatalf("ParseSelect(%q): %v", sql, err)
	}
	plan := p.BuildPlan(q, schema, 10)
	opts := execution.DefaultExecutorOptions()
	opts.SessionVars = sessionVars
	getTable := func(name string) (*storage.TableSchema, error) {
		return eng.GetTable(name)
	}
	iter, err := execution.BuildExecutorWithOptions(plan, tx, getTable, opts)
	if err != nil {
		t.Fatalf("BuildExecutorWithOptions(%q): %v", sql, err)
	}
	defer iter.Close()
	ctx := context.Background()
	if err := iter.Open(ctx); err != nil {
		t.Fatalf("Open(%q): %v", sql, err)
	}
	cols := iter.Schema()
	var out []map[string]any
	for {
		tup, err := iter.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next(%q): %v", sql, err)
		}
		row := make(map[string]any, len(cols))
		for i, c := range cols {
			if i < len(tup.Values) {
				row[c] = tup.Values[i]
			}
		}
		out = append(out, row)
	}
	return out
}

func TestBatch4B_WindowIteratorHardening(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "win_items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "grp", Type: storage.TypeVarChar, Nullable: true},
			{Name: "val", Type: storage.TypeVarChar, Nullable: true},
			{Name: "num", Type: storage.TypeInt, Nullable: true},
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
	rows := []storage.Record{
		{"id": storage.IntValue(1), "grp": storage.StringValue("a"), "val": storage.StringValue("B"), "num": storage.IntValue(10)},
		{"id": storage.IntValue(2), "grp": storage.StringValue("A"), "val": storage.StringValue("a"), "num": storage.IntValue(12)},
		{"id": storage.IntValue(3), "grp": storage.StringValue("a"), "val": storage.StringValue("C"), "num": storage.IntValue(20)},
		{"id": storage.IntValue(4), "grp": storage.StringValue("a"), "val": storage.StringValue("D"), "num": storage.IntValue(25)},
	}
	for _, r := range rows {
		if err := tx.Insert("win_items", r); err != nil {
			t.Fatalf("Insert: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// 1. PG compat case-sensitive PARTITION BY + sliding MIN
	pgVars := map[string]any{"__postgres_compat__": true}
	resPG := runWindowQuery(t, eng, schema, `SELECT id, COUNT(*) OVER (PARTITION BY grp) AS cnt, MIN(val) OVER (ORDER BY id ROWS BETWEEN CURRENT ROW AND 1 FOLLOWING) AS m FROM win_items ORDER BY id`, pgVars)
	if len(resPG) != 4 {
		t.Fatalf("expected 4 rows, got %d", len(resPG))
	}
	// grp='a' has 3 rows (id=1,3,4), grp='A' has 1 row (id=2)
	if resPG[0]["cnt"] != int64(3) || resPG[1]["cnt"] != int64(1) {
		t.Fatalf("PG case-sensitive PARTITION BY failed: row0=%v row1=%v", resPG[0]["cnt"], resPG[1]["cnt"])
	}
	// In PG ASCII/case-sensitive order: 'B' (66) < 'a' (97), so MIN('B', 'a') = 'B'
	if resPG[0]["m"] != "B" {
		t.Fatalf("PG case-sensitive sliding MIN failed: expected 'B', got %v", resPG[0]["m"])
	}

	// 2. Sparse keys RANGE BETWEEN 5 PRECEDING AND 5 FOLLOWING
	resRange := runWindowQuery(t, eng, schema, `SELECT id, SUM(num) OVER (ORDER BY num RANGE BETWEEN 5 PRECEDING AND 5 FOLLOWING) AS s FROM win_items ORDER BY id`, nil)
	// num=10 -> [5..15] -> 10+12=22
	// num=12 -> [7..17] -> 10+12=22
	// num=20 -> [15..25] -> 20+25=45
	// num=25 -> [20..30] -> 20+25=45
	if resRange[0]["s"] != int64(22) || resRange[1]["s"] != int64(22) || resRange[2]["s"] != int64(45) || resRange[3]["s"] != int64(45) {
		t.Fatalf("RANGE BETWEEN 5 PRECEDING AND 5 FOLLOWING failed: %#v", resRange)
	}

	// 3. Literal PARTITION BY 'k' and COUNT('a') OVER ()
	resLit := runWindowQuery(t, eng, schema, `SELECT id, COUNT('a') OVER (PARTITION BY 'k') AS c FROM win_items ORDER BY id`, nil)
	if len(resLit) != 4 || resLit[0]["c"] != int64(4) {
		t.Fatalf("literal PARTITION BY / COUNT('a') failed: %#v", resLit)
	}
}
