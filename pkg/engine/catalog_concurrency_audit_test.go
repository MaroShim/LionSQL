package engine

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestTransactionalAlterView_RollbackRestoresPreviousView(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	sessID := "sess_audit_view"
	if _, err := coord.GetOrCreateSession(sessID); err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}
	defer coord.CloseSession(sessID)

	// 1. Create initial view
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE VIEW v_audit AS SELECT 100 AS val;"); err != nil {
		t.Fatalf("CREATE VIEW failed: %v", err)
	}

	v1, err := coord.GetView("v_audit")
	if err != nil {
		t.Fatalf("GetView failed: %v", err)
	}
	if !strings.Contains(v1.Query, "100") {
		t.Fatalf("expected initial view query with 100, got: %s", v1.Query)
	}

	// 2. Begin transaction and ALTER VIEW
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION;"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "ALTER VIEW v_audit AS SELECT 200 AS val;"); err != nil {
		t.Fatalf("ALTER VIEW failed: %v", err)
	}

	v2, err := coord.GetView("v_audit")
	if err != nil {
		t.Fatalf("GetView after ALTER failed: %v", err)
	}
	if !strings.Contains(v2.Query, "200") {
		t.Fatalf("expected altered view query with 200, got: %s", v2.Query)
	}

	// 3. Rollback
	if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK;"); err != nil {
		t.Fatalf("ROLLBACK failed: %v", err)
	}

	// 4. View must be restored to 100
	vRestored, err := coord.GetView("v_audit")
	if err != nil {
		t.Fatalf("GetView after ROLLBACK failed: %v", err)
	}
	if !strings.Contains(vRestored.Query, "100") {
		t.Fatalf("[CAT-001 DEFECT] Expected view to be restored to 100 after ROLLBACK, got: %s", vRestored.Query)
	}
}

func TestTransactionalDropTable_RollbackRestoresTriggers(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	sessID := "sess_audit_trig"
	if _, err := coord.GetOrCreateSession(sessID); err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}
	defer coord.CloseSession(sessID)

	// 1. Create table and trigger
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE t_trig_audit (id INT PRIMARY KEY, val INT);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TRIGGER trg_audit ON t_trig_audit AFTER INSERT AS BEGIN SELECT 1 END;"); err != nil {
		t.Fatalf("CREATE TRIGGER failed: %v", err)
	}

	trigs := coord.Catalog().GetTableTriggers("t_trig_audit")
	if len(trigs) != 1 {
		t.Fatalf("expected 1 trigger before drop, got %d", len(trigs))
	}

	// 2. Drop table within transaction
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION;"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP TABLE t_trig_audit;"); err != nil {
		t.Fatalf("DROP TABLE failed: %v", err)
	}

	// 3. Rollback
	if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK;"); err != nil {
		t.Fatalf("ROLLBACK failed: %v", err)
	}

	// 4. Verify table exists
	if _, err := eng.GetTable("t_trig_audit"); err != nil {
		t.Fatalf("expected table to be restored, got: %v", err)
	}

	// 5. Verify trigger is restored
	trigsAfter := coord.Catalog().GetTableTriggers("t_trig_audit")
	if len(trigsAfter) != 1 {
		t.Fatalf("[CAT-002 DEFECT] Expected trigger to be restored after ROLLBACK, got %d triggers", len(trigsAfter))
	}
}
