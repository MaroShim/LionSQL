package planner

import "testing"

func FuzzPlannerParseSelect(f *testing.F) {
	seeds := []string{
		"",
		"SELECT a, b FROM t WHERE x = 1",
		"WITH cte AS (SELECT 1 AS a) SELECT a FROM cte",
		"SELECT a, ROW_NUMBER() OVER (PARTITION BY a ORDER BY b ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) FROM t",
		"SELECT * FROM a JOIN b ON a.id = b.id LEFT JOIN c ON b.id = c.id",
		"SELECT 'FROM (SELECT 1)' FROM (SELECT 2) sub",
		"SELECT (((((1))))) FROM [t",
		"WITH r AS (SELECT 1 UNION ALL SELECT 2) SELECT * FROM r",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	p := NewPlanner()
	f.Fuzz(func(t *testing.T, query string) {
		if len(query) > 2048 {
			return
		}
		_, _ = p.ParseSelect(query)
		_, _ = ParseCTEs(query)
		_, _ = ParseWindowDef(query)
		_, _, _, _ = parseFromAndJoins(query)
	})
}
