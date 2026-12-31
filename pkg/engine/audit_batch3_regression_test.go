package engine

import (
	"testing"
)

func TestAuditBatch3_RenameColumnRollback_RevertsIndexColumns(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	sess := "sess_ren_idx_rb"
	for _, q := range []string{
		`CREATE TABLE rb_idx_t (id INT PRIMARY KEY, a INT, b VARCHAR(20))`,
		`CREATE INDEX idx_rb_a ON rb_idx_t (a)`,
		`INSERT INTO rb_idx_t VALUES (1, 42, 'ok')`,
		`BEGIN`,
		`ALTER TABLE rb_idx_t RENAME COLUMN a TO a_new`,
		`ROLLBACK`,
	} {
		if _, err := coord.ExecuteSessionSQL(sess, q); err != nil {
			t.Fatalf("stmt %q failed: %v", q, err)
		}
	}

	sch, err := coord.engine.GetTable("rb_idx_t")
	if err != nil || sch == nil {
		t.Fatalf("GetTable failed: %v", err)
	}
	if len(sch.Indexes) != 1 || len(sch.Indexes[0].Columns) != 1 || sch.Indexes[0].Columns[0] != "a" {
		t.Fatalf("expected index column reverted to 'a', got %+v", sch.Indexes)
	}
}

func TestAuditBatch3_IfNotExists_IfExists_DoNotSwallowRealErrors(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	if _, err := coord.ExecuteSQL(`CREATE INDEX IF NOT EXISTS idx_bad ON no_such_table (col1)`); err == nil {
		t.Fatalf("expected CREATE INDEX IF NOT EXISTS on missing table to return error")
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_idx_err (id INT PRIMARY KEY, x INT)`); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE INDEX IF NOT EXISTS idx_bad_col ON t_idx_err (no_such_col)`); err == nil {
		t.Fatalf("expected CREATE INDEX IF NOT EXISTS on missing column to return error")
	}
	// Dropping an actually missing index with IF EXISTS must still succeed.
	if _, err := coord.ExecuteSQL(`DROP INDEX IF EXISTS idx_missing ON t_idx_err`); err != nil {
		t.Fatalf("expected DROP INDEX IF EXISTS on missing index to succeed, got: %v", err)
	}
}
