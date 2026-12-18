package planner

import (
	"strings"
	"testing"

	"lionsql/pkg/storage"
)

func TestBatch3_BuildSingleJoinNode_AntiNullAwareAndRightJoinFilter(t *testing.T) {
	p := NewPlanner()
	t1 := &storage.TableSchema{
		Name: "t1",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "v", Type: storage.TypeInt},
		},
	}
	t2 := &storage.TableSchema{
		Name: "t2",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "v", Type: storage.TypeInt},
		},
	}
	schemas := map[string]*storage.TableSchema{
		"t1": t1,
		"t2": t2,
	}

	t.Run("anti_null_aware_never_selects_merge_join", func(t *testing.T) {
		q := &QueryInfo{
			TableName: "t1",
			Joins: []*JoinInfo{
				{
					Type:     "ANTI_NULL_AWARE",
					Table:    "t2",
					LeftKey:  "t1.id",
					RightKey: "t2.id",
					Hints:    []string{"MERGE"},
				},
			},
		}
		plan := p.BuildMultiJoinPlanWithStats(q, t1, nil, schemas, nil)
		for plan != nil && len(plan.Children) == 1 {
			plan = plan.Children[0]
		}
		if plan == nil {
			t.Fatalf("BuildMultiJoinPlanWithStats returned nil")
		}
		if plan.Type == NodeMergeJoin {
			t.Fatalf("expected ANTI_NULL_AWARE not to choose NodeMergeJoin")
		}
	})

	t.Run("right_join_does_not_push_right_on_filter_below_join", func(t *testing.T) {
		q := &QueryInfo{
			TableName: "t1",
			Joins: []*JoinInfo{
				{
					Type:     "RIGHT",
					Table:    "t2",
					LeftKey:  "t1.id",
					RightKey: "t2.id",
					Filter:   "t2.v = 1",
				},
			},
		}
		plan := p.BuildMultiJoinPlanWithStats(q, t1, nil, schemas, nil)
		for plan != nil && len(plan.Children) == 1 {
			plan = plan.Children[0]
		}
		if plan == nil {
			t.Fatalf("BuildMultiJoinPlanWithStats returned nil")
		}
		if len(plan.Children) < 2 {
			t.Fatalf("expected join node with 2 children, got %d", len(plan.Children))
		}
		rightChild := plan.Children[1]
		if rightChild.Type == NodeHash && len(rightChild.Children) > 0 {
			rightChild = rightChild.Children[0]
		}
		if strings.Contains(rightChild.FilterCond, "t2.v = 1") {
			t.Fatalf("RIGHT JOIN must not push ON filter %q into right scan", rightChild.FilterCond)
		}
	})
}
