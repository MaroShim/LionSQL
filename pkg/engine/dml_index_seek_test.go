package engine

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestDML_IndexAndPKSeek_UpdateDeleteReturning(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE inventories (
			item_id VARCHAR(64) PRIMARY KEY,
			sku VARCHAR(64),
			quantity INT NOT NULL,
			reserved_quantity INT NOT NULL,
			updated_by VARCHAR(64)
		);
	`); err != nil {
		t.Fatalf("create table failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE INDEX idx_inventories_sku ON inventories (sku);`); err != nil {
		t.Fatalf("create index failed: %v", err)
	}

	for i := 0; i < 200; i++ {
		qty := 100
		if i == 150 {
			qty = 0
		}
		sql := fmt.Sprintf(
			"INSERT INTO inventories (item_id, sku, quantity, reserved_quantity, updated_by) VALUES ('item_%04d', 'sku_%04d', %d, 0, 'seed');",
			i, i, qty,
		)
		if _, err := coord.ExecuteSQL(sql); err != nil {
			t.Fatalf("insert %d failed: %v", i, err)
		}
	}

	// 1. PK seek UPDATE ... RETURNING * inside explicit BEGIN ... COMMIT
	const sessID = "dml-seek-sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN;"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL(sessID, `
		UPDATE inventories
		SET reserved_quantity = reserved_quantity + 5, updated_by = 'worker1'
		WHERE item_id = 'item_0088' AND (quantity - reserved_quantity) >= 5
		RETURNING *;
	`)
	if err != nil {
		t.Fatalf("PK seek UPDATE RETURNING * failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["item_id"] != "item_0088" {
		t.Fatalf("expected 1 row for item_0088, got %+v", res.Rows)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT;"); err != nil {
		t.Fatalf("COMMIT failed: %v", err)
	}

	// 2. PK seek with failing residual predicate -> 0 rows
	resFail, err := coord.ExecuteSQL(`
		UPDATE inventories
		SET reserved_quantity = reserved_quantity + 1
		WHERE item_id = 'item_0150' AND (quantity - reserved_quantity) >= 1
		RETURNING *;
	`)
	if err != nil {
		t.Fatalf("PK seek residual filter failed: %v", err)
	}
	if len(resFail.Rows) != 0 || resFail.RowsAffected != 0 {
		t.Fatalf("expected 0 rows for exhausted item_0150, got rows=%d affected=%d", len(resFail.Rows), resFail.RowsAffected)
	}

	// 3. PK seek on non-existent key -> 0 rows, no error
	resMiss, err := coord.ExecuteSQL(`
		UPDATE inventories
		SET reserved_quantity = reserved_quantity + 1
		WHERE item_id = 'item_9999'
		RETURNING *;
	`)
	if err != nil {
		t.Fatalf("PK seek missing key failed: %v", err)
	}
	if len(resMiss.Rows) != 0 || resMiss.RowsAffected != 0 {
		t.Fatalf("expected 0 rows for missing key, got rows=%d affected=%d", len(resMiss.Rows), resMiss.RowsAffected)
	}

	// 4. Secondary index seek UPDATE ... RETURNING
	resIdx, err := coord.ExecuteSQL(`
		UPDATE inventories
		SET updated_by = 'idx_worker'
		WHERE sku = 'sku_0099'
		RETURNING item_id, updated_by;
	`)
	if err != nil {
		t.Fatalf("secondary index UPDATE RETURNING failed: %v", err)
	}
	if len(resIdx.Rows) != 1 || resIdx.Rows[0]["item_id"] != "item_0099" || resIdx.Rows[0]["updated_by"] != "idx_worker" {
		t.Fatalf("unexpected secondary index UPDATE RETURNING result: %+v", resIdx.Rows)
	}

	// 5. OR disjunction falls back cleanly to full scan and updates both matching rows
	resOr, err := coord.ExecuteSQL(`
		UPDATE inventories
		SET updated_by = 'or_worker'
		WHERE item_id = 'item_0001' OR item_id = 'item_0002'
		RETURNING item_id;
	`)
	if err != nil {
		t.Fatalf("OR fallback UPDATE RETURNING failed: %v", err)
	}
	if len(resOr.Rows) != 2 {
		t.Fatalf("expected 2 rows for OR fallback, got %d (%+v)", len(resOr.Rows), resOr.Rows)
	}

	// 6. PK seek DELETE ... RETURNING *
	resDelPK, err := coord.ExecuteSQL(`
		DELETE FROM inventories WHERE item_id = 'item_0042' RETURNING item_id, sku;
	`)
	if err != nil {
		t.Fatalf("PK seek DELETE RETURNING failed: %v", err)
	}
	if len(resDelPK.Rows) != 1 || resDelPK.Rows[0]["item_id"] != "item_0042" {
		t.Fatalf("expected 1 deleted row for item_0042, got %+v", resDelPK.Rows)
	}

	// 7. Secondary index seek DELETE ... RETURNING *
	resDelIdx, err := coord.ExecuteSQL(`
		DELETE FROM inventories WHERE sku = 'sku_0043' RETURNING item_id;
	`)
	if err != nil {
		t.Fatalf("secondary index DELETE RETURNING failed: %v", err)
	}
	if len(resDelIdx.Rows) != 1 || resDelIdx.Rows[0]["item_id"] != "item_0043" {
		t.Fatalf("expected 1 deleted row for sku_0043, got %+v", resDelIdx.Rows)
	}
}
