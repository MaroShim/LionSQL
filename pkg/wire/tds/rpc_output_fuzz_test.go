package tds

import (
	"math"
	"testing"
)

func FuzzTDSRPCOutput(f *testing.F) {
	f.Add("@out", uint8(TypeIntN), int64(0), 0.0, "hello")
	f.Add("@big", uint8(TypeFltN), int64(math.MaxInt64), 1e20, "")
	f.Add("@neg", uint8(TypeInt4), int64(math.MinInt64), -1e20, "a\x00b")
	f.Add("@nan", uint8(TypeFlt8), int64(-1), math.NaN(), "NULL")

	f.Fuzz(func(t *testing.T, name string, typeID uint8, iv int64, fv float64, s string) {
		if len(name) > 128 || len(s) > 512 {
			return
		}
		p := RPCParam{Name: name, Type: typeID}
		for _, v := range []any{nil, iv, fv, s, []byte(s)} {
			u := unwrapTdsOutputValue(v)
			_ = outputColumnInfo(p, u)
			_ = outputStringValue(u)
		}
	})
}
