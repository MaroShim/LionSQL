package oracle

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
	"lionsql/pkg/storage/memengine"
)

func TestCheckAlgebraic_SkipsDataDomainOverflowParity(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	sessID := "algebraic_overflow_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	ddl := `CREATE TABLE fuzz_w2_53163 (id INT PRIMARY KEY, c1 INT);`
	if _, err := coord.ExecuteSessionSQL(sessID, ddl); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	inserts := []string{
		`INSERT INTO fuzz_w2_53163 VALUES (1, -2147483648);`,
		`INSERT INTO fuzz_w2_53163 VALUES (2, 10);`,
	}
	for _, ins := range inserts {
		if _, err := coord.ExecuteSessionSQL(sessID, ins); err != nil {
			t.Fatalf("insert failed: %v", err)
		}
	}

	pair := grammar.AlgebraicDualityPair{
		Table:  grammar.TableSchema{Name: "fuzz_w2_53163"},
		QueryA: `SELECT id FROM fuzz_w2_53163 WHERE NOT ((((c1 - 2) > 100)) OR (NOT ((id IN (-1, -2147483648, NULL))))) ORDER BY id ASC;`,
		QueryB: `SELECT id FROM fuzz_w2_53163 WHERE (NOT ((c1 - 2) > 100)) AND (id IN (-1, -2147483648, NULL)) ORDER BY id ASC;`,
	}
	disc, err := CheckAlgebraic(coord, sessID, pair, ddl, inserts)
	if err != nil {
		t.Fatalf("CheckAlgebraic error: %v", err)
	}
	if disc != nil {
		t.Fatalf("expected nil discrepancy for data-domain overflow short-circuit difference, got: %+v", disc)
	}
}
