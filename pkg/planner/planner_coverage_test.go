package planner

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestPlanner_DMLPlan_SetOp_And_StatsParallel(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "amount", Type: storage.TypeInt},
			{Name: "status", Type: storage.TypeVarChar},
		},
	}

	ts := BuildTableStatsParallel("orders", schema, map[string][]storage.Value{
		"id":     {storage.IntValue(1), storage.IntValue(2), storage.IntValue(3)},
		"amount": {storage.IntValue(10), storage.IntValue(20), storage.IntValue(30)},
		"status": {storage.StringValue("ok"), storage.StringValue("ok"), storage.StringValue("err")},
	}, map[string]int64{"status": 0}, 3)
	if ts == nil || ts.RowCount != 3 || len(ts.Columns) != 3 {
		t.Fatalf("unexpected BuildTableStatsParallel result: %+v", ts)
	}

	p := NewPlanner()
	if n := p.BuildDMLPlanNode("INSERT", "orders", "", schema, ts, 0); n == nil || n.Type != NodeModifyTable {
		t.Fatalf("unexpected INSERT PlanNode: %+v", n)
	}
	if n := p.BuildDMLPlanNode("UPDATE", "orders", "id = 1", schema, ts, 1); n == nil || n.Type != NodeModifyTable {
		t.Fatalf("unexpected UPDATE PlanNode: %+v", n)
	}
	if n := p.BuildDMLPlanNode("DELETE", "orders", "", schema, ts, 3); n == nil || n.Type != NodeModifyTable {
		t.Fatalf("unexpected DELETE PlanNode: %+v", n)
	}

	if !HasTopLevelSetOp("SELECT 1 UNION SELECT 2") {
		t.Fatal("expected HasTopLevelSetOp true")
	}
	if HasTopLevelSetOp("SELECT 1 WHERE id IN (SELECT 1 UNION SELECT 2)") {
		t.Fatal("expected HasTopLevelSetOp false for nested UNION")
	}

	for _, tc := range []struct{ in, want string }{
		{"<", ">"},
		{"<=", ">="},
		{">", "<"},
		{">=", "<="},
		{"=", "="},
	} {
		if got := flipComparisonOp(tc.in); got != tc.want {
			t.Fatalf("flipComparisonOp(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPlanner_Validator_WindowFrame_And_Helpers(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "events",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}
	scope := NewTableScopeFromMap(map[string]*storage.TableSchema{"e": schema})
	scope.SetPostgres(true)

	if err := ValidateSubqueryColumnCount(proc.ParseExprLowest("1 + 2")); err != nil {
		t.Fatalf("ValidateSubqueryColumnCount: %v", err)
	}

	if wf := parseWindowFrame("ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING"); wf == nil {
		t.Fatal("expected parseWindowFrame ROWS BETWEEN to succeed")
	}
	if wf := parseWindowFrame("RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW"); wf == nil {
		t.Fatal("expected parseWindowFrame RANGE BETWEEN to succeed")
	}

	parts := splitTopLevelCommas("a, func(1, 2), 'x,y', b")
	if len(parts) != 4 {
		t.Fatalf("expected 4 comma parts, got %v", parts)
	}
	masked := maskSubqueries("id IN (SELECT id FROM t) AND x = 1")
	if masked == "" {
		t.Fatal("expected non-empty maskSubqueries")
	}
	if !isSimpleBetweenBound(proc.ParseExprLowest("100")) || isSimpleBetweenBound(proc.ParseExprLowest("(SELECT 1)")) {
		t.Fatal("unexpected isSimpleBetweenBound result")
	}
	if !isIntColumn(schema, "id") || isIntColumn(schema, "name") {
		t.Fatal("unexpected isIntColumn result")
	}
}
