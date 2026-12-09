package engine_test

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

// TestCompositeIndex_DuplicateColumnEquality_NotDropped verifies that when a query
// has contradictory or duplicate equality predicates on the same column covered by a
// composite index (e.g. c2 = -1 AND c1 = -1 AND c2 = -9223372036854775807), the
// non-indexed equality predicate is preserved in the residual Filter node rather than
// silently dropped.
func TestCompositeIndex_DuplicateColumnEquality_NotDropped(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("memengine open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	for _, ddl := range []string{
		`CREATE TABLE dup_eq_t (id INT PRIMARY KEY, c1 BIGINT, c2 BIGINT);`,
		`CREATE INDEX idx_dup_eq_c1_c2 ON dup_eq_t (c1, c2);`,
		`INSERT INTO dup_eq_t VALUES (1, -1, -9223372036854775807);`,
		`INSERT INTO dup_eq_t VALUES (2, -1, -1);`,
		`INSERT INTO dup_eq_t VALUES (3, 0, 0);`,
	} {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Fatalf("setup %q failed: %v", ddl, err)
		}
	}

	queries := []string{
		`SELECT COUNT(*) AS total FROM dup_eq_t WHERE (((c2 = -1) AND (((c1 = -1) AND (c2 = -9223372036854775807)) AND ((c2 <> -9223372036854775808) AND (id < 100)))) AND ((id - 2) > -2147483648));`,
		`SELECT COUNT(*) AS total FROM dup_eq_t WHERE (c2 = -9223372036854775807) AND (c1 = -1) AND (c2 = -1);`,
	}
	for _, q := range queries {
		res, err := coord.ExecuteSQL(q)
		if err != nil {
			t.Fatalf("query %q failed: %v", q, err)
		}
		if len(res.Rows) != 1 || fmt.Sprintf("%v", res.Rows[0]["total"]) != "0" {
			t.Fatalf("query %q: expected total=0, got %v", q, res.Rows)
		}
	}
}
