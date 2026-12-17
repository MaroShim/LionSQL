package execution

import "testing"

func TestBatchA_SetOp_EncodeTupleKey_NumericParity(t *testing.T) {
	tInt := Tuple{Values: []any{int64(1)}}
	tFloat := Tuple{Values: []any{float64(1.0)}}
	if encodeTupleKey(&tInt) != encodeTupleKey(&tFloat) {
		t.Fatalf("expected int(1) and float(1.0) keys to match, got %q vs %q", encodeTupleKey(&tInt), encodeTupleKey(&tFloat))
	}

	tNegZero := Tuple{Values: []any{mathNegZero()}}
	tPosZero := Tuple{Values: []any{float64(0.0)}}
	if encodeTupleKey(&tNegZero) != encodeTupleKey(&tPosZero) {
		t.Fatalf("expected -0.0 and +0.0 keys to match, got %q vs %q", encodeTupleKey(&tNegZero), encodeTupleKey(&tPosZero))
	}
}

func mathNegZero() float64 {
	z := 0.0
	return -z
}
