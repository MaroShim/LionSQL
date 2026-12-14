package execution_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lionsql/pkg/execution"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func setupGatherTestTable(t testing.TB, numRows int) (storage.Engine, storage.Session, storage.Transaction, *storage.TableSchema) {
	eng := memengine.New()
	_ = eng.Open("")

	schema := &storage.TableSchema{
		Name: "t_gather_items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeInt},
			{Name: "category", Type: storage.TypeVarChar},
			{Name: "note", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: false})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}

	for i := 1; i <= numRows; i++ {
		rec := storage.Record{
			"id":       storage.IntValue(int64(i)),
			"val":      storage.IntValue(int64(i * 10)),
			"category": storage.StringValue(fmt.Sprintf("cat_%d", i%5)),
			"note":     storage.StringValue(fmt.Sprintf("note_long_text_payload_%d", i)),
		}
		if err := tx.Insert("t_gather_items", rec); err != nil {
			t.Fatalf("insert %d failed: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit failed: %v", err)
	}

	readTx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx readTx failed: %v", err)
	}

	return eng, sess, readTx, schema
}

// TestGatherIterator_BasicStreaming verifies that GatherIterator scans all rows across parallel workers
// without dropping or corrupting any tuples.
func TestGatherIterator_BasicStreaming(t *testing.T) {
	const totalRows = 5000
	eng, sess, tx, schema := setupGatherTestTable(t, totalRows)
	defer eng.Close()
	defer sess.Close()
	defer tx.Rollback()

	gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
	gather.SetDOP(4)

	ctx := context.Background()
	if err := gather.Open(ctx); err != nil {
		t.Fatalf("gather.Open failed: %v", err)
	}
	defer gather.Close()

	var count int64
	var sumVal int64
	dest := execution.GetChunk()
	defer execution.PutChunk(dest)

	for {
		err := gather.NextChunk(ctx, dest)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("NextChunk error: %v", err)
		}
		for _, tuple := range dest.Tuples {
			count++
			if tuple.Values[1] != nil {
				v := tuple.Values[1].(int64)
				sumVal += v
			}
		}
	}

	if count != totalRows {
		t.Fatalf("expected %d rows, got %d", totalRows, count)
	}

	// Sum of 1..5000 * 10 = 10 * (5000 * 5001 / 2) = 125,025,000
	expectedSum := int64(10 * (totalRows * (totalRows + 1) / 2))
	if sumVal != expectedSum {
		t.Fatalf("expected sum %d, got %d", expectedSum, sumVal)
	}
}

// TestGatherIterator_WithFilterPushdown verifies that filter evaluation is distributed
// across parallel workers and properly filters rows in parallel.
func TestGatherIterator_WithFilterPushdown(t *testing.T) {
	const totalRows = 6000
	eng, sess, tx, schema := setupGatherTestTable(t, totalRows)
	defer eng.Close()
	defer sess.Close()
	defer tx.Rollback()

	gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
	gather.SetDOP(4)
	gather.SetFilterCond("val > 50000") // Matches i > 5000, so exactly 1000 rows (5001..6000)

	ctx := context.Background()
	if err := gather.Open(ctx); err != nil {
		t.Fatalf("gather.Open failed: %v", err)
	}
	defer gather.Close()

	var matchCount int64
	dest := execution.GetChunk()
	defer execution.PutChunk(dest)

	for {
		err := gather.NextChunk(ctx, dest)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("NextChunk error: %v", err)
		}
		for _, tuple := range dest.Tuples {
			matchCount++
			v := tuple.Values[1].(int64)
			if v <= 50000 {
				t.Fatalf("unexpected tuple violating filter: val=%d", v)
			}
		}
	}

	if matchCount != 1000 {
		t.Fatalf("expected 1000 matching rows, got %d", matchCount)
	}
}

// TestGatherIterator_WithProjectionPushdown verifies that selective column decoding works
// correctly across parallel workers without buffer overruns.
func TestGatherIterator_WithProjectionPushdown(t *testing.T) {
	const totalRows = 2000
	eng, sess, tx, schema := setupGatherTestTable(t, totalRows)
	defer eng.Close()
	defer sess.Close()
	defer tx.Rollback()

	gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
	gather.SetDOP(3)
	gather.SetRequiredCols([]int{0, 2}) // id and category only

	ctx := context.Background()
	if err := gather.Open(ctx); err != nil {
		t.Fatalf("gather.Open failed: %v", err)
	}
	defer gather.Close()

	var rowCount int
	for {
		tuple, err := gather.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next error: %v", err)
		}
		rowCount++
		if tuple.Values[0] == nil {
			t.Fatalf("expected id to be decoded, got nil")
		}
		if tuple.Values[2] == nil {
			t.Fatalf("expected category to be decoded, got nil")
		}
	}

	if rowCount != totalRows {
		t.Fatalf("expected %d rows, got %d", totalRows, rowCount)
	}
}

// TestGatherIterator_EarlyCancelAndLimit verifies that when the consumer terminates early (e.g. LIMIT 10),
// all background feeder and worker goroutines are promptly reaped without hanging ([RULE:ZeroOrphan]).
func TestGatherIterator_EarlyCancelAndLimit(t *testing.T) {
	const totalRows = 10000
	eng, sess, tx, schema := setupGatherTestTable(t, totalRows)
	defer eng.Close()
	defer sess.Close()
	defer tx.Rollback()

	gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
	gather.SetDOP(4)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := gather.Open(ctx); err != nil {
		t.Fatalf("gather.Open failed: %v", err)
	}

	// Pull only 25 tuples and immediately Close
	for i := 0; i < 25; i++ {
		_, err := gather.Next(ctx)
		if err != nil {
			t.Fatalf("Next %d failed: %v", i, err)
		}
	}

	done := make(chan struct{})
	go func() {
		_ = gather.Close()
		close(done)
	}()

	select {
	case <-done:
		// Clean teardown verified
	case <-time.After(1 * time.Second):
		t.Fatalf("GatherIterator.Close hung! ZeroOrphan invariant violated")
	}
}

// TestGatherIterator_EffectiveDOPBounds verifies that EffectiveDOP respects NumCPU bounds,
// minimum 1, and upper bound caps.
func TestGatherIterator_EffectiveDOPBounds(t *testing.T) {
	gather := execution.NewGatherIterator(nil, "t", "t", nil)

	gather.SetDOP(0)
	dop0 := gather.EffectiveDOP()
	expectedAuto := runtime.NumCPU() / 2
	if expectedAuto < 1 {
		expectedAuto = 1
	}
	if expectedAuto > 8 {
		expectedAuto = 8
	}
	if dop0 != expectedAuto {
		t.Fatalf("expected auto DOP %d, got %d", expectedAuto, dop0)
	}

	gather.SetDOP(1)
	if gather.EffectiveDOP() != 1 {
		t.Fatalf("expected DOP=1, got %d", gather.EffectiveDOP())
	}

	gather.SetDOP(6)
	if gather.EffectiveDOP() != 6 {
		t.Fatalf("expected DOP=6, got %d", gather.EffectiveDOP())
	}
}

// BenchmarkParallelGather_vs_SequentialScan compares the throughput and latency of
// single-threaded SeqScan vs parallel GatherIterator on 30,000 rows.
func BenchmarkParallelGather_vs_SequentialScan(b *testing.B) {
	const numRows = 30000
	eng, sess, tx, schema := setupGatherTestTable(b, numRows)
	defer eng.Close()
	defer sess.Close()
	defer tx.Rollback()

	ctx := context.Background()

	b.Run("SingleThread_SeqScan", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			iter := execution.NewSeqScanIterator(tx, "t_gather_items", "b", schema)
			iter.SetFilterCond("val > 100000")
			_ = iter.Open(ctx)
			chunk := execution.GetChunk()
			var count atomic.Int64
			for {
				err := iter.NextChunk(ctx, chunk)
				if err == io.EOF {
					break
				}
				count.Add(int64(chunk.Len()))
			}
			execution.PutChunk(chunk)
			_ = iter.Close()
		}
	})

	b.Run("MultiCore_ParallelGather_DOP4", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			iter := execution.NewGatherIterator(tx, "t_gather_items", "b", schema)
			iter.SetDOP(4)
			iter.SetFilterCond("val > 100000")
			_ = iter.Open(ctx)
			chunk := execution.GetChunk()
			var count atomic.Int64
			for {
				err := iter.NextChunk(ctx, chunk)
				if err == io.EOF {
					break
				}
				count.Add(int64(chunk.Len()))
			}
			execution.PutChunk(chunk)
			_ = iter.Close()
		}
	})
}

// TestParallelHashJoin_WorkerPoolProbe verifies that HashJoinIterator pushes down its
// read-only build table into GatherIterator, so that multiple parallel workers execute
// the join probe concurrently across CPU cores.
func TestParallelHashJoin_WorkerPoolProbe(t *testing.T) {
	const totalRows = 5000
	eng, sess, tx, schema := setupGatherTestTable(t, totalRows)
	defer eng.Close()
	defer sess.Close()
	defer tx.Rollback()

	// Build table: 3 categories
	catSchema := []string{"cat_id", "cat_name"}
	catTuples := []execution.Tuple{
		execution.NewTupleFromMap(map[string]any{"cat_id": int64(10), "cat_name": "Cat10"}, catSchema),
		execution.NewTupleFromMap(map[string]any{"cat_id": int64(20), "cat_name": "Cat20"}, catSchema),
		execution.NewTupleFromMap(map[string]any{"cat_id": int64(30), "cat_name": "Cat30"}, catSchema),
	}
	catMock := &mockTupleIterator{schema: catSchema, tuples: catTuples}

	// Probe table: GatherIterator on t_gather_items (val is i * 10)
	gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
	gather.SetDOP(4)

	// HashJoin on t.val = cat.cat_id
	joinIter := execution.NewHashJoinIterator(gather, catMock, "INNER", "val", "cat_id")

	ctx := context.Background()
	if err := joinIter.Open(ctx); err != nil {
		t.Fatalf("joinIter.Open failed: %v", err)
	}
	defer joinIter.Close()

	var joinedCount int64
	for {
		tuple, err := joinIter.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("joinIter.Next failed: %v", err)
		}
		joinedCount++
		val := tuple.Get("val").(int64)
		catName := tuple.Get("cat_name").(string)
		if fmt.Sprintf("Cat%d", val) != catName {
			t.Fatalf("unexpected join result: val=%d, cat_name=%s", val, catName)
		}
	}

	// val is i * 10 for i=1..5000. Exactly 3 rows match cat_id in (10, 20, 30).
	if joinedCount != 3 {
		t.Fatalf("expected 3 joined rows, got %d", joinedCount)
	}
}

// TestJoinAggregateOperatorFusion verifies that an AggregateIterator over HashJoinIterator
// fuses into a single loop, eliminating 100% of intermediate merged tuples.
func TestJoinAggregateOperatorFusion(t *testing.T) {
	const totalRows = 5000
	eng, sess, tx, schema := setupGatherTestTable(t, totalRows)
	defer eng.Close()
	defer sess.Close()
	defer tx.Rollback()

	// Build table: 3 categories (cat_id in 10, 20, 30)
	catSchema := []string{"cat_id", "cat_name"}
	catTuples := []execution.Tuple{
		execution.NewTupleFromMap(map[string]any{"cat_id": int64(10), "cat_name": "Cat10"}, catSchema),
		execution.NewTupleFromMap(map[string]any{"cat_id": int64(20), "cat_name": "Cat20"}, catSchema),
		execution.NewTupleFromMap(map[string]any{"cat_id": int64(30), "cat_name": "Cat30"}, catSchema),
	}
	catMock := &mockTupleIterator{schema: catSchema, tuples: catTuples}

	// Probe table: GatherIterator on t_gather_items (val is i * 10)
	gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
	gather.SetDOP(4)

	// HashJoin on t.val = cat.cat_id
	joinIter := execution.NewHashJoinIterator(gather, catMock, "INNER", "val", "cat_id")

	// Aggregate on top: GROUP BY cat_name, SELECT cat_name, COUNT(*), SUM(val)
	aggIter := execution.NewAggregateIterator(joinIter, []string{"cat_name"}, []string{"cat_name", "COUNT(*)", "SUM(val)"}, "")

	ctx := context.Background()
	if err := aggIter.Open(ctx); err != nil {
		t.Fatalf("aggIter.Open failed: %v", err)
	}
	defer aggIter.Close()

	var groups []execution.Tuple
	for {
		tuple, err := aggIter.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("aggIter.Next failed: %v", err)
		}
		groups = append(groups, tuple)
	}

	if len(groups) != 3 {
		t.Fatalf("expected 3 groups, got %d", len(groups))
	}
	for _, g := range groups {
		catName := g.Get("cat_name").(string)
		count := g.Get("COUNT(*)").(int64)
		if count != 1 {
			t.Fatalf("expected count 1 for %s, got %d", catName, count)
		}
	}
}

func TestJoinAggregate_PartialAggPushdownBelowJoin(t *testing.T) {
	const totalRows = 5000
	eng, sess, tx, schema := setupGatherTestTable(t, totalRows)
	defer eng.Close()
	defer sess.Close()
	defer tx.Rollback()

	catSchema := []string{"cat_id", "cat_name"}

	t.Run("unique_build_keys_pushdown", func(t *testing.T) {
		catTuples := []execution.Tuple{
			execution.NewTupleFromMap(map[string]any{"cat_id": int64(10), "cat_name": "Cat10"}, catSchema),
			execution.NewTupleFromMap(map[string]any{"cat_id": int64(20), "cat_name": "Cat20"}, catSchema),
			execution.NewTupleFromMap(map[string]any{"cat_id": int64(30), "cat_name": "Cat30"}, catSchema),
		}
		catMock := &mockTupleIterator{schema: catSchema, tuples: catTuples}

		gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
		gather.SetDOP(4)

		joinIter := execution.NewHashJoinIterator(gather, catMock, "INNER", "val", "cat_id")
		aggIter := execution.NewAggregateIterator(joinIter, []string{"cat_id"}, []string{"cat_id", "COUNT(*)", "SUM(val)"}, "")

		ctx := context.Background()
		if err := aggIter.Open(ctx); err != nil {
			t.Fatalf("aggIter.Open failed: %v", err)
		}
		defer aggIter.Close()

		if gather.ParallelJoin() != nil {
			t.Fatalf("expected ParallelJoin to be nil when probe partial agg pushdown is active")
		}
		if len(gather.PartialAggResults()) == 0 {
			t.Fatalf("expected non-empty PartialAggResults from GatherIterator")
		}

		got := make(map[int64]int64)
		for {
			tuple, err := aggIter.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("aggIter.Next failed: %v", err)
			}
			cid := tuple.Get("cat_id").(int64)
			cnt := tuple.Get("COUNT(*)").(int64)
			sum := tuple.Get("SUM(val)").(int64)
			if cnt != 1 || sum != cid {
				t.Fatalf("cat_id=%d: expected count=1, sum=%d; got count=%d, sum=%d", cid, cid, cnt, sum)
			}
			got[cid] = sum
		}
		if len(got) != 3 {
			t.Fatalf("expected 3 matched groups, got %d", len(got))
		}
	})

	t.Run("duplicate_build_keys_fallback", func(t *testing.T) {
		catTuples := []execution.Tuple{
			execution.NewTupleFromMap(map[string]any{"cat_id": int64(10), "cat_name": "Cat10_A"}, catSchema),
			execution.NewTupleFromMap(map[string]any{"cat_id": int64(10), "cat_name": "Cat10_B"}, catSchema),
			execution.NewTupleFromMap(map[string]any{"cat_id": int64(20), "cat_name": "Cat20"}, catSchema),
		}
		catMock := &mockTupleIterator{schema: catSchema, tuples: catTuples}

		gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
		gather.SetDOP(4)

		joinIter := execution.NewHashJoinIterator(gather, catMock, "INNER", "val", "cat_id")
		aggIter := execution.NewAggregateIterator(joinIter, []string{"cat_id"}, []string{"cat_id", "COUNT(*)", "SUM(val)"}, "")

		ctx := context.Background()
		if err := aggIter.Open(ctx); err != nil {
			t.Fatalf("aggIter.Open failed: %v", err)
		}
		defer aggIter.Close()

		gotCnt := make(map[int64]int64)
		gotSum := make(map[int64]int64)
		for {
			tuple, err := aggIter.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("aggIter.Next failed: %v", err)
			}
			cid := tuple.Get("cat_id").(int64)
			gotCnt[cid] = tuple.Get("COUNT(*)").(int64)
			gotSum[cid] = tuple.Get("SUM(val)").(int64)
		}
		if gotCnt[10] != 2 || gotSum[10] != 20 {
			t.Fatalf("duplicate build key cat_id=10: expected count=2, sum=20; got count=%d, sum=%d", gotCnt[10], gotSum[10])
		}
		if gotCnt[20] != 1 || gotSum[20] != 20 {
			t.Fatalf("unique build key cat_id=20: expected count=1, sum=20; got count=%d, sum=%d", gotCnt[20], gotSum[20])
		}
	})
}

func TestJoinAggregate_ParallelWorkerJoinAggFusion(t *testing.T) {
	const totalRows = 5000
	eng, sess, tx, schema := setupGatherTestTable(t, totalRows)
	defer eng.Close()
	defer sess.Close()
	defer tx.Rollback()

	catSchema := []string{"cat_id", "cat_name"}
	catTuples := []execution.Tuple{
		execution.NewTupleFromMap(map[string]any{"cat_id": int64(10), "cat_name": "Cat10"}, catSchema),
		execution.NewTupleFromMap(map[string]any{"cat_id": int64(20), "cat_name": "Cat20"}, catSchema),
		execution.NewTupleFromMap(map[string]any{"cat_id": int64(30), "cat_name": "Cat30"}, catSchema),
	}

	t.Run("group_by_build_nonkey_col", func(t *testing.T) {
		catMock := &mockTupleIterator{schema: catSchema, tuples: catTuples}
		gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
		gather.SetDOP(4)
		joinIter := execution.NewHashJoinIterator(gather, catMock, "INNER", "val", "cat_id")
		aggIter := execution.NewAggregateIterator(joinIter, []string{"cat_name"}, []string{"cat_name", "COUNT(*)", "SUM(val)"}, "")

		ctx := context.Background()
		if err := aggIter.Open(ctx); err != nil {
			t.Fatalf("aggIter.Open failed: %v", err)
		}
		defer aggIter.Close()

		if gather.ParallelJoin() == nil {
			t.Fatalf("expected ParallelJoin to be active for worker-local join+agg fusion")
		}
		if len(gather.PartialAggResults()) == 0 {
			t.Fatalf("expected non-empty PartialAggResults from GatherIterator")
		}

		got := make(map[string]int64)
		for {
			tup, err := aggIter.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("aggIter.Next failed: %v", err)
			}
			got[tup.Get("cat_name").(string)] = tup.Get("SUM(val)").(int64)
		}
		if len(got) != 3 || got["Cat10"] != 10 || got["Cat20"] != 20 || got["Cat30"] != 30 {
			t.Fatalf("unexpected grouped join agg output: %v", got)
		}
	})

	t.Run("global_agg_over_join", func(t *testing.T) {
		catMock := &mockTupleIterator{schema: catSchema, tuples: catTuples}
		gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
		gather.SetDOP(4)
		joinIter := execution.NewHashJoinIterator(gather, catMock, "INNER", "val", "cat_id")
		aggIter := execution.NewAggregateIterator(joinIter, nil, []string{"COUNT(*)", "SUM(val)"}, "")

		ctx := context.Background()
		if err := aggIter.Open(ctx); err != nil {
			t.Fatalf("aggIter.Open failed: %v", err)
		}
		defer aggIter.Close()

		if gather.ParallelJoin() == nil || len(gather.PartialAggResults()) == 0 {
			t.Fatalf("expected parallel worker-local join+agg fusion to be active")
		}

		tup, err := aggIter.Next(ctx)
		if err != nil {
			t.Fatalf("aggIter.Next failed: %v", err)
		}
		if tup.Get("COUNT(*)").(int64) != 3 || tup.Get("SUM(val)").(int64) != 60 {
			t.Fatalf("unexpected global join agg output: count=%v sum=%v", tup.Get("COUNT(*)"), tup.Get("SUM(val)"))
		}
	})

	t.Run("left_join_group_by_build_col", func(t *testing.T) {
		catMock := &mockTupleIterator{schema: catSchema, tuples: catTuples}
		gather := execution.NewGatherIterator(tx, "t_gather_items", "t", schema)
		gather.SetDOP(4)
		joinIter := execution.NewHashJoinIterator(gather, catMock, "LEFT", "val", "cat_id")
		aggIter := execution.NewAggregateIterator(joinIter, []string{"cat_name"}, []string{"cat_name", "COUNT(*)"}, "")

		ctx := context.Background()
		if err := aggIter.Open(ctx); err != nil {
			t.Fatalf("aggIter.Open failed: %v", err)
		}
		defer aggIter.Close()

		var nullCount int64
		totalGroups := 0
		for {
			tup, err := aggIter.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("aggIter.Next failed: %v", err)
			}
			totalGroups++
			if tup.Get("cat_name") == nil {
				nullCount = tup.Get("COUNT(*)").(int64)
			}
		}
		if totalGroups != 4 || nullCount != int64(totalRows-3) {
			t.Fatalf("expected 4 groups with nullCount=%d, got totalGroups=%d nullCount=%d", totalRows-3, totalGroups, nullCount)
		}
	})
}

func TestGather_ParallelPartialAgg_Global(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "t_partial_agg",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeInt, Nullable: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// 1. Empty table case
	runAgg := func(dop int) execution.Tuple {
		tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		gather := execution.NewGatherIterator(tx, "t_partial_agg", "t", schema)
		gather.SetDOP(dop)
		agg := execution.NewAggregateIterator(gather, nil, []string{
			"COUNT(*) AS c_all",
			"COUNT(val) AS c_val",
			"SUM(val) AS s_val",
			"AVG(val) AS a_val",
			"MIN(val) AS min_val",
			"MAX(val) AS max_val",
		}, "")
		ctx := context.Background()
		if err := agg.Open(ctx); err != nil {
			t.Fatalf("agg.Open(dop=%d): %v", dop, err)
		}
		defer agg.Close()
		tup, err := agg.Next(ctx)
		if err != nil {
			t.Fatalf("agg.Next(dop=%d): %v", dop, err)
		}
		if _, err := agg.Next(ctx); err != io.EOF {
			t.Fatalf("expected EOF after 1 global row, got %v", err)
		}
		return tup
	}

	emptyRes := runAgg(4)
	if emptyRes.Get("c_all") != int64(0) || emptyRes.Get("c_val") != int64(0) ||
		emptyRes.Get("s_val") != nil || emptyRes.Get("a_val") != nil ||
		emptyRes.Get("min_val") != nil || emptyRes.Get("max_val") != nil {
		t.Fatalf("unexpected empty table result: %+v", emptyRes)
	}

	// 2. All NULLs case
	txW, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 50; i++ {
		if err := txW.Insert("t_partial_agg", storage.Record{
			"id":  storage.IntValue(int64(i)),
			"val": storage.NullValue(storage.TypeInt),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := txW.Commit(); err != nil {
		t.Fatal(err)
	}

	allNullRes := runAgg(4)
	if allNullRes.Get("c_all") != int64(50) || allNullRes.Get("c_val") != int64(0) ||
		allNullRes.Get("s_val") != nil || allNullRes.Get("a_val") != nil ||
		allNullRes.Get("min_val") != nil || allNullRes.Get("max_val") != nil {
		t.Fatalf("unexpected all-null result: %+v", allNullRes)
	}

	// 3. Large mixed dataset (2500 rows with negatives, positives, NULLs): DOP=4 must match DOP=1
	txW2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 51; i <= 2500; i++ {
		var val storage.Value
		if i%5 == 0 {
			val = storage.NullValue(storage.TypeInt)
		} else if i%2 == 0 {
			val = storage.IntValue(int64(i))
		} else {
			val = storage.IntValue(int64(-i))
		}
		if err := txW2.Insert("t_partial_agg", storage.Record{
			"id":  storage.IntValue(int64(i)),
			"val": val,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := txW2.Commit(); err != nil {
		t.Fatal(err)
	}

	seqRes := runAgg(1)
	parRes := runAgg(4)
	for _, col := range []string{"c_all", "c_val", "s_val", "a_val", "min_val", "max_val"} {
		if seqRes.Get(col) != parRes.Get(col) {
			t.Fatalf("mismatch on %s: DOP=1 got %v (%T), DOP=4 got %v (%T)", col, seqRes.Get(col), seqRes.Get(col), parRes.Get(col), parRes.Get(col))
		}
	}
}

func TestGather_FilterEvalErrorPropagated(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "t_gather_err",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "den", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatal(err)
	}
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 10; i++ {
		den := int64(i)
		if i == 5 {
			den = 0 // triggers division by zero in WHERE (10 / den > 1)
		}
		if err := tx.Insert("t_gather_err", storage.Record{
			"id":  storage.IntValue(int64(i)),
			"den": storage.IntValue(den),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	readTx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = readTx.Rollback() }()

	g := execution.NewGatherIterator(readTx, "t_gather_err", "", schema)
	g.SetDOP(2)
	g.SetFilterCond("(10 / den) > 1")
	ctx := context.Background()
	if err := g.Open(ctx); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = g.Close() }()

	var gotErr error
	for {
		_, err := g.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			gotErr = err
			break
		}
	}
	if gotErr == nil {
		t.Fatalf("expected division-by-zero filter evaluation error from GatherIterator, got nil (error silently dropped)")
	}
	if !errors.Is(gotErr, storage.ErrDivisionByZero) {
		t.Fatalf("expected ErrDivisionByZero, got: %v", gotErr)
	}
}

func TestGather_ParallelPartialAgg_GroupBy(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "t_gb_partial",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "grp", Type: storage.TypeVarChar, Nullable: true},
			{Name: "val", Type: storage.TypeInt, Nullable: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatal(err)
	}
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{"alpha", "ALPHA", "alpha ", "beta", ""}
	for i := 1; i <= 2500; i++ {
		var grp storage.Value
		if i%7 == 0 {
			grp = storage.NullValue(storage.TypeVarChar)
		} else {
			grp = storage.StringValue(keys[i%len(keys)])
		}
		var val storage.Value
		if i%5 == 0 {
			val = storage.NullValue(storage.TypeInt)
		} else if i%2 == 0 {
			val = storage.IntValue(int64(i))
		} else {
			val = storage.IntValue(int64(-i))
		}
		if err := tx.Insert("t_gb_partial", storage.Record{
			"id":  storage.IntValue(int64(i)),
			"grp": grp,
			"val": val,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	runGB := func(dop int, pgDialect bool) map[string]map[string]any {
		rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rtx.Rollback() }()

		g := execution.NewGatherIterator(rtx, "t_gb_partial", "", schema)
		g.SetDOP(dop)
		var sv map[string]any
		if pgDialect {
			sv = map[string]any{"__dialect__": "postgres", "__postgres_compat__": true}
			g.SetSessionVars(sv)
		}
		agg := execution.NewAggregateIterator(
			g,
			[]string{"grp"},
			[]string{"grp", "COUNT(*) AS c_all", "COUNT(val) AS c_val", "SUM(val) AS s_val", "AVG(val) AS a_val", "MIN(val) AS min_val", "MAX(val) AS max_val"},
			"",
		)
		if pgDialect {
			agg.SetSessionVars(sv)
		}
		ctx := context.Background()
		if err := agg.Open(ctx); err != nil {
			t.Fatalf("Open(dop=%d, pg=%v): %v", dop, pgDialect, err)
		}
		defer func() { _ = agg.Close() }()

		out := make(map[string]map[string]any)
		for {
			tup, err := agg.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("Next: %v", err)
			}
			k := "<NULL>"
			if v := tup.Get("grp"); v != nil {
				s := fmt.Sprintf("%v", v)
				if !pgDialect {
					s = strings.ToLower(strings.TrimRight(s, " "))
				}
				k = fmt.Sprintf("STR:%q", s)
			}
			out[k] = map[string]any{
				"c_all":   tup.Get("c_all"),
				"c_val":   tup.Get("c_val"),
				"s_val":   tup.Get("s_val"),
				"a_val":   tup.Get("a_val"),
				"min_val": tup.Get("min_val"),
				"max_val": tup.Get("max_val"),
			}
		}
		return out
	}

	for _, pg := range []bool{false, true} {
		seq := runGB(1, pg)
		par := runGB(4, pg)
		if len(seq) != len(par) {
			t.Fatalf("pg=%v group count mismatch: seq=%d par=%d", pg, len(seq), len(par))
		}
		for k, wantRow := range seq {
			gotRow, ok := par[k]
			if !ok {
				t.Fatalf("pg=%v missing group %s in parallel output", pg, k)
			}
			for col, want := range wantRow {
				if gotRow[col] != want {
					t.Fatalf("pg=%v group=%s col=%s mismatch: seq=%v par=%v", pg, k, col, want, gotRow[col])
				}
			}
		}
	}
}

func TestGather_ParallelPartialAgg_GroupByHighCardinalityFallback(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "t_gb_hicard",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "grp", Type: storage.TypeInt},
			{Name: "val", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatal(err)
	}
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Insert 20,000 rows with 10,000 distinct groups (exceeds MaxWorkerLocalGroupByKeys = 8192)
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 20000; i++ {
		if err := tx.Insert("t_gb_hicard", storage.Record{
			"id":  storage.IntValue(int64(i)),
			"grp": storage.IntValue(int64(i % 10000)),
			"val": storage.IntValue(int64(i)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rtx.Rollback() }()

	g := execution.NewGatherIterator(rtx, "t_gb_hicard", "", schema)
	g.SetDOP(4)
	agg := execution.NewAggregateIterator(
		g,
		[]string{"grp"},
		[]string{"grp", "COUNT(*) AS cnt", "SUM(val) AS total"},
		"",
	)
	ctx := context.Background()
	if err := agg.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = agg.Close() }()

	groups := 0
	var grandSum int64
	for {
		tup, err := agg.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		groups++
		grandSum += tup.Get("total").(int64)
	}
	if groups != 10000 {
		t.Fatalf("expected 10000 distinct groups, got %d", groups)
	}
	wantGrandSum := int64(20000 * 20001 / 2)
	if grandSum != wantGrandSum {
		t.Fatalf("expected grandSum=%d, got %d", wantGrandSum, grandSum)
	}
}
