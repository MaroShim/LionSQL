package spec_defects

import (
	"os"
	"path/filepath"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

// TestSpecDefect_DualEngine_8 reproduces dual-fuzz MemEngine vs WiredTiger
// row-count divergence on single-quote ('''') and space (' ') equality filters.
func TestSpecDefect_DualEngine_8(t *testing.T) {
	eng1 := memengine.New()
	_ = eng1.Open("")
	defer eng1.Close()
	cat1 := catalog.New(eng1)
	coord1 := engine.NewCoordinator(cat1, eng1, engine.Config{})

	wtDir := filepath.Join(t.TempDir(), "wt_spec_tdd_8")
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

	sessID := "TestSpecDefect_DualEngine_8_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	indexVariants := []struct {
		name string
		ddl  string
	}{
		{"ASC", "CREATE INDEX idx_fuzz_c1 ON fuzz_w_quote_space(c1 ASC);"},
		{"DESC", "CREATE INDEX idx_fuzz_c1 ON fuzz_w_quote_space(c1 DESC);"},
		{"COMPOSITE_DESC", "CREATE INDEX idx_fuzz_c1 ON fuzz_w_quote_space(c1 DESC, c2);"},
		{"COVERING", "CREATE INDEX idx_fuzz_c1 ON fuzz_w_quote_space(c1 DESC) INCLUDE (c2);"},
	}

	for _, iv := range indexVariants {
		t.Run(iv.name, func(t *testing.T) {
			_, _ = coord1.ExecuteSessionSQL(sessID, "DROP TABLE IF EXISTS fuzz_w_quote_space;")
			_, _ = coord2.ExecuteSessionSQL(sessID, "DROP TABLE IF EXISTS fuzz_w_quote_space;")

			ddl := "CREATE TABLE fuzz_w_quote_space (id INT PRIMARY KEY, c1 VARCHAR(50), c2 VARCHAR(50));"
			if _, err := coord1.ExecuteSessionSQL(sessID, ddl); err != nil {
				t.Fatalf("eng1 DDL failed: %v", err)
			}
			if _, err := coord2.ExecuteSessionSQL(sessID, ddl); err != nil {
				t.Fatalf("eng2 DDL failed: %v", err)
			}
			if _, err := coord2.ExecuteSessionSQL(sessID, iv.ddl); err != nil {
				t.Fatalf("eng2 CREATE INDEX failed: %v", err)
			}

			inserts := []string{
				"INSERT INTO fuzz_w_quote_space VALUES (1, '''', 'a');",
				"INSERT INTO fuzz_w_quote_space VALUES (2, '''', 'b');",
				"INSERT INTO fuzz_w_quote_space VALUES (3, '', 'c');",
				"INSERT INTO fuzz_w_quote_space VALUES (4, 'a', 'd');",
				"INSERT INTO fuzz_w_quote_space VALUES (5, 'A', 'e');",
				"INSERT INTO fuzz_w_quote_space VALUES (6, '''--', 'f');",
				"INSERT INTO fuzz_w_quote_space VALUES (7, NULL, 'g');",
			}
			for _, ins := range inserts {
				if _, err := coord1.ExecuteSessionSQL(sessID, ins); err != nil {
					t.Fatalf("eng1 insert failed (%s): %v", ins, err)
				}
				if _, err := coord2.ExecuteSessionSQL(sessID, ins); err != nil {
					t.Fatalf("eng2 insert failed (%s): %v", ins, err)
				}
			}

			queries := []string{
				"SELECT UPPER(c1), (id - 2) FROM fuzz_w_quote_space WHERE (c1 = '''') ORDER BY id;",
				"SELECT UPPER(c1), (id * 5) FROM fuzz_w_quote_space WHERE (c1 = ' ') ORDER BY id;",
			}
			for _, q := range queries {
				r1, err1 := coord1.ExecuteSessionSQL(sessID, q)
				r2, err2 := coord2.ExecuteSessionSQL(sessID, q)
				if err1 != nil || err2 != nil {
					t.Fatalf("query %q error: eng1=%v, eng2=%v", q, err1, err2)
				}
				if len(r1.Rows) != len(r2.Rows) {
					t.Errorf("TDD RED divergence on %q: MemEngine=%d rows (%v) vs WiredTiger=%d rows (%v)",
						q, len(r1.Rows), r1.Rows, len(r2.Rows), r2.Rows)
				}
			}
		})
	}
}
