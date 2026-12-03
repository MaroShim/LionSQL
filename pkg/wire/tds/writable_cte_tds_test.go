package tds_test

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"testing"
	"time"

	_ "github.com/microsoft/go-mssqldb"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/wire/tds"
)

func TestTDS_WritableCTE_UpdateReturning(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()

	cat := catalog.New(eng)
	srv := tds.NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		t.Fatalf("tds.Start failed: %v", err)
	}
	defer srv.Close()

	port := srv.Addr().(*net.TCPAddr).Port
	connStr := fmt.Sprintf("server=127.0.0.1;port=%d;database=master;user id=sa;password=secret;encrypt=disable;connection timeout=3", port)
	db, err := sql.Open("sqlserver", connStr)
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := db.ExecContext(ctx, `CREATE TABLE inventories (
		item_id VARCHAR(64) PRIMARY KEY,
		quantity INT NOT NULL,
		reserved_quantity INT NOT NULL,
		updated_by VARCHAR(64)
	)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO inventories (item_id, quantity, reserved_quantity, updated_by) VALUES ('item_1', 100, 0, 'seed')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 1. Autocommit Writable CTE via TDS
	var id, by string
	var qty, res int
	err = db.QueryRowContext(ctx, `
		WITH upd_inv AS (
			UPDATE inventories
			SET reserved_quantity = reserved_quantity + @p2,
			    updated_by = @p3
			WHERE item_id = @p1
			  AND (quantity - reserved_quantity) >= @p2
			RETURNING *
		)
		SELECT item_id, quantity, reserved_quantity, updated_by FROM upd_inv;
	`, "item_1", 5, "tds_user").Scan(&id, &qty, &res, &by)
	if err != nil {
		t.Fatalf("TDS Writable CTE autocommit failed: %v", err)
	}
	if id != "item_1" || qty != 100 || res != 5 || by != "tds_user" {
		t.Fatalf("unexpected row: id=%q qty=%d res=%d by=%q", id, qty, res, by)
	}

	// 2. Explicit BEGIN ... COMMIT transaction Writable CTE via TDS
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	defer tx.Rollback()

	err = tx.QueryRowContext(ctx, `
		WITH upd_inv AS (
			UPDATE inventories
			SET reserved_quantity = reserved_quantity + @p2,
			    updated_by = @p3
			WHERE item_id = @p1
			  AND (quantity - reserved_quantity) >= @p2
			RETURNING *
		)
		SELECT item_id, quantity, reserved_quantity, updated_by FROM upd_inv;
	`, "item_1", 3, "tds_tx").Scan(&id, &qty, &res, &by)
	if err != nil {
		t.Fatalf("TDS Writable CTE inside tx failed: %v", err)
	}
	if id != "item_1" || qty != 100 || res != 8 || by != "tds_tx" {
		t.Fatalf("unexpected tx row: id=%q qty=%d res=%d by=%q", id, qty, res, by)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
}
