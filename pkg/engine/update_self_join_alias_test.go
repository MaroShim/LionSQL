package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestUpdate_SelfJoinWithTargetAlias(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE comments (id INT PRIMARY KEY, "parentCommentId" INT, "resolvedAt" VARCHAR(50), "resolvedById" INT)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO comments VALUES (1, NULL, '2026-01-01', 10), (2, 1, NULL, NULL)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	sql := `UPDATE comments AS reply
      SET "resolvedAt" = parent."resolvedAt",
          "resolvedById" = parent."resolvedById"
      FROM comments AS parent
      WHERE reply."parentCommentId" = parent.id
        AND parent."resolvedAt" IS NOT NULL
        AND reply."resolvedAt" IS NULL;`
	if _, err := coord.ExecuteSQL(sql); err != nil {
		t.Fatalf("UPDATE self-join with alias failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT "resolvedAt", "resolvedById" FROM comments WHERE id = 2`)
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("SELECT failed: err=%v rows=%v", err, res)
	}
	if res.Rows[0]["resolvedAt"] != "2026-01-01" || res.Rows[0]["resolvedById"] != int64(10) {
		t.Fatalf("unexpected updated row: %+v", res.Rows[0])
	}
}
