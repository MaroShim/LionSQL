//go:build cgo && wiredtiger

package tds_test

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/microsoft/go-mssqldb"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
	"lionsql/pkg/wire/tds"
)

func setupTDSReserveBench(b *testing.B) (*sql.DB, func()) {
	b.Helper()
	dir := b.TempDir()
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		b.Fatalf("wiredtiger.Open failed: %v", err)
	}
	cat := catalog.New(eng)
	srv := tds.NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		eng.Close()
		b.Fatalf("tds.Start failed: %v", err)
	}

	port := srv.Addr().(*net.TCPAddr).Port
	connStr := fmt.Sprintf("server=127.0.0.1;port=%d;database=master;user id=sa;password=secret;encrypt=disable;connection timeout=5", port)
	db, err := sql.Open("sqlserver", connStr)
	if err != nil {
		srv.Close()
		eng.Close()
		b.Fatalf("sql.Open failed: %v", err)
	}
	db.SetMaxOpenConns(64)
	db.SetMaxIdleConns(64)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if _, err := db.ExecContext(ctx, `CREATE TABLE inventories (
		item_id VARCHAR(64) PRIMARY KEY,
		quantity INT NOT NULL,
		reserved_quantity INT NOT NULL,
		updated_by VARCHAR(64),
		updated_at DATETIME2
	)`); err != nil {
		b.Fatalf("CREATE TABLE failed: %v", err)
	}

	for i := 0; i < 100; i++ {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO inventories (item_id, quantity, reserved_quantity, updated_by, updated_at) VALUES (@p1, 10000000, 0, 'seed', CURRENT_TIMESTAMP)`,
			fmt.Sprintf("bench_item_%03d", i),
		); err != nil {
			b.Fatalf("seed %d failed: %v", i, err)
		}
	}

	if _, err := db.ExecContext(ctx, `
		CREATE PROCEDURE sp_ReserveInventory
			@item_id VARCHAR(64),
			@qty INT,
			@updated_by VARCHAR(64)
		AS
		BEGIN
			UPDATE inventories
			SET reserved_quantity = reserved_quantity + @qty,
			    updated_by = @updated_by,
			    updated_at = CURRENT_TIMESTAMP
			OUTPUT inserted.item_id, inserted.quantity, inserted.reserved_quantity, inserted.updated_by, inserted.updated_at
			WHERE item_id = @item_id
			  AND (quantity - reserved_quantity) >= @qty;
		END
	`); err != nil {
		b.Fatalf("CREATE PROCEDURE failed: %v", err)
	}

	cleanup := func() {
		db.Close()
		srv.Close()
		eng.Close()
	}
	return db, cleanup
}

func BenchmarkTDS_ReserveInventory_1Worker(b *testing.B) {
	db, cleanup := setupTDSReserveBench(b)
	defer cleanup()

	ctx := context.Background()
	var id, by string
	var qty, res int
	var at time.Time
	if err := db.QueryRowContext(ctx, "sp_ReserveInventory",
		sql.Named("item_id", "bench_item_001"),
		sql.Named("qty", 1),
		sql.Named("updated_by", "bench"),
	).Scan(&id, &qty, &res, &by, &at); err != nil {
		b.Fatalf("warmup failed: %v", err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var rid, rby string
		var rqty, rres int
		var rat time.Time
		key := fmt.Sprintf("bench_item_%03d", i%100)
		if err := db.QueryRowContext(ctx, "sp_ReserveInventory",
			sql.Named("item_id", key),
			sql.Named("qty", 1),
			sql.Named("updated_by", "bench"),
		).Scan(&rid, &rqty, &rres, &rby, &rat); err != nil {
			b.Fatalf("exec failed: %v", err)
		}
	}
}

func BenchmarkTDS_ReserveInventory_Parallel(b *testing.B) {
	db, cleanup := setupTDSReserveBench(b)
	defer cleanup()

	ctx := context.Background()
	var id, by string
	var qty, res int
	var at time.Time
	if err := db.QueryRowContext(ctx, "sp_ReserveInventory",
		sql.Named("item_id", "bench_item_001"),
		sql.Named("qty", 1),
		sql.Named("updated_by", "bench"),
	).Scan(&id, &qty, &res, &by, &at); err != nil {
		b.Fatalf("warmup failed: %v", err)
	}

	var counter atomic.Int64
	var conflicts atomic.Int64
	b.SetParallelism(8) // 8 * GOMAXPROCS(8) = 64 goroutines (similar to 50 workers)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			n := counter.Add(1)
			key := fmt.Sprintf("bench_item_%03d", n%100)
			var rid, rby string
			var rqty, rres int
			var rat time.Time
			if err := db.QueryRowContext(ctx, "sp_ReserveInventory",
				sql.Named("item_id", key),
				sql.Named("qty", 1),
				sql.Named("updated_by", "bench"),
			).Scan(&rid, &rqty, &rres, &rby, &rat); err != nil {
				conflicts.Add(1)
			}
		}
	})
	b.StopTimer()
	b.ReportMetric(float64(conflicts.Load())*100.0/float64(b.N), "%err")
}
