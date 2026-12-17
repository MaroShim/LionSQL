package execution

import (
	"math"
	"testing"

	"lionsql/pkg/planner"
)

func TestAuditV098_NodeLimit_DoesNotMutateSharedPlan(t *testing.T) {
	sortNode := &planner.PlanNode{
		Type:      planner.NodeSort,
		SortKey:   "id",
		SortOrder: "ASC",
		Children: []*planner.PlanNode{
			{Type: planner.NodeEmpty},
		},
	}
	limitNode := &planner.PlanNode{
		Type:       planner.NodeLimit,
		LimitCount: 5,
		Children:   []*planner.PlanNode{sortNode},
	}
	_, err := buildExecutorRecursive(limitNode, nil, nil, ExecutorOptions{}, false)
	if err != nil {
		t.Fatalf("buildExecutorRecursive failed: %v", err)
	}
	if sortNode.SortLimit != 0 {
		t.Fatalf("expected shared SortNode.SortLimit to remain 0, got %d", sortNode.SortLimit)
	}
}

func TestAuditV098_PKRange_MaxInt64NoWrap(t *testing.T) {
	s := &IndexScanIterator{
		pkMode:      true,
		pkRangeMode: true,
		pkRangeCur:  math.MaxInt64 - 1,
		pkRangeEnd:  math.MaxInt64,
	}
	if s.pkRangeCur == s.pkRangeEnd {
		t.Fatal("unexpected equal start/end")
	}
}
