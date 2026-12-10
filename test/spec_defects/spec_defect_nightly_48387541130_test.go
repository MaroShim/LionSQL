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

func TestSpecDefect_Nightly48387541130_Algebraic(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Nightly48387541130_Algebraic_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w1_62131 (id INT PRIMARY KEY, c1 DATETIME, c2 INT, c3 VARCHAR(50), c4 BIT);")
	if err != nil {
		t.Fatalf("setup DDL failed: %v", err)
	}

	inserts := []string{
		"INSERT INTO fuzz_w1_62131 VALUES (1, NULL, NULL, NULL, NULL);",
		"INSERT INTO fuzz_w1_62131 VALUES (2, '2026-01-01 00:00:00', NULL, '/* block */', NULL);",
		"INSERT INTO fuzz_w1_62131 VALUES (3, NULL, NULL, ' ', 1);",
		"INSERT INTO fuzz_w1_62131 VALUES (4, '1900-01-01 00:00:00', NULL, 'NULL', 1);",
		"INSERT INTO fuzz_w1_62131 VALUES (5, '2024-02-29 23:59:59', NULL, NULL, 0);",
		"INSERT INTO fuzz_w1_62131 VALUES (6, '2026-01-01 00:00:00', NULL, NULL, 1);",
		"INSERT INTO fuzz_w1_62131 VALUES (7, NULL, 2147483646, ' ', 0);",
		"INSERT INTO fuzz_w1_62131 VALUES (8, NULL, 2147483647, NULL, 0);",
		"INSERT INTO fuzz_w1_62131 VALUES (9, '1900-01-01 00:00:00', 100, NULL, 1);",
		"INSERT INTO fuzz_w1_62131 VALUES (10, '9999-12-31 23:59:59', NULL, 'null', 0);",
	}
	for _, dml := range inserts {
		if _, err := coord.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("insert failed: %v", err)
		}
	}

	resA, errA := coord.ExecuteSessionSQL(sessID, "SELECT id, MAX(CASE WHEN id % 2 = 0 THEN c2 ELSE NULL END) AS even_val, MAX(CASE WHEN id % 2 != 0 THEN c2 ELSE NULL END) AS odd_val FROM fuzz_w1_62131 GROUP BY id ORDER BY id ASC;")
	resB, errB := coord.ExecuteSessionSQL(sessID, "SELECT t1.id, (SELECT MAX(t2.c2) FROM fuzz_w1_62131 t2 WHERE t2.id = t1.id AND t2.id % 2 = 0) AS even_val, (SELECT MAX(t3.c2) FROM fuzz_w1_62131 t3 WHERE t3.id = t1.id AND t3.id % 2 != 0) AS odd_val FROM (SELECT DISTINCT id FROM fuzz_w1_62131) AS t1 ORDER BY t1.id ASC;")
	if (errA != nil) != (errB != nil) {
		t.Fatalf("TDD RED Algebraic Error Discrepancy: errA=%v vs errB=%v", errA, errB)
	}
	if errA != nil {
		return
	}
	if fmt.Sprintf("%v", resA.Rows) != fmt.Sprintf("%v", resB.Rows) {
		t.Fatalf("TDD RED Algebraic Result Discrepancy: QueryA=%v vs QueryB=%v", resA.Rows, resB.Rows)
	}
}

func TestSpecDefect_Nightly48387541130_SavepointDualEngine(t *testing.T) {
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

	sessID := "TestSpecDefect_Nightly48387541130_SP_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	_, err1 := coord1.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_m2_23150_p (id INT PRIMARY KEY, c1 INT NOT NULL, c2 FLOAT, c3 SMALLINT, c4 FLOAT);")
	_, err2 := coord2.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_m2_23150_p (id INT PRIMARY KEY, c1 INT NOT NULL, c2 FLOAT, c3 SMALLINT, c4 FLOAT);")
	if err1 != nil || err2 != nil {
		t.Fatalf("setup DDL failed: eng1=%v, eng2=%v", err1, err2)
	}

	inserts := []string{
		"INSERT INTO fuzz_m2_23150_p VALUES (1, -2147483647, NULL, NULL, 3.14159);",
		"INSERT INTO fuzz_m2_23150_p VALUES (2, 1, -1e-20, NULL, 0.0);",
		"INSERT INTO fuzz_m2_23150_p VALUES (3, 1, -1e-20, -32768, 3.14159);",
		"INSERT INTO fuzz_m2_23150_p VALUES (4, 42, -1e20, -1, 3.14159);",
		"INSERT INTO fuzz_m2_23150_p VALUES (5, 42, 1e20, 255, 0.0);",
		"INSERT INTO fuzz_m2_23150_p VALUES (6, -2147483648, -999.99, 255, NULL);",
		"INSERT INTO fuzz_m2_23150_p VALUES (7, 2147483647, NULL, -1, -1e20);",
		"INSERT INTO fuzz_m2_23150_p VALUES (8, -2147483648, -1e-20, 1, 1e20);",
		"INSERT INTO fuzz_m2_23150_p VALUES (9, 100, -999.99, 1, -1e20);",
		"INSERT INTO fuzz_m2_23150_p VALUES (10, -2147483647, NULL, NULL, 1.0);",
	}
	for _, dml := range inserts {
		if _, err := coord1.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng1 insert failed: %v", err)
		}
		if _, err := coord2.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng2 insert failed: %v", err)
		}
	}

	batch := "BEGIN TRANSACTION; UPDATE fuzz_m2_23150_p SET c1 = 42 WHERE id = 1; SAVE TRANSACTION sp_lvl1; UPDATE fuzz_m2_23150_p SET c1 = 100 WHERE id = 8; SAVE TRANSACTION sp_lvl2; UPDATE fuzz_m2_23150_p SET c1 = 2147483646 WHERE id = 1; ROLLBACK TRANSACTION sp_lvl2; UPDATE fuzz_m2_23150_p SET c1 = 2147483646 WHERE id = 8; ROLLBACK TRANSACTION sp_lvl1; UPDATE fuzz_m2_23150_p SET c1 = 42 WHERE id = 10; COMMIT;"
	res1, err1 := coord1.ExecuteSessionSQL(sessID, batch)
	res2, err2 := coord2.ExecuteSessionSQL(sessID, batch)
	if (err1 != nil) != (err2 != nil) {
		t.Fatalf("TDD RED DualEngine Error Discrepancy: eng1=%v vs eng2=%v", err1, err2)
	}
	if err1 != nil {
		return
	}
	if fmt.Sprintf("%v", res1.Rows) != fmt.Sprintf("%v", res2.Rows) {
		t.Fatalf("TDD RED DualEngine Result Discrepancy: eng1=%v vs eng2=%v", res1.Rows, res2.Rows)
	}
}
