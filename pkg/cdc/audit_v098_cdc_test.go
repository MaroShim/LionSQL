package cdc

import (
	"math"
	"testing"
)

func TestAuditV098_CoerceInt64_NaNInf(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), float64(math.MaxInt64) * 2} {
		if _, ok := coerceInt64(v); ok {
			t.Fatalf("expected coerceInt64(%v) to return false", v)
		}
	}
	if got, ok := coerceInt64(float64(42)); !ok || got != 42 {
		t.Fatalf("expected (42, true), got (%d, %v)", got, ok)
	}
}
