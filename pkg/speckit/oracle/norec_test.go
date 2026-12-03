package oracle

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
	"lionsql/pkg/storage/memengine"
)

func TestCheckNoREC_IgnoresUnoptimizedDataDomainErrorOnSkippedRows(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("memengine open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	sessID := "norec_overflow_sess"
	if _, err := coord.GetOrCreateSession(sessID); err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}
	defer coord.CloseSession(sessID)

	ddl := "CREATE TABLE t_norec_ovf (id INT PRIMARY KEY, c1 FLOAT, c2 INT);"
	if _, err := coord.ExecuteSessionSQL(sessID, ddl); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE INDEX idx_t_norec_c1 ON t_norec_ovf(c1);"); err != nil {
		t.Fatalf("CREATE INDEX failed: %v", err)
	}
	inserts := []string{
		"INSERT INTO t_norec_ovf VALUES (1, NULL, 2147483647);",
		"INSERT INTO t_norec_ovf VALUES (2, 1.0, 10);",
	}
	for _, ins := range inserts {
		if _, err := coord.ExecuteSessionSQL(sessID, ins); err != nil {
			t.Fatalf("INSERT failed (%s): %v", ins, err)
		}
	}

	cond := "((c1 = -1e20) AND (((c2 * 5) > 2147483647) OR ((c1 <> 0.0) OR (c2 BETWEEN -1 AND 1))))"
	pair := grammar.NoRECPair{
		Table:          grammar.TableSchema{Name: "t_norec_ovf"},
		OptimizedSQL:   fmt.Sprintf("SELECT COUNT(*) AS total FROM t_norec_ovf WHERE %s;", cond),
		UnoptimizedSQL: fmt.Sprintf("SELECT COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0) AS total FROM t_norec_ovf;", cond),
	}

	disc, err := CheckNoREC(coord, sessID, pair, ddl, inserts)
	if err != nil {
		t.Fatalf("CheckNoREC returned unexpected error: %v", err)
	}
	if disc != nil {
		t.Fatalf("expected nil discrepancy when unoptimized CASE hits data-domain overflow on skipped row, got: %+v", disc)
	}
}
