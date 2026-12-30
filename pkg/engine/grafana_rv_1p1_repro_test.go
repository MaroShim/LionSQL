package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/planner"
	"lionsql/pkg/storage/memengine"
)

func TestRepro_Grafana_RV_1Plus1_Filter(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sess := "repro_grafana_1p1"
	for _, q := range []string{
		`CREATE TABLE "resource_version" ("group" VARCHAR(190) NOT NULL, "resource" VARCHAR(190) NOT NULL, "resource_version" BIGINT NOT NULL)`,
		`CREATE UNIQUE INDEX "UQE_resource_version_group_resource" ON "resource_version" ("group", "resource")`,
		`INSERT INTO "resource_version" ("group", "resource", "resource_version") VALUES ('folder.grafana.app', 'folders', 12345)`,
	} {
		if _, err := coord.ExecuteSessionSQL(sess, q); err != nil {
			t.Fatalf("stmt %q failed: %v", q, err)
		}
	}

	exp, err := coord.ExecuteSessionSQL(sess, `EXPLAIN SELECT "resource_version", 1 + 1 FROM "resource_version" WHERE 1 = 1 AND "group" = 'folder.grafana.app' AND "resource" = 'folders'`)
	if err != nil {
		t.Fatalf("EXPLAIN failed: %v", err)
	}
	t.Logf("EXPLAIN: %v", exp.Rows)

	sch, _ := eng.GetTable("resource_version")
	lo, hi := planner.ParseIndexCondWithVars(`group = 'folder.grafana.app' AND resource = 'folders'`, sch, nil, "UQE_resource_version_group_resource")
	t.Logf("BOUNDS: lo=%q hi=%q", lo, hi)
	res, err := coord.ExecuteSessionSQL(sess, `SELECT "resource_version", 1 + 1 FROM "resource_version" WHERE 1 = 1 AND "group" = 'folder.grafana.app' AND "resource" = 'folders'`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d (rows=%v)", len(res.Rows), res.Rows)
	}
	t.Logf("OK rows=%v", res.Rows)

	for _, q := range []string{
		`SELECT statement_timestamp()`,
		`SELECT EXTRACT(EPOCH FROM statement_timestamp())`,
		`SELECT EXTRACT(EPOCH FROM statement_timestamp()) FROM "resource_version"`,
		`SELECT (EXTRACT(EPOCH FROM statement_timestamp()) * 1000000) FROM "resource_version"`,
		`SELECT (EXTRACT(EPOCH FROM statement_timestamp()) * 1000000)::BIGINT`,
		`SELECT "resource_version", (EXTRACT(EPOCH FROM statement_timestamp()) * 1000000)::BIGINT FROM "resource_version"`,
		`SELECT "resource_version", (EXTRACT(EPOCH FROM statement_timestamp()) * 1000000)::BIGINT FROM "resource_version" WHERE 1 = 1 AND "group" = 'folder.grafana.app' AND "resource" = 'folders'`,
	} {
		r, err := coord.ExecuteSessionSQL(sess, q)
		t.Logf("Q=%q err=%v rows=%v", q, err, r.Rows)
	}
}
