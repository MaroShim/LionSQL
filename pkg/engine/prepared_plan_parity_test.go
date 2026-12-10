package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestPreparedPlan_ProtocolTierParity(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})

	if _, err := coord.ExecuteSQL(`CREATE TABLE inv_parity (
		item_id VARCHAR(64) PRIMARY KEY,
		quantity INT NOT NULL,
		reserved_quantity INT NOT NULL
	)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO inv_parity VALUES ('item_1', 100, 5)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	cases := []struct {
		name     string
		pgSQL    string
		tdsSQL   string
		wantTier PreparedPlanTier
	}{
		{
			name:     "PointLookup",
			pgSQL:    `SELECT item_id, quantity FROM inv_parity WHERE item_id = $1`,
			tdsSQL:   `SELECT item_id, quantity FROM inv_parity WHERE item_id = @p1`,
			wantTier: PlanTierPointLookup,
		},
		{
			name:     "VDBE_SimpleUpdate",
			pgSQL:    `UPDATE inv_parity SET reserved_quantity = reserved_quantity + 1 WHERE item_id = $1`,
			tdsSQL:   `UPDATE inv_parity SET reserved_quantity = reserved_quantity + 1 WHERE item_id = @p1`,
			wantTier: PlanTierVDBE,
		},
		{
			name:     "SelectPlan_JoinGroupBy",
			pgSQL:    `SELECT a.item_id, SUM(a.quantity) AS total_q FROM inv_parity a JOIN inv_parity b ON a.item_id = b.item_id WHERE a.quantity > $1 GROUP BY a.item_id ORDER BY a.item_id`,
			tdsSQL:   `SELECT a.item_id, SUM(a.quantity) AS total_q FROM inv_parity a JOIN inv_parity b ON a.item_id = b.item_id WHERE a.quantity > @p1 GROUP BY a.item_id ORDER BY a.item_id`,
			wantTier: PlanTierSelect,
		},
		{
			name:     "DMLPlan_ConditionalUpdate_ReturningVsOutput",
			pgSQL:    `UPDATE inv_parity SET reserved_quantity = reserved_quantity + 1 WHERE item_id = $1 AND (quantity - reserved_quantity) >= 1 RETURNING item_id, quantity, reserved_quantity`,
			tdsSQL:   `UPDATE inv_parity SET reserved_quantity = reserved_quantity + 1 OUTPUT inserted.item_id, inserted.quantity, inserted.reserved_quantity WHERE item_id = @p1 AND (quantity - reserved_quantity) >= 1`,
			wantTier: PlanTierDML,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pgPlan := coord.PrepareQueryPlan(tc.pgSQL)
			tdsPlan := coord.PrepareQueryPlan(tc.tdsSQL)
			if pgPlan.Tier != tc.wantTier {
				t.Fatalf("PGWire plan tier = %s, want %s", pgPlan.Tier, tc.wantTier)
			}
			if tdsPlan.Tier != tc.wantTier {
				t.Fatalf("TDS plan tier = %s, want %s", tdsPlan.Tier, tc.wantTier)
			}
		})
	}

	// Verify ExecutePreparedNonVDBEPlan executes both PGWire and TDS DMLPlan identically
	pgDML := coord.PrepareQueryPlan(`UPDATE inv_parity SET reserved_quantity = reserved_quantity + 1 WHERE item_id = $1 AND (quantity - reserved_quantity) >= 1 RETURNING item_id, quantity, reserved_quantity`)
	tdsDML := coord.PrepareQueryPlan(`UPDATE inv_parity SET reserved_quantity = reserved_quantity + 1 OUTPUT inserted.item_id, inserted.quantity, inserted.reserved_quantity WHERE item_id = @p1 AND (quantity - reserved_quantity) >= 1`)

	resPG, handledPG, errPG := coord.ExecutePreparedNonVDBEPlan("s-pg", pgDML, nil, []storage.Value{storage.StringValue("item_1")}, nil)
	if !handledPG || errPG != nil || len(resPG.Rows) != 1 {
		t.Fatalf("PG DML execution failed: handled=%v err=%v res=%+v", handledPG, errPG, resPG)
	}
	resTDS, handledTDS, errTDS := coord.ExecutePreparedNonVDBEPlan("s-tds", tdsDML, []string{"@p1"}, []storage.Value{storage.StringValue("item_1")}, nil)
	if !handledTDS || errTDS != nil || len(resTDS.Rows) != 1 {
		t.Fatalf("TDS DML execution failed: handled=%v err=%v res=%+v", handledTDS, errTDS, resTDS)
	}
	if fmtInt(resPG.Rows[0]["reserved_quantity"]) != 6 || fmtInt(resTDS.Rows[0]["reserved_quantity"]) != 7 {
		t.Fatalf("unexpected reserved_quantity progression: pg=%v tds=%v", resPG.Rows[0], resTDS.Rows[0])
	}
}

func fmtInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	default:
		return -1
	}
}

func TestPreparedPlan_LinearWritableCTE_AndNullParams(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE inv_cte (item_id VARCHAR(64) PRIMARY KEY, quantity INT NOT NULL, reserved_quantity INT NOT NULL, updated_by VARCHAR(64));`); err != nil {
		t.Fatalf("CREATE inv_cte failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE tx_cte (id VARCHAR(64) PRIMARY KEY, item_id VARCHAR(64), actor VARCHAR(64));`); err != nil {
		t.Fatalf("CREATE tx_cte failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO inv_cte VALUES ('sku-1', 100, 0, 'seed');`); err != nil {
		t.Fatalf("seed failed: %v", err)
	}

	const reserveSQL = `
	-- name: ReserveInventory :one
	WITH upd_inv AS (
		UPDATE inv_cte
		SET reserved_quantity = reserved_quantity + $2,
		    updated_by = $3
		WHERE item_id = $1
		  AND (quantity - reserved_quantity) >= $2
		RETURNING item_id, quantity, reserved_quantity, updated_by
	), ins_tx AS (
		INSERT INTO tx_cte (id, item_id, actor)
		SELECT $4, item_id, updated_by
		FROM upd_inv
	)
	SELECT item_id, quantity, reserved_quantity, updated_by
	FROM upd_inv`

	plan := coord.PrepareQueryPlanForDialect(reserveSQL, DialectPostgres)
	if plan.Tier != PlanTierLinearCTE {
		t.Fatalf("expected PlanTierLinearCTE, got %s", plan.Tier)
	}

	// Execute with typed values
	res1, handled, err := coord.ExecutePreparedNonVDBEPlan("s-cte", plan, nil, []storage.Value{
		storage.StringValue("sku-1"),
		storage.IntValue(3),
		storage.StringValue("alice"),
		storage.StringValue("tx-1"),
	}, nil)
	if !handled || err != nil || len(res1.Rows) != 1 {
		t.Fatalf("CTE execution 1 failed: handled=%v err=%v res=%+v", handled, err, res1)
	}
	if fmtInt(res1.Rows[0]["reserved_quantity"]) != 3 || res1.Rows[0]["updated_by"] != "alice" {
		t.Fatalf("unexpected row 1: %+v", res1.Rows[0])
	}

	// Execute with NULL parameter ($3 = NULL)
	res2, handled2, err2 := coord.ExecutePreparedNonVDBEPlan("s-cte", plan, nil, []storage.Value{
		storage.StringValue("sku-1"),
		storage.IntValue(2),
		storage.NullValue(storage.TypeVarChar),
		storage.StringValue("tx-2"),
	}, nil)
	if !handled2 || err2 != nil || len(res2.Rows) != 1 {
		t.Fatalf("CTE execution 2 (NULL) failed: handled=%v err=%v res=%+v", handled2, err2, res2)
	}
	if fmtInt(res2.Rows[0]["reserved_quantity"]) != 5 || res2.Rows[0]["updated_by"] != nil {
		t.Fatalf("expected reserved=5 and updated_by=nil, got %+v", res2.Rows[0])
	}

	// ANY($1::text[]) must safely stay on PlanTierFallback
	anySQL := `WITH upd AS (UPDATE inv_cte SET reserved_quantity = reserved_quantity + 1 WHERE item_id = ANY($1::text[]) RETURNING item_id) SELECT item_id FROM upd`
	anyPlan := coord.PrepareQueryPlanForDialect(anySQL, DialectPostgres)
	if anyPlan.Tier == PlanTierLinearCTE {
		t.Fatalf("expected ANY($1::text[]) to stay off PlanTierLinearCTE, got %s", anyPlan.Tier)
	}
}
