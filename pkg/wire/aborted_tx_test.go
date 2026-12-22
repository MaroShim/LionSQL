package wire

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPGWire_AbortedTx_ExtendedAndVersionQueries(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)

	srv := NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, "postgres://admin:@"+srv.Addr().String()+"/postgres?sslmode=disable")
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, "CREATE TABLE pg_abort_t (id INT PRIMARY KEY, v INT)"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO pg_abort_t VALUES (1, 10)"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	if _, err := conn.Exec(ctx, "BEGIN"); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	if _, err := conn.Exec(ctx, "SELECT * FROM nonexistent_abort_tbl"); err == nil {
		t.Fatal("expected error inside BEGIN")
	}

	// Extended query (PointLookup) in aborted 'E' state must return 25P02
	var v int
	err = conn.QueryRow(ctx, "SELECT v FROM pg_abort_t WHERE id = $1", 1).Scan(&v)
	if err == nil || !strings.Contains(err.Error(), "25P02") && !strings.Contains(strings.ToLower(err.Error()), "aborted") {
		t.Fatalf("expected 25P02/aborted error on extended query in 'E' state, got: %v", err)
	}

	// Simple query SELECT VERSION() in aborted 'E' state must also return 25P02
	var ver string
	err = conn.QueryRow(ctx, "SELECT VERSION()", pgx.QueryExecModeSimpleProtocol).Scan(&ver)
	if err == nil || !strings.Contains(err.Error(), "25P02") && !strings.Contains(strings.ToLower(err.Error()), "aborted") {
		t.Fatalf("expected 25P02/aborted error on SELECT VERSION() in 'E' state, got: %v", err)
	}

	if _, err := conn.Exec(ctx, "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK: %v", err)
	}
}
