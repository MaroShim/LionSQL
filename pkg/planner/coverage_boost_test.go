package planner

import (
	"testing"

	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func TestCoverageBoost_Planner_HelpersAndExplain(t *testing.T) {
	// Bounds helpers.
	if compareBoundStrings("abc", "abd") >= 0 {
		t.Fatalf("expected abc < abd")
	}
	sch := &storage.TableSchema{
		Name:    "t",
		Columns: []storage.Column{{Name: "id", Type: storage.TypeInt, PrimaryKey: true}},
	}
	if _, ok := ParseIndexInListWithVars("id IN (1, 2, 3)", sch, nil); !ok {
		t.Fatalf("expected ParseIndexInListWithVars ok")
	}

	// EXPLAIN options & JSON formatting.
	opts, rest, err := ParseExplainOptions("EXPLAIN (ANALYZE, FORMAT JSON) SELECT * FROM users")
	if err != nil || !opts.Analyze || opts.Format != "JSON" || rest == "" {
		t.Fatalf("ParseExplainOptions: opts=%+v rest=%q err=%v", opts, rest, err)
	}
	plan := &PlanNode{Type: "SeqScan", EstimatedRows: 100}
	if out, jErr := FormatPostgresPlanJSON(plan, false); jErr != nil || out == "" {
		t.Fatalf("FormatPostgresPlanJSON: out=%q err=%v", out, jErr)
	}

	// SplitProjections & ParseCTEs & ExtractWindowDefs & Clone.
	projs := SplitProjections("a, CONCAT(b, ','), c AS alias_c")
	if len(projs) != 3 {
		t.Fatalf("SplitProjections: got %v", projs)
	}
	ctes, body := ParseCTEs("WITH c AS (SELECT id FROM t) SELECT * FROM c")
	if len(ctes) != 1 || body == "" {
		t.Fatalf("ParseCTEs: ctes=%d body=%q", len(ctes), body)
	}
	p := NewPlanner()
	qi, err := p.ParseSelect("SELECT id, ROW_NUMBER() OVER (ORDER BY id) FROM t ORDER BY id DESC")
	if err != nil {
		t.Fatalf("ParseSelect: %v", err)
	}
	if qi.Clone() == nil {
		t.Fatalf("expected non-nil QueryInfo.Clone()")
	}
	if got := formatOrderByWithPGNulls([]sqlutil.OrderByItem{{Column: "id", Desc: true}}); got == "" {
		t.Fatalf("expected non-empty formatOrderByWithPGNulls")
	}
	if defs := ExtractWindowDefs("SUM(x) OVER (PARTITION BY y ORDER BY z)"); len(defs) == 0 {
		t.Fatalf("expected extracted window def")
	}
}
