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
