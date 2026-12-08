package engine

import (
	"fmt"
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPlanner_INListIndexMultiSeek(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()
	coord.SetSessionDialect("in_seek", DialectPostgres)

	if _, err := coord.ExecuteSessionSQL("in_seek", `CREATE TABLE "ms_users" ("id" int PRIMARY KEY, "email" varchar(64), "name" varchar(64))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("in_seek", `CREATE INDEX "idx_ms_email" ON "ms_users" ("email")`); err != nil {
		t.Fatalf("CREATE INDEX failed: %v", err)
	}
	for i := 1; i <= 100; i++ {
		sql := fmt.Sprintf(`INSERT INTO "ms_users" VALUES (%d, 'u%d@example.com', 'User%d')`, i, i, i)
		if _, err := coord.ExecuteSessionSQL("in_seek", sql); err != nil {
			t.Fatalf("INSERT %d failed: %v", i, err)
		}
	}

	// 1. EXPLAIN must choose Index Scan for PK IN (...)
	expPK, err := coord.ExecuteSessionSQL("in_seek", `EXPLAIN SELECT "id", "name" FROM "ms_users" WHERE "id" IN (10, 50, 10)`)
	if err != nil {
		t.Fatalf("EXPLAIN PK IN failed: %v", err)
	}
	planText := fmt.Sprintf("%+v", expPK.Rows)
	if !strings.Contains(planText, "Index Scan") {
		t.Fatalf("expected Index Scan for PK IN (...), got: %s", planText)
	}

	// 2. Execution must return exact deduplicated rows and ignore NULL
	resPK, err := coord.ExecuteSessionSQL("in_seek", `SELECT "id", "name" FROM "ms_users" WHERE "id" IN (10, 50, 10, NULL) ORDER BY "id" ASC`)
	if err != nil {
		t.Fatalf("SELECT PK IN failed: %v", err)
	}
	if len(resPK.Rows) != 2 || resPK.Rows[0]["id"] != int64(10) || resPK.Rows[1]["id"] != int64(50) {
		t.Fatalf("expected [10, 50], got %+v", resPK.Rows)
	}

	// 3. EXPLAIN must choose Index Scan for secondary index IN (...)
	expIdx, err := coord.ExecuteSessionSQL("in_seek", `EXPLAIN SELECT "id", "email" FROM "ms_users" WHERE "email" IN ('u20@example.com', 'u80@example.com')`)
	if err != nil {
		t.Fatalf("EXPLAIN secondary IN failed: %v", err)
	}
	planIdxText := fmt.Sprintf("%+v", expIdx.Rows)
	if !strings.Contains(planIdxText, "Index Scan") {
		t.Fatalf("expected Index Scan for secondary IN (...), got: %s", planIdxText)
	}

	resIdx, err := coord.ExecuteSessionSQL("in_seek", `SELECT "id", "email" FROM "ms_users" WHERE "email" IN ('u20@example.com', 'u80@example.com', 'u20@example.com') ORDER BY "id" ASC`)
	if err != nil {
		t.Fatalf("SELECT secondary IN failed: %v", err)
	}
	if len(resIdx.Rows) != 2 || resIdx.Rows[0]["id"] != int64(20) || resIdx.Rows[1]["id"] != int64(80) {
		t.Fatalf("expected [20, 80], got %+v", resIdx.Rows)
	}
}

func TestINList_FuzzRegressions(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open: %v", err)
	}
	defer eng.Close()
	coord := NewCoordinator(catalog.New(eng), eng, DefaultConfig())
	defer coord.Close()

	// 1. TLP_1: VARCHAR IN ('hello world', 'A', NULL)
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_tlp1 (id INT PRIMARY KEY, c1 VARCHAR(50));`); err != nil {
		t.Fatalf("create t_tlp1: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_tlp1 VALUES (1, 'a'), (2, 'hello world'), (3, NULL);`); err != nil {
		t.Fatalf("insert t_tlp1: %v", err)
	}
	res1, err := coord.ExecuteSQL(`SELECT COUNT(*) AS total FROM t_tlp1 WHERE ((c1 IN ('hello world', 'A', NULL)));`)
	if err != nil {
		t.Fatalf("select t_tlp1: %v", err)
	}
	if fmt.Sprintf("%v", res1.Rows[0]["total"]) != "2" {
		t.Fatalf("TLP_1 expected count 2 (case-insensitive 'a' and 'hello world'), got %v", res1.Rows)
	}

	// 2. NoREC_74: BIT IN (0, NULL, 1)
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_norec74 (id INT PRIMARY KEY, c1 BIT NOT NULL);`); err != nil {
		t.Fatalf("create t_norec74: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_norec74 VALUES (1, 0), (2, 1);`); err != nil {
		t.Fatalf("insert t_norec74: %v", err)
	}
	res2, err := coord.ExecuteSQL(`SELECT COUNT(*) AS total FROM t_norec74 WHERE (c1 IN (0, NULL, 1));`)
	if err != nil {
		t.Fatalf("select t_norec74: %v", err)
	}
	if fmt.Sprintf("%v", res2.Rows[0]["total"]) != "2" {
		t.Fatalf("NoREC_74 expected count 2, got %v", res2.Rows)
	}

	// 3. DualEngine_50: composite index (c1, c2) with WHERE (c1 IN (255, 255, NULL))
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_dual50 (id INT PRIMARY KEY, c1 TINYINT, c2 DECIMAL(10,2));`); err != nil {
		t.Fatalf("create t_dual50: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE INDEX idx_t_dual50_c1_c2 ON t_dual50(c1, c2);`); err != nil {
		t.Fatalf("create index t_dual50: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_dual50 VALUES (1, NULL, 99.99), (2, 255, -0.01);`); err != nil {
		t.Fatalf("insert t_dual50: %v", err)
	}
	res3, err := coord.ExecuteSQL(`SELECT ABS(c2) AS ac2 FROM t_dual50 WHERE (c1 IN (255, 255, NULL)) ORDER BY id;`)
	if err != nil {
		t.Fatalf("select t_dual50: %v", err)
	}
	if len(res3.Rows) != 1 {
		t.Fatalf("DualEngine_50 expected 1 row, got %v", res3.Rows)
	}

	// 4. DualEngine_3: FLOAT index with Decimal literals IN (3.14159, 1.0, NULL)
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_dual3 (id INT PRIMARY KEY, c1 FLOAT, c2 BIGINT NOT NULL);`); err != nil {
		t.Fatalf("create t_dual3: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE INDEX idx_t_dual3_c1 ON t_dual3(c1 ASC) INCLUDE (c2);`); err != nil {
		t.Fatalf("create index t_dual3: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_dual3 VALUES (1, NULL, 10), (2, 1.0, 20), (3, 0.0, 30);`); err != nil {
		t.Fatalf("insert t_dual3: %v", err)
	}
	res4, err := coord.ExecuteSQL(`SELECT id FROM t_dual3 WHERE (c1 IN (3.14159, 1.0, NULL)) ORDER BY id;`)
	if err != nil {
		t.Fatalf("select t_dual3: %v", err)
	}
	if len(res4.Rows) != 1 || res4.Rows[0]["id"] != int64(2) {
		t.Fatalf("DualEngine_3 expected [id=2], got %v", res4.Rows)
	}
}
