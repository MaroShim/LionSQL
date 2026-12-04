package wire

import (
	"context"
	"fmt"
	"net"
	"testing"

	"github.com/jackc/pgx/v5"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPGWire_DifferentialRegressions(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	defer func() { _ = eng.Close() }()
	cat := catalog.New(eng)

	srv := NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	tcpAddr := srv.Addr().(*net.TCPAddr)
	dsn := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", tcpAddr.Port)

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	for _, q := range []string{
		`CREATE TABLE w_items (id INT PRIMARY KEY, grp INT, a INT, b INT)`,
		`CREATE TABLE w_orders (id INT PRIMARY KEY, item_id INT, b INT)`,
		`INSERT INTO w_items VALUES (1, 1, 10, 100), (2, 1, 20, 200)`,
		`INSERT INTO w_orders VALUES (1, 1, 15), (2, 2, 25)`,
	} {
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatalf("setup (%s) failed: %v", q, err)
		}
	}

	// 1. COALESCE(SUM(y.b), 0) in JOIN + GROUP BY must infer INT8 OID (20) so pgx scans into *int64
	t.Run("CoalesceSumInt8OID", func(t *testing.T) {
		var rgrp, cnt, sumB int64
		err := conn.QueryRow(ctx,
			`SELECT x.grp, COUNT(*), COALESCE(SUM(y.b), 0) FROM w_items x JOIN w_orders y ON x.id = y.item_id WHERE x.grp = $1 GROUP BY x.grp`,
			1,
		).Scan(&rgrp, &cnt, &sumB)
		if err != nil {
			t.Fatalf("Scan into *int64 failed: %v", err)
		}
		if rgrp != 1 || cnt != 2 || sumB != 40 {
			t.Fatalf("unexpected result: grp=%d cnt=%d sumB=%d", rgrp, cnt, sumB)
		}
	})

	// 2. Parenthesized set operation with trailing ORDER BY + LIMIT must not return NoData (0 rows)
	t.Run("ParenthesizedUnionOrderByLimit", func(t *testing.T) {
		rows, err := conn.Query(ctx,
			`(SELECT a, b FROM w_items WHERE id >= $1) UNION (SELECT item_id, b FROM w_orders WHERE id >= $2) ORDER BY a NULLS LAST, b NULLS LAST LIMIT 10`,
			1, 1,
		)
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		defer rows.Close()
		var count int
		for rows.Next() {
			var a, b int64
			if err := rows.Scan(&a, &b); err != nil {
				t.Fatalf("Scan failed: %v", err)
			}
			count++
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows.Err: %v", err)
		}
		if count != 4 {
			t.Fatalf("expected 4 rows from parenthesized UNION, got %d", count)
		}
	})

	// 3. JSONB @> and ? operators must infer BOOL OID (16) so pgx scans into *bool
	t.Run("JSONBBoolOID", func(t *testing.T) {
		var id int64
		var kv string
		var hasK, keyEx bool
		err := conn.QueryRow(ctx,
			`SELECT id, CAST('{"k":1}' AS JSONB) ->> 'k' AS kv, (CAST('{"k":1}' AS JSONB) @> CAST('{"k":1}' AS JSONB)) AS has_k, (CAST('{"k":1}' AS JSONB) ? 'k') AS key_ex FROM w_items WHERE id >= $1 ORDER BY id LIMIT 1`,
			1,
		).Scan(&id, &kv, &hasK, &keyEx)
		if err != nil {
			t.Fatalf("JSONB Scan failed: %v", err)
		}
		if id != 1 || kv != "1" || !hasK || !keyEx {
			t.Fatalf("unexpected JSONB values: id=%d kv=%q hasK=%v keyEx=%v", id, kv, hasK, keyEx)
		}
	})

	// 4. Caret (^) in PGWire must evaluate exponentiation (not bitwise XOR)
	t.Run("CaretExponentiation", func(t *testing.T) {
		var id int64
		var p float64
		err := conn.QueryRow(ctx,
			`SELECT id, ((COALESCE(grp, 0) + 1) ^ 7) AS bxor FROM w_items WHERE id >= 1 ORDER BY id LIMIT 1`,
		).Scan(&id, &p)
		if err != nil {
			t.Fatalf("Caret QueryRow failed: %v", err)
		}
		// w_items id=1 has grp=1 -> (1+1)^7 = 2^7 = 128 (vs XOR 2^7 = 5)
		if p != 128 {
			t.Fatalf("expected 2^7 = 128 in PGWire, got %v", p)
		}
	})

	// 5. Sequence nextval in PGWire Describe must NOT consume a sequence value
	t.Run("SequenceNextvalNoDoubleAdvance", func(t *testing.T) {
		if _, err := conn.Exec(ctx, `CREATE SEQUENCE w_seq_test START WITH 1000`); err != nil {
			t.Fatalf("CREATE SEQUENCE failed: %v", err)
		}
		var nv int64
		if err := conn.QueryRow(ctx, `SELECT nextval('w_seq_test') AS nv`).Scan(&nv); err != nil {
			t.Fatalf("nextval QueryRow failed: %v", err)
		}
		if nv != 1000 {
			t.Fatalf("expected first nextval=1000 (Describe must not advance sequence), got %d", nv)
		}
	})

	// 6. Aggregate + FILTER + correlated scalar subquery in SELECT & ORDER BY over PGWire
	t.Run("AggregateFilterAndCorrelatedSubquery", func(t *testing.T) {
		if _, err := conn.Exec(ctx, `
			CREATE TABLE w_p (id INT PRIMARY KEY, grp INT, val INT, flag BOOLEAN);
			CREATE TABLE w_c (id INT PRIMARY KEY, pid INT, qty INT);
			INSERT INTO w_p VALUES (1, 1, 20, true), (2, 1, 30, false), (3, 2, 10, true);
			INSERT INTO w_c VALUES (10, 1, 5), (11, 2, 7), (12, 3, 2);
		`); err != nil {
			t.Fatalf("setup failed: %v", err)
		}
		var grp, sv, ccnt any
		err := conn.QueryRow(ctx,
			`SELECT p.grp, COALESCE(SUM(p.val) FILTER (WHERE p.flag = true), 0) AS sv, (SELECT COUNT(*) FROM w_c c JOIN w_p p2 ON c.pid = p2.id WHERE p2.grp = p.grp) AS ccnt FROM w_p p GROUP BY p.grp ORDER BY p.grp LIMIT 1`,
		).Scan(&grp, &sv, &ccnt)
		if err != nil {
			t.Fatalf("adv_filter_subq QueryRow failed: %v", err)
		}
		if fmt.Sprintf("%v|%v|%v", grp, sv, ccnt) != "1|20|2" {
			t.Fatalf("expected (1|20|2), got (%v|%v|%v)", grp, sv, ccnt)
		}

		// ORDER BY correlated subquery on GROUP BY (grp=1 has MAX(qty)=7, grp=2 has MAX(qty)=2 -> grp=1 first)
		var g2, cnt2 any
		err = conn.QueryRow(ctx,
			`SELECT p.grp, COUNT(*) AS cnt FROM w_p p GROUP BY p.grp ORDER BY (SELECT COALESCE(MAX(c.qty), 0) FROM w_c c JOIN w_p p2 ON c.pid = p2.id WHERE p2.grp = p.grp) DESC, p.grp ASC LIMIT 1`,
		).Scan(&g2, &cnt2)
		if err != nil {
			t.Fatalf("adv_corr_having_orderby QueryRow failed: %v", err)
		}
		if fmt.Sprintf("%v|%v", g2, cnt2) != "1|2" {
			t.Fatalf("expected (1|2), got (%v|%v)", g2, cnt2)
		}
	})
}
