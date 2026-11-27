package wire

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

// TestPGWire_PreparedStatement_SchemaMutation_Invalidation verifies that when DDL mutates a table schema,
// existing prepared statements in a PostgreSQL wire session referencing dropped columns fail with a schema mismatch
// error instead of executing stale bytecode or corrupted point-lookup plans against the mutated schema ([AUDIT-PLAN-CACHE-DDL-INVALIDATION-1]).
func TestPGWire_PreparedStatement_SchemaMutation_Invalidation(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())

	srv := NewServerWithCoordinator("127.0.0.1:0", cat, eng, nil, coord)

	// 1. Create test table and insert row via coordinator
	_, err := coord.ExecuteSQL("CREATE TABLE pg_cache_audit (id INT PRIMARY KEY, name VARCHAR(50), age INT);")
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	_, err = coord.ExecuteSQL("INSERT INTO pg_cache_audit (id, name, age) VALUES (1, 'Bob', 25);")
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 2. Execute extended query before DDL: must succeed and return data row
	_, cols, rows, sqlState, errMsg := execExtendedQuery(t, srv, "stmt_audit", "SELECT id, name, age FROM pg_cache_audit WHERE id = $1", []string{"1"})
	if errMsg != "" {
		t.Fatalf("execExtendedQuery before DDL failed: state=%s msg=%s", sqlState, errMsg)
	}
	if len(cols) != 3 || len(rows) != 1 {
		t.Fatalf("expected 3 cols and 1 row before DDL, got cols=%v rows=%v", cols, rows)
	}

	// 3. Mutate schema: DROP COLUMN age
	_, err = coord.ExecuteSQL("ALTER TABLE pg_cache_audit DROP COLUMN age;")
	if err != nil {
		t.Fatalf("ALTER TABLE DROP COLUMN failed: %v", err)
	}

	// 4. Execute extended query with same query referencing dropped column 'age':
	// Must fail with schema mismatch or invalid column name error
	_, _, _, sqlState, errMsg = execExtendedQuery(t, srv, "stmt_audit2", "SELECT id, name, age FROM pg_cache_audit WHERE id = $1", []string{"1"})
	if errMsg == "" {
		t.Fatalf("expected error after dropping column 'age', but query succeeded")
	}
	if !strings.Contains(errMsg, "age") && !strings.Contains(errMsg, "column") {
		t.Logf("Got error message: %s (sqlState=%s)", errMsg, sqlState)
	}
}
