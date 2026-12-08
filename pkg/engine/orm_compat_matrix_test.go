package engine

import (
	"encoding/json"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

// TestORMMatrix_IntrospectionQueries verifies Axis 1 (Schema Introspection)
// across common ORM metadata queries (TypeORM, Prisma, Sequelize, Kysely, Django).
func TestORMMatrix_IntrospectionQueries(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()
	coord.SetSessionDialect("orm_introspect", DialectPostgres)

	ddl := []string{
		`CREATE TABLE "orm_parent" ("id" varchar(36) PRIMARY KEY, "code" varchar(32) UNIQUE)`,
		`CREATE TABLE "orm_child" ("id" varchar(36) PRIMARY KEY, "parent_id" varchar(36) REFERENCES "orm_parent"("id"), "amount" int CHECK ("amount" >= 0))`,
		`CREATE INDEX "idx_orm_child_parent" ON "orm_child" ("parent_id")`,
	}
	for _, sql := range ddl {
		if _, err := coord.ExecuteSessionSQL("orm_introspect", sql); err != nil {
			t.Fatalf("DDL setup failed (%s): %v", sql, err)
		}
	}

	t.Run("information_schema_columns_filtered", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_introspect",
			`SELECT "table_catalog", "table_schema", "table_name", "column_name", "ordinal_position", "udt_schema", "udt_name" FROM "information_schema"."columns" WHERE "table_schema" = 'public' AND "table_name" = 'orm_child' ORDER BY "ordinal_position" ASC`)
		if err != nil {
			t.Fatalf("information_schema.columns failed: %v", err)
		}
		if len(res.Rows) != 3 {
			t.Fatalf("expected 3 columns for orm_child, got %d: %+v", len(res.Rows), res.Rows)
		}
	})

	t.Run("pg_constraint_filtered_by_table_alias", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_introspect",
			`SELECT "ns"."nspname" AS "table_schema", "t"."relname" AS "table_name", "cnst"."conname" AS "constraint_name", "cnst"."contype" FROM "pg_constraint" "cnst" INNER JOIN "pg_class" "t" ON "t"."oid" = "cnst"."conrelid" INNER JOIN "pg_namespace" "ns" ON "ns"."oid" = "cnst"."connamespace" WHERE "ns"."nspname" = 'public' AND "t"."relname" = 'orm_child'`)
		if err != nil {
			t.Fatalf("pg_constraint query failed: %v", err)
		}
		if len(res.Rows) == 0 {
			t.Fatalf("expected constraints for orm_child, got 0 rows")
		}
		for _, r := range res.Rows {
			if r["table_name"] != "orm_child" {
				t.Fatalf("expected filtered table_name='orm_child', got %+v", r)
			}
		}
	})

	t.Run("pg_index_filtered_by_table_alias", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_introspect",
			`SELECT "ns"."nspname" AS "table_schema", "t"."relname" AS "table_name", "i"."relname" AS "index_name" FROM "pg_index" "idx" INNER JOIN "pg_class" "t" ON "t"."oid" = "idx"."indrelid" INNER JOIN "pg_class" "i" ON "i"."oid" = "idx"."indexrelid" INNER JOIN "pg_namespace" "ns" ON "ns"."oid" = "t"."relnamespace" WHERE "ns"."nspname" = 'public' AND "t"."relname" = 'orm_child'`)
		if err != nil {
			t.Fatalf("pg_index query failed: %v", err)
		}
		if len(res.Rows) == 0 {
			t.Fatalf("expected indexes for orm_child, got 0 rows")
		}
		for _, r := range res.Rows {
			if r["table_name"] != "orm_child" {
				t.Fatalf("expected filtered table_name='orm_child', got %+v", r)
			}
		}
	})
}

// TestORMMatrix_InTxMixedDDLandDML verifies Axis 2 (In-Transaction DDL + DML).
func TestORMMatrix_InTxMixedDDLandDML(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()
	coord.SetSessionDialect("orm_tx", DialectPostgres)

	if _, err := coord.ExecuteSessionSQL("orm_tx", `BEGIN`); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_tx", `CREATE TABLE "items" ("id" int PRIMARY KEY, "name" varchar(32))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_tx", `INSERT INTO "items" ("id", "name") VALUES (1, 'alpha')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_tx", `ALTER TABLE "items" ADD COLUMN "status" varchar(16) DEFAULT 'pending'`); err != nil {
		t.Fatalf("ADD COLUMN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_tx", `UPDATE "items" SET "status" = 'active' WHERE "id" = 1`); err != nil {
		t.Fatalf("UPDATE after ADD COLUMN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_tx", `DROP TABLE "items"`); err != nil {
		t.Fatalf("DROP TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_tx", `CREATE TABLE "items_new" ("id" int PRIMARY KEY, "title" varchar(64))`); err != nil {
		t.Fatalf("CREATE TABLE items_new failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_tx", `ALTER TABLE "items_new" RENAME TO "items"`); err != nil {
		t.Fatalf("RENAME TO items failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_tx", `INSERT INTO "items" ("id", "title") VALUES (2, 'beta')`); err != nil {
		t.Fatalf("INSERT into recreated table failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_tx", `COMMIT`); err != nil {
		t.Fatalf("COMMIT failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL("orm_tx", `SELECT "id", "title" FROM "items"`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["title"] != "beta" {
		t.Fatalf("expected 1 row (id=2, title='beta'), got %+v", res.Rows)
	}
}

// TestORMMatrix_ExtendedDMLAndJSON verifies Axis 3 (ON CONFLICT, AS alias, RETURNING, nested JSON).
func TestORMMatrix_ExtendedDMLAndJSON(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()
	coord.SetSessionDialect("orm_dml", DialectPostgres)

	if _, err := coord.ExecuteSessionSQL("orm_dml", `CREATE TABLE "kv_store" ("id" varchar(36) PRIMARY KEY, "meta" json, "val" int)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL("orm_dml",
		`INSERT INTO "public"."kv_store" AS "KvStore"("id", "meta", "val") VALUES ('k1', '{"enabled":true}', 10) ON CONFLICT DO NOTHING RETURNING "id", "val"`)
	if err != nil {
		t.Fatalf("INSERT ... AS alias ON CONFLICT DO NOTHING RETURNING failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["id"] != "k1" {
		t.Fatalf("expected 1 returned row, got %+v", res.Rows)
	}

	// Duplicate should do nothing
	dupRes, err := coord.ExecuteSessionSQL("orm_dml",
		`INSERT INTO "public"."kv_store" AS "KvStore"("id", "meta", "val") VALUES ('k1', '{"enabled":false}', 20) ON CONFLICT DO NOTHING RETURNING "id"`)
	if err != nil {
		t.Fatalf("duplicate INSERT ON CONFLICT DO NOTHING failed: %v", err)
	}
	if len(dupRes.Rows) != 0 {
		t.Fatalf("expected 0 rows on conflict do nothing, got %+v", dupRes.Rows)
	}

	// Nested JSON builders
	jRes, err := coord.ExecuteSessionSQL("orm_dml",
		`SELECT COALESCE(json_agg(json_build_object('id', "id", 'nested', json_build_object('val', "val"))), '[]'::json) AS "items" FROM "kv_store"`)
	if err != nil {
		t.Fatalf("nested json_agg(json_build_object(...)) failed: %v", err)
	}
	raw, _ := jRes.Rows[0]["items"].(string)
	var arr []map[string]any
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		t.Fatalf("invalid JSON array %q: %v", raw, err)
	}
	if len(arr) != 1 {
		t.Fatalf("expected 1 item, got %+v", arr)
	}
	nested, ok := arr[0]["nested"].(map[string]any)
	if !ok || nested["val"] == nil {
		t.Fatalf("expected nested object, got %T (%v) in %s", arr[0]["nested"], arr[0]["nested"], raw)
	}
}

// TestORMMatrix_PgFunctionsAndIntervals verifies Axis 4 (PG scalar/interval functions used by ORMs).
func TestORMMatrix_PgFunctionsAndIntervals(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()
	coord.SetSessionDialect("orm_fn", DialectPostgres)

	t.Run("to_regproc_returns_null_for_unknown", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_fn", `SELECT to_regproc('aurora_version') IS NOT NULL AS "aurora"`)
		if err != nil {
			t.Fatalf("to_regproc failed: %v", err)
		}
		if len(res.Rows) != 1 || res.Rows[0]["aurora"] != false {
			t.Fatalf("expected aurora=false, got %+v", res.Rows)
		}
	})

	t.Run("timestamp_plus_cast_interval", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_fn", `SELECT CURRENT_TIMESTAMP(3) + (18000 || ' milliseconds')::interval AS "future_ts"`)
		if err != nil {
			t.Fatalf("CURRENT_TIMESTAMP(3) + interval failed: %v", err)
		}
		if len(res.Rows) != 1 || res.Rows[0]["future_ts"] == nil {
			t.Fatalf("expected non-nil future_ts, got %+v", res.Rows)
		}
	})

	t.Run("make_interval_named_arg", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_fn", `SELECT CURRENT_TIMESTAMP(3) + make_interval(secs => 120) AS "next_ts"`)
		if err != nil {
			t.Fatalf("make_interval(secs => 120) failed: %v", err)
		}
		if len(res.Rows) != 1 || res.Rows[0]["next_ts"] == nil {
			t.Fatalf("expected non-nil next_ts, got %+v", res.Rows)
		}
	})
}

// TestORMMatrix_Phase3_ParserGaps verifies Phase 3 (unquoted keyword aliases, UPDATE AS alias, composite expr indexes).
func TestORMMatrix_Phase3_ParserGaps(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()
	coord.SetSessionDialect("orm_p3", DialectPostgres)

	if _, err := coord.ExecuteSessionSQL("orm_p3", `CREATE TABLE "p3_tbl" ("id" int PRIMARY KEY, "a" varchar(32), "b" varchar(32), "val" int)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p3", `CREATE INDEX "idx_p3_comp" ON "p3_tbl" ("a", COALESCE("b", ''), "val" DESC)`); err != nil {
		t.Fatalf("CREATE INDEX with COALESCE + DESC failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p3", `INSERT INTO "p3_tbl" VALUES (1, 'x', NULL, 10)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL("orm_p3", `SELECT COUNT(*) AS count, MAX("val") AS status, MIN("a") AS type FROM "p3_tbl"`)
	if err != nil {
		t.Fatalf("unquoted keyword aliases failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["count"] == nil || res.Rows[0]["status"] == nil || res.Rows[0]["type"] == nil {
		t.Fatalf("expected lowercase keyword aliases count/status/type, got %+v", res.Rows)
	}

	updRes, err := coord.ExecuteSessionSQL("orm_p3", `UPDATE "public"."p3_tbl" AS "P3" SET "val" = 20 WHERE "P3"."id" = 1 RETURNING "id", "val"`)
	if err != nil {
		t.Fatalf("UPDATE ... AS alias failed: %v", err)
	}
	if len(updRes.Rows) != 1 || updRes.Rows[0]["val"] != int64(20) {
		t.Fatalf("expected updated val=20, got %+v", updRes.Rows)
	}
}

// TestORMMatrix_Phase4_TxDDLBoundary verifies Phase 4 (in-tx ADD/ALTER/DROP COLUMN + local row remap + ROLLBACK/COMMIT).
func TestORMMatrix_Phase4_TxDDLBoundary(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()
	coord.SetSessionDialect("orm_p4", DialectPostgres)

	if _, err := coord.ExecuteSessionSQL("orm_p4", `CREATE TABLE "p4_tbl" ("id" int PRIMARY KEY, "code" varchar(16), "drop_me" varchar(16))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `INSERT INTO "p4_tbl" VALUES (1, '100', 'tmp')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// Tx 1: ADD COLUMN -> ALTER COLUMN TYPE -> UPDATE -> DROP COLUMN -> COMMIT
	if _, err := coord.ExecuteSessionSQL("orm_p4", `BEGIN`); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `ALTER TABLE "p4_tbl" ADD COLUMN "extra" varchar(32) DEFAULT 'ok'`); err != nil {
		t.Fatalf("ADD COLUMN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `ALTER TABLE "p4_tbl" ALTER COLUMN "code" TYPE varchar(64)`); err != nil {
		t.Fatalf("ALTER COLUMN TYPE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `INSERT INTO "p4_tbl" ("id", "code", "drop_me", "extra") VALUES (2, '200', 'tmp2', 'new')`); err != nil {
		t.Fatalf("in-tx INSERT failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `ALTER TABLE "p4_tbl" DROP COLUMN "drop_me"`); err != nil {
		t.Fatalf("in-tx DROP COLUMN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `UPDATE "p4_tbl" SET "extra" = 'updated' WHERE "id" = 2`); err != nil {
		t.Fatalf("in-tx UPDATE after DROP COLUMN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `COMMIT`); err != nil {
		t.Fatalf("COMMIT failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL("orm_p4", `SELECT "id", "code", "extra" FROM "p4_tbl" ORDER BY "id" ASC`)
	if err != nil {
		t.Fatalf("SELECT after COMMIT failed: %v", err)
	}
	if len(res.Rows) != 2 || res.Rows[0]["extra"] != "ok" || res.Rows[1]["extra"] != "updated" {
		t.Fatalf("unexpected rows after in-tx DDL+DML commit: %+v", res.Rows)
	}

	// Tx 2: ADD COLUMN -> INSERT -> ROLLBACK must cleanly revert
	if _, err := coord.ExecuteSessionSQL("orm_p4", `BEGIN`); err != nil {
		t.Fatalf("BEGIN 2 failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `ALTER TABLE "p4_tbl" ADD COLUMN "temp_col" int`); err != nil {
		t.Fatalf("ADD COLUMN 2 failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `INSERT INTO "p4_tbl" ("id", "code", "extra", "temp_col") VALUES (3, '300', 'rolled', 99)`); err != nil {
		t.Fatalf("INSERT 2 failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_p4", `ROLLBACK`); err != nil {
		t.Fatalf("ROLLBACK failed: %v", err)
	}
	resAfter, err := coord.ExecuteSessionSQL("orm_p4", `SELECT "id" FROM "p4_tbl" ORDER BY "id" ASC`)
	if err != nil {
		t.Fatalf("SELECT after ROLLBACK failed: %v", err)
	}
	if len(resAfter.Rows) != 2 {
		t.Fatalf("expected 2 rows after ROLLBACK, got %+v", resAfter.Rows)
	}
}

// TestORMMatrix_PartialUniqueIndexLifecycle verifies partial unique index enforcement across INSERT/UPDATE/SELECT.
func TestORMMatrix_PartialUniqueIndexLifecycle(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()
	coord.SetSessionDialect("orm_pidx", DialectPostgres)

	if _, err := coord.ExecuteSessionSQL("orm_pidx", `CREATE TABLE "tokens" ("id" int PRIMARY KEY, "kind" varchar(32) NOT NULL, "status" varchar(16) NOT NULL)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_pidx", `CREATE UNIQUE INDEX "idx_tokens_active_kind" ON "tokens" ("kind") WHERE "status" = 'active'`); err != nil {
		t.Fatalf("CREATE UNIQUE partial INDEX failed: %v", err)
	}

	// Multiple 'inactive' rows with the same kind must be allowed.
	if _, err := coord.ExecuteSessionSQL("orm_pidx", `INSERT INTO "tokens" VALUES (1, 'jwt', 'inactive'), (2, 'jwt', 'inactive')`); err != nil {
		t.Fatalf("INSERT inactive duplicates failed: %v", err)
	}
	// One 'active' row with kind='jwt' must succeed.
	if _, err := coord.ExecuteSessionSQL("orm_pidx", `INSERT INTO "tokens" VALUES (3, 'jwt', 'active')`); err != nil {
		t.Fatalf("INSERT active row failed: %v", err)
	}
	// Second 'active' row with kind='jwt' must fail.
	if _, err := coord.ExecuteSessionSQL("orm_pidx", `INSERT INTO "tokens" VALUES (4, 'jwt', 'active')`); err == nil {
		t.Fatalf("expected unique violation for duplicate active partial index key")
	}
	// Deactivating id=3 frees the active slot for id=4.
	if _, err := coord.ExecuteSessionSQL("orm_pidx", `UPDATE "tokens" SET "status" = 'inactive' WHERE "id" = 3`); err != nil {
		t.Fatalf("UPDATE to inactive failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_pidx", `INSERT INTO "tokens" VALUES (4, 'jwt', 'active')`); err != nil {
		t.Fatalf("INSERT active after deactivation failed: %v", err)
	}
	// General SELECT on non-matching kind must not be hidden by partial index.
	if _, err := coord.ExecuteSessionSQL("orm_pidx", `INSERT INTO "tokens" VALUES (5, 'oauth', 'active')`); err != nil {
		t.Fatalf("INSERT oauth failed: %v", err)
	}
	selRes, err := coord.ExecuteSessionSQL("orm_pidx", `SELECT "id" FROM "tokens" WHERE "kind" = 'oauth' AND "status" = 'active'`)
	if err != nil {
		t.Fatalf("SELECT oauth failed: %v", err)
	}
	if len(selRes.Rows) != 1 || selRes.Rows[0]["id"] != int64(5) {
		t.Fatalf("expected 1 row (id=5), got %+v", selRes.Rows)
	}
}

// TestORMMatrix_JsonAggOrderByWithNulls verifies ordered json_agg(json_build_object(...)) with NULL fields.
func TestORMMatrix_JsonAggOrderByWithNulls(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()
	coord.SetSessionDialect("orm_jagg", DialectPostgres)

	if _, err := coord.ExecuteSessionSQL("orm_jagg", `CREATE TABLE "tags" ("id" varchar(16) PRIMARY KEY, "name" varchar(32), "note" varchar(32))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("orm_jagg", `INSERT INTO "tags" VALUES ('t2', 'beta', NULL), ('t1', 'alpha', 'first')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL("orm_jagg",
		`SELECT COALESCE(json_agg(json_build_object('id', "id", 'name', "name", 'note', "note") ORDER BY "id" ASC), '[]'::json) AS "tags" FROM "tags"`)
	if err != nil {
		t.Fatalf("ordered json_agg failed: %v", err)
	}
	raw, _ := res.Rows[0]["tags"].(string)
	var arr []map[string]any
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	if len(arr) != 2 || arr[0]["id"] != "t1" || arr[1]["id"] != "t2" {
		t.Fatalf("expected ordered [t1, t2], got %+v", arr)
	}
}
