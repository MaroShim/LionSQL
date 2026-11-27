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

// TestSpecDefect_DualEngine_5 verifies the spec discrepancy:
// Discrepancy Type: DualEngine
// Details: Row count divergence across engines: MemEngine vs WiredTiger
func TestSpecDefect_DualEngine_5(t *testing.T) {
	if testing.Short() {
		t.Skip("TDD RED: DEFECT-ENGINE-DualEngine-5 - pending resolution sprint")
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

	sessID := "TestSpecDefect_DualEngine_5_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	// Setup Schema & Data on both engines
	_, err1 := coord1.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w0_27728 (id INT PRIMARY KEY, c1 VARCHAR(50) NOT NULL, c2 BIT, c3 TINYINT, c4 INT NOT NULL, c5 TINYINT NOT NULL);")
	_, err2 := coord2.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w0_27728 (id INT PRIMARY KEY, c1 VARCHAR(50) NOT NULL, c2 BIT, c3 TINYINT, c4 INT NOT NULL, c5 TINYINT NOT NULL);")
	if err1 != nil || err2 != nil {
		t.Fatalf("setup DDL failed: eng1=%v, eng2=%v", err1, err2)
	}
	_, _ = coord2.ExecuteSessionSQL(sessID, "CREATE INDEX idx_fuzz_w0_27728_c1 ON fuzz_w0_27728(c1);")

	inserts := []string{
		"INSERT INTO fuzz_w0_27728 VALUES (1, 'SELECT * FROM t', 0, 128, 1, 42);",
		"INSERT INTO fuzz_w0_27728 VALUES (2, '한글_UTF8_테스트_🚀', 1, 255, 100, 128);",
		"INSERT INTO fuzz_w0_27728 VALUES (3, '-- comment', 0, 254, -2147483647, 128);",
		"INSERT INTO fuzz_w0_27728 VALUES (4, '', 0, NULL, 100, 255);",
		"INSERT INTO fuzz_w0_27728 VALUES (5, ' ', 0, 255, 2147483646, 0);",
		"INSERT INTO fuzz_w0_27728 VALUES (6, 'foo', 1, NULL, 0, 42);",
		"INSERT INTO fuzz_w0_27728 VALUES (7, '-- comment', 0, 42, 1, 42);",
		"INSERT INTO fuzz_w0_27728 VALUES (8, '''', 0, 0, -1, 0);",
		"INSERT INTO fuzz_w0_27728 VALUES (9, 'A', NULL, 255, 1, 0);",
		"INSERT INTO fuzz_w0_27728 VALUES (10, '''', 0, 254, 1, 42);",
		"BEGIN TRANSACTION; UPDATE fuzz_w0_27728 SET c1 = 'O''Reilly' WHERE id = 6; COMMIT;",

	}
	for _, dml := range inserts {
		if _, err := coord1.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng1 insert failed: %v", err)
		}
		if _, err := coord2.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng2 insert failed: %v", err)
		}
	}

	res1, err1 := coord1.ExecuteSessionSQL(sessID, "SELECT (id % 3), c2, UPPER(c1), (id % 5), (c5 % 7), c2 FROM fuzz_w0_27728 WHERE (c1 >= 'NULL') ORDER BY id;")
	res2, err2 := coord2.ExecuteSessionSQL(sessID, "SELECT (id % 3), c2, UPPER(c1), (id % 5), (c5 % 7), c2 FROM fuzz_w0_27728 WHERE (c1 >= 'NULL') ORDER BY id;")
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
