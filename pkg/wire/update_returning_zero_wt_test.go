//go:build cgo && wiredtiger

package wire_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
	"lionsql/pkg/wire"
)

func TestPGX_WT_UpdateReturningZeroRows_NoHang(t *testing.T) {
	dir := t.TempDir()
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("wiredtiger.Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	srv := wire.NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start failed: %v", err)
	}
	defer srv.Close()

	port := srv.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	dsn := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	conn1, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect 1 failed: %v", err)
	}
	defer conn1.Close(ctx)

	conn2, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect 2 failed: %v", err)
	}
	defer conn2.Close(ctx)

	if _, err := conn1.Exec(ctx, `CREATE TABLE order_items (id varchar(64) PRIMARY KEY, quantity int, fulfilled_quantity int, updated_at timestamp)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := conn1.Exec(ctx, `INSERT INTO order_items (id, quantity, fulfilled_quantity, updated_at) VALUES ('oi-1', 10, 6, NOW())`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	const q = `UPDATE order_items SET fulfilled_quantity = fulfilled_quantity + $1, updated_at = NOW() WHERE id = $2 AND fulfilled_quantity + $1 <= quantity RETURNING id, fulfilled_quantity`

	// 1st call (autocommit): 0 rows -> pgx.ErrNoRows
	var id string
	var fq int
	err = conn1.QueryRow(ctx, q, 5, "oi-1").Scan(&id, &fq)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("1st QueryRow got err=%v, want pgx.ErrNoRows", err)
	}

	// 2nd call on same conn1
	err = conn1.QueryRow(ctx, q, 4, "oi-1").Scan(&id, &fq)
	if err != nil {
		t.Fatalf("2nd QueryRow (conn1) failed: %v", err)
	}
	if id != "oi-1" || fq != 10 {
		t.Fatalf("2nd QueryRow got (%s, %d), want (oi-1, 10)", id, fq)
	}

	// 3rd call from conn2 on the same row
	err = conn2.QueryRow(ctx, q, 0, "oi-1").Scan(&id, &fq)
	if err != nil {
		t.Fatalf("3rd QueryRow (conn2) failed: %v", err)
	}
}
