//go:build wiredtiger

package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

func TestWT_InTx_DML_AlterAddColumn_DML(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "tx_alter_wt"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE tx_alter_user (id INT PRIMARY KEY, name VARCHAR(50))"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_alter_user (id, name) VALUES (1, 'alice')"); err != nil {
		t.Fatalf("seed row: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "UPDATE tx_alter_user SET name = 'bob' WHERE id = 1"); err != nil {
		t.Fatalf("first update: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ALTER TABLE tx_alter_user ADD COLUMN role VARCHAR(20)"); err != nil {
		t.Fatalf("alter add column: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "UPDATE tx_alter_user SET role = 'admin' WHERE id = 1"); err != nil {
		t.Fatalf("second update after alter failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT"); err != nil {
		t.Fatalf("commit: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, "SELECT id, name, role FROM tx_alter_user WHERE id = 1")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["name"] != "bob" || res.Rows[0]["role"] != "admin" {
		t.Fatalf("unexpected row after in-tx alter+dml: %+v", res.Rows)
	}
}

func TestWT_InTx_DML_CreateIndex_And_AlterColumn_DML(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "tx_idx_alter_wt"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE tx_mig (id INT PRIMARY KEY, name VARCHAR(50))"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_mig (id, name) VALUES (1, 'm1')"); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE INDEX idx_tx_mig_name ON tx_mig (name)"); err != nil {
		t.Fatalf("create index: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_mig (id, name) VALUES (2, 'm2')"); err != nil {
		t.Fatalf("insert after create index failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ALTER TABLE tx_mig ALTER COLUMN name VARCHAR(100)"); err != nil {
		t.Fatalf("alter column: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_mig (id, name) VALUES (3, 'm3')"); err != nil {
		t.Fatalf("insert after alter column failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT"); err != nil {
		t.Fatalf("commit: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, "SELECT COUNT(*) AS cnt FROM tx_mig")
	if err != nil {
		t.Fatalf("select count: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["cnt"] != int64(3) {
		t.Fatalf("expected 3 rows, got %+v", res.Rows)
	}
}

func TestWT_InTx_DML_DropOtherTableCascade_DML(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "tx_cascade_wt"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE tx_keep (id INT PRIMARY KEY, v VARCHAR(20))"); err != nil {
		t.Fatalf("create tx_keep: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE tx_drop_target (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("create tx_drop_target: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_keep (id, v) VALUES (1, 'a')"); err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP TABLE IF EXISTS tx_drop_target CASCADE"); err != nil {
		t.Fatalf("drop table cascade: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_keep (id, v) VALUES (2, 'b')"); err != nil {
		t.Fatalf("insert 2 after drop cascade failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT"); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func TestWT_InTx_DML_DropAndRecreateTable_DML(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "tx_drop_recreate_wt"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE tx_role (id INT PRIMARY KEY, name VARCHAR(20))"); err != nil {
		t.Fatalf("create tx_role: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ALTER TABLE tx_role ADD COLUMN extra VARCHAR(20)"); err != nil {
		t.Fatalf("alter tx_role: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_role (id, name) VALUES (1, 'old')"); err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP TABLE tx_role"); err != nil {
		t.Fatalf("drop tx_role: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE tx_role (id INT PRIMARY KEY, slug VARCHAR(20))"); err != nil {
		t.Fatalf("recreate tx_role: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_role (id, slug) VALUES (2, 'new')"); err != nil {
		t.Fatalf("insert 2 after drop+recreate failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT"); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func TestWT_InTx_ShadowCatalog_CreateTableAndIndex_PGTypeORMIndexes(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "sess-shadow-idx"

	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE DATABASE shadow_idx_db"); err != nil {
		t.Fatalf("create database: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "USE shadow_idx_db"); err != nil {
		t.Fatalf("use database: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE agent_background_job (id VARCHAR(36) PRIMARY KEY, status VARCHAR(16), "parentThreadId" VARCHAR(128), "settledAt" TIMESTAMP, "notifiedAt" TIMESTAMP)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE INDEX "IDX_agent_background_job_parentThreadId" ON "agent_background_job" ("parentThreadId") WHERE "settledAt" IS NOT NULL AND "notifiedAt" IS NULL`); err != nil {
		t.Fatalf("create index: %v", err)
	}

	indicesSQL := `SELECT "ns"."nspname" AS "table_schema", "t"."relname" AS "table_name", "i"."relname" AS "constraint_name", "a"."attname" AS "column_name", ` +
		`CASE "ix"."indisunique" WHEN 't' THEN 'TRUE' ELSE 'FALSE' END AS "is_unique", pg_get_expr("ix"."indpred", "ix"."indrelid") AS "condition", ` +
		`"types"."typname" AS "type_name", "am"."amname" AS "index_type" ` +
		`FROM "pg_class" "t" ` +
		`INNER JOIN "pg_index" "ix" ON "ix"."indrelid" = "t"."oid" ` +
		`INNER JOIN "pg_attribute" "a" ON "a"."attrelid" = "t"."oid" AND "a"."attnum" = ANY ("ix"."indkey") ` +
		`INNER JOIN "pg_namespace" "ns" ON "ns"."oid" = "t"."relnamespace" ` +
		`INNER JOIN "pg_class" "i" ON "i"."oid" = "ix"."indexrelid" ` +
		`INNER JOIN "pg_type" "types" ON "types"."oid" = "a"."atttypid" ` +
		`INNER JOIN "pg_am" "am" ON "i"."relam" = "am"."oid" ` +
		`LEFT JOIN "pg_constraint" "cnst" ON "cnst"."conname" = "i"."relname" ` +
		`WHERE "t"."relkind" IN ('r', 'p') AND "cnst"."contype" IS NULL AND ("ns"."nspname" = 'public' AND "t"."relname" = 'agent_background_job')`

	res, err := coord.ExecuteSessionSQL(sessID, indicesSQL)
	if err != nil {
		t.Fatalf("PG_TypeORMIndexes query failed: %v", err)
	}
	found := false
	for _, row := range res.Rows {
		if row["constraint_name"] == "IDX_agent_background_job_parentThreadId" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected IDX_agent_background_job_parentThreadId in PG_TypeORMIndexes, got rows=%v", res.Rows)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, `DROP INDEX "IDX_agent_background_job_parentThreadId"`); err != nil {
		t.Fatalf("drop index: %v", err)
	}
	res2, err := coord.ExecuteSessionSQL(sessID, indicesSQL)
	if err != nil {
		t.Fatalf("PG_TypeORMIndexes after drop failed: %v", err)
	}
	for _, row := range res2.Rows {
		if row["constraint_name"] == "IDX_agent_background_job_parentThreadId" {
			t.Fatalf("expected IDX_agent_background_job_parentThreadId to be removed after DROP INDEX, got rows=%v", res2.Rows)
		}
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT"); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func TestWT_InTx_CreateAndDropTrigger_Rollback(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "sess-trg-rollback"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE trg_t (id INT PRIMARY KEY, v INT)"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	// 1. CREATE TRIGGER inside BEGIN ... ROLLBACK must remove the trigger on rollback.
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("begin 1: %v", err)
	}
	createTrgSQL := "CREATE TRIGGER trg_after_ins AFTER INSERT ON trg_t FOR EACH ROW BEGIN SELECT 1; END"
	if _, err := coord.ExecuteSessionSQL(sessID, createTrgSQL); err != nil {
		t.Fatalf("create trigger in tx: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK"); err != nil {
		t.Fatalf("rollback 1: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, createTrgSQL); err != nil {
		t.Fatalf("re-create trigger after rollback failed: %v", err)
	}

	// 2. DROP TRIGGER inside BEGIN ... ROLLBACK must restore the trigger on rollback.
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("begin 2: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP TRIGGER trg_after_ins"); err != nil {
		t.Fatalf("drop trigger in tx: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK"); err != nil {
		t.Fatalf("rollback 2: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP TRIGGER trg_after_ins"); err != nil {
		t.Fatalf("expected trigger to be restored after DROP TRIGGER rollback: %v", err)
	}
}

func TestLogicalDB_DropDatabase_CascadesFKsAndTriggers(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "sess-drop-db-fk"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE DATABASE drop_fk_db"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "USE drop_fk_db"); err != nil {
		t.Fatalf("use db: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE parent_t (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("create parent_t: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE child_t (id INT PRIMARY KEY, pid INT REFERENCES parent_t(id))"); err != nil {
		t.Fatalf("create child_t: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TRIGGER trg_child AFTER INSERT ON child_t FOR EACH ROW BEGIN SELECT 1; END"); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "USE postgres"); err != nil {
		t.Fatalf("use postgres: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP DATABASE drop_fk_db"); err != nil {
		t.Fatalf("drop db: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE DATABASE drop_fk_db"); err != nil {
		t.Fatalf("recreate db: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "USE drop_fk_db"); err != nil {
		t.Fatalf("use recreated db: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, "SELECT table_name FROM information_schema.tables")
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	if len(res.Rows) != 0 {
		t.Fatalf("expected 0 leftover tables after DROP DATABASE, got %v", res.Rows)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE parent_t (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("recreate parent_t: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TRIGGER trg_child AFTER INSERT ON parent_t FOR EACH ROW BEGIN SELECT 1; END"); err != nil {
		t.Fatalf("recreate trigger after DROP DATABASE failed: %v", err)
	}
}
