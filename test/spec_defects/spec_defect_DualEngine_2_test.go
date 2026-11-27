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

// TestSpecDefect_DualEngine_2 verifies the spec discrepancy:
// Discrepancy Type: DualEngine
// Details: Row count divergence across engines: MemEngine vs WiredTiger
func TestSpecDefect_DualEngine_2(t *testing.T) {
	if testing.Short() {
		t.Skip("TDD RED: DEFECT-ENGINE-DualEngine-2 - pending resolution sprint")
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

	sessID := "TestSpecDefect_DualEngine_2_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	// Setup Schema & Data on both engines
	_, err1 := coord1.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w2_3974 (id INT PRIMARY KEY, c1 VARCHAR(50), c2 SMALLINT NOT NULL);")
	_, err2 := coord2.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w2_3974 (id INT PRIMARY KEY, c1 VARCHAR(50), c2 SMALLINT NOT NULL);")
	if err1 != nil || err2 != nil {
		t.Fatalf("setup DDL failed: eng1=%v, eng2=%v", err1, err2)
	}
	_, _ = coord2.ExecuteSessionSQL(sessID, "CREATE INDEX idx_fuzz_w2_3974_c1 ON fuzz_w2_3974(c1);")

	inserts := []string{
		"INSERT INTO fuzz_w2_3974 VALUES (1, '한글_UTF8_테스트_🚀', 255);",
		"INSERT INTO fuzz_w2_3974 VALUES (2, 'null', -1);",
		"INSERT INTO fuzz_w2_3974 VALUES (3, 'foo', -32767);",
		"INSERT INTO fuzz_w2_3974 VALUES (4, 'SELECT * FROM t', -32767);",
		"INSERT INTO fuzz_w2_3974 VALUES (5, '''--', -32768);",
		"INSERT INTO fuzz_w2_3974 VALUES (6, NULL, -1);",
		"INSERT INTO fuzz_w2_3974 VALUES (7, 'NULL', 255);",
		"INSERT INTO fuzz_w2_3974 VALUES (8, 'NULL', -1);",
		"INSERT INTO fuzz_w2_3974 VALUES (9, NULL, -32767);",
		"INSERT INTO fuzz_w2_3974 VALUES (10, NULL, 32767);",

	}
	for _, dml := range inserts {
		if _, err := coord1.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng1 insert failed: %v", err)
		}
		if _, err := coord2.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng2 insert failed: %v", err)
		}
	}

	res1, err1 := coord1.ExecuteSessionSQL(sessID, "SELECT (c2 % 3) FROM fuzz_w2_3974 WHERE (c1 = '''--') ORDER BY id;")
	res2, err2 := coord2.ExecuteSessionSQL(sessID, "SELECT (c2 % 3) FROM fuzz_w2_3974 WHERE (c1 = '''--') ORDER BY id;")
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
