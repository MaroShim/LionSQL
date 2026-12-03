package e2e_test

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/microsoft/go-mssqldb"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/wire"
	"lionsql/pkg/wire/tds"
)

func TestWire_PreparedPlanParity(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	pgSrv := wire.NewServer("127.0.0.1:0", cat, eng)
	pgSrv.SetCoordinator(coord)
	if err := pgSrv.Start(); err != nil {
		t.Fatal(err)
	}
	defer pgSrv.Close()
	pgPort := pgSrv.Addr().(*net.TCPAddr).Port

	tdsSrv := tds.NewServer("127.0.0.1:0", cat, eng)
	tdsSrv.SetCoordinator(coord)
	if err := tdsSrv.Start(); err != nil {
		t.Fatal(err)
	}
	defer tdsSrv.Close()
	tdsPort := tdsSrv.Addr().(*net.TCPAddr).Port

	pgPool, err := pgxpool.New(context.Background(), fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", pgPort))
	if err != nil {
		t.Fatal(err)
	}
	defer pgPool.Close()

	tdsDB, err := sql.Open("sqlserver", fmt.Sprintf("sqlserver://sa:@127.0.0.1:%d?database=master&encrypt=disable", tdsPort))
	if err != nil {
		t.Fatal(err)
	}
	defer tdsDB.Close()

	if _, err := pgPool.Exec(context.Background(), `CREATE TABLE wire_inv_parity (
		item_id VARCHAR(64) PRIMARY KEY,
		quantity INT NOT NULL,
		reserved_quantity INT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pgPool.Exec(context.Background(), `INSERT INTO wire_inv_parity VALUES ('item_a', 10, 0)`); err != nil {
		t.Fatal(err)
	}

	// Execute conditional UPDATE via PGWire (RETURNING) and TDS (OUTPUT)
	var pgID string
	var pgQ, pgRQ int
	if err := pgPool.QueryRow(context.Background(),
		`UPDATE wire_inv_parity SET reserved_quantity = reserved_quantity + 1 WHERE item_id = $1 AND (quantity - reserved_quantity) >= 1 RETURNING item_id, quantity, reserved_quantity`,
		"item_a",
	).Scan(&pgID, &pgQ, &pgRQ); err != nil {
		t.Fatalf("PGWire conditional update failed: %v", err)
	}
	if pgID != "item_a" || pgQ != 10 || pgRQ != 1 {
		t.Fatalf("PGWire unexpected output: %s %d %d", pgID, pgQ, pgRQ)
	}

	var tdsID string
	var tdsQ, tdsRQ int
	if err := tdsDB.QueryRowContext(context.Background(),
		`UPDATE wire_inv_parity SET reserved_quantity = reserved_quantity + 1 OUTPUT inserted.item_id, inserted.quantity, inserted.reserved_quantity WHERE item_id = @p1 AND (quantity - reserved_quantity) >= 1`,
		sql.Named("p1", "item_a"),
	).Scan(&tdsID, &tdsQ, &tdsRQ); err != nil {
		t.Fatalf("TDS conditional update failed: %v", err)
	}
	if tdsID != "item_a" || tdsQ != 10 || tdsRQ != 2 {
		t.Fatalf("TDS unexpected output: %s %d %d", tdsID, tdsQ, tdsRQ)
	}
}

func TestWire_WritableCTEParity(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	pgSrv := wire.NewServer("127.0.0.1:0", cat, eng)
	pgSrv.SetCoordinator(coord)
	if err := pgSrv.Start(); err != nil {
		t.Fatal(err)
	}
	defer pgSrv.Close()
	pgPort := pgSrv.Addr().(*net.TCPAddr).Port

	tdsSrv := tds.NewServer("127.0.0.1:0", cat, eng)
	tdsSrv.SetCoordinator(coord)
	if err := tdsSrv.Start(); err != nil {
		t.Fatal(err)
	}
	defer tdsSrv.Close()
	tdsPort := tdsSrv.Addr().(*net.TCPAddr).Port

	pgPool, err := pgxpool.New(context.Background(), fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", pgPort))
	if err != nil {
		t.Fatal(err)
	}
	defer pgPool.Close()

	tdsDB, err := sql.Open("sqlserver", fmt.Sprintf("sqlserver://sa:@127.0.0.1:%d?database=master&encrypt=disable", tdsPort))
	if err != nil {
		t.Fatal(err)
	}
	defer tdsDB.Close()

	if _, err := pgPool.Exec(context.Background(), `CREATE TABLE wire_cte_inv (
		item_id VARCHAR(64) PRIMARY KEY,
		quantity INT NOT NULL,
		reserved_quantity INT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pgPool.Exec(context.Background(), `INSERT INTO wire_cte_inv VALUES ('item_hot', 1000, 0)`); err != nil {
		t.Fatal(err)
	}

	// Sequential parity check: PGWire RETURNING vs TDS OUTPUT ... FROM
	var pgID string
	var pgQ, pgRQ int
	if err := pgPool.QueryRow(context.Background(),
		`WITH target AS (SELECT item_id FROM wire_cte_inv WHERE item_id = $1 AND (quantity - reserved_quantity) >= 1)
		 UPDATE wire_cte_inv SET reserved_quantity = reserved_quantity + 1 FROM target WHERE wire_cte_inv.item_id = target.item_id RETURNING wire_cte_inv.item_id, wire_cte_inv.quantity, wire_cte_inv.reserved_quantity`,
		"item_hot",
	).Scan(&pgID, &pgQ, &pgRQ); err != nil {
		t.Fatalf("PGWire Writable CTE failed: %v", err)
	}
	if pgID != "item_hot" || pgQ != 1000 || pgRQ != 1 {
		t.Fatalf("PGWire Writable CTE unexpected output: %s %d %d", pgID, pgQ, pgRQ)
	}

	var tdsID string
	var tdsQ, tdsRQ int
	if err := tdsDB.QueryRowContext(context.Background(),
		`WITH target AS (SELECT item_id FROM wire_cte_inv WHERE item_id = @p1 AND (quantity - reserved_quantity) >= 1)
		 UPDATE wire_cte_inv SET reserved_quantity = reserved_quantity + 1 OUTPUT inserted.item_id, inserted.quantity, inserted.reserved_quantity FROM target WHERE wire_cte_inv.item_id = target.item_id`,
		sql.Named("p1", "item_hot"),
	).Scan(&tdsID, &tdsQ, &tdsRQ); err != nil {
		t.Fatalf("TDS Writable CTE OUTPUT ... FROM failed: %v", err)
	}
	if tdsID != "item_hot" || tdsQ != 1000 || tdsRQ != 2 {
		t.Fatalf("TDS Writable CTE unexpected output: %s %d %d", tdsID, tdsQ, tdsRQ)
	}

	// Concurrent single-hot-key Writable CTE contention across PGWire & TDS
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				var oID string
				var oQ, oRQ int
				if id%2 == 0 {
					if e := pgPool.QueryRow(context.Background(),
						`WITH target AS (SELECT item_id FROM wire_cte_inv WHERE item_id = $1 AND (quantity - reserved_quantity) >= 1)
						 UPDATE wire_cte_inv SET reserved_quantity = reserved_quantity + 1 FROM target WHERE wire_cte_inv.item_id = target.item_id RETURNING wire_cte_inv.item_id, wire_cte_inv.quantity, wire_cte_inv.reserved_quantity`,
						"item_hot",
					).Scan(&oID, &oQ, &oRQ); e != nil {
						errs <- fmt.Errorf("PGWire concurrent Writable CTE error: %w", e)
						return
					}
				} else {
					if e := tdsDB.QueryRowContext(context.Background(),
						`WITH target AS (SELECT item_id FROM wire_cte_inv WHERE item_id = @p1 AND (quantity - reserved_quantity) >= 1)
						 UPDATE wire_cte_inv SET reserved_quantity = reserved_quantity + 1 OUTPUT inserted.item_id, inserted.quantity, inserted.reserved_quantity FROM target WHERE wire_cte_inv.item_id = target.item_id`,
						sql.Named("p1", "item_hot"),
					).Scan(&oID, &oQ, &oRQ); e != nil {
						errs <- fmt.Errorf("TDS concurrent Writable CTE error: %w", e)
						return
					}
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
}
