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
