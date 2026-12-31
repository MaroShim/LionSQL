package cdc

import (
	"math"
	"testing"
)

func FuzzArrowCoerce(f *testing.F) {
	f.Add("0", 0.0, int64(0))
	f.Add("1e20", 1e20, int64(math.MaxInt64))
	f.Add("-1e20", -1e20, int64(math.MinInt64))
	f.Add("NaN", math.NaN(), int64(-1))
	f.Add("2026-12-31T23:59:59Z", math.Inf(1), int64(42))
	f.Add("true", math.Inf(-1), int64(1))

	f.Fuzz(func(t *testing.T, s string, fv float64, iv int64) {
		if len(s) > 256 {
			return
		}
		for _, v := range []any{nil, s, fv, iv, []byte(s)} {
			_, _ = coerceInt64(v)
			_, _ = coerceFloat64(v)
			_, _ = coerceBool(v)
			_, _ = coerceTime(v)
		}
	})
}
