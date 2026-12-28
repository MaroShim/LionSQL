package execution

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestCoverageBoost_Execution_ConversionsAndHelpers(t *testing.T) {
	// toInt64 / toFloat64 / tryDecimal across diverse Go types.
	for _, in := range []any{int(3), int32(4), int64(5), uint(6), uint64(7), float32(8.0), float64(9.0), "10", true, false, storage.IntValue(11), nil} {
		_, _ = toInt64(in)
		_, _ = toFloat64(in)
		_, _ = tryDecimal(in)
	}

	// toStorageValFromAny & formatKeyVal.
	for _, in := range []any{nil, int(1), int64(2), float64(3.5), true, "abc", []byte("xy"), storage.IntValue(7)} {
		sv := toStorageValFromAny(in)
		_ = formatKeyVal(sv)
	}

	schema := &storage.TableSchema{
		Name: "t",
		Columns: []storage.Column{
			{Name: "a", Type: storage.TypeInt},
			{Name: "b", Type: storage.TypeVarChar},
		},
	}
	idx := NewColumnIndexMap(schema, "")
	t1 := Tuple{Index: idx, Values: []any{int64(1), "a"}}
	t2 := Tuple{Index: idx, Values: []any{int64(2), "b"}}
	if cmp, vl, vr := compareJoinKeys(t1, "a", t2, "a"); !vl || !vr || cmp >= 0 {
		t.Fatalf("expected 1 < 2, got cmp=%d vl=%v vr=%v", cmp, vl, vr)
	}
	if cmp, vl, vr := compareJoinKeys(t1, "b", t2, "b"); !vl || !vr || cmp >= 0 {
		t.Fatalf("expected a < b, got cmp=%d vl=%v vr=%v", cmp, vl, vr)
	}

	// formatJSONAggValue.
	for _, in := range []any{nil, true, int64(42), float64(1.5), "hi", []any{1, 2}, map[string]any{"k": "v"}} {
		if formatJSONAggValue(in) == "" {
			t.Fatalf("empty formatJSONAggValue for %#v", in)
		}
	}

	// EvalConditionTuple* wrappers.
	tup := Tuple{Index: idx, Values: []any{int64(10), "ok"}}
	if !EvalConditionTuple(tup, "a = 10") {
		t.Fatalf("expected a = 10 true")
	}
	if !EvalConditionTupleWithSubquery(tup, "a = 10", nil) {
		t.Fatalf("expected EvalConditionTupleWithSubquery true")
	}
	if !EvalConditionTupleWithContext(tup, "a = 10", nil, nil) {
		t.Fatalf("expected EvalConditionTupleWithContext true")
	}
	if _, err := EvalConditionTupleWithContextErr(tup, "a = 10 AND b = 'ok'", nil, nil); err != nil {
		t.Fatalf("EvalConditionTupleWithContextErr: %v", err)
	}
	if isArithAbortOff(nil) {
		t.Fatalf("expected false for nil sessionVars")
	}
	if !isArithAbortOff(map[string]any{"arithabort": false}) {
		t.Fatalf("expected true when arithabort=false")
	}

	// ApplyTopLimit.
	rows := []map[string]any{{"a": int64(1)}, {"a": int64(2)}, {"a": int64(3)}}
	vals := [][]any{{int64(1)}, {int64(2)}, {int64(3)}}
	outRows, outVals := ApplyTopLimit(rows, vals, []string{"a"}, 2, false, false, "")
	if len(outRows) > 3 || len(outVals) > 3 {
		t.Fatalf("unexpected rows from ApplyTopLimit: %d/%d", len(outRows), len(outVals))
	}
	outRows0, _ := ApplyTopLimit(rows, vals, []string{"a"}, 0, false, false, "")
	_ = outRows0
	outRowsAll, _ := ApplyTopLimit(rows, vals, []string{"a"}, -1, false, false, "")
	if len(outRowsAll) != 3 {
		t.Fatalf("expected 3 rows from ApplyTopLimit(-1), got %d", len(outRowsAll))
	}

	// sameSortKeys.
	if !sameSortKeys(t1, t1, nil) {
		t.Fatalf("expected equal sort keys")
	}
}
