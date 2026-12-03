//go:build cgo && wiredtiger

package engine

import (
	"fmt"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

func TestWiredTiger_UpdateReturning_PKSeek_5000Rows(t *testing.T) {
	dir := t.TempDir()
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("wiredtiger.Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE inventories (
			item_id VARCHAR(64) PRIMARY KEY,
			quantity INT NOT NULL,
			reserved_quantity INT NOT NULL,
			updated_by VARCHAR(64),
			updated_at TIMESTAMP
		);
	`); err != nil {
		t.Fatalf("create table failed: %v", err)
	}

	const sessID = "wt-dml-seek-sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN;"); err != nil {
		t.Fatalf("BEGIN seed failed: %v", err)
	}
	for i := 0; i < 5000; i++ {
		q := fmt.Sprintf("INSERT INTO inventories (item_id, quantity, reserved_quantity, updated_by, updated_at) VALUES ('bench_item_%04d', 1000000, 0, 'seed', CURRENT_TIMESTAMP);", i)
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("seed insert %d failed: %v", i, err)
		}
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT;"); err != nil {
		t.Fatalf("COMMIT seed failed: %v", err)
	}

	start := time.Now()
	for i := 0; i < 100; i++ {
		if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN;"); err != nil {
			t.Fatalf("BEGIN %d failed: %v", i, err)
		}
		q := fmt.Sprintf(`
			UPDATE inventories
			SET reserved_quantity = reserved_quantity + 1,
			    updated_by = 'bench',
			    updated_at = CURRENT_TIMESTAMP
			WHERE item_id = 'bench_item_%04d'
			  AND (quantity - reserved_quantity) >= 1
			RETURNING *;
		`, i*47)
		res, err := coord.ExecuteSessionSQL(sessID, q)
		if err != nil {
			t.Fatalf("UPDATE %d failed: %v", i, err)
		}
		if len(res.Rows) != 1 {
			t.Fatalf("UPDATE %d expected 1 row, got %d", i, len(res.Rows))
		}
		if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT;"); err != nil {
			t.Fatalf("COMMIT %d failed: %v", i, err)
		}
	}
	elapsed := time.Since(start)
	t.Logf("100x UPDATE ... RETURNING * on 5000-row WiredTiger table completed in %v (avg %v/tx)", elapsed, elapsed/100)
}
