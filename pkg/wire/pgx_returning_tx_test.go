package wire_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPGX_UpdateReturningInsideBeginTx(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	dsn := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	t.Run("CommittedTable_TxQuery", func(t *testing.T) {
		if _, err := conn.Exec(ctx, `CREATE TABLE inventories (
			id INT PRIMARY KEY,
			item_id INT NOT NULL,
			quantity INT NOT NULL,
			reserved_quantity INT NOT NULL,
			updated_by TEXT,
			updated_at TIMESTAMP,
			col7 INT,
			col8 INT,
			col9 INT
		)`); err != nil {
			t.Fatalf("CREATE TABLE failed: %v", err)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO inventories (id, item_id, quantity, reserved_quantity, updated_by, col7, col8, col9) VALUES (1, 100, 10, 2, 'init', 7, 8, 9)`); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}

		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatalf("Begin failed: %v", err)
		}
		defer tx.Rollback(ctx)

		rows, err := tx.Query(ctx, `UPDATE inventories
SET reserved_quantity = reserved_quantity + $2,
    updated_by = $3,
    updated_at = CURRENT_TIMESTAMP
WHERE item_id = $1
  AND (quantity - reserved_quantity) >= $2
RETURNING *;`, 100, 3, "alice")
		if err != nil {
			t.Fatalf("tx.Query UPDATE RETURNING * failed: %v", err)
		}
		defer rows.Close()

		fds := rows.FieldDescriptions()
		if len(fds) != 9 {
			t.Fatalf("expected 9 field descriptions, got %d (%+v)", len(fds), fds)
		}
		if !rows.Next() {
			t.Fatalf("expected 1 row, got none (err=%v)", rows.Err())
		}
		vals, err := rows.Values()
		if err != nil {
			t.Fatalf("rows.Values failed: %v", err)
		}
		if len(vals) != 9 {
			t.Fatalf("expected 9 values, got %d", len(vals))
		}
		rows.Close()
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("Commit failed: %v", err)
		}
	})

	t.Run("TableCreatedInsideTx_TxQuery", func(t *testing.T) {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatalf("Begin failed: %v", err)
		}
		defer tx.Rollback(ctx)

		if _, err := tx.Exec(ctx, `CREATE TABLE inv_tx (
			id INT PRIMARY KEY,
			item_id INT NOT NULL,
			quantity INT NOT NULL,
			reserved_quantity INT NOT NULL,
			updated_by TEXT,
			updated_at TIMESTAMP,
			col7 INT,
			col8 INT,
			col9 INT
		)`); err != nil {
			t.Fatalf("CREATE TABLE inside tx failed: %v", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO inv_tx (id, item_id, quantity, reserved_quantity, updated_by, col7, col8, col9) VALUES (1, 100, 10, 2, 'init', 7, 8, 9)`); err != nil {
			t.Fatalf("INSERT inside tx failed: %v", err)
		}

		rows, err := tx.Query(ctx, `UPDATE inv_tx
SET reserved_quantity = reserved_quantity + $2,
    updated_by = $3,
    updated_at = CURRENT_TIMESTAMP
WHERE item_id = $1
  AND (quantity - reserved_quantity) >= $2
RETURNING *;`, 100, 3, "alice")
		if err != nil {
			t.Fatalf("tx.Query UPDATE RETURNING * failed: %v", err)
		}
		defer rows.Close()

		fds := rows.FieldDescriptions()
		if len(fds) != 9 {
			t.Fatalf("expected 9 field descriptions, got %d (%+v)", len(fds), fds)
		}
		if !rows.Next() {
			t.Fatalf("expected 1 row, got none (err=%v)", rows.Err())
		}
		vals, err := rows.Values()
		if err != nil {
			t.Fatalf("rows.Values failed: %v", err)
		}
		if len(vals) != 9 {
			t.Fatalf("expected 9 values, got %d", len(vals))
		}
		rows.Close()
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("Commit failed: %v", err)
		}
	})

	t.Run("ExecModes_And_Batch_InsideTx", func(t *testing.T) {
		q := `UPDATE inventories
SET reserved_quantity = reserved_quantity + $2,
    updated_by = $3,
    updated_at = CURRENT_TIMESTAMP
WHERE item_id = $1
  AND (quantity - reserved_quantity) >= $2
RETURNING *;`

		for _, mode := range []pgx.QueryExecMode{
			pgx.QueryExecModeCacheStatement,
			pgx.QueryExecModeCacheDescribe,
			pgx.QueryExecModeDescribeExec,
			pgx.QueryExecModeExec,
		} {
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatalf("Begin failed (%v): %v", mode, err)
			}
			rows, err := tx.Query(ctx, q, mode, 100, 1, "bob")
			if err != nil {
				_ = tx.Rollback(ctx)
				t.Fatalf("tx.Query (%v) failed: %v", mode, err)
			}
			fds := rows.FieldDescriptions()
			if len(fds) != 9 {
				rows.Close()
				_ = tx.Rollback(ctx)
				t.Fatalf("mode %v: expected 9 field descriptions, got %d", mode, len(fds))
			}
			if !rows.Next() {
				rows.Close()
				_ = tx.Rollback(ctx)
				t.Fatalf("mode %v: expected 1 row, got none (err=%v)", mode, rows.Err())
			}
			vals, err := rows.Values()
			if err != nil {
				rows.Close()
				_ = tx.Rollback(ctx)
				t.Fatalf("mode %v: rows.Values failed: %v", mode, err)
			}
			if len(vals) != 9 {
				rows.Close()
				_ = tx.Rollback(ctx)
				t.Fatalf("mode %v: expected 9 values, got %d", mode, len(vals))
			}
			rows.Close()
			_ = tx.Rollback(ctx)
		}

		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatalf("Begin batch failed: %v", err)
		}
		defer tx.Rollback(ctx)
		batch := &pgx.Batch{}
		batch.Queue(q, 100, 1, "batch")
		br := tx.SendBatch(ctx, batch)
		rows, err := br.Query()
		if err != nil {
			_ = br.Close()
			t.Fatalf("batch.Query failed: %v", err)
		}
		if len(rows.FieldDescriptions()) != 9 || !rows.Next() {
			t.Fatalf("batch: fds=%d err=%v", len(rows.FieldDescriptions()), rows.Err())
		}
		if vals, err := rows.Values(); err != nil || len(vals) != 9 {
			t.Fatalf("batch values err=%v len=%d", err, len(vals))
		}
		rows.Close()
		_ = br.Close()
	})

	t.Run("ExplicitColumns_TxQuery", func(t *testing.T) {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatalf("Begin failed: %v", err)
		}
		defer tx.Rollback(ctx)

		var id, reserved int
		var updatedBy string
		err = tx.QueryRow(ctx, `UPDATE inventories
SET reserved_quantity = reserved_quantity + $2,
    updated_by = $3
WHERE item_id = $1
  AND (quantity - reserved_quantity) >= $2
RETURNING id, reserved_quantity, updated_by;`, 100, 2, "charlie").Scan(&id, &reserved, &updatedBy)
		if err != nil {
			t.Fatalf("tx.QueryRow UPDATE RETURNING explicit cols failed: %v", err)
		}
		if id != 1 || reserved != 7 || updatedBy != "charlie" {
			t.Fatalf("unexpected scanned values: id=%d reserved=%d updatedBy=%q", id, reserved, updatedBy)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("Commit failed: %v", err)
		}
	})

	t.Run("SqlcLeadingComment_ReturningExplicitCols", func(t *testing.T) {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatalf("Begin failed: %v", err)
		}
		defer tx.Rollback(ctx)

		var retItem, updBy string
		var qty, resQty int
		err = tx.QueryRow(ctx, `-- name: ReserveInventory :one
UPDATE inventories
SET reserved_quantity = reserved_quantity + $2,
    updated_by = $3,
    updated_at = CURRENT_TIMESTAMP
WHERE item_id = $1
  AND (quantity - reserved_quantity) >= $2
RETURNING item_id, quantity, reserved_quantity, updated_by;`, 100, 1, "sqlc").Scan(&retItem, &qty, &resQty, &updBy)
		if err != nil {
			t.Fatalf("sqlc comment UPDATE RETURNING failed: %v", err)
		}
		if retItem != "100" || qty != 10 || resQty != 8 || updBy != "sqlc" {
			t.Fatalf("unexpected values: item=%q qty=%d res=%d updBy=%q", retItem, qty, resQty, updBy)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("Commit failed: %v", err)
		}
	})

	t.Run("RollbackOutsideTx_Benign", func(t *testing.T) {
		if _, err := conn.Exec(ctx, "ROLLBACK", pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatalf("simple ROLLBACK outside tx should succeed like PostgreSQL, got: %v", err)
		}
		if _, err := conn.Exec(ctx, "ROLLBACK"); err != nil {
			t.Fatalf("extended ROLLBACK outside tx should succeed like PostgreSQL, got: %v", err)
		}
	})
}
