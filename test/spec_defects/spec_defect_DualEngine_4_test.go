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

// TestSpecDefect_DualEngine_4 verifies the spec discrepancy:
// Discrepancy Type: DualEngine
// Details: Row count divergence across engines: MemEngine vs WiredTiger
func TestSpecDefect_DualEngine_4(t *testing.T) {
	if testing.Short() {
		t.Skip("TDD RED: DEFECT-ENGINE-DualEngine-4 - pending resolution sprint")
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

	sessID := "TestSpecDefect_DualEngine_4_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	// Setup Schema & Data on both engines
	_, err1 := coord1.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w1_16633 (id INT PRIMARY KEY, c1 VARCHAR(50), c2 VARCHAR(50));")
	_, err2 := coord2.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w1_16633 (id INT PRIMARY KEY, c1 VARCHAR(50), c2 VARCHAR(50));")
	if err1 != nil || err2 != nil {
		t.Fatalf("setup DDL failed: eng1=%v, eng2=%v", err1, err2)
	}
	_, _ = coord2.ExecuteSessionSQL(sessID, "CREATE INDEX idx_fuzz_w1_16633_c1 ON fuzz_w1_16633(c1);")

	inserts := []string{
		"INSERT INTO fuzz_w1_16633 VALUES (1, '한글_UTF8_테스트_🚀', '');",
		"INSERT INTO fuzz_w1_16633 VALUES (2, '123', 'null');",
		"INSERT INTO fuzz_w1_16633 VALUES (3, NULL, '/* block */');",
		"INSERT INTO fuzz_w1_16633 VALUES (4, NULL, '');",
		"INSERT INTO fuzz_w1_16633 VALUES (5, 'a', '한글_UTF8_테스트_🚀');",
		"INSERT INTO fuzz_w1_16633 VALUES (6, '/* block */', 'O''Reilly');",
		"INSERT INTO fuzz_w1_16633 VALUES (7, 'O''Reilly', '''--');",
		"INSERT INTO fuzz_w1_16633 VALUES (8, NULL, 'NULL');",
		"INSERT INTO fuzz_w1_16633 VALUES (9, NULL, NULL);",
		"INSERT INTO fuzz_w1_16633 VALUES (10, NULL, NULL);",
		"UPDATE fuzz_w1_16633 SET c1 = NULL WHERE id = 6;",
		"BEGIN TRANSACTION; UPDATE fuzz_w1_16633 SET c1 = 'A' WHERE id = 5; COMMIT;",
		"INSERT INTO fuzz_w1_16633 VALUES (690, 'null', 'hello world');",

	}
	for _, dml := range inserts {
		if _, err := coord1.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng1 insert failed: %v", err)
		}
		if _, err := coord2.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng2 insert failed: %v", err)
		}
	}

	res1, err1 := coord1.ExecuteSessionSQL(sessID, "SELECT UPPER(c1), UPPER(c2) FROM fuzz_w1_16633 WHERE (c1 < 'null') ORDER BY id;")
	res2, err2 := coord2.ExecuteSessionSQL(sessID, "SELECT UPPER(c1), UPPER(c2) FROM fuzz_w1_16633 WHERE (c1 < 'null') ORDER BY id;")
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
