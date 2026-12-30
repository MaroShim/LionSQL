package wire

import (
	"database/sql"
	"fmt"
	"testing"

	_ "github.com/lib/pq"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

func TestPGWire_Grafana_RV_InsertThenSelect_InTx(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	defer eng.Close()
	cat := catalog.New(eng)

	srv := NewServer("127.0.0.1:0", cat, eng)
	srv.SetDevMode(true)
	if err := srv.Start(); err != nil {
		t.Fatalf("start pgwire: %v", err)
	}
	defer srv.Close()

	dsn := fmt.Sprintf("postgres://admin:@%s/postgres?sslmode=disable", srv.Addr().String())
	adminDB, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("sql.Open admin: %v", err)
	}
	if _, err := adminDB.Exec(`CREATE DATABASE grafana`); err != nil {
		t.Fatalf("CREATE DATABASE grafana: %v", err)
	}
	_ = adminDB.Close()

	grafanaDSN := fmt.Sprintf("postgres://admin:@%s/grafana?sslmode=disable", srv.Addr().String())
	db, err := sql.Open("postgres", grafanaDSN)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	_, err = db.Exec(`CREATE TABLE "resource_version" (
		"group" VARCHAR(190) NOT NULL,
		"resource" VARCHAR(190) NOT NULL,
		"resource_version" BIGINT NOT NULL
	)`)
	if err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX "UQE_resource_version_group_resource" ON "resource_version" ("group", "resource")`); err != nil {
		t.Fatalf("CREATE UNIQUE INDEX: %v", err)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 1. Lock missing row
	var rv, epoch sql.NullInt64
	err = tx.QueryRow(`SELECT "resource_version", (EXTRACT(EPOCH FROM statement_timestamp()) * 1000000)::BIGINT FROM "resource_version" WHERE 1 = 1 AND "group" = $1 AND "resource" = $2 FOR UPDATE`, "folder.grafana.app", "folders").Scan(&rv, &epoch)
	if err != sql.ErrNoRows {
		t.Fatalf("expected ErrNoRows on initial FOR UPDATE, got rv=%v epoch=%v err=%v", rv, epoch, err)
	}

	// 2. Insert row with parameterized $1, $2
	res, err := tx.Exec(`INSERT INTO "resource_version" ("group", "resource", "resource_version") VALUES ($1, $2, (EXTRACT(EPOCH FROM statement_timestamp()) * 1000000)::BIGINT)`, "folder.grafana.app", "folders")
	if err != nil {
		t.Fatalf("INSERT: %v", err)
	}
	ra, _ := res.RowsAffected()
	t.Logf("INSERT rowsAffected=%d", ra)

	// 3. Re-read inside the SAME transaction
	var g, r string
	var rvAll sql.NullInt64
	if err2 := tx.QueryRow(`SELECT "group", "resource", "resource_version" FROM "resource_version"`).Scan(&g, &r, &rvAll); err2 != nil {
		t.Logf("FULL SCAN after INSERT failed: %v", err2)
	} else {
		t.Logf("FULL SCAN after INSERT OK: group=%q resource=%q rv=%v", g, r, rvAll)
	}
	var rvLit sql.NullInt64
	if err3 := tx.QueryRow(`SELECT "resource_version" FROM "resource_version" WHERE "group" = 'folder.grafana.app' AND "resource" = 'folders'`).Scan(&rvLit); err3 != nil {
		t.Logf("LITERAL WHERE failed: %v", err3)
	} else {
		t.Logf("LITERAL WHERE OK: rv=%v", rvLit)
	}
	if err4 := tx.QueryRow(`SELECT "resource_version" FROM "resource_version" WHERE "group" = $1 AND "resource" = $2`, "folder.grafana.app", "folders").Scan(&rvLit); err4 != nil {
		t.Logf("PARAM WHERE (no 1=1) failed: %v", err4)
	} else {
		t.Logf("PARAM WHERE (no 1=1) OK: rv=%v", rvLit)
	}
	if err5 := tx.QueryRow(`SELECT "resource_version" FROM "resource_version" WHERE 1 = 1 AND "group" = $1 AND "resource" = $2`, "folder.grafana.app", "folders").Scan(&rvLit); err5 != nil {
		t.Logf("PARAM WHERE (with 1=1, no epoch) failed: %v", err5)
	} else {
		t.Logf("PARAM WHERE (with 1=1, no epoch) OK: rv=%v", rvLit)
	}
	if err6 := tx.QueryRow(`SELECT "resource_version", (EXTRACT(EPOCH FROM statement_timestamp()) * 1000000)::BIGINT FROM "resource_version"`).Scan(&rv, &epoch); err6 != nil {
		t.Logf("FULL SCAN WITH EPOCH failed: %v", err6)
	} else {
		t.Logf("FULL SCAN WITH EPOCH OK: rv=%v epoch=%v", rv, epoch)
	}
	if err7 := tx.QueryRow(`SELECT "resource_version", 1 + 1 FROM "resource_version" WHERE 1 = 1 AND "group" = $1 AND "resource" = $2`, "folder.grafana.app", "folders").Scan(&rv, &epoch); err7 != nil {
		t.Logf("PARAM WHERE WITH 1+1 failed: %v", err7)
	} else {
		t.Logf("PARAM WHERE WITH 1+1 OK: rv=%v epoch=%v", rv, epoch)
	}
	err = tx.QueryRow(`SELECT "resource_version", (EXTRACT(EPOCH FROM statement_timestamp()) * 1000000)::BIGINT FROM "resource_version" WHERE 1 = 1 AND "group" = $1 AND "resource" = $2`, "folder.grafana.app", "folders").Scan(&rv, &epoch)
	if err != nil {
		t.Fatalf("SELECT after INSERT failed: %v", err)
	}
	if !rv.Valid || rv.Int64 <= 0 || !epoch.Valid || epoch.Int64 <= 0 {
		t.Fatalf("expected valid positive rv and epoch, got rv=%v epoch=%v", rv, epoch)
	}
	t.Logf("SELECT after INSERT OK: rv=%v epoch=%v", rv, epoch)
}
