package planner

import (
	"strings"
	"testing"
)

func TestIsInsideCaseExpr(t *testing.T) {
	tests := []struct {
		name  string
		where string
		probe string
		want  bool
	}{
		{"Plain", "a = 1 AND EXISTS (SELECT 1)", "EXISTS", false},
		{"InsideCaseWhen", "a = 1 AND CASE WHEN EXISTS (SELECT 1) THEN TRUE ELSE FALSE END", "EXISTS", true},
		{"AfterClosedCase", "CASE WHEN x = 1 THEN 1 END = 1 AND EXISTS (SELECT 1)", "EXISTS", false},
		{"NestedCase", "CASE WHEN CASE WHEN y THEN 1 END = 1 AND EXISTS (SELECT 1) THEN 1 END = 1", "EXISTS", true},
		{"CaseInLiteralIgnored", "note = 'CASE' AND EXISTS (SELECT 1)", "EXISTS", false},
		{"IdentWithCaseSubstring", "suitcase = 1 AND EXISTS (SELECT 1)", "EXISTS", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			idx := -1
			for i := 0; i+len(tc.probe) <= len(tc.where); i++ {
				if tc.where[i:i+len(tc.probe)] == tc.probe {
					idx = i
				}
			}
			if idx < 0 {
				t.Fatalf("probe %q not in %q", tc.probe, tc.where)
			}
			if got := isInsideCaseExpr(tc.where, idx); got != tc.want {
				t.Fatalf("isInsideCaseExpr = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDecorrelate_NotExistsWithOuterResidualIsNotRewritten(t *testing.T) {
	p := NewPlanner()
	q, err := p.ParseSelect("SELECT a.id FROM a_tbl a CROSS JOIN b_tbl b WHERE NOT EXISTS (SELECT 1 FROM c_tbl c WHERE c.a_id = a.id AND c.b_id = b.id);")
	if err != nil {
		t.Fatalf("ParseSelect failed: %v", err)
	}
	if err := p.DecorrelateSubqueries(q, nil); err != nil {
		t.Fatalf("DecorrelateSubqueries failed: %v", err)
	}
	for _, j := range q.Joins {
		if j.Type == "ANTI" || j.Type == "SEMI" {
			t.Fatalf("subquery with a residual outer correlation must not become %s join: %+v", j.Type, j)
		}
	}
}

func TestDecorrelate_NotExistsSingleCorrelationStillRewritten(t *testing.T) {
	p := NewPlanner()
	q, err := p.ParseSelect("SELECT a.id FROM a_tbl a WHERE NOT EXISTS (SELECT 1 FROM c_tbl c WHERE c.a_id = a.id AND c.kind = 'x');")
	if err != nil {
		t.Fatalf("ParseSelect failed: %v", err)
	}
	if err := p.DecorrelateSubqueries(q, nil); err != nil {
		t.Fatalf("DecorrelateSubqueries failed: %v", err)
	}
	if len(q.Joins) != 1 || q.Joins[0].Type != "ANTI" {
		t.Fatalf("expected one ANTI join, got %+v", q.Joins)
	}
}

func TestDecorrelate_ExistsInsideCaseIsNotRewritten(t *testing.T) {
	p := NewPlanner()
	q, err := p.ParseSelect("SELECT u.id FROM users u WHERE u.name != 'A' AND CASE WHEN EXISTS (SELECT 1 FROM orders o WHERE o.user_id = u.id) THEN TRUE ELSE FALSE END;")
	if err != nil {
		t.Fatalf("ParseSelect failed: %v", err)
	}
	if err := p.DecorrelateSubqueries(q, nil); err != nil {
		t.Fatalf("DecorrelateSubqueries failed: %v", err)
	}
	if len(q.Joins) != 0 {
		t.Fatalf("EXISTS inside CASE must not become a join, got %+v", q.Joins)
	}
	if !strings.Contains(q.WhereClause, "CASE WHEN EXISTS (SELECT 1 FROM orders") || !strings.Contains(q.WhereClause, "END") || strings.Contains(q.WhereClause, "WHEN AND") {
		t.Fatalf("WHERE clause mutated: %q", q.WhereClause)
	}
}
