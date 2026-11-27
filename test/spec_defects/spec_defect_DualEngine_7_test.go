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

// TestSpecDefect_DualEngine_7 verifies the spec discrepancy:
// Discrepancy Type: DualEngine
// Details: Row count divergence across engines: MemEngine vs WiredTiger (BIGINT precision in CompareValuesCS)
func TestSpecDefect_DualEngine_7(t *testing.T) {
	if testing.Short() {
		t.Skip("TDD RED: DEFECT-ENGINE-DualEngine-7 - pending resolution sprint")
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

	sessID := "TestSpecDefect_DualEngine_7_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	// Setup Schema & Data on both engines
	_, err1 := coord1.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w2_86914 (id INT PRIMARY KEY, c1 BIGINT, c2 BIGINT);")
	_, err2 := coord2.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w2_86914 (id INT PRIMARY KEY, c1 BIGINT, c2 BIGINT);")
	if err1 != nil || err2 != nil {
		t.Fatalf("setup DDL failed: eng1=%v, eng2=%v", err1, err2)
	}
	_, _ = coord2.ExecuteSessionSQL(sessID, "CREATE INDEX idx_fuzz_w2_86914_c1 ON fuzz_w2_86914(c1);")

	inserts := []string{
		"INSERT INTO fuzz_w2_86914 VALUES (1, -1, NULL);",
		"INSERT INTO fuzz_w2_86914 VALUES (2, -1, -9223372036854775808);",
		"INSERT INTO fuzz_w2_86914 VALUES (3, 9223372036854775806, 1000000);",
		"INSERT INTO fuzz_w2_86914 VALUES (4, -9223372036854775808, NULL);",
		"INSERT INTO fuzz_w2_86914 VALUES (5, 9223372036854775806, 9223372036854775806);",
		"INSERT INTO fuzz_w2_86914 VALUES (6, NULL, NULL);",
		"INSERT INTO fuzz_w2_86914 VALUES (7, NULL, 9223372036854775807);",
		"INSERT INTO fuzz_w2_86914 VALUES (8, 9223372036854775806, 9223372036854775806);",
		"INSERT INTO fuzz_w2_86914 VALUES (9, NULL, 9223372036854775806);",
		"INSERT INTO fuzz_w2_86914 VALUES (10, -1, 9223372036854775806);",
		"BEGIN TRANSACTION; UPDATE fuzz_w2_86914 SET c1 = 1000000 WHERE id = 4; COMMIT;",
		"INSERT INTO fuzz_w2_86914 VALUES (843, -9223372036854775808, -9223372036854775808);",
		"DELETE FROM fuzz_w2_86914 WHERE id = 6;",

	}
	for _, dml := range inserts {
		if _, err := coord1.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng1 insert failed: %v", err)
		}
		if _, err := coord2.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng2 insert failed: %v", err)
		}
	}

	res1, err1 := coord1.ExecuteSessionSQL(sessID, "SELECT (c2 % 10), (id % 3) FROM fuzz_w2_86914 WHERE (c1 >= 9223372036854775807) ORDER BY id;")
	res2, err2 := coord2.ExecuteSessionSQL(sessID, "SELECT (c2 % 10), (id % 3) FROM fuzz_w2_86914 WHERE (c1 >= 9223372036854775807) ORDER BY id;")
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
