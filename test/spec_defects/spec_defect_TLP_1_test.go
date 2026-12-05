package spec_defects

import (
	"testing"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/oracle"
	"lionsql/pkg/storage/memengine"
)

// TestSpecDefect_TLP_1 verifies the spec discrepancy:
// Discrepancy Type: TLP
// Details: TLP 3VL Partitioning violation for predicate (c1 = -1e-20)
func TestSpecDefect_TLP_1(t *testing.T) {
	if testing.Short() {
		t.Skip("TDD RED: DEFECT-ENGINE-TLP-1 - pending resolution sprint")
	}

	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_TLP_1_sess"
	cs, _ := coord.GetOrCreateSession(sessID)
	cs.Dialect = engine.DialectPostgres
	defer coord.CloseSession(sessID)

	// Setup Schema & Data
	_, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w3_62741 (id INT PRIMARY KEY, c1 FLOAT NOT NULL, c2 FLOAT);")
	if err != nil {
		t.Fatalf("setup DDL failed: %v", err)
	}

	inserts := []string{
		"INSERT INTO fuzz_w3_62741 VALUES (1, -999.99, -1e20);",
		"INSERT INTO fuzz_w3_62741 VALUES (2, 0.0, 0.0);",
		"INSERT INTO fuzz_w3_62741 VALUES (3, 0.0, 0.0);",
		"INSERT INTO fuzz_w3_62741 VALUES (4, 1e20, NULL);",
		"INSERT INTO fuzz_w3_62741 VALUES (5, -1.0, -1.0);",
		"INSERT INTO fuzz_w3_62741 VALUES (6, 0.0, -1e-20);",
		"INSERT INTO fuzz_w3_62741 VALUES (7, 1e-20, NULL);",
		"INSERT INTO fuzz_w3_62741 VALUES (8, 1.0, NULL);",
		"INSERT INTO fuzz_w3_62741 VALUES (9, 1.0, 0.00001);",
		"INSERT INTO fuzz_w3_62741 VALUES (10, -1e-20, NULL);",
		"UPDATE fuzz_w3_62741 SET c1 = -1e-20 WHERE id = 3;",
		"UPDATE fuzz_w3_62741 SET c1 = 1e-20 WHERE id = 3;",
		"UPDATE fuzz_w3_62741 SET c1 = 0.00001 WHERE id = 4;",

	}
	for _, dml := range inserts {
		if _, err := coord.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("insert failed: %v", err)
		}
	}

	_, _ = coord.ExecuteSessionSQL(sessID, "CREATE INDEX idx_fuzz_w3_62741_c1_eng1 ON fuzz_w3_62741(c1);")

	// 1. Run Total Count Query
	resTotal, err := coord.ExecuteSessionSQL(sessID, "SELECT COUNT(*) AS total FROM fuzz_w3_62741;")
	if err != nil {
		t.Fatalf("total count query failed: %v", err)
	}
	countTotal, err := oracle.ExtractCount(resTotal)
	if err != nil {
		t.Fatalf("failed to extract total count: %v", err)
	}

	// 2. Run Partition Queries (True, False, Null)
	partQueries := []string{
		"SELECT COUNT(*) AS total FROM fuzz_w3_62741 WHERE ((c1 = -1e-20));",
		"SELECT COUNT(*) AS total FROM fuzz_w3_62741 WHERE NOT ((c1 = -1e-20));",
		"SELECT COUNT(*) AS total FROM fuzz_w3_62741 WHERE ((c1 = -1e-20)) IS NULL;",
	}
	var sumPartitions int64
	for i, q := range partQueries {
		resPart, err := coord.ExecuteSessionSQL(sessID, q)
		if err != nil {
			t.Fatalf("partition query %d failed: %v", i, err)
		}
		c, err := oracle.ExtractCount(resPart)
		if err != nil {
			t.Fatalf("failed to extract partition %d count: %v", i, err)
		}
		sumPartitions += c
	}

	// 3. Assert TLP 3VL Invariant: Total == True + False + Null
	if countTotal != sumPartitions {
		t.Fatalf("TDD Discrepancy (TLP): Total (%d) != Sum of Partitions (%d)", countTotal, sumPartitions)
	}
}
