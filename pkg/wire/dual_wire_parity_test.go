package wire_test

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/microsoft/go-mssqldb"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/wire"
	"lionsql/pkg/wire/tds"
)

func TestDualWire_Parity_PGWireAndTDS(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	if coord.Executor() == nil || coord.Executor().GetQueryExecutor() == nil {
		t.Fatalf("Coordinator.Executor() must have QueryExecutor configured")
	}

	pgSrv := wire.NewServerWithCoordinator("127.0.0.1:0", cat, eng, coord.BytecodePlanCache(), coord)
	if err := pgSrv.Start(); err != nil {
		t.Fatalf("PGWire Start failed: %v", err)
	}
	defer pgSrv.Close()

	tdsSrv := tds.NewServerWithCoordinator("127.0.0.1:0", cat, eng, coord.BytecodePlanCache(), coord)
	if err := tdsSrv.Start(); err != nil {
		t.Fatalf("TDS Start failed: %v", err)
	}
	defer tdsSrv.Close()

	if tdsSrv.Coordinator() != coord {
		t.Fatalf("TDS server does not share the Coordinator instance")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pgPort := pgSrv.Addr().(*net.TCPAddr).Port
	pgConn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", pgPort))
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer pgConn.Close(ctx)

	tdsPort := tdsSrv.Addr().(*net.TCPAddr).Port
	tdsDB, err := sql.Open("sqlserver", fmt.Sprintf("server=127.0.0.1;port=%d;database=master;user id=sa;password=secret;encrypt=disable;connection timeout=3", tdsPort))
	if err != nil {
		t.Fatalf("sql.Open(sqlserver) failed: %v", err)
	}
	defer tdsDB.Close()

	// Seed schema & data via Coordinator
	if _, err := coord.ExecuteSQL(`
		CREATE TABLE parity_items (
			item_id VARCHAR(64) PRIMARY KEY,
			category VARCHAR(32) NOT NULL,
			quantity INT NOT NULL,
			reserved INT NOT NULL
		);
	`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`
		INSERT INTO parity_items (item_id, category, quantity, reserved) VALUES
			('p1', 'books', 100, 0),
			('p2', 'books', 50, 0),
			('p3', 'games', 80, 0);
	`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 1. Writable CTE parity: WITH upd AS (UPDATE ... RETURNING *) SELECT ... FROM upd
	var pgID, pgCat string
	var pgQty, pgRes int
	if err := pgConn.QueryRow(ctx, `
		WITH upd AS (
			UPDATE parity_items
			SET reserved = reserved + $2
			WHERE item_id = $1 AND (quantity - reserved) >= $2
			RETURNING *
		)
		SELECT item_id, category, quantity, reserved FROM upd;
	`, "p1", 4).Scan(&pgID, &pgCat, &pgQty, &pgRes); err != nil {
		t.Fatalf("PGWire Writable CTE failed: %v", err)
	}
	if pgID != "p1" || pgRes != 4 {
		t.Fatalf("unexpected PGWire Writable CTE result: id=%q res=%d", pgID, pgRes)
	}

	var tdsID, tdsCat string
	var tdsQty, tdsRes int
	if err := tdsDB.QueryRowContext(ctx, `
		WITH upd AS (
			UPDATE parity_items
			SET reserved = reserved + @p2
			WHERE item_id = @p1 AND (quantity - reserved) >= @p2
			RETURNING *
		)
		SELECT item_id, category, quantity, reserved FROM upd;
	`, "p1", 6).Scan(&tdsID, &tdsCat, &tdsQty, &tdsRes); err != nil {
		t.Fatalf("TDS Writable CTE failed: %v", err)
	}
	if tdsID != "p1" || tdsRes != 10 {
		t.Fatalf("unexpected TDS Writable CTE result: id=%q res=%d", tdsID, tdsRes)
	}

	// 2. Rollback parity on both wires leaves reserved=10 untouched
	pgTx, err := pgConn.Begin(ctx)
	if err != nil {
		t.Fatalf("pgConn.Begin failed: %v", err)
	}
	if _, err := pgTx.Exec(ctx, `UPDATE parity_items SET reserved = reserved + 50 WHERE item_id = $1`, "p1"); err != nil {
		t.Fatalf("pgTx.Exec failed: %v", err)
	}
	if err := pgTx.Rollback(ctx); err != nil {
		t.Fatalf("pgTx.Rollback failed: %v", err)
	}

	tdsTx, err := tdsDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("tdsDB.BeginTx failed: %v", err)
	}
	if _, err := tdsTx.ExecContext(ctx, `UPDATE parity_items SET reserved = reserved + 50 WHERE item_id = @p1`, "p1"); err != nil {
		t.Fatalf("tdsTx.ExecContext failed: %v", err)
	}
	if err := tdsTx.Rollback(); err != nil {
		t.Fatalf("tdsTx.Rollback failed: %v", err)
	}

	// 3. Aggregate query parity after rollbacks
	var pgTotal, tdsTotal int
	if err := pgConn.QueryRow(ctx, `SELECT SUM(reserved) FROM parity_items WHERE category = $1`, "books").Scan(&pgTotal); err != nil {
		t.Fatalf("PGWire aggregate failed: %v", err)
	}
	if err := tdsDB.QueryRowContext(ctx, `SELECT SUM(reserved) FROM parity_items WHERE category = @p1`, "books").Scan(&tdsTotal); err != nil {
		t.Fatalf("TDS aggregate failed: %v", err)
	}
	if pgTotal != 10 || tdsTotal != 10 {
		t.Fatalf("expected pgTotal=10 and tdsTotal=10, got pg=%d tds=%d", pgTotal, tdsTotal)
	}

	// 4. Virtual catalog parity
	var pgCatCnt, tdsCatCnt int
	if err := pgConn.QueryRow(ctx, `SELECT COUNT(*) FROM information_schema.tables`).Scan(&pgCatCnt); err != nil {
		t.Fatalf("PGWire virtual catalog query failed: %v", err)
	}
	if err := tdsDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables`).Scan(&tdsCatCnt); err != nil {
		t.Fatalf("TDS virtual catalog query failed: %v", err)
	}
	if pgCatCnt <= 0 || pgCatCnt != tdsCatCnt {
		t.Fatalf("virtual catalog parity mismatch: pg=%d tds=%d", pgCatCnt, tdsCatCnt)
	}
}
