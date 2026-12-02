package wire

import (
	"testing"
)

func TestPGWire_GORM_HasTableAndBoolFilter(t *testing.T) {
	srv, _ := setupPreparedSelectTestServer(t)

	// Item 1: GORM AutoMigrate HasTable query
	if _, err := srv.coordinator.ExecuteSQL(`CREATE TABLE "gorm_users" ("id" bigserial,"name" text,"email" text,"age" bigint,"active" boolean,PRIMARY KEY ("id"))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	res, err := srv.coordinator.ExecuteSQL(`SELECT count(*) FROM information_schema.tables WHERE table_schema = CURRENT_SCHEMA() AND table_name = 'gorm_users' AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatalf("information_schema.tables query failed: %v", err)
	}
	if len(res.Rows) != 1 || fmtCountVal(res.Rows[0]["count"]) != 1 {
		t.Fatalf("Item 1 TDD RED: expected count=1 for gorm_users, got cols=%v rows=%v", res.Columns, res.Rows)
	}

	// Item 2: GORM CreateInBatchesAndPagination bool filter over PGWire extended query (both literal true and $1)
	if _, err := srv.coordinator.ExecuteSQL(`INSERT INTO "gorm_users" ("name","email","age","active") VALUES ('Alice','a@x.com',30,true),('Bob','b@x.com',25,true),('Carol','c@x.com',35,false),('Dave','d@x.com',40,true)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	_, _, rowsLit, stateLit, msgLit := execExtendedQuery(t, srv, "stmt_gorm_bool_lit", `SELECT * FROM "gorm_users" WHERE active = true ORDER BY age ASC LIMIT 2 OFFSET 1`, nil)
	if msgLit != "" || len(rowsLit) != 2 {
		t.Fatalf("Item 2 literal true failed: state=%s msg=%s rows=%v", stateLit, msgLit, rowsLit)
	}
	_, _, rows, state, msg := execExtendedQuery(t, srv, "stmt_gorm_bool", `SELECT * FROM "gorm_users" WHERE active = $1 ORDER BY age ASC LIMIT 2 OFFSET 1`, []string{"true"})
	if msg != "" || len(rows) != 2 {
		t.Fatalf("Item 2 TDD RED: expected 2 rows for active=$1('true') LIMIT 2 OFFSET 1, got state=%s msg=%s rows=%v", state, msg, rows)
	}
}

func fmtCountVal(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	default:
		return -1
	}
}
