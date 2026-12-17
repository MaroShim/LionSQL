package planner

import (
	"math"
	"testing"

	"lionsql/pkg/storage"
)

func TestBatch1_Stats_InterpolateRange_NoSignedOverflow(t *testing.T) {
	cs := &ColumnStats{
		Type: storage.TypeInt,
		Histogram: []storage.Value{
			storage.IntValue(math.MinInt64 + 10),
			storage.IntValue(math.MaxInt64 - 10),
		},
	}
	frac := cs.EstimateRangeSelectivity("0", true, true)
	if math.IsNaN(frac) || frac < 0.4 || frac > 0.6 {
		t.Fatalf("expected ~0.5 selectivity without signed overflow, got %v", frac)
	}
}
