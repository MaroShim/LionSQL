package wire

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPGWire_BigIntCastViewAndDerivedTable_NoInt32Wrap(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()
	cat := catalog.New(eng)

	srv := NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		t.Fatalf("start pgwire: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()
	dsn := fmt.Sprintf("postgres://admin:@%s/postgres?sslmode=disable", srv.Addr().String())
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE VIEW v_bigint_cast AS SELECT (CAST(3000000000 AS BIGINT) + 1) AS big_v, CAST(32767 AS SMALLINT) AS sm_v, CAST(123.4567 AS DECIMAL(18, 4)) AS dec_v, CAST('abcdefgh' AS VARCHAR(5)) AS vc_v;`); err != nil {
		t.Fatalf("CREATE VIEW: %v", err)
	}

	var bigV int64
	var smV int16
	var decV, vcV string
	if err := conn.QueryRow(ctx, `SELECT * FROM v_bigint_cast;`).Scan(&bigV, &smV, &decV, &vcV); err != nil {
		t.Fatalf("SELECT view failed: %v", err)
	}
	if bigV != 3000000001 {
		t.Fatalf("view big_v = %d, want 3000000001", bigV)
	}
	if smV != 32767 {
		t.Fatalf("view sm_v = %d, want 32767", smV)
	}
	if vcV != "abcde" {
		t.Fatalf("view vc_v = %q, want %q", vcV, "abcde")
	}

	var bigV2, bigPG int64
	if err := conn.QueryRow(ctx, `SELECT sub.big_v, sub.big_pg FROM (SELECT (CAST(3000000000 AS BIGINT) + 1) AS big_v, (3000000000::bigint) AS big_pg) sub;`).Scan(&bigV2, &bigPG); err != nil {
		t.Fatalf("SELECT derived failed: %v", err)
	}
	if bigV2 != 3000000001 || bigPG != 3000000000 {
		t.Fatalf("derived big_v=%d big_pg=%d, want 3000000001, 3000000000", bigV2, bigPG)
	}
}

func TestPGWire_BigIntMultiRow_Row1Int32_Row2Int64_NoWrap(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()
	cat := catalog.New(eng)

	srv := NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		t.Fatalf("start pgwire: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()
	dsn := fmt.Sprintf("postgres://admin:@%s/postgres?sslmode=disable", srv.Addr().String())
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE t_mixed_int (id INT PRIMARY KEY, v BIGINT);`); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO t_mixed_int VALUES (1, 1), (2, 3000000000);`); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	// Query through a derived table / CAST expression so column metadata doesn't come straight from base column precision.
	rows, err := conn.Query(ctx, `SELECT sub.v FROM (SELECT (v + 0) AS v FROM t_mixed_int ORDER BY id ASC) sub;`)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	defer rows.Close()

	var got []int64
	for rows.Next() {
		var x int64
		if err := rows.Scan(&x); err != nil {
			t.Fatalf("Scan failed: %v", err)
		}
		got = append(got, x)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	if len(got) != 2 || got[0] != 1 || got[1] != 3000000000 {
		t.Fatalf("got %v, want [1 3000000000]", got)
	}

	// Also test UNION ALL where row 1 is literal 1 (int32) and row 2 is 3000000000 (int64).
	uRows, err := conn.Query(ctx, `SELECT 1 AS v UNION ALL SELECT 3000000000 AS v;`)
	if err != nil {
		t.Fatalf("UNION Query failed: %v", err)
	}
	defer uRows.Close()
	var uGot []int64
	for uRows.Next() {
		var x int64
		if err := uRows.Scan(&x); err != nil {
			t.Fatalf("UNION Scan failed: %v", err)
		}
		uGot = append(uGot, x)
	}
	if err := uRows.Err(); err != nil {
		t.Fatalf("UNION rows.Err: %v", err)
	}
	if len(uGot) != 2 || uGot[0] != 1 || uGot[1] != 3000000000 {
		t.Fatalf("UNION got %v, want [1 3000000000]", uGot)
	}

	// Also test NULL in row 1 followed by 3000000000 in row 2.
	nRows, err := conn.Query(ctx, `SELECT NULL::bigint AS v UNION ALL SELECT 3000000000 AS v;`)
	if err != nil {
		t.Fatalf("NULL UNION Query failed: %v", err)
	}
	defer nRows.Close()
	var nGot []*int64
	for nRows.Next() {
		var x *int64
		if err := nRows.Scan(&x); err != nil {
			t.Fatalf("NULL UNION Scan failed: %v", err)
		}
		nGot = append(nGot, x)
	}
	if err := nRows.Err(); err != nil {
		t.Fatalf("NULL UNION rows.Err: %v", err)
	}
	if len(nGot) != 2 || nGot[0] != nil || nGot[1] == nil || *nGot[1] != 3000000000 {
		t.Fatalf("NULL UNION got %v, want [nil 3000000000]", nGot)
	}
}
