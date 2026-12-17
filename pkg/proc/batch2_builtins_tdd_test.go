package proc

import (
	"math"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestBatch2_DateAdd_MicrosecondAndNanosecond(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	gotUs, okUs := evalDateAdd("microsecond", 500, base)
	if !okUs || gotUs.Sub(base) != 500*time.Microsecond {
		t.Fatalf("expected +500us, got ok=%v t=%v", okUs, gotUs)
	}
	gotNs, okNs := evalDateAdd("nanosecond", 100, base)
	if !okNs || gotNs.Sub(base) != 100*time.Nanosecond {
		t.Fatalf("expected +100ns, got ok=%v t=%v", okNs, gotNs)
	}
}

func TestBatch2_DateBucket_WidthOverflowNoPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("evalDateBucket panicked on overflow width: %v", r)
		}
	}()
	origin := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	_ = evalDateBucket("day", math.MaxInt64/10, ts, origin, false)
	_ = evalDateBucket("minute", math.MaxInt64/10, ts, origin, false)
}

func TestBatch2_MathAbs_MinInt64NoNegativeWrap(t *testing.T) {
	res := evalMathBuiltin("ABS", []storage.Value{storage.IntValue(math.MinInt64)})
	if res.Type == storage.TypeInt && res.IVal < 0 {
		t.Fatalf("ABS(MinInt64) wrapped negative: %d", res.IVal)
	}
}

func TestBatch2_HashBytes_UnsupportedMD2ReturnsError(t *testing.T) {
	_, err := evalSysBuiltinWithErrAndSession("HASHBYTES", []storage.Value{
		storage.StringValue("MD2"),
		storage.StringValue("abc"),
	}, "")
	if err == nil {
		t.Fatalf("expected error for unsupported HASHBYTES algorithm MD2, got nil")
	}
}
