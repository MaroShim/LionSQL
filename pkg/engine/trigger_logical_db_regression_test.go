package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

// TestTrigger_LogicalDB_QueriesInsertedRegression verifies that a trigger created
// inside a non-default logical database fires on DML and can execute SELECT queries
// against the transient "inserted" pseudo-table via QueryExecutor with transient tables attached.
func TestTrigger_LogicalDB_QueriesInsertedRegression(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sess := "sess_trg_ldb_inserted"
	for _, stmt := range []string{
		"CREATE DATABASE trgdb",
		"USE trgdb",
		"CREATE TABLE emp (id INT IDENTITY(1,1) PRIMARY KEY, name VARCHAR(50))",
		`CREATE TRIGGER trg_emp_ins ON emp INSTEAD OF INSERT AS BEGIN SELECT count(*) FROM inserted; END`,
		"INSERT INTO emp (name) VALUES ('a'), ('b'), ('c')",
	} {
		if _, err := coord.ExecuteSessionSQL(sess, stmt); err != nil {
			t.Fatalf("stmt %q failed: %v", stmt, err)
		}
	}

	res, err := coord.ExecuteSessionSQL(sess, "SELECT count(*) FROM emp")
	if err != nil {
		t.Fatalf("verify SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	for _, v := range res.Rows[0] {
		if v != int64(3) && v != 3 {
			t.Fatalf("expected count 3, got %v (%T)", v, v)
		}
	}
}
