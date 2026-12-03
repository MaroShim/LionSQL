package e2e_test

import (
	"context"
	"database/sql"
	"fmt"
	"net"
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
