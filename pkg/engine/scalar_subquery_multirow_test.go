package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestScalarSubquery_MultiRowError(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_outer (id INT PRIMARY KEY, k INT)`); err != nil {
		t.Fatalf("create t_outer: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_sub (id INT PRIMARY KEY, k INT, v INT)`); err != nil {
		t.Fatalf("create t_sub: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_outer VALUES (1, 10), (2, 20)`); err != nil {
		t.Fatalf("insert t_outer: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_sub VALUES (1, 10, 100), (2, 10, 200)`); err != nil {
		t.Fatalf("insert t_sub: %v", err)
	}

	queries := []struct {
		name string
		sql  string
	}{
		{"select_list_uncorrelated", `SELECT (SELECT v FROM t_sub)`},
		{"select_list_with_from", `SELECT id, (SELECT v FROM t_sub) FROM t_outer`},
		{"where_uncorrelated", `SELECT id FROM t_outer WHERE id = (SELECT id FROM t_sub)`},
		{"where_correlated", `SELECT id FROM t_outer WHERE id = (SELECT id FROM t_sub WHERE t_sub.k = t_outer.k)`},
		{"select_list_correlated", `SELECT id, (SELECT v FROM t_sub WHERE t_sub.k = t_outer.k) FROM t_outer WHERE id = 1`},
		{"update_set", `UPDATE t_outer SET k = (SELECT v FROM t_sub) WHERE id = 1`},
		{"insert_values", `INSERT INTO t_outer VALUES (3, (SELECT v FROM t_sub))`},
		{"case_when", `SELECT CASE WHEN id = 1 THEN (SELECT v FROM t_sub) ELSE 0 END FROM t_outer`},
		{"order_by", `SELECT id FROM t_outer ORDER BY (SELECT v FROM t_sub)`},
		{"having", `SELECT k, COUNT(*) FROM t_outer GROUP BY k HAVING COUNT(*) = (SELECT id FROM t_sub)`},
	}

	for _, tc := range queries {
		t.Run(tc.name, func(t *testing.T) {
			res, err := coord.ExecuteSQL(tc.sql)
			if err == nil {
				t.Fatalf("expected multi-row scalar subquery error for %s (%s), but succeeded with rows=%v", tc.name, tc.sql, res.Rows)
			}
		})
	}
}
