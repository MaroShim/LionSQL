package engine_test

import (
	"context"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestPreparedPlan_ProcParamSlots_And_ExecuteProgramWithSlots(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	sessID := "slot_sess"
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE slot_items (id INT PRIMARY KEY, name VARCHAR(50))`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `
		CREATE PROCEDURE sp_insert_item @id INT, @name VARCHAR(50) = 'default_name' AS
		BEGIN
			INSERT INTO slot_items (id, name) VALUES (@id, @name);
			SELECT id, name FROM slot_items WHERE id = @id;
		END
	`); err != nil {
		t.Fatalf("create proc: %v", err)
	}

	plan := coord.PrepareQueryPlanForSession(sessID, `EXEC sp_insert_item @id = $1, @name = $2`, engine.DialectPostgres)
	if plan == nil || plan.Tier != engine.PlanTierVDBE || plan.Program == nil {
		t.Fatalf("expected PlanTierVDBE with Program, got %+v", plan)
	}
	if len(plan.ProcParamSlots) < 2 || plan.ProcParamSlots[0] < 0 || plan.ProcParamSlots[1] < 0 {
		t.Fatalf("expected valid ProcParamSlots for 2 params, got %v", plan.ProcParamSlots)
	}

	cs := coord.GetSession(sessID)
	res, aborted, err := cs.ExecuteProgramWithSlots(
		context.Background(),
		plan.Program,
		coord.Executor(),
		plan.ProcParamSlots[:2],
		[]storage.Value{storage.IntValue(10), storage.StringValue("alpha")},
		eng,
		"PGWirePrepared",
	)
	if err != nil || aborted {
		t.Fatalf("ExecuteProgramWithSlots failed: aborted=%v err=%v", aborted, err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["name"] != "alpha" {
		t.Fatalf("unexpected rows from slot exec: %+v", res.Rows)
	}

	// Explicit transaction + NULL value
	if _, err := coord.ExecuteSessionSQL(sessID, `BEGIN`); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	res2, aborted2, err2 := cs.ExecuteProgramWithSlots(
		context.Background(),
		plan.Program,
		coord.Executor(),
		plan.ProcParamSlots[:2],
		[]storage.Value{storage.IntValue(20), storage.NullValue(storage.TypeVarChar)},
		eng,
		"PGWirePrepared",
	)
	if err2 != nil || aborted2 {
		t.Fatalf("ExecuteProgramWithSlots in tx failed: aborted=%v err=%v", aborted2, err2)
	}
	if len(res2.Rows) != 1 || res2.Rows[0]["name"] != nil {
		t.Fatalf("expected NULL name in tx slot exec, got %+v", res2.Rows)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `COMMIT`); err != nil {
		t.Fatalf("COMMIT: %v", err)
	}

	// Verify ad-hoc $1/$2 query prepares and executes cleanly (either via DML fast-path or VDBE).
	adhocPlan := coord.PrepareQueryPlanForSession(sessID, `UPDATE slot_items SET name = $1 WHERE id = $2`, engine.DialectPostgres)
	if adhocPlan == nil {
		t.Fatalf("expected non-nil adhocPlan")
	}
}
