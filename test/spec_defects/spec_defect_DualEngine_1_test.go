package spec_defects

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

// TestSpecDefect_DualEngine_1 verifies the spec discrepancy:
// Discrepancy Type: DualEngine
// Details: Transactional mutation error divergence between engines
func TestSpecDefect_DualEngine_1(t *testing.T) {
	if testing.Short() {
		t.Skip("TDD RED: DEFECT-ENGINE-DualEngine-1 - pending resolution sprint")
	}

	eng1 := memengine.New()
	_ = eng1.Open("")
	defer eng1.Close()
	cat1 := catalog.New(eng1)
	coord1 := engine.NewCoordinator(cat1, eng1, engine.Config{})

	wtDir := filepath.Join(t.TempDir(), "wt_spec_tdd")
	eng2 := wiredtiger.New()
	if err := eng2.Open(wtDir); err != nil {
		t.Skipf("WiredTiger not available in this build: %v", err)
		return
	}
	defer func() {
		_ = eng2.Close()
		_ = os.RemoveAll(wtDir)
	}()
	cat2 := catalog.New(eng2)
	coord2 := engine.NewCoordinator(cat2, eng2, engine.Config{})

	sessID := "TestSpecDefect_DualEngine_1_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	// Setup Schema & Data on both engines
	_, err1 := coord1.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_m1_56028_p (id INT PRIMARY KEY, c1 BIT, c2 VARCHAR(50), c3 INT NOT NULL);\nCREATE TABLE fuzz_m1_56028_s (id INT PRIMARY KEY, c1 DECIMAL(10,2) NOT NULL, c2 BIT NOT NULL, c3 TINYINT, t1_id INT NOT NULL);")
	_, err2 := coord2.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_m1_56028_p (id INT PRIMARY KEY, c1 BIT, c2 VARCHAR(50), c3 INT NOT NULL);\nCREATE TABLE fuzz_m1_56028_s (id INT PRIMARY KEY, c1 DECIMAL(10,2) NOT NULL, c2 BIT NOT NULL, c3 TINYINT, t1_id INT NOT NULL);")
	if err1 != nil || err2 != nil {
		t.Fatalf("setup DDL failed: eng1=%v, eng2=%v", err1, err2)
	}

	_, _ = coord2.ExecuteSessionSQL(sessID, "CREATE INDEX idx_fuzz_m1_56028_p_c1 ON fuzz_m1_56028_p(c1);")

	inserts := []string{
		"INSERT INTO fuzz_m1_56028_p VALUES (1, 0, ' ', 1);",
		"INSERT INTO fuzz_m1_56028_p VALUES (2, 0, '''', 2147483647);",
		"INSERT INTO fuzz_m1_56028_p VALUES (3, 0, 'foo', -2147483648);",
		"INSERT INTO fuzz_m1_56028_p VALUES (4, NULL, NULL, 2147483646);",
		"INSERT INTO fuzz_m1_56028_p VALUES (5, 1, '123', 0);",
		"INSERT INTO fuzz_m1_56028_p VALUES (6, NULL, NULL, 100);",
		"INSERT INTO fuzz_m1_56028_p VALUES (7, 1, NULL, -2147483647);",
		"INSERT INTO fuzz_m1_56028_p VALUES (8, NULL, 'SELECT * FROM t', 100);",
		"INSERT INTO fuzz_m1_56028_p VALUES (9, 0, NULL, 100);",
		"INSERT INTO fuzz_m1_56028_p VALUES (10, 1, '''', 2147483647);",
		"INSERT INTO fuzz_m1_56028_s VALUES (1, -1.00, 0, 255, 8);",
		"INSERT INTO fuzz_m1_56028_s VALUES (2, 99999999.99, 1, NULL, 8);",
		"INSERT INTO fuzz_m1_56028_s VALUES (3, 0.00, 1, 254, 8);",
		"INSERT INTO fuzz_m1_56028_s VALUES (4, -0.01, 0, NULL, 4);",
		"INSERT INTO fuzz_m1_56028_s VALUES (5, 0.10, 0, 255, 2);",
		"INSERT INTO fuzz_m1_56028_s VALUES (6, -0.10, 1, 254, 9);",
		"INSERT INTO fuzz_m1_56028_s VALUES (7, -1.00, 1, 42, 3);",
		"INSERT INTO fuzz_m1_56028_s VALUES (8, -1.00, 0, 1, 9);",
		"INSERT INTO fuzz_m1_56028_s VALUES (9, 0.00, 1, NULL, 9);",
		"INSERT INTO fuzz_m1_56028_s VALUES (10, -0.01, 1, 254, 2);",
		"DELETE FROM fuzz_m1_56028_p WHERE id = 8;",
		"BEGIN TRANSACTION; UPDATE fuzz_m1_56028_p SET c1 = 1 WHERE id = 1; COMMIT;",
		"UPDATE fuzz_m1_56028_p SET c1 = 0 WHERE id = 6;",

	}
	for _, dml := range inserts {
		if _, err := coord1.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng1 insert failed: %v", err)
		}
		if _, err := coord2.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng2 insert failed: %v", err)
		}
	}

	res1, err1 := coord1.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION; UPDATE fuzz_m1_56028_p SET c1 = 0 WHERE id = 6; COMMIT;")
	res2, err2 := coord2.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION; UPDATE fuzz_m1_56028_p SET c1 = 0 WHERE id = 6; COMMIT;")
	if (err1 != nil) != (err2 != nil) {
		t.Fatalf("TDD RED DualEngine Error Discrepancy: eng1=%v vs eng2=%v", err1, err2)
	}
	if fmt.Sprintf("%v", res1.Rows) != fmt.Sprintf("%v", res2.Rows) {
		t.Fatalf("TDD RED DualEngine Result Discrepancy: eng1=%v vs eng2=%v", res1.Rows, res2.Rows)
	}
}
