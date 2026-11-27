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

// TestSpecDefect_DualEngine_3 verifies the spec discrepancy:
// Discrepancy Type: DualEngine
// Details: Row count divergence across engines: MemEngine vs WiredTiger
func TestSpecDefect_DualEngine_3(t *testing.T) {
	if testing.Short() {
		t.Skip("TDD RED: DEFECT-ENGINE-DualEngine-3 - pending resolution sprint")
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

	sessID := "TestSpecDefect_DualEngine_3_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	// Setup Schema & Data on both engines
	_, err1 := coord1.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w3_18741 (id INT PRIMARY KEY, c1 VARCHAR(50), c2 INT, c3 BIGINT, c4 VARCHAR(50), c5 DECIMAL(10,2));")
	_, err2 := coord2.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w3_18741 (id INT PRIMARY KEY, c1 VARCHAR(50), c2 INT, c3 BIGINT, c4 VARCHAR(50), c5 DECIMAL(10,2));")
	if err1 != nil || err2 != nil {
		t.Fatalf("setup DDL failed: eng1=%v, eng2=%v", err1, err2)
	}
	_, _ = coord2.ExecuteSessionSQL(sessID, "CREATE INDEX idx_fuzz_w3_18741_c1 ON fuzz_w3_18741(c1);")

	inserts := []string{
		"INSERT INTO fuzz_w3_18741 VALUES (1, '123', 1, NULL, NULL, 1234.56);",
		"INSERT INTO fuzz_w3_18741 VALUES (2, '', -1, 9223372036854775807, '-- comment', NULL);",
		"INSERT INTO fuzz_w3_18741 VALUES (3, NULL, -1, 9223372036854775806, NULL, 0.01);",
		"INSERT INTO fuzz_w3_18741 VALUES (4, 'a', -2147483648, 0, 'O''Reilly', -99999999.99);",
		"INSERT INTO fuzz_w3_18741 VALUES (5, '''--', 1, NULL, '-- comment', NULL);",
		"INSERT INTO fuzz_w3_18741 VALUES (6, NULL, -2147483648, 9223372036854775807, 'NULL', 99999999.99);",
		"INSERT INTO fuzz_w3_18741 VALUES (7, ' ', NULL, NULL, '''--', NULL);",
		"INSERT INTO fuzz_w3_18741 VALUES (8, 'NULL', 0, NULL, 'hello world', NULL);",
		"INSERT INTO fuzz_w3_18741 VALUES (9, '/* block */', 2147483646, NULL, NULL, 99999999.99);",
		"INSERT INTO fuzz_w3_18741 VALUES (10, 'hello world', -1, 9223372036854775807, NULL, -0.01);",
		"INSERT INTO fuzz_w3_18741 VALUES (994, 'a', 42, -9223372036854775808, '123', NULL);",
		"INSERT INTO fuzz_w3_18741 VALUES (449, 'foo', -2147483648, -9223372036854775807, NULL, 1234.56);",

	}
	for _, dml := range inserts {
		if _, err := coord1.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng1 insert failed: %v", err)
		}
		if _, err := coord2.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng2 insert failed: %v", err)
		}
	}

	res1, err1 := coord1.ExecuteSessionSQL(sessID, "SELECT UPPER(c4), UPPER(c1), UPPER(c1) FROM fuzz_w3_18741 WHERE (c1 = '''') ORDER BY id;")
	res2, err2 := coord2.ExecuteSessionSQL(sessID, "SELECT UPPER(c4), UPPER(c1), UPPER(c1) FROM fuzz_w3_18741 WHERE (c1 = '''') ORDER BY id;")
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
