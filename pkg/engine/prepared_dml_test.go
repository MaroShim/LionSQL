package engine

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestPreparedDMLPlan_UpdateReturningAndInvalidation(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE inv_prep (
			item_id VARCHAR(64) PRIMARY KEY,
			quantity INT NOT NULL,
			reserved_quantity INT NOT NULL,
			updated_by VARCHAR(64)
		);
	`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	for i := 0; i < 20; i++ {
		if _, err := coord.ExecuteSQL(fmt.Sprintf(
			"INSERT INTO inv_prep (item_id, quantity, reserved_quantity, updated_by) VALUES ('item_%02d', 100, 0, 'seed');",
			i,
		)); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
	}

	const q = `-- name: Reserve :one
UPDATE inv_prep
SET reserved_quantity = reserved_quantity + $2, updated_by = $3
WHERE item_id = $1 AND (quantity - reserved_quantity) >= $2
RETURNING *;
`
	plan, err := coord.PrepareDMLPlan(q)
	if err != nil {
		t.Fatalf("PrepareDMLPlan failed: %v", err)
	}
	if plan == nil {
		t.Fatalf("expected non-nil PreparedDMLPlan")
	}
	if plan.PKParamIdx != 0 {
		t.Fatalf("expected PKParamIdx=0 for $1, got %d", plan.PKParamIdx)
	}

	// Execute inside explicit BEGIN ... COMMIT
	const sessID = "prep-dml-sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN;"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	res, err := coord.ExecutePreparedDMLPlan(
		sessID,
		plan,
		[]storage.Value{storage.StringValue("item_07"), storage.IntValue(5), storage.StringValue("alice")},
		[]string{"item_07", "5", "alice"},
	)
	if err != nil {
		t.Fatalf("ExecutePreparedDMLPlan failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["item_id"] != "item_07" {
		t.Fatalf("expected 1 updated row for item_07, got %+v", res.Rows)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT;"); err != nil {
		t.Fatalf("COMMIT failed: %v", err)
	}

	// Residual condition failure ($2 = 999 > remaining 95) -> 0 rows
	resEmpty, err := coord.ExecutePreparedDMLPlan(
		sessID,
		plan,
		[]storage.Value{storage.StringValue("item_07"), storage.IntValue(999), storage.StringValue("bob")},
		[]string{"item_07", "999", "bob"},
	)
	if err != nil {
		t.Fatalf("ExecutePreparedDMLPlan residual check failed: %v", err)
	}
	if len(resEmpty.Rows) != 0 || resEmpty.RowsAffected != 0 {
		t.Fatalf("expected 0 rows on insufficient quantity, got rows=%d affected=%d", len(resEmpty.Rows), resEmpty.RowsAffected)
	}

	// Schema change invalidates stale PreparedDMLPlan
	if _, err := coord.ExecuteSQL("ALTER TABLE inv_prep ADD COLUMN note VARCHAR(32);"); err != nil {
		t.Fatalf("ALTER TABLE failed: %v", err)
	}
	if _, err := coord.ExecutePreparedDMLPlan(
		sessID,
		plan,
		[]storage.Value{storage.StringValue("item_07"), storage.IntValue(1), storage.StringValue("bob")},
		[]string{"item_07", "1", "bob"},
	); err == nil {
		t.Fatalf("expected stale PreparedDMLPlan error after ALTER TABLE")
	}
}
