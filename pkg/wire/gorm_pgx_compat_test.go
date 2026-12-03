package wire_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPGX_BoolParamFilterWithLimitOffset(t *testing.T) {
	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	connStr := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, connStr)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE t_pgx_bool (id bigserial PRIMARY KEY, name text, age bigint, active boolean)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO t_pgx_bool (name, age, active) VALUES ('Alice', 30, true), ('Bob', 25, true), ('Carol', 35, false), ('Dave', 40, true)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	var litRows []string
	r0, err := conn.Query(ctx, `SELECT name FROM t_pgx_bool WHERE active = true`)
	if err != nil { t.Fatalf("Query0 failed: %v", err) }
	for r0.Next() { var n string; _ = r0.Scan(&n); litRows = append(litRows, n) }
	r0.Close()
	t.Logf("Literal true: %v", litRows)
	var allTrue []string
	r1, err := conn.Query(ctx, `SELECT name FROM t_pgx_bool WHERE active = $1`, true)
	if err != nil {
		t.Fatalf("Query1 failed: %v", err)
	}
	for r1.Next() {
		var n string
		_ = r1.Scan(&n)
		allTrue = append(allTrue, n)
	}
	r1.Close()
	t.Logf("Without ORDER/LIMIT: %v (err=%v)", allTrue, r1.Err())

	rows, err := conn.Query(ctx, `SELECT name FROM t_pgx_bool WHERE active = $1 ORDER BY age ASC LIMIT 2 OFFSET 1`, true)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("Scan failed: %v", err)
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	if len(names) != 2 || names[0] != "Alice" || names[1] != "Dave" {
		t.Fatalf("TDD RED: expected [Alice Dave], got %v", names)
	}
}

func TestPGX_GiteaQuotedIndexColumnFilter(t *testing.T) {
	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	connStr := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, connStr)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE issue (id bigserial PRIMARY KEY, repo_id bigint, "index" bigint, name text)`); err != nil {
		t.Fatalf("CREATE TABLE issue failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO issue (repo_id, "index", name) VALUES (1, 1, 'E2E Issue 1')`); err != nil {
		t.Fatalf("INSERT issue failed: %v", err)
	}

	var id, repoID, idx int64
	var name string
	err = conn.QueryRow(ctx, `SELECT "id", "repo_id", "index", "name" FROM "issue" WHERE "repo_id"=$1 AND "index"=$2 LIMIT 1`, int64(1), int64(1)).Scan(&id, &repoID, &idx, &name)
	if err != nil {
		t.Fatalf("Gitea GetIssueByIndex failed: %v", err)
	}
	if id != 1 || repoID != 1 || idx != 1 || name != "E2E Issue 1" {
		t.Fatalf("unexpected row: id=%d repoID=%d idx=%d name=%q", id, repoID, idx, name)
	}

	// Also verify quoted reserved keyword in UPDATE, ORDER BY, and RETURNING
	var retIdx int64
	if err := conn.QueryRow(ctx, `INSERT INTO issue (repo_id, "index", name) VALUES (1, 2, 'E2E Issue 2') RETURNING "index"`).Scan(&retIdx); err != nil {
		t.Fatalf("INSERT RETURNING quoted index failed: %v", err)
	}
	if retIdx != 2 {
		t.Fatalf("expected RETURNING index=2, got %d", retIdx)
	}

	var secondName string
	if err := conn.QueryRow(ctx, `SELECT "name" FROM "issue" WHERE "repo_id"=$1 ORDER BY "index" DESC LIMIT 1`, int64(1)).Scan(&secondName); err != nil {
		t.Fatalf("SELECT ORDER BY quoted index failed: %v", err)
	}
	if secondName != "E2E Issue 2" {
		t.Fatalf("expected 'E2E Issue 2', got %q", secondName)
	}
}

func TestPGX_VikunjaFilterViewJSONKeyExistsAny(t *testing.T) {
	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	connStr := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, connStr)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS "public"."saved_filters" ("id" bigserial PRIMARY KEY, "filters" text, "title" text)`); err != nil {
		t.Fatalf("CREATE TABLE saved_filters failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO "public"."saved_filters" ("filters", "title") VALUES ('{"due_date":"2026-12-03"}', 'Due Filter'), ('{"priority":1}', 'Priority Filter')`); err != nil {
		t.Fatalf("INSERT saved_filters failed: %v", err)
	}

	rows, err := conn.Query(ctx, `SELECT "id", "filters", "title" FROM "public"."saved_filters" WHERE (filters::jsonb ?| array['due_date', 'start_date', 'end_date'])`)
	if err != nil {
		t.Fatalf("Vikunja Cron saved_filters query failed: %v", err)
	}
	defer rows.Close()

	var titles []string
	for rows.Next() {
		var id int64
		var filters, title string
		if err := rows.Scan(&id, &filters, &title); err != nil {
			t.Fatalf("Scan failed: %v", err)
		}
		titles = append(titles, title)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	if len(titles) != 1 || titles[0] != "Due Filter" {
		t.Fatalf("expected [Due Filter], got %v", titles)
	}
}

func TestPGX_InfoSchemaMasterCatalogTablesAndColumns(t *testing.T) {
	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	connStr := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, connStr)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `USE master`); err != nil {
		t.Fatalf("USE master failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `CREATE TABLE gorm_users (id bigserial PRIMARY KEY, email varchar(255))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	var tblCnt, colCnt int64
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_NAME = 'gorm_users' AND TABLE_CATALOG = 'master' AND TABLE_SCHEMA like '%' AND TABLE_TYPE = 'BASE TABLE'`).Scan(&tblCnt); err != nil {
		t.Fatalf("INFORMATION_SCHEMA.TABLES query failed: %v", err)
	}
	if tblCnt != 1 {
		t.Fatalf("expected count=1 for INFORMATION_SCHEMA.TABLES master, got %d", tblCnt)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_CATALOG = 'master' AND TABLE_NAME = 'gorm_users' AND COLUMN_NAME = 'email'`).Scan(&colCnt); err != nil {
		t.Fatalf("INFORMATION_SCHEMA.COLUMNS query failed: %v", err)
	}
	if colCnt != 1 {
		t.Fatalf("expected count=1 for INFORMATION_SCHEMA.COLUMNS master.email, got %d", colCnt)
	}
}

func TestPGX_TypesBatchAndPreparedSum(t *testing.T) {
	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	connStr := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, connStr)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `CREATE TABLE pgx_types_reg (id bigserial PRIMARY KEY, i2 smallint, i4 int, i8 bigint, b boolean, txt text)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	var id int64
	if err := conn.QueryRow(ctx, `INSERT INTO pgx_types_reg (i2, i4, i8, b, txt) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		int16(123), int32(456789), int64(9000000000), true, "hello 'pgx'").Scan(&id); err != nil {
		t.Fatalf("INSERT RETURNING id failed: %v", err)
	}

	var i2 int16
	var i4 int32
	var i8 int64
	var b bool
	var txt string
	if err := conn.QueryRow(ctx, `SELECT i2, i4, i8, b, txt FROM pgx_types_reg WHERE id = $1 AND b = $2`, id, true).Scan(&i2, &i4, &i8, &b, &txt); err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if i2 != 123 || i4 != 456789 || i8 != 9000000000 || !b || txt != "hello 'pgx'" {
		t.Fatalf("unexpected roundtrip: i2=%d i4=%d i8=%d b=%v txt=%q", i2, i4, i8, b, txt)
	}

	batch := &pgx.Batch{}
	batch.Queue(`INSERT INTO pgx_types_reg (i4, b, txt) VALUES ($1, $2, $3)`, int32(10), true, "b1")
	batch.Queue(`SELECT count(*) FROM pgx_types_reg WHERE b = $1`, true)
	br := conn.SendBatch(ctx, batch)
	if _, err := br.Exec(); err != nil {
		t.Fatalf("batch[0] failed: %v", err)
	}
	var cnt int64
	if err := br.QueryRow().Scan(&cnt); err != nil {
		t.Fatalf("batch[1] failed: %v", err)
	}
	_ = br.Close()
	if cnt != 2 {
		t.Fatalf("expected cnt=2, got %d", cnt)
	}

	sd, err := conn.Prepare(ctx, "prep_sum_reg", `SELECT SUM(i4) FROM pgx_types_reg WHERE b = $1`)
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	var sumVal int64
	if err := conn.QueryRow(ctx, sd.Name, true).Scan(&sumVal); err != nil {
		t.Fatalf("Execute prepared SUM failed: %v", err)
	}
	if sumVal != 456799 {
		t.Fatalf("expected sumVal=456799, got %d", sumVal)
	}
	if err := conn.Deallocate(ctx, sd.Name); err != nil {
		t.Fatalf("Deallocate failed: %v", err)
	}
}

func TestPGX_CurrentCatalogAndUpdateFromNoData(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srv, port := startTestPostgresServer(t)
	defer srv.Close()

	dsn := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", port)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect failed: %v", err)
	}
	defer conn.Close(ctx)

	var curCat, curDB string
	if err := conn.QueryRow(ctx, `SELECT current_catalog`).Scan(&curCat); err != nil {
		t.Fatalf("SELECT current_catalog failed: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT current_database()`).Scan(&curDB); err != nil {
		t.Fatalf("SELECT current_database() failed: %v", err)
	}
	if curCat != "master" || curDB != "master" {
		t.Fatalf("expected current_catalog=master current_database=master, got %q / %q", curCat, curDB)
	}

	if _, err := conn.Exec(ctx, `CREATE TABLE u_tgt (id INT PRIMARY KEY, val TEXT, uid INT)`); err != nil {
		t.Fatalf("CREATE u_tgt failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `CREATE TABLE u_src (id INT PRIMARY KEY, val TEXT)`); err != nil {
		t.Fatalf("CREATE u_src failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO u_src (id, val) VALUES (1, 'updated')`); err != nil {
		t.Fatalf("INSERT u_src failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO u_tgt (id, val, uid) VALUES (10, 'old', 1)`); err != nil {
		t.Fatalf("INSERT u_tgt failed: %v", err)
	}
	if _, err := conn.Exec(ctx, `UPDATE u_tgt c SET val = u.val FROM u_src u WHERE c.uid = u.id`); err != nil {
		t.Fatalf("UPDATE ... FROM failed: %v", err)
	}
	var got string
	if err := conn.QueryRow(ctx, `SELECT val FROM u_tgt WHERE id = 10`).Scan(&got); err != nil {
		t.Fatalf("SELECT u_tgt failed: %v", err)
	}
	if got != "updated" {
		t.Fatalf("expected updated, got %q", got)
	}
}
