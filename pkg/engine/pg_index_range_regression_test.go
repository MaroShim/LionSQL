package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestRegression_PG_IndexedStringRangeScanTLP(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "pg-idx-range-tlp"
	cs, _ := coord.GetOrCreateSession(sessID)
	cs.Dialect = DialectPostgres
	defer coord.CloseSession(sessID)

	if _, err := coord.ExecuteSessionSQL(sessID, `
		CREATE TABLE pg_idx_tlp (id INT PRIMARY KEY, c1 VARCHAR(50), c2 DECIMAL(10,2), c3 TINYINT);
		CREATE INDEX idx_pg_idx_tlp_c1 ON pg_idx_tlp(c1);
		INSERT INTO pg_idx_tlp VALUES (1, 'NULL', NULL, NULL);
		INSERT INTO pg_idx_tlp VALUES (2, '''', -99999999.99, NULL);
		INSERT INTO pg_idx_tlp VALUES (3, NULL, -1.00, NULL);
		INSERT INTO pg_idx_tlp VALUES (4, NULL, 1234.56, 1);
		INSERT INTO pg_idx_tlp VALUES (5, 'SELECT * FROM t', NULL, 254);
		INSERT INTO pg_idx_tlp VALUES (6, 'NULL', NULL, NULL);
		INSERT INTO pg_idx_tlp VALUES (7, '-- comment', 99.99, 1);
		INSERT INTO pg_idx_tlp VALUES (8, NULL, 1.00, NULL);
		INSERT INTO pg_idx_tlp VALUES (9, 'hello world', 99999999.99, 1);
		INSERT INTO pg_idx_tlp VALUES (10, 'hello world', 99999999.99, NULL);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	queries := []string{
		"SELECT COUNT(*) AS total FROM pg_idx_tlp WHERE ((c1 < 'hello world'));",
		"SELECT COUNT(*) AS total FROM pg_idx_tlp WHERE NOT ((c1 < 'hello world'));",
		"SELECT COUNT(*) AS total FROM pg_idx_tlp WHERE ((c1 < 'hello world')) IS NULL;",
	}
	var sum int64
	for _, q := range queries {
		res, err := coord.ExecuteSessionSQL(sessID, q)
		if err != nil {
			t.Fatalf("query %q failed: %v", q, err)
		}
		sum += res.Rows[0]["total"].(int64)
	}
	if sum != 10 {
		t.Fatalf("TLP partition sum mismatch on indexed VARCHAR under PG CS: expected 10, got %d", sum)
	}
}

func TestRegression_PG_StringGreaterEqualNullLiteralTLP(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "pg-ge-null-literal-tlp"
	cs, _ := coord.GetOrCreateSession(sessID)
	cs.Dialect = DialectPostgres
	defer coord.CloseSession(sessID)

	if _, err := coord.ExecuteSessionSQL(sessID, `
		CREATE TABLE fuzz_ge_null (id INT PRIMARY KEY, c1 VARCHAR(50), c2 BIT, c3 BIT NOT NULL);
		INSERT INTO fuzz_ge_null VALUES (1, '''', 0, 1);
		INSERT INTO fuzz_ge_null VALUES (2, '''', NULL, 1);
		INSERT INTO fuzz_ge_null VALUES (3, 'hello world', NULL, 1);
		INSERT INTO fuzz_ge_null VALUES (4, 'foo', NULL, 0);
		INSERT INTO fuzz_ge_null VALUES (5, NULL, 0, 1);
		INSERT INTO fuzz_ge_null VALUES (6, NULL, 1, 1);
		INSERT INTO fuzz_ge_null VALUES (7, '''', NULL, 1);
		INSERT INTO fuzz_ge_null VALUES (8, NULL, 1, 0);
		INSERT INTO fuzz_ge_null VALUES (9, NULL, 0, 0);
		INSERT INTO fuzz_ge_null VALUES (10, NULL, 0, 1);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	queries := []string{
		"SELECT COUNT(*) AS total FROM fuzz_ge_null WHERE ((c1 >= 'NULL'));",
		"SELECT COUNT(*) AS total FROM fuzz_ge_null WHERE NOT ((c1 >= 'NULL'));",
		"SELECT COUNT(*) AS total FROM fuzz_ge_null WHERE ((c1 >= 'NULL')) IS NULL;",
	}
	var sum int64
	for _, q := range queries {
		res, err := coord.ExecuteSessionSQL(sessID, q)
		if err != nil {
			t.Fatalf("query %q failed: %v", q, err)
		}
		sum += res.Rows[0]["total"].(int64)
	}
	if sum != 10 {
		t.Fatalf("TLP partition sum mismatch on (c1 >= 'NULL') under PG CS: expected 10, got %d", sum)
	}
}

func TestRegression_PG_IndexedStringEqAndRangeEmptyTLP(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "pg-idx-eq-range-empty-tlp"
	cs, _ := coord.GetOrCreateSession(sessID)
	cs.Dialect = DialectPostgres
	defer coord.CloseSession(sessID)

	if _, err := coord.ExecuteSessionSQL(sessID, `
		CREATE TABLE pg_idx_eq_tlp (id INT PRIMARY KEY, c1 VARCHAR(50) NOT NULL, c2 BIT NOT NULL);
		CREATE INDEX idx_pg_idx_eq_tlp_c1 ON pg_idx_eq_tlp(c1);
		INSERT INTO pg_idx_eq_tlp VALUES (1, 'hello world', 0);
		INSERT INTO pg_idx_eq_tlp VALUES (2, 'SELECT * FROM t', 1);
		INSERT INTO pg_idx_eq_tlp VALUES (3, 'NULL', 1);
		INSERT INTO pg_idx_eq_tlp VALUES (4, 'a', 1);
		INSERT INTO pg_idx_eq_tlp VALUES (5, 'SELECT * FROM t', 0);
		INSERT INTO pg_idx_eq_tlp VALUES (6, 'O''Reilly', 1);
		INSERT INTO pg_idx_eq_tlp VALUES (7, 'null', 0);
		INSERT INTO pg_idx_eq_tlp VALUES (8, '''--', 0);
		INSERT INTO pg_idx_eq_tlp VALUES (9, 'hello world', 0);
		INSERT INTO pg_idx_eq_tlp VALUES (10, '/* block */', 1);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. Point lookup with CI index must still respect CS ('null' != 'NULL')
	eqQueries := []string{
		"SELECT COUNT(*) AS total FROM pg_idx_eq_tlp WHERE ((c1 = 'null'));",
		"SELECT COUNT(*) AS total FROM pg_idx_eq_tlp WHERE NOT ((c1 = 'null'));",
		"SELECT COUNT(*) AS total FROM pg_idx_eq_tlp WHERE ((c1 = 'null')) IS NULL;",
	}
	var eqSum int64
	for _, q := range eqQueries {
		res, err := coord.ExecuteSessionSQL(sessID, q)
		if err != nil {
			t.Fatalf("query %q failed: %v", q, err)
		}
		eqSum += res.Rows[0]["total"].(int64)
	}
	if eqSum != 10 {
		t.Fatalf("TLP partition sum mismatch on indexed (c1 = 'null') under PG CS: expected 10, got %d", eqSum)
	}

	// 2. Range predicate with '>=' must not trigger '=' fallback in bounds.go
	geQueries := []string{
		"SELECT COUNT(*) AS total FROM pg_idx_eq_tlp WHERE (((c1 >= '') AND (c1 NOT LIKE 'a%')));",
		"SELECT COUNT(*) AS total FROM pg_idx_eq_tlp WHERE NOT (((c1 >= '') AND (c1 NOT LIKE 'a%')));",
		"SELECT COUNT(*) AS total FROM pg_idx_eq_tlp WHERE (((c1 >= '') AND (c1 NOT LIKE 'a%'))) IS NULL;",
	}
	var geSum int64
	for _, q := range geQueries {
		res, err := coord.ExecuteSessionSQL(sessID, q)
		if err != nil {
			t.Fatalf("query %q failed: %v", q, err)
		}
		geSum += res.Rows[0]["total"].(int64)
	}
	if geSum != 10 {
		t.Fatalf("TLP partition sum mismatch on indexed (c1 >= '' AND c1 NOT LIKE 'a%%') under PG CS: expected 10, got %d", geSum)
	}
}

func TestRegression_PG_WindowDenseRankCS(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "pg-win-dense-rank-cs"
	cs, _ := coord.GetOrCreateSession(sessID)
	cs.Dialect = DialectPostgres
	defer coord.CloseSession(sessID)

	if _, err := coord.ExecuteSessionSQL(sessID, `
		CREATE TABLE pg_win_rank (id INT PRIMARY KEY, c1 VARCHAR(20) NOT NULL);
		INSERT INTO pg_win_rank VALUES (1, 'alpha'), (2, 'ALPHA'), (3, 'beta'), (4, 'BETA');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, `
		SELECT id, DENSE_RANK() OVER (ORDER BY c1 ASC) AS rk FROM pg_win_rank ORDER BY id ASC;
	`)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(res.Rows) != 4 {
		t.Fatalf("expected 4 rows, got %d", len(res.Rows))
	}
	// Under PG CS: 'ALPHA' (1), 'BETA' (2), 'alpha' (3), 'beta' (4) -> 4 distinct ranks
	want := []int64{3, 1, 4, 2}
	for i, row := range res.Rows {
		if got := row["rk"]; got != want[i] {
			t.Fatalf("row %d (id=%v): expected rk=%d, got %v", i, row["id"], want[i], got)
		}
	}
}
