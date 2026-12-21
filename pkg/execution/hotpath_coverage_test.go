package execution

import (
	"testing"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestExecution_BloomFilterRaw_And_Row(t *testing.T) {
	sch := &storage.TableSchema{
		Name: "bf_t",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "tag", Type: storage.TypeVarChar},
		},
	}
	bf := NewFastBloomFilter(64)
	bf.AddInt(42)

	rowHit := storage.Row{Values: []storage.Value{storage.IntValue(42), storage.StringValue("ok")}}
	rowMiss := storage.Row{Values: []storage.Value{storage.IntValue(999999), storage.StringValue("no")}}

	rawHit, err := storage.EncodeRowToBuffer(sch, rowHit, nil)
	if err != nil {
		t.Fatalf("EncodeRowToBuffer hit: %v", err)
	}
	rawMiss, err := storage.EncodeRowToBuffer(sch, rowMiss, nil)
	if err != nil {
		t.Fatalf("EncodeRowToBuffer miss: %v", err)
	}

	filters := []RuntimeBloomFilter{
		{ColIdx: -1, Filter: bf}, // skipped
		{ColIdx: 0, Filter: bf},
	}
	if !matchRuntimeFiltersRaw(sch, rawHit, filters) {
		t.Fatalf("expected rawHit to pass bloom filter")
	}
	if matchRuntimeFiltersRaw(sch, rawMiss, filters) {
		t.Fatalf("expected rawMiss to be rejected by bloom filter")
	}
	// Corrupt raw bytes must fail-open
	if !matchRuntimeFiltersRaw(sch, []byte{0x00}, filters) {
		t.Fatalf("expected corrupt raw bytes to fail-open")
	}

	if !matchRuntimeFiltersRow(rowHit, filters) {
		t.Fatalf("expected rowHit to pass bloom filter")
	}
	if matchRuntimeFiltersRow(rowMiss, filters) {
		t.Fatalf("expected rowMiss to be rejected by bloom filter")
	}
	if matchRuntimeFiltersRow(storage.Row{Values: []storage.Value{}}, filters) {
		t.Fatalf("expected short row to return false")
	}
}

func TestExecution_Filter_And_TupleBinaryHelpers(t *testing.T) {
	sch := &storage.TableSchema{
		Name: "flt_t",
		Columns: []storage.Column{
			{Name: "a", Type: storage.TypeInt},
			{Name: "b", Type: storage.TypeVarChar},
		},
	}
	idxMap := NewColumnIndexMap(sch, "")
	tup := Tuple{
		Values: []any{int64(10), "hello"},
		Index:  idxMap,
		Schema: sch,
	}

	// FilterIterator.evaluate + ColIndexMap
	fConstTrue := &FilterIterator{condition: "1 = 1"}
	if !fConstTrue.evaluate(tup) {
		t.Fatalf("expected 1=1 to evaluate true")
	}
	fConstFalse := &FilterIterator{condition: "1 = 0"}
	if fConstFalse.evaluate(tup) {
		t.Fatalf("expected 1=0 to evaluate false")
	}
	fCond := NewFilterIterator(nil, "a > 5 AND b = 'hello'")
	if !fCond.evaluate(tup) {
		t.Fatalf("expected parsed condition to evaluate true")
	}
	if fCond.ColIndexMap() != nil {
		t.Fatalf("expected nil ColIndexMap for nil child")
	}

	// Subquery path in evaluateErr
	fSub := NewFilterIterator(nil, "a IN (SELECT 10)")
	fSub.SetSubqueryExecutor(func(sql string) ([]map[string]any, []string, error) {
		return []map[string]any{{"c1": int64(10)}}, []string{"c1"}, nil
	})
	if !fSub.evaluate(tup) {
		t.Fatalf("expected subquery filter to evaluate true")
	}

	// evalTupleBinaryExpr & evalTupleBinaryExprWithSubquery
	binExpr := &proc.BinaryExpr{
		Op:    proc.TokenPlus,
		Left:  &proc.ColumnRefExpr{Name: "a"},
		Right: &proc.LiteralExpr{Val: storage.IntValue(5)},
	}
	if v, ok := evalTupleBinaryExpr(tup, binExpr); !ok || v != int64(15) {
		t.Fatalf("evalTupleBinaryExpr = (%v, %v), want (15, true)", v, ok)
	}
	if v, ok := evalTupleBinaryExprWithSubquery(tup, binExpr, nil); !ok || v != int64(15) {
		t.Fatalf("evalTupleBinaryExprWithSubquery = (%v, %v), want (15, true)", v, ok)
	}

	// filter.go utility functions
	if !isPureInteger("-42") || isPureInteger("42.5") || isPureInteger("") {
		t.Fatalf("isPureInteger mismatch")
	}
	if v := parseLiteralValue("'hi'"); v != "'hi'" {
		t.Fatalf("parseLiteralValue string = %v", v)
	}
	if v := parseLiteralValue("true"); v != true {
		t.Fatalf("parseLiteralValue bool = %v", v)
	}
	if v := parseLiteralValue("NULL"); v != nil {
		t.Fatalf("parseLiteralValue null = %v", v)
	}
	if parts := splitLogicalParts("a = 1 AND b = 2", "AND"); len(parts) != 2 {
		t.Fatalf("splitLogicalParts = %v, want 2 parts", parts)
	}
	if !isErrorFreeSimpleExpr(&proc.FunctionCallExpr{
		Name: "COALESCE",
		Args: []proc.Expr{&proc.ColumnRefExpr{Name: "a"}, &proc.LiteralExpr{Val: storage.IntValue(1)}},
	}, 0) {
		t.Fatalf("expected COALESCE(a, 1) to be error-free")
	}
	if isErrorFreeSimpleExpr(binExpr, 0) {
		t.Fatalf("expected BinaryExpr not to be classified as simple error-free")
	}
}

func TestExecution_Aggregate_FusionAndConstHelpers(t *testing.T) {
	agg := &AggregateIterator{
		groupByMod: proc.GroupByNormal,
		groupKeys:  []string{"k"},
		fields:     []aggField{{parsed: &proc.ColumnRefExpr{Name: "v"}}},
	}
	hjValid := &HashJoinIterator{joinType: "INNER"}
	if !agg.canFuseWithHashJoin(hjValid) {
		t.Fatalf("expected valid INNER HashJoin to be fusable")
	}
	if agg.canFuseWithHashJoin(nil) {
		t.Fatalf("expected nil HashJoin not fusable")
	}
	if agg.canFuseWithHashJoin(&HashJoinIterator{joinType: "LEFT"}) {
		t.Fatalf("expected LEFT HashJoin not fusable")
	}
	if agg.canFuseWithHashJoin(&HashJoinIterator{joinType: "INNER", parsedJoinFilter: &proc.LiteralExpr{Val: storage.BoolValue(true)}}) {
		t.Fatalf("expected filtered HashJoin not fusable")
	}

	if exprHasWindow(&proc.ColumnRefExpr{Name: "a"}) {
		t.Fatalf("expected ColumnRefExpr not to have window")
	}
	if !isConstant(&proc.LiteralExpr{Val: storage.IntValue(1)}) || isConstant(&proc.ColumnRefExpr{Name: "a"}) {
		t.Fatalf("isConstant mismatch")
	}
	if !isConstantNonNull(&proc.LiteralExpr{Val: storage.IntValue(1)}) || isConstantNonNull(&proc.LiteralExpr{Val: storage.NullValue(storage.TypeInt)}) {
		t.Fatalf("isConstantNonNull mismatch")
	}
	if !isConstantNull(&proc.LiteralExpr{Val: storage.NullValue(storage.TypeInt)}) || isConstantNull(&proc.LiteralExpr{Val: storage.IntValue(1)}) {
		t.Fatalf("isConstantNull mismatch")
	}
}

func TestExecution_IteratorHelpers_And_ExtractTupleKey(t *testing.T) {
	sch := &storage.TableSchema{
		Name: "it_t",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "k", Type: storage.TypeVarChar},
		},
	}
	idxMap := NewColumnIndexMap(sch, "")
	tup := Tuple{
		Values: []any{int64(7), "us"},
		Index:  idxMap,
		Schema: sch,
	}

	// LimitIterator helpers
	limNil := &LimitIterator{}
	if limNil.Schema() != nil || limNil.ColIndexMap() != nil {
		t.Fatalf("expected nil Schema/ColIndexMap on nil child")
	}
	if rt := limNil.ColumnRawType("id"); rt != "" {
		t.Fatalf("expected empty raw type for nil child, got %q", rt)
	}

	// MergeJoinIterator helpers
	mj := &MergeJoinIterator{}
	if mj.Schema() != nil || mj.ColIndexMap() != nil {
		t.Fatalf("expected nil Schema/ColIndexMap on empty MergeJoinIterator")
	}
	mj.EarlyAbort()

	// ProjectionIterator ColIndexMap
	proj := &ProjectionIterator{}
	if proj.ColIndexMap() == nil {
		t.Fatalf("expected initialized ColIndexMap on ProjectionIterator")
	}

	// HashJoinIterator & IndexNestedLoopJoinIterator helpers + extractTupleKey
	hj := &HashJoinIterator{}
	hj.DisableParallelJoinProbe()
	hj.EarlyAbort()
	nlj := &IndexNestedLoopJoinIterator{}
	nlj.SetInnerPlan(nil)

	if k, ok := extractTupleKey(tup, "id", nil); !ok || k != "7" {
		t.Fatalf("extractTupleKey single = (%q, %v), want (7, true)", k, ok)
	}
	if k, ok := extractTupleKey(tup, "id, k", nil); !ok || k != "7\x00us" {
		t.Fatalf("extractTupleKey composite = (%q, %v), want (7\\x00us, true)", k, ok)
	}
	if _, ok := extractTupleKey(tup, "", nil); ok {
		t.Fatalf("expected empty key to return false")
	}

	// IndexScanIterator.SetRuntimeBloomFilter
	is := &IndexScanIterator{schema: sch}
	is.SetRuntimeBloomFilter("id", NewFastBloomFilter(16))
	if len(is.runtimeFilters) != 1 {
		t.Fatalf("expected 1 runtime filter registered")
	}

	// SortIterator.PeakMemory
	srt := &SortIterator{peakMemory: 4096}
	if srt.PeakMemory() != 4096 {
		t.Fatalf("PeakMemory = %d, want 4096", srt.PeakMemory())
	}

	// WindowIterator.computeWindowPercentile & coerceDefaultValue
	w := &WindowIterator{
		rows: []Tuple{
			{Values: []any{float64(10)}, Index: idxMap, Schema: sch},
			{Values: []any{float64(20)}, Index: idxMap, Schema: sch},
			{Values: []any{float64(30)}, Index: idxMap, Schema: sch},
		},
	}
	winValsCont := make([]any, 3)
	w.computeWindowPercentile(planner.WindowDef{Function: "PERCENTILE_CONT", Args: []string{"id", "0.5"}}, []int{0, 1, 2}, winValsCont)
	if winValsCont[0] != int64(20) && winValsCont[0] != float64(20) {
		t.Fatalf("PERCENTILE_CONT(0.5) = %#v, want 20", winValsCont[0])
	}
	winValsDisc := make([]any, 3)
	w.computeWindowPercentile(planner.WindowDef{Function: "PERCENTILE_DISC", Args: []string{"id", "0.5"}}, []int{0, 1, 2}, winValsDisc)
	if winValsDisc[0] != int64(20) && winValsDisc[0] != float64(20) {
		t.Fatalf("PERCENTILE_DISC(0.5) = %#v, want 20", winValsDisc[0])
	}
	if v := coerceDefaultValue(float64(1.0), int64(5)); v != float64(5) {
		t.Fatalf("coerceDefaultValue float64 = %#v", v)
	}
	if v := coerceDefaultValue(float32(1.0), float64(2.5)); v != float32(2.5) {
		t.Fatalf("coerceDefaultValue float32 = %#v", v)
	}
}
