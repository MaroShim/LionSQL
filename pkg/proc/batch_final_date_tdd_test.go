package proc

import (
	"testing"
	"time"
)

func TestBatchFinal_DateDiff_LargeSpanMillisecond(t *testing.T) {
	t1 := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC) // 400 years (> 292y time.Duration limit)
	got := evalDateDiff("millisecond", t1, t2)
	// Exact days between 1900-01-01 and 2300-01-01 = 146097 days = 12,622,780,800,000 ms
	expected := int64(146097) * 86400 * 1000
	if got.IVal != expected {
		t.Fatalf("expected %d ms for 400y span, got %d (saturated)", expected, got.IVal)
	}
}
