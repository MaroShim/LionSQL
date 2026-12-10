package wire_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPGX_UpdateReturningZeroRows_NoHang(t *testing.T) {
	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	connStr := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, connStr)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE order_items (id bigint PRIMARY KEY, quantity bigint, fulfilled_quantity bigint)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO order_items (id, quantity, fulfilled_quantity) VALUES (1, 10, 6)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	const q = `UPDATE order_items SET fulfilled_quantity = fulfilled_quantity + $1 WHERE id = $2 AND fulfilled_quantity + $1 <= quantity RETURNING id, fulfilled_quantity`

	// 1st call: 6 + 5 <= 10 is false -> 0 rows -> pgx.ErrNoRows
	var id, fq int64
	err = conn.QueryRow(ctx, q, int64(5), int64(1)).Scan(&id, &fq)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("1st QueryRow got err=%v, want pgx.ErrNoRows", err)
	}

	// 2nd call on the same row: 6 + 4 <= 10 is true -> must return immediately without hanging
	err = conn.QueryRow(ctx, q, int64(4), int64(1)).Scan(&id, &fq)
	if err != nil {
		t.Fatalf("2nd QueryRow failed: %v", err)
	}
	if id != 1 || fq != 10 {
		t.Fatalf("2nd QueryRow got (%d, %d), want (1, 10)", id, fq)
	}
}

func TestPGX_UpdateReturningCoalesce(t *testing.T) {
	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	connStr := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, connStr)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE wh_items (id bigint PRIMARY KEY, warehouse_id varchar(64), qty bigint)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO wh_items (id, warehouse_id, qty) VALUES (1, NULL, 10), (2, 'wh_seoul', 5)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	var wh string
	err = conn.QueryRow(ctx, `UPDATE wh_items SET qty = qty + 1 WHERE id = $1 RETURNING COALESCE(warehouse_id, 'wh_default')`, int64(1)).Scan(&wh)
	if err != nil {
		t.Fatalf("UPDATE RETURNING COALESCE failed: %v", err)
	}
	if wh != "wh_default" {
		t.Fatalf("got %q, want wh_default", wh)
	}

	var wh2 string
	err = conn.QueryRow(ctx, `UPDATE wh_items SET qty = qty + 1 WHERE id = $1 RETURNING COALESCE(wh_items.warehouse_id, 'wh_default')`, int64(1)).Scan(&wh2)
	if err != nil {
		t.Fatalf("UPDATE RETURNING qualified COALESCE failed: %v", err)
	}
	if wh2 != "wh_default" {
		t.Fatalf("got %q, want wh_default", wh2)
	}

	var wh3 string
	err = conn.QueryRow(ctx, `INSERT INTO wh_items (id, warehouse_id, qty) VALUES (3, NULL, 1) RETURNING COALESCE(warehouse_id, 'wh_ins')`).Scan(&wh3)
	if err != nil {
		t.Fatalf("INSERT RETURNING COALESCE failed: %v", err)
	}
	if wh3 != "wh_ins" {
		t.Fatalf("got %q, want wh_ins", wh3)
	}

	var wh4 string
	err = conn.QueryRow(ctx, `DELETE FROM wh_items WHERE id = 3 RETURNING COALESCE(warehouse_id, 'wh_del') AS wh`).Scan(&wh4)
	if err != nil {
		t.Fatalf("DELETE RETURNING COALESCE AS failed: %v", err)
	}
	if wh4 != "wh_del" {
		t.Fatalf("got %q, want wh_del", wh4)
	}
}

func TestPGX_MultiArrayUnnest(t *testing.T) {
	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	connStr := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, connStr)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE bulk_items (sku varchar(64) PRIMARY KEY, qty int, active boolean)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	// 1. sqlc-style bulk INSERT ... SELECT * FROM UNNEST($1::text[], $2::int[], $3::bool[])
	skus := []string{"SKU-1", "SKU-2", "SKU-3"}
	qtys := []int32{10, 20, 30}
	actives := []bool{true, false, true}
	if _, err := conn.Exec(ctx, `INSERT INTO bulk_items (sku, qty, active) SELECT * FROM UNNEST($1::text[], $2::int[], $3::bool[])`, skus, qtys, actives); err != nil {
		t.Fatalf("INSERT FROM UNNEST failed: %v", err)
	}

	var count, sumQty int64
	if err := conn.QueryRow(ctx, `SELECT COUNT(*), SUM(qty) FROM bulk_items WHERE active = true`).Scan(&count, &sumQty); err != nil {
		t.Fatalf("SELECT verify failed: %v", err)
	}
	if count != 2 || sumQty != 40 {
		t.Fatalf("got (count=%d, sum=%d), want (2, 40)", count, sumQty)
	}

	// 2. SELECT with AS t(col1, col2) and WITH ORDINALITY + uneven array lengths
	rows, err := conn.Query(ctx, `SELECT k, v, ord FROM UNNEST(ARRAY['a', 'b'], ARRAY[100]) WITH ORDINALITY AS t(k, v, ord)`)
	if err != nil {
		t.Fatalf("SELECT UNNEST WITH ORDINALITY failed: %v", err)
	}
	defer rows.Close()

	type rec struct {
		k   string
		v   *int64
		ord int64
	}
	var got []rec
	for rows.Next() {
		var r rec
		if err := rows.Scan(&r.k, &r.v, &r.ord); err != nil {
			t.Fatalf("rows.Scan failed: %v", err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err failed: %v", err)
	}
	if len(got) != 2 || got[0].k != "a" || *got[0].v != 100 || got[0].ord != 1 || got[1].k != "b" || got[1].v != nil || got[1].ord != 2 {
		t.Fatalf("unexpected UNNEST WITH ORDINALITY result: %+v", got)
	}

	// 3. Validation checks (unknown column even on empty array, extra alias, negative limit, empty WHERE)
	invalidQueries := []string{
		`SELECT missing_col FROM UNNEST(ARRAY['a']) AS t(x)`,
		`SELECT missing_col FROM UNNEST('{}'::text[]) AS t(x)`,
		`SELECT x FROM UNNEST(ARRAY['a']) AS t(x) WHERE bad_col = 'a'`,
		`SELECT x FROM UNNEST(ARRAY['a']) AS t(x, y)`,
		`SELECT x FROM UNNEST(ARRAY['a']) AS t(x) LIMIT -1`,
		`SELECT x FROM UNNEST(ARRAY['a']) AS t(x) WHERE`,
	}
	for _, iq := range invalidQueries {
		if _, qErr := conn.Exec(ctx, iq); qErr == nil {
			t.Fatalf("expected validation error for %q, got nil", iq)
		}
	}
}
