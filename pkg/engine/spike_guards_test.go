package engine

import (
	"testing"
	"time"
)

func TestGenerateSeriesInt64Overflow(t *testing.T) {
	coord := &Coordinator{}
	if _, err := coord.execGenerateSeries("-1, 9223372036854775807, 1", nil, time.Now(), nil); err == nil {
		t.Fatal("expected generate_series(-1, MaxInt64, 1) to fail row limit instead of overflowing")
	}
	if _, err := coord.execGenerateSeries("9223372036854775807, -1, -1", nil, time.Now(), nil); err == nil {
		t.Fatal("expected descending generate_series(MaxInt64, -1, -1) to fail row limit instead of overflowing")
	}
	res, err := coord.execGenerateSeries("1, 3, 1", nil, time.Now(), nil)
	if err != nil || len(res.Rows) != 3 {
		t.Fatalf("unexpected normal generate_series(1, 3, 1): res=%v, err=%v", res, err)
	}
}
