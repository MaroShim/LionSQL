package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestRegression_AlterDropColumnCascade_RollbackPreservesChildFK(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sess := "sess_drop_col_cascade_rb"
	for _, stmt := range []string{
		"CREATE TABLE parent_rb (id INT PRIMARY KEY, code TEXT UNIQUE)",
		"CREATE TABLE child_rb (cid INT PRIMARY KEY, pcode TEXT REFERENCES parent_rb(code))",
		"INSERT INTO parent_rb VALUES (1, 'p1')",
		"INSERT INTO child_rb VALUES (10, 'p1')",
		"BEGIN TRANSACTION",
		"ALTER TABLE parent_rb DROP COLUMN code CASCADE",
		"ROLLBACK",
	} {
		if _, err := coord.ExecuteSessionSQL(sess, stmt); err != nil {
			t.Fatalf("stmt %q failed: %v", stmt, err)
		}
	}

	childTbl, err := eng.GetTable("child_rb")
	if err != nil {
		t.Fatalf("get child_rb: %v", err)
	}
	if len(childTbl.ForeignKeys) == 0 {
		t.Fatalf("expected child_rb FK to be preserved after ROLLBACK of DROP COLUMN CASCADE")
	}
}

func TestRegression_DropIndexRollback_PreservesWhereClause(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sess := "sess_drop_idx_where_rb"
	for _, stmt := range []string{
		"CREATE TABLE partial_rb (id INT PRIMARY KEY, active INT, code TEXT)",
		"CREATE INDEX idx_active_code ON partial_rb (code) WHERE active = 1",
		"BEGIN TRANSACTION",
		"DROP INDEX idx_active_code ON partial_rb",
		"ROLLBACK",
	} {
		if _, err := coord.ExecuteSessionSQL(sess, stmt); err != nil {
			t.Fatalf("stmt %q failed: %v", stmt, err)
		}
	}

	tbl, err := eng.GetTable("partial_rb")
	if err != nil {
		t.Fatalf("get partial_rb: %v", err)
	}
	idx, _, ok := tbl.FindIndex("idx_active_code")
	if !ok || idx == nil {
		t.Fatalf("expected idx_active_code to be restored after ROLLBACK")
	}
	if idx.WhereClause == "" {
		t.Fatalf("expected restored partial index WhereClause to be preserved, got empty string")
	}
}
