package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/planner"
	"lionsql/pkg/storage/memengine"
)

func TestExistsNullNot_Repro(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_a (id INT PRIMARY KEY, a INT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_b (id INT PRIMARY KEY, a INT, b INT, flag BOOLEAN)`); err != nil {
		t.Fatal(err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_a VALUES (1, 10), (2, 20), (3, 30)`); err != nil {
		t.Fatal(err)
	}
	// row 1: b=5, flag=NULL -> NOT (flag = true) is UNKNOWN -> must NOT match!
	// row 2: b=5, flag=false -> NOT (flag = true) is TRUE -> MUST match!
	// row 3: b=5, flag=true -> NOT (flag = true) is FALSE -> must NOT match!
	if _, err := coord.ExecuteSQL(`INSERT INTO t_b VALUES (1, 10, 5, NULL), (2, 20, 5, false), (3, 30, 5, true)`); err != nil {
		t.Fatal(err)
	}

	q := `SELECT x.id, x.a FROM t_a x WHERE EXISTS (SELECT 1 FROM t_b y WHERE y.a = x.a AND (y.b > 1 OR y.b IS NULL) AND NOT (y.flag = true)) ORDER BY x.id`
	p := planner.NewPlanner()
	qi, err := p.ParseSelect(q)
	if err != nil {
		t.Fatal(err)
	}
	_ = p.DecorrelateSubqueries(qi, func(s string) bool { return true })
	t.Logf("Decorrelated Joins=%d Where=%q", len(qi.Joins), qi.WhereClause)
	for i, j := range qi.Joins {
		t.Logf("  Join[%d]: type=%s table=%s alias=%s left=%s right=%s filter=%q", i, j.Type, j.Table, j.Alias, j.LeftKey, j.RightKey, j.Filter)
	}

	res, err := coord.ExecuteSQL(q)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Result rows (%d): %+v", len(res.Rows), res.Rows)
	if len(res.Rows) != 1 || res.Rows[0]["id"] != int64(2) {
		t.Fatalf("expected only row id=2, got %+v", res.Rows)
	}
}
