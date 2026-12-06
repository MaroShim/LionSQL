package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestRegression_UnknownNullPredicateShortCircuitBeforeOverflow(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("setup", `
		CREATE TABLE unk_ovf_t (id INT PRIMARY KEY, c1 INT, c2 INT, c3 INT, c5 BIGINT);
		INSERT INTO unk_ovf_t VALUES (1, 10, 32766, 5, -9223372036854775808);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	queries := []string{
		`SELECT (c5 + 6) FROM unk_ovf_t WHERE (((c5 - 3) > 0) AND (COALESCE(c1, NULL) = NULL)) ORDER BY id;`,
		`SELECT COUNT(*) AS total FROM unk_ovf_t WHERE (((c5 - 5) > 1) AND NOT (((c3 = NULL) OR (c1 IS NULL))));`,
		`SELECT id FROM unk_ovf_t WHERE NOT ((((COALESCE(c2, 32766) = 32766) AND ((c3 - 1) > 1))) OR ((c1 >= NULL))) ORDER BY id ASC;`,
	}

	for _, dialect := range []Dialect{DialectPostgres, DialectTSQL} {
		sessID := "unk-ovf-" + string(rune('0'+int(dialect)))
		cs, _ := coord.GetOrCreateSession(sessID)
		cs.Dialect = dialect
		for _, q := range queries {
			res, err := coord.ExecuteSessionSQL(sessID, q)
			if err != nil {
				t.Fatalf("dialect=%v query=%q unexpected error: %v", dialect, q, err)
			}
			// First and third queries return 0 rows; COUNT(*) returns 1 row with 0.
			if len(res.Rows) > 1 {
				t.Fatalf("dialect=%v query=%q unexpected rows: %+v", dialect, q, res.Rows)
			}
		}
		coord.CloseSession(sessID)
	}
}
