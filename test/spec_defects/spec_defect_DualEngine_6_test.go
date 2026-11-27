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

// TestSpecDefect_DualEngine_6 verifies the spec discrepancy:
// Discrepancy Type: DualEngine
// Details: Row count divergence across engines: MemEngine vs WiredTiger
func TestSpecDefect_DualEngine_6(t *testing.T) {
	if testing.Short() {
		t.Skip("TDD RED: DEFECT-ENGINE-DualEngine-6 - pending resolution sprint")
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

	sessID := "TestSpecDefect_DualEngine_6_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	// Setup Schema & Data on both engines
	_, err1 := coord1.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w3_80377 (id INT PRIMARY KEY, c1 VARCHAR(50) NOT NULL, c2 FLOAT, c3 BIGINT, c4 BIT NOT NULL);")
	_, err2 := coord2.ExecuteSessionSQL(sessID, "CREATE TABLE fuzz_w3_80377 (id INT PRIMARY KEY, c1 VARCHAR(50) NOT NULL, c2 FLOAT, c3 BIGINT, c4 BIT NOT NULL);")
	if err1 != nil || err2 != nil {
		t.Fatalf("setup DDL failed: eng1=%v, eng2=%v", err1, err2)
	}
	_, _ = coord2.ExecuteSessionSQL(sessID, "CREATE INDEX idx_fuzz_w3_80377_c1 ON fuzz_w3_80377(c1);")

	inserts := []string{
		"INSERT INTO fuzz_w3_80377 VALUES (1, '123', -1e20, NULL, 1);",
		"INSERT INTO fuzz_w3_80377 VALUES (2, '123', -999.99, -9223372036854775808, 1);",
		"INSERT INTO fuzz_w3_80377 VALUES (3, '''--', 1.0, 9223372036854775807, 0);",
		"INSERT INTO fuzz_w3_80377 VALUES (4, 'null', 0.0, -9223372036854775807, 1);",
		"INSERT INTO fuzz_w3_80377 VALUES (5, 'a', NULL, NULL, 0);",
		"INSERT INTO fuzz_w3_80377 VALUES (6, '', -1e-20, -9223372036854775807, 0);",
		"INSERT INTO fuzz_w3_80377 VALUES (7, 'null', -999.99, 9223372036854775807, 1);",
		"INSERT INTO fuzz_w3_80377 VALUES (8, 'foo', NULL, NULL, 0);",
		"INSERT INTO fuzz_w3_80377 VALUES (9, 'a', 1.0, NULL, 0);",
		"INSERT INTO fuzz_w3_80377 VALUES (10, 'hello world', -1e-20, 0, 0);",
		"INSERT INTO fuzz_w3_80377 VALUES (304, 'foo', NULL, NULL, 0);",
		"UPDATE fuzz_w3_80377 SET c4 = 1 WHERE id = 3;",

	}
	for _, dml := range inserts {
		if _, err := coord1.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng1 insert failed: %v", err)
		}
		if _, err := coord2.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("eng2 insert failed: %v", err)
		}
	}

	res1, err1 := coord1.ExecuteSessionSQL(sessID, "SELECT ABS(c2), ABS(c2), ABS(c2), UPPER(c1) FROM fuzz_w3_80377 WHERE (((COALESCE(id, 0) = 0) OR ((c4 <> 0) OR ((c3 IS NOT NULL) AND (id = 2147483647)))) AND ((c1 < 'null') AND (id IN (-1, 1, 1)))) ORDER BY id;")
	res2, err2 := coord2.ExecuteSessionSQL(sessID, "SELECT ABS(c2), ABS(c2), ABS(c2), UPPER(c1) FROM fuzz_w3_80377 WHERE (((COALESCE(id, 0) = 0) OR ((c4 <> 0) OR ((c3 IS NOT NULL) AND (id = 2147483647)))) AND ((c1 < 'null') AND (id IN (-1, 1, 1)))) ORDER BY id;")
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
