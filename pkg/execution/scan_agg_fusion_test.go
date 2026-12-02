package execution

import (
	"context"
	"io"
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

func seedScanAggTestTable(t testing.TB, eng storage.Engine, numRows int) *storage.TableSchema {
	t.Helper()
	schema := &storage.TableSchema{
		Name: "agg_accounts",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "bid", Type: storage.TypeInt, Nullable: true},
			{Name: "tbalance", Type: storage.TypeInt, Nullable: true},
			{Name: "note", Type: storage.TypeVarChar, Nullable: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 1; i <= numRows; i++ {
		bidVal := storage.IntValue(int64(i % 10))
		balVal := storage.IntValue(int64(i * 10))
		if i%17 == 0 {
			bidVal = storage.NullValue(storage.TypeInt)
		}
		if i%13 == 0 {
			balVal = storage.NullValue(storage.TypeInt)
		}
		rec := storage.Record{
			"id":       storage.IntValue(int64(i)),
			"bid":      bidVal,
			"tbalance": balVal,
			"note":     storage.StringValue("row"),
		}
		if err := tx.Insert("agg_accounts", rec); err != nil {
			t.Fatalf("Insert failed: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	return schema
}

func runAggQuery(t *testing.T, eng storage.Engine, schema *storage.TableSchema, groupKeys []string, projections []string, filterCond string) [][]any {
	t.Helper()
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	scan := NewSeqScanIterator(tx, schema.Name, "", schema)
	if filterCond != "" {
		scan.SetFilterCond(filterCond)
	}
	agg := NewAggregateIterator(scan, groupKeys, projections, "")
	if err := agg.Open(context.Background()); err != nil {
		t.Fatalf("agg.Open failed: %v", err)
	}
	defer func() { _ = agg.Close() }()

	var out [][]any
	chunk := GetChunk()
	defer PutChunk(chunk)
	for {
		err := agg.NextChunk(context.Background(), chunk)
		if err != nil && err != io.EOF {
			t.Fatalf("NextChunk failed: %v", err)
		}
		for _, tup := range chunk.Tuples {
			row := make([]any, len(tup.Values))
			copy(row, tup.Values)
			out = append(out, row)
		}
		if err == io.EOF {
			break
		}
	}
	return out
}

func TestScanAggregateFusion_GlobalAndGroupByParity(t *testing.T) {
	eng := memengine.New()
	schema := seedScanAggTestTable(t, eng, 200)

	// 1. Global aggregation (empty filter vs non-empty)
	rows := runAggQuery(t, eng, schema, nil, []string{"COUNT(*)", "COUNT(tbalance)", "SUM(tbalance)", "MIN(tbalance)", "MAX(tbalance)"}, "id > 0")
	if len(rows) != 1 {
		t.Fatalf("expected 1 global agg row, got %d", len(rows))
	}
	if rows[0][0] != int64(200) {
		t.Fatalf("COUNT(*) = %v, want 200", rows[0][0])
	}

	// 2. Empty result set global agg must still return 1 row with COUNT(*)=0, SUM=nil
	emptyRows := runAggQuery(t, eng, schema, nil, []string{"COUNT(*)", "SUM(tbalance)"}, "id < 0")
	if len(emptyRows) != 1 || emptyRows[0][0] != int64(0) || emptyRows[0][1] != nil {
		t.Fatalf("unexpected empty global agg result: %+v", emptyRows)
	}

	// 3. GROUP BY bid with NULL group and WHERE filter
	groupRows := runAggQuery(t, eng, schema, []string{"bid"}, []string{"bid", "COUNT(*)", "SUM(tbalance)", "AVG(tbalance)"}, "id <= 100")
	if len(groupRows) != 11 { // 0..9 + NULL
		t.Fatalf("expected 11 groups (0..9 + NULL), got %d", len(groupRows))
	}
}

func TestScanAggregateFusion_WiredTigerParity(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Skipf("wiredtiger not available in this build: %v", err)
	}
	defer func() { _ = eng.Close() }()

	schema := seedScanAggTestTable(t, eng, 200)
	rows := runAggQuery(t, eng, schema, nil, []string{"COUNT(*)", "COUNT(tbalance)", "SUM(tbalance)", "MIN(tbalance)", "MAX(tbalance)"}, "id > 0")
	if len(rows) != 1 || rows[0][0] != int64(200) {
		t.Fatalf("unexpected WT global agg result: %+v", rows)
	}
	groupRows := runAggQuery(t, eng, schema, []string{"bid"}, []string{"bid", "COUNT(*)", "SUM(tbalance)", "AVG(tbalance)"}, "id <= 100")
	if len(groupRows) != 11 {
		t.Fatalf("expected 11 WT groups (0..9 + NULL), got %d", len(groupRows))
	}
}

func BenchmarkScanAggregateFusion_WT_GroupBy10k(b *testing.B) {
	eng := wiredtiger.New()
	if err := eng.Open(b.TempDir()); err != nil {
		b.Skipf("wiredtiger not available in this build: %v", err)
	}
	defer func() { _ = eng.Close() }()

	schema := seedScanAggTestTable(b, eng, 10000)
	sess, err := eng.NewSession()
	if err != nil {
		b.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
		if err != nil {
			b.Fatalf("BeginTx failed: %v", err)
		}
		scan := NewSeqScanIterator(tx, schema.Name, "", schema)
		agg := NewAggregateIterator(scan, []string{"bid"}, []string{"bid", "COUNT(*)", "SUM(tbalance)"}, "")
		if err := agg.Open(context.Background()); err != nil {
			b.Fatalf("Open failed: %v", err)
		}
		chunk := GetChunk()
		for {
			err := agg.NextChunk(context.Background(), chunk)
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatalf("NextChunk failed: %v", err)
			}
		}
		PutChunk(chunk)
		_ = agg.Close()
		_ = tx.Rollback()
	}
}

func BenchmarkScanAggregateFusion_GroupBy10k(b *testing.B) {
	eng := memengine.New()
	schema := seedScanAggTestTable(b, eng, 10000)

	sess, err := eng.NewSession()
	if err != nil {
		b.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
		if err != nil {
			b.Fatalf("BeginTx failed: %v", err)
		}
		scan := NewSeqScanIterator(tx, schema.Name, "", schema)
		agg := NewAggregateIterator(scan, []string{"bid"}, []string{"bid", "COUNT(*)", "SUM(tbalance)"}, "")
		if err := agg.Open(context.Background()); err != nil {
			b.Fatalf("Open failed: %v", err)
		}
		chunk := GetChunk()
		for {
			err := agg.NextChunk(context.Background(), chunk)
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatalf("NextChunk failed: %v", err)
			}
		}
		PutChunk(chunk)
		_ = agg.Close()
		_ = tx.Rollback()
	}
}
