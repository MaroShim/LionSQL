package storage

import (
	"math"
	"testing"
)

func FuzzIndexKeyCodec(f *testing.F) {
	f.Add(int64(0), int64(1), 0.0, 1.0, "a", "b")
	f.Add(int64(math.MinInt64), int64(math.MaxInt64), math.Inf(-1), math.Inf(1), "", "\x00NULL")
	f.Add(int64(-1), int64(0), -1e20, 1e20, "a\x00b", "a\x00c")
	f.Add(int64(42), int64(42), math.Copysign(0, -1), 0.0, "hello", "world")

	f.Fuzz(func(t *testing.T, a, b int64, fa, fb float64, sa, sb string) {
		ka := EncodeIndexKeyPart(IntValue(a))
		kb := EncodeIndexKeyPart(IntValue(b))
		if a < b && !(ka < kb) {
			t.Fatalf("int64 index order violated: %d < %d but %q >= %q", a, b, ka, kb)
		}

		kfa := EncodeIndexKeyPart(FloatValue(fa))
		kfb := EncodeIndexKeyPart(FloatValue(fb))
		if !math.IsNaN(fa) && !math.IsNaN(fb) && fa < fb && !(kfa < kfb) {
			t.Fatalf("float64 index order violated: %g < %g but %q >= %q", fa, fb, kfa, kfb)
		}

		if len(sa) <= 256 && len(sb) <= 256 {
			_ = EncodeIndexKeyPart(StringValue(sa))
			_ = EncodeIndexKeyPart(StringValue(sb))
		}
	})
}
