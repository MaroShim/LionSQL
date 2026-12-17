package proc

import (
	"math"
	"testing"

	"lionsql/pkg/storage"
)

func TestP2_EvalCast_FloatToIntOverflow(t *testing.T) {
	if _, err := EvalCast(storage.FloatValue(1e30), storage.TypeInt, 0, 0, 0, false); err == nil {
		t.Fatalf("expected overflow error for CAST(1e30 AS BIGINT), got nil")
	}
	if _, err := EvalCast(storage.FloatValue(math.NaN()), storage.TypeInt, 0, 0, 0, false); err == nil {
		t.Fatalf("expected overflow error for CAST(NaN AS BIGINT), got nil")
	}
	if _, err := EvalCast(storage.FloatValue(math.Inf(1)), storage.TypeInt, 0, 0, 0, false); err == nil {
		t.Fatalf("expected overflow error for CAST(+Inf AS BIGINT), got nil")
	}
}
