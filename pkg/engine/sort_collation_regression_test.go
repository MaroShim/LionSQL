package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestRegression_AggregateOrderByCollationAndNullString(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	// Setup table with NULL, 'NULL', 'A', 'foo', 'a'
	if _, err := coord.ExecuteSessionSQL("setup", `
		CREATE TABLE agg_sort_t (id INT PRIMARY KEY, c1 VARCHAR(50), c2 INT);
		INSERT INTO agg_sort_t VALUES
			(1, NULL, 10),
			(2, 'A', 20),
			(3, 'foo', 30),
			(4, 'NULL', 40),
			(5, 'a', 50);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. T-SQL (CI) mode: 'A' and 'a' merge into one group, and 'foo' < 'NULL' (CI: 'f' < 'n')
	tsqlSess := "tsql-agg-sort"
	csTSQL, _ := coord.GetOrCreateSession(tsqlSess)
	csTSQL.Dialect = DialectTSQL
	defer coord.CloseSession(tsqlSess)

	resTSQL, err := coord.ExecuteSessionSQL(tsqlSess, `
		SELECT c1, COUNT(*) AS cnt, COALESCE(SUM(c2), 0) AS s
		FROM agg_sort_t
		GROUP BY c1
		HAVING COUNT(*) >= 1
		ORDER BY c1, cnt, s;
	`)
	if err != nil {
		t.Fatalf("TSQL query failed: %v", err)
	}
	if len(resTSQL.Rows) != 4 {
		t.Fatalf("expected 4 CI groups, got %d: %+v", len(resTSQL.Rows), resTSQL.Rows)
	}
	// Expected T-SQL order: NULL (nil), 'A'/'a', 'foo', 'NULL'
	if resTSQL.Rows[0]["c1"] != nil || resTSQL.Rows[2]["c1"] != "foo" || resTSQL.Rows[3]["c1"] != "NULL" {
		t.Fatalf("expected T-SQL CI order [nil, A/a, foo, 'NULL'], got: [%v, %v, %v, %v]",
			resTSQL.Rows[0]["c1"], resTSQL.Rows[1]["c1"], resTSQL.Rows[2]["c1"], resTSQL.Rows[3]["c1"])
	}

	// 2. PG (CS + NULLS LAST) mode: 'A' (0x41) < 'NULL' (0x4E) < 'a' (0x61) < 'foo' (0x66) < nil
	pgSess := "pg-agg-sort"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	resPG, err := coord.ExecuteSessionSQL(pgSess, `
		SELECT c1, COUNT(*) AS cnt, COALESCE(SUM(c2), 0) AS s
		FROM agg_sort_t
		GROUP BY c1
		HAVING COUNT(*) >= 1
		ORDER BY c1, cnt, s;
	`)
	if err != nil {
		t.Fatalf("PG query failed: %v", err)
	}
	if len(resPG.Rows) != 5 {
		t.Fatalf("expected 5 CS groups, got %d: %+v", len(resPG.Rows), resPG.Rows)
	}
	if resPG.Rows[0]["c1"] != "A" || resPG.Rows[1]["c1"] != "NULL" || resPG.Rows[2]["c1"] != "a" || resPG.Rows[3]["c1"] != "foo" || resPG.Rows[4]["c1"] != nil {
		t.Fatalf("expected PG CS order [A, 'NULL', a, foo, nil], got: [%v, %v, %v, %v, %v]",
			resPG.Rows[0]["c1"], resPG.Rows[1]["c1"], resPG.Rows[2]["c1"], resPG.Rows[3]["c1"], resPG.Rows[4]["c1"])
	}
}
