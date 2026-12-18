package wire

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPGX_Gate6_Int2Join_And_BigIntSubquery_Repro(t *testing.T) {
	srv, _ := setupTestPGServerP1(t)
	if err := srv.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	dsn := fmt.Sprintf("postgres://admin:@%s/postgres?sslmode=disable", srv.Addr().String())
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	// 1. SMALLINT (int2) in LEFT JOIN
	if _, err := conn.Exec(ctx, "CREATE TABLE g6_p (id INT PRIMARY KEY, c1 SMALLINT)"); err != nil {
		t.Fatalf("create g6_p failed: %v", err)
	}
	if _, err := conn.Exec(ctx, "CREATE TABLE g6_s (id INT PRIMARY KEY, t1_id INT)"); err != nil {
		t.Fatalf("create g6_s failed: %v", err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO g6_p VALUES (1, 32766)"); err != nil {
		t.Fatalf("insert g6_p failed: %v", err)
	}

	rows, err := conn.Query(ctx, "SELECT t1.id, t1.c1 FROM g6_p t1 LEFT JOIN g6_s t2 ON t1.id = t2.t1_id WHERE t2.id IS NULL ORDER BY t1.id ASC")
	if err != nil {
		t.Fatalf("LEFT JOIN query failed: %v", err)
	}
	if !rows.Next() {
		t.Fatalf("expected 1 row from LEFT JOIN, err=%v", rows.Err())
	}
	vals, err := rows.Values()
	rows.Close()
	if err != nil {
		t.Fatalf("LEFT JOIN rows.Values() failed: %v", err)
	}
	t.Logf("LEFT JOIN values: %#v", vals)

	// 2. BIGINT MinInt64 in derived table when earlier row has 0
	if _, err := conn.Exec(ctx, "CREATE TABLE g6_big (id INT PRIMARY KEY, c1 BIGINT, c2 BIGINT)"); err != nil {
		t.Fatalf("create g6_big failed: %v", err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO g6_big VALUES (1, 0, 1), (2, -9223372036854775808, -1), (3, 9223372036854775806, 0)"); err != nil {
		t.Fatalf("insert g6_big failed: %v", err)
	}

	rows2, err := conn.Query(ctx, "SELECT sub.id, sub.c1, sub.c2 FROM (SELECT id, c1, c2 FROM g6_big) AS sub ORDER BY sub.id ASC")
	if err != nil {
		t.Fatalf("derived table query failed: %v", err)
	}
	defer rows2.Close()
	var gotC1 []int64
	for rows2.Next() {
		var id int64
		var c1, c2 int64
		if err := rows2.Scan(&id, &c1, &c2); err != nil {
			t.Fatalf("derived table Scan failed: %v", err)
		}
		gotC1 = append(gotC1, c1)
	}
	if err := rows2.Err(); err != nil {
		t.Fatalf("derived table rows2.Err: %v", err)
	}
	if len(gotC1) != 3 || gotC1[1] != -9223372036854775808 || gotC1[2] != 9223372036854775806 {
		t.Fatalf("expected [0, -9223372036854775808, 9223372036854775806], got %v", gotC1)
	}
}
