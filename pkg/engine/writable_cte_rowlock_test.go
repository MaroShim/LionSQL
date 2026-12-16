package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestExtractSingleRowDMLKey_WritableCTE(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "cte-rowlock-test"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE inventories (item_id VARCHAR(64) PRIMARY KEY, quantity INT, reserved_quantity INT)"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	cs := coord.sessions[sessID]
	if cs == nil {
		t.Fatalf("session %q not found", sessID)
	}

	cases := []struct {
		name      string
		stmt      string
		wantOK    bool
		wantTable string
		wantPK    string
	}{
		{
			name:      "WritableCTE_Update",
			stmt:      "WITH upd_inv AS (UPDATE inventories SET reserved_quantity = reserved_quantity + 1 WHERE item_id = 'sku-hot' AND (quantity - reserved_quantity) >= 1 RETURNING item_id) SELECT item_id FROM upd_inv",
			wantOK:    true,
			wantTable: "inventories",
			wantPK:    "sku-hot",
		},
		{
			name:      "WritableCTE_Delete",
			stmt:      "WITH del_inv AS (DELETE FROM inventories WHERE item_id = 'sku-del' RETURNING item_id) SELECT item_id FROM del_inv",
			wantOK:    true,
			wantTable: "inventories",
			wantPK:    "sku-del",
		},
		{
			name:   "NonDML_CTE_Select",
			stmt:   "WITH q AS (SELECT item_id FROM inventories WHERE item_id = 'sku-hot') SELECT item_id FROM q",
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tbl, pk, ok := coord.extractSingleRowDMLKey(cs, tc.stmt)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (tbl=%q pk=%q)", ok, tc.wantOK, tbl, string(pk))
			}
			if !tc.wantOK {
				return
			}
			if tbl != tc.wantTable || string(pk) != tc.wantPK {
				t.Fatalf("got (%q, %q), want (%q, %q)", tbl, string(pk), tc.wantTable, tc.wantPK)
			}
		})
	}
}
