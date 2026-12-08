package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPlane_UUIDCastAndIndexSeek(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE "users" ("id" UUID PRIMARY KEY, "email" VARCHAR(255))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "users" ("id", "email") VALUES ('27c0a153-459d-4e9f-b110-346c53e6ec3a', 'user@example.com')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 1. Scalar ::uuid cast normalization (32-char hex without hyphens -> canonical 8-4-4-4-12)
	castRes, err := coord.ExecuteSQL(`SELECT '27c0a153459d4e9fb110346c53e6ec3a'::uuid AS u`)
	if err != nil {
		t.Fatalf("scalar ::uuid failed: %v", err)
	}
	if len(castRes.Rows) != 1 || castRes.Rows[0]["u"] != "27c0a153-459d-4e9f-b110-346c53e6ec3a" {
		t.Fatalf("expected canonical UUID, got %+v", castRes.Rows)
	}

	// 2. Primary key index lookup with 32-char hex ::uuid cast (Django/psycopg pattern)
	res, err := coord.ExecuteSQL(`SELECT "users"."id", "users"."email" FROM "users" WHERE "users"."id" = '27c0a153459d4e9fb110346c53e6ec3a'::uuid LIMIT 21`)
	if err != nil {
		t.Fatalf("UUID index lookup failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["email"] != "user@example.com" {
		t.Fatalf("expected 1 row for user@example.com, got %+v", res.Rows)
	}

	// 3. Secondary unique index lookup on VARCHAR column with ::uuid cast (Plane profiles.user_id)
	if _, err := coord.ExecuteSQL(`CREATE TABLE "profiles" ("id" VARCHAR(64) PRIMARY KEY, "user_id" VARCHAR(64))`); err != nil {
		t.Fatalf("CREATE TABLE profiles failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE UNIQUE INDEX "uq_profiles_user_id" ON "profiles" ("user_id")`); err != nil {
		t.Fatalf("CREATE UNIQUE INDEX failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "profiles" ("id", "user_id") VALUES ('p1', '27c0a153-459d-4e9f-b110-346c53e6ec3a')`); err != nil {
		t.Fatalf("INSERT profiles failed: %v", err)
	}
	profRes, err := coord.ExecuteSQL(`SELECT "user_id" FROM "profiles" WHERE "user_id" = '27c0a153459d4e9fb110346c53e6ec3a'::uuid`)
	if err != nil {
		t.Fatalf("profiles ::uuid lookup failed: %v", err)
	}
	if len(profRes.Rows) != 1 || profRes.Rows[0]["user_id"] != "27c0a153-459d-4e9f-b110-346c53e6ec3a" {
		t.Fatalf("expected 1 profile row, got %+v", profRes.Rows)
	}
}

func TestCI_SumInt64OverflowThenCancelParity(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_sum (id INT PRIMARY KEY, c1 BIGINT)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	inserts := []string{
		`INSERT INTO t_sum VALUES (1, -9223372036854775807)`,
		`INSERT INTO t_sum VALUES (2, 9223372036854775806)`,
		`INSERT INTO t_sum VALUES (4, -9223372036854775807)`,
		`INSERT INTO t_sum VALUES (5, 9223372036854775807)`,
		`INSERT INTO t_sum VALUES (7, 9223372036854775807)`,
		`INSERT INTO t_sum VALUES (9, -1)`,
		`INSERT INTO t_sum VALUES (10, -9223372036854775808)`,
	}
	for _, sql := range inserts {
		if _, err := coord.ExecuteSQL(sql); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
	}

	resA, errA := coord.ExecuteSQL(`SELECT t1.id, SUM(t1.c1) OVER (ORDER BY t1.id ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS running_total FROM t_sum t1 WHERE t1.c1 IS NOT NULL ORDER BY t1.id ASC`)
	resB, errB := coord.ExecuteSQL(`SELECT t1.id, (SELECT COALESCE(SUM(t2.c1), 0) FROM t_sum t2 WHERE t2.id <= t1.id AND t2.c1 IS NOT NULL) AS running_total FROM t_sum t1 WHERE t1.c1 IS NOT NULL ORDER BY t1.id ASC`)
	if errA != nil || errB != nil {
		t.Fatalf("unexpected error: errA=%v errB=%v", errA, errB)
	}
	if len(resA.Rows) != len(resB.Rows) || len(resA.Rows) != 7 {
		t.Fatalf("row count mismatch: A=%d B=%d", len(resA.Rows), len(resB.Rows))
	}
	for i := range resA.Rows {
		if resA.Rows[i]["running_total"] != resB.Rows[i]["running_total"] {
			t.Fatalf("row[%d] mismatch: A=%v vs B=%v", i, resA.Rows[i]["running_total"], resB.Rows[i]["running_total"])
		}
	}
}
