package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestLogicalDB_SerialSequence_SetvalNextvalCurrval(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "logical_seq_sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE DATABASE app_seq_db"); err != nil {
		t.Fatalf("create database: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "USE app_seq_db"); err != nil {
		t.Fatalf("use database: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE items (id SERIAL PRIMARY KEY, name VARCHAR(50))"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "SELECT setval('items_id_seq', 41)"); err != nil {
		t.Fatalf("setval in logical DB failed: %v", err)
	}
	resNext, err := coord.ExecuteSessionSQL(sessID, "SELECT nextval('items_id_seq') AS v")
	if err != nil {
		t.Fatalf("nextval in logical DB failed: %v", err)
	}
	if len(resNext.Rows) != 1 || resNext.Rows[0]["v"] != int64(42) {
		t.Fatalf("expected nextval=42, got %+v", resNext.Rows)
	}
	resCurr, err := coord.ExecuteSessionSQL(sessID, "SELECT currval('items_id_seq') AS v")
	if err != nil {
		t.Fatalf("currval in logical DB failed: %v", err)
	}
	if len(resCurr.Rows) != 1 || resCurr.Rows[0]["v"] != int64(42) {
		t.Fatalf("expected currval=42, got %+v", resCurr.Rows)
	}
}

func TestLogicalDB_VirtualCatalog_StripsFKParentTablePrefix(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "logical_fk_sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE DATABASE app_fk_db"); err != nil {
		t.Fatalf("create database: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "USE app_fk_db"); err != nil {
		t.Fatalf("use database: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE folder (id VARCHAR(36) PRIMARY KEY)"); err != nil {
		t.Fatalf("create folder: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE workflow_entity (id VARCHAR(36) PRIMARY KEY, parentFolderId VARCHAR(36), CONSTRAINT fk_wf_folder FOREIGN KEY (parentFolderId) REFERENCES folder(id) ON DELETE CASCADE)`); err != nil {
		t.Fatalf("create workflow_entity: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, `
		SELECT
			"con"."conname" AS "constraint_name",
			"con"."relname" AS "table_name",
			"att2"."attname" AS "column_name",
			"cl"."relname" AS "referenced_table_name",
			"att"."attname" AS "referenced_column_name",
			"con"."condeferrable" AS "deferrable",
			"con"."condeferred" AS "deferred"
		FROM (
			SELECT UNNEST("con1"."conkey") AS "parent", UNNEST("con1"."confkey") AS "child",
				"con1"."confrelid", "con1"."conrelid", "con1"."conname", "con1"."contype",
				"ns"."nspname", "cl"."relname", "con1"."condeferrable",
				CASE WHEN "con1"."condeferred" THEN 'INITIALLY DEFERRED' ELSE 'INITIALLY IMMEDIATE' END AS condeferred
			FROM "pg_class" "cl"
			INNER JOIN "pg_namespace" "ns" ON "cl"."relnamespace" = "ns"."oid"
			INNER JOIN "pg_constraint" "con1" ON "con1"."conrelid" = "cl"."oid"
			WHERE "con1"."contype" = 'f' AND ("ns"."nspname" = 'public' AND "cl"."relname" = 'workflow_entity')
		) "con"
		INNER JOIN "pg_attribute" "att" ON "att"."attrelid" = "con"."confrelid" AND "att"."attnum" = "con"."child"
		INNER JOIN "pg_class" "cl" ON "cl"."oid" = "con"."confrelid"
		INNER JOIN "pg_attribute" "att2" ON "att2"."attrelid" = "con"."conrelid" AND "att2"."attnum" = "con"."parent"`)
	if err != nil {
		t.Fatalf("pg_constraint FK query failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 FK row, got %d: %+v", len(res.Rows), res.Rows)
	}
	if got := res.Rows[0]["referenced_table_name"]; got != "folder" {
		t.Fatalf("expected referenced_table_name='folder', got %v", got)
	}
}
