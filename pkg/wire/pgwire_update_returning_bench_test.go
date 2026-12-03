//go:build cgo && wiredtiger

package wire_test

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
	"lionsql/pkg/wire"
)

func BenchmarkPGWire_UpdateReturning_PKSeek(b *testing.B) {
	dir := b.TempDir()
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		b.Fatalf("wiredtiger.Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	srv := wire.NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		b.Fatalf("srv.Start failed: %v", err)
	}
	defer srv.Close()

	port := srv.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	dsn := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		b.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE inventories (
		item_id VARCHAR(64) PRIMARY KEY,
		quantity INT NOT NULL,
		reserved_quantity INT NOT NULL,
		updated_by VARCHAR(64),
		updated_at TIMESTAMP
	)`); err != nil {
		b.Fatalf("CREATE TABLE failed: %v", err)
	}

	if _, err := conn.Exec(ctx, "BEGIN"); err != nil {
		b.Fatalf("BEGIN seed failed: %v", err)
	}
	for i := 0; i < 1000; i++ {
		if _, err := conn.Exec(ctx, `INSERT INTO inventories (item_id, quantity, reserved_quantity, updated_by, updated_at) VALUES ($1, 10000000, 0, 'seed', CURRENT_TIMESTAMP)`, fmt.Sprintf("bench_item_%04d", i)); err != nil {
			b.Fatalf("seed %d failed: %v", i, err)
		}
	}
	if _, err := conn.Exec(ctx, "COMMIT"); err != nil {
		b.Fatalf("COMMIT seed failed: %v", err)
	}

	const q = `-- name: ReserveInventory :one
UPDATE inventories
SET reserved_quantity = reserved_quantity + $2,
    updated_by = $3,
    updated_at = CURRENT_TIMESTAMP
WHERE item_id = $1
  AND (quantity - reserved_quantity) >= $2
RETURNING *;`

	// Warm up prepared statement in pgx
	var warmID string
	var warmQty, warmRes int
	var warmBy string
	var warmAt time.Time
	if err := conn.QueryRow(ctx, q, "bench_item_0001", 1, "bench").Scan(&warmID, &warmQty, &warmRes, &warmBy, &warmAt); err != nil {
		b.Fatalf("warmup failed: %v", err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx, err := conn.Begin(ctx)
		if err != nil {
			b.Fatalf("Begin failed: %v", err)
		}
		var id string
		var qty, res int
		var by string
		var at time.Time
		key := fmt.Sprintf("bench_item_%04d", i%1000)
		if err := tx.QueryRow(ctx, q, key, 1, "bench").Scan(&id, &qty, &res, &by, &at); err != nil {
			b.Fatalf("QueryRow failed: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			b.Fatalf("Commit failed: %v", err)
		}
	}
}
