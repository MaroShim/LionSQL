package planner

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestBatchA_Stats_BetweenReversedReturnsMinSel(t *testing.T) {
	cs := &ColumnStats{
		Type: storage.TypeInt,
		Histogram: []storage.Value{
			storage.IntValue(0),
			storage.IntValue(100),
		},
	}
	sel := cs.EstimateBetweenSelectivity("80", "20")
	if sel > 0.001 {
		t.Fatalf("expected minSel (~0.0001) for reversed BETWEEN 80 AND 20, got %v", sel)
	}
}

func TestBatchA_PrunePartitions_ZeroMatchNonNilAndIntersect(t *testing.T) {
	sch := &storage.TableSchema{
		Name: "orders",
		Partition: &storage.PartitionDef{
			Column: "ym",
			Expr:   "ym",
		},
	}
	avail := []string{"202401", "202402"}
	// Disjoint equality predicates ym = '202401' AND ym = '202402' -> 0 matching partitions (non-nil empty slice)
	res := PrunePartitions(sch, []string{"ym = '202401'", "ym = '202402'"}, avail)
	if res == nil || len(res) != 0 {
		t.Fatalf("expected non-nil empty slice []string{} for disjoint partition filters, got %#v", res)
	}
}
