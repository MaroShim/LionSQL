package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestAlterTable_DropColumnCascade_ForeignKey(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE users (id INT PRIMARY KEY)`); err != nil {
		t.Fatalf("CREATE users failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE issue_timelines (id INT PRIMARY KEY, created_by_id INT REFERENCES users(id))`); err != nil {
		t.Fatalf("CREATE issue_timelines failed: %v", err)
	}

	// Without CASCADE, DROP COLUMN should fail due to FK dependency
	if _, err := coord.ExecuteSQL(`ALTER TABLE issue_timelines DROP COLUMN created_by_id`); err == nil {
		t.Fatalf("expected error dropping FK column without CASCADE")
	}

	// With CASCADE, DROP COLUMN should drop the FK constraint and column cleanly
	if _, err := coord.ExecuteSQL(`ALTER TABLE issue_timelines DROP COLUMN created_by_id CASCADE`); err != nil {
		t.Fatalf("DROP COLUMN CASCADE failed: %v", err)
	}

	sch, err := eng.GetTable("issue_timelines")
	if err != nil {
		t.Fatalf("GetTable failed: %v", err)
	}
	if _, _, found := sch.FindColumn("created_by_id"); found {
		t.Fatalf("expected column created_by_id to be dropped")
	}
	if len(sch.ForeignKeys) != 0 {
		t.Fatalf("expected dependent FK to be dropped by CASCADE, got %+v", sch.ForeignKeys)
	}
}

func TestAlterTable_ValidateConstraint(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE users (id INT PRIMARY KEY)`); err != nil {
		t.Fatalf("CREATE users failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE docs (id INT PRIMARY KEY, "deletedById" INT)`); err != nil {
		t.Fatalf("CREATE docs failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`ALTER TABLE docs ADD CONSTRAINT "docs_deletedById_fkey" FOREIGN KEY ("deletedById") REFERENCES users (id) NOT VALID`); err != nil {
		t.Fatalf("ADD CONSTRAINT NOT VALID failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`ALTER TABLE docs VALIDATE CONSTRAINT "docs_deletedById_fkey"`); err != nil {
		t.Fatalf("VALIDATE CONSTRAINT failed: %v", err)
	}
}
