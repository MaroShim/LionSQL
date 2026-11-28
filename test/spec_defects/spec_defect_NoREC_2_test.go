package spec_defects

import (
	"fmt"
	"testing"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

// TestSpecDefect_NoREC_2 verifies the spec discrepancy:
// Discrepancy Type: NoREC
// Details: NoREC Invariant Violation: WHERE count (5) != SUM(CASE WHEN ...) (2) for predicate: (c1 = -0.0)
func TestSpecDefect_NoREC_2(t *testing.T) {
	if testing.Short() {
		t.Skip("TDD RED: DEFECT-ENGINE-NoREC-2 - pending resolution sprint")
	}

	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_NoREC_2_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	// Setup Schema & Data
	_, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w6_1134 (id INT PRIMARY KEY, c1 FLOAT NOT NULL, c2 FLOAT, c3 DECIMAL(10,2), c4 DECIMAL(10,2) NOT NULL, c5 DECIMAL(10,2));")
	if err != nil {
		t.Fatalf("setup DDL failed: %v", err)
	}

	inserts := []string{
		"INSERT INTO fuzz_w6_1134 VALUES (1, -1e-20, 0.00001, -0.10, 1234.56, 0.01);",
		"INSERT INTO fuzz_w6_1134 VALUES (2, -1.0, 0.00001, 1.00, -1.00, NULL);",
		"INSERT INTO fuzz_w6_1134 VALUES (3, -0.0, NULL, -0.01, 1234.56, -99999999.99);",
		"INSERT INTO fuzz_w6_1134 VALUES (4, 1e-20, 1e-20, NULL, 1.00, 0.10);",
		"INSERT INTO fuzz_w6_1134 VALUES (5, 3.14159, -1e-20, 99999999.99, 0.10, 99999999.99);",
		"INSERT INTO fuzz_w6_1134 VALUES (6, -999.99, NULL, 0.01, -0.10, -99999999.99);",
		"INSERT INTO fuzz_w6_1134 VALUES (7, -0.0, 1e-20, 0.00, -99999999.99, NULL);",
		"INSERT INTO fuzz_w6_1134 VALUES (8, -1e-20, 3.14159, NULL, -0.10, 99999999.99);",
		"INSERT INTO fuzz_w6_1134 VALUES (9, 0.00001, 0.0, NULL, 0.00, NULL);",
		"INSERT INTO fuzz_w6_1134 VALUES (10, 0.00001, -0.0, 99999999.99, -0.10, 1234.56);",
		"INSERT INTO fuzz_w6_1134 VALUES (459, 3.14159, 0.0, 0.00, -99999999.99, 0.00);",
		"UPDATE fuzz_w6_1134 SET c4 = 0.00 WHERE id = 3;",
		"UPDATE fuzz_w6_1134 SET c1 = -0.0 WHERE id = 3;",
		"BEGIN TRANSACTION; UPDATE fuzz_w6_1134 SET c1 = 1.0 WHERE id = 10; COMMIT;",

	}
	for _, dml := range inserts {
		if _, err := coord.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("insert failed: %v", err)
		}
	}

	_, err = coord.ExecuteSessionSQL(sessID, "CREATE INDEX idx_fuzz_w6_1134_c1_eng1 ON fuzz_w6_1134(c1);")
	if err != nil {
		t.Logf("create index err: %v", err)
	}

	// 1. Run Optimized Query
	resOpt, err := coord.ExecuteSessionSQL(sessID, "SELECT COUNT(*) AS total FROM fuzz_w6_1134 WHERE (c1 = -0.0);")
	if err != nil {
		t.Fatalf("optimized query failed: %v", err)
	}

	// 2. Run Unoptimized Query
	resUnopt, err := coord.ExecuteSessionSQL(sessID, "SELECT COALESCE(SUM(CASE WHEN (c1 = -0.0) THEN 1 ELSE 0 END), 0) AS total FROM fuzz_w6_1134;")
	if err != nil {
		t.Fatalf("unoptimized query failed: %v", err)
	}

	// 3. Assert Equivalence
	if len(resOpt.Rows) == 0 || len(resUnopt.Rows) == 0 {
		t.Fatalf("empty rows returned")
	}
	rowOpt := resOpt.Rows[0]
	rowUnopt := resUnopt.Rows[0]
	if fmt.Sprintf("%v", rowOpt) != fmt.Sprintf("%v", rowUnopt) {
		t.Fatalf("TDD Discrepancy: Optimized (%v) != Unoptimized (%v)", rowOpt, rowUnopt)
	}
}
