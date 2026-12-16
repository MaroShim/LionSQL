package engine

import (
	"context"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestORMIntrospection_Prisma_ActiveRecord_JDBC(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("memengine.Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sess := "orm_introspect_post10"
	coord.SetSessionDialect(sess, DialectPostgres)
	ctx := context.Background()

	for _, sql := range []string{
		`CREATE TABLE "orm_parent" ("id" SERIAL PRIMARY KEY, "code" varchar(32) UNIQUE NOT NULL)`,
		`CREATE TABLE "orm_child" ("id" SERIAL PRIMARY KEY, "parent_id" int REFERENCES "orm_parent"("id"), "amount" int DEFAULT 0 NOT NULL)`,
		`CREATE INDEX "idx_orm_child_parent" ON "orm_child" ("parent_id")`,
	} {
		if _, err := coord.ExecuteSessionSQLContext(ctx, sess, sql); err != nil {
			t.Fatalf("setup %q failed: %v", sql, err)
		}
	}

	t.Run("prisma_tables_and_obj_description", func(t *testing.T) {
		sql := `SELECT tbl.relname AS table_name, namespace.nspname AS namespace, obj_description(tbl.oid, 'pg_class') AS description
			FROM pg_class AS tbl
			INNER JOIN pg_namespace AS namespace ON namespace.oid = tbl.relnamespace
			WHERE tbl.relkind = 'r' AND tbl.relispartition = false AND namespace.nspname NOT IN ('pg_catalog', 'information_schema')
			ORDER BY table_name`
		res, err := coord.ExecuteSessionSQLContext(ctx, sess, sql)
		if err != nil {
			t.Fatalf("prisma tables query failed: %v", err)
		}
		if len(res.Rows) < 2 {
			t.Fatalf("expected >= 2 tables, got %d (%+v)", len(res.Rows), res.Rows)
		}
	})

	t.Run("prisma_columns_format_type_and_attrdef", func(t *testing.T) {
		sql := `SELECT att.attname AS column_name, att.attnotnull, format_type(att.atttypid, att.atttypmod) AS formatted_type,
				pg_get_expr(def.adbin, def.adrelid) AS column_default, att.attidentity, att.attgenerated
			FROM pg_attribute att
			JOIN pg_class cls ON cls.oid = att.attrelid
			JOIN pg_namespace ns ON ns.oid = cls.relnamespace
			LEFT JOIN pg_attrdef def ON def.adrelid = att.attrelid AND def.adnum = att.attnum
			WHERE cls.relname = 'orm_child' AND ns.nspname = 'public' AND att.attnum > 0 AND NOT att.attisdropped
			ORDER BY att.attnum`
		res, err := coord.ExecuteSessionSQLContext(ctx, sess, sql)
		if err != nil {
			t.Fatalf("prisma columns query failed: %v", err)
		}
		if len(res.Rows) != 3 {
			t.Fatalf("expected 3 columns for orm_child, got %d (%+v)", len(res.Rows), res.Rows)
		}
	})

	t.Run("prisma_foreign_keys", func(t *testing.T) {
		sql := `SELECT con.conname, con.conrelid, con.confrelid, con.conkey, con.confkey, con.confupdtype, con.confdeltype
			FROM pg_constraint con
			JOIN pg_class cls ON cls.oid = con.conrelid
			WHERE cls.relname = 'orm_child' AND con.contype = 'f'`
		res, err := coord.ExecuteSessionSQLContext(ctx, sess, sql)
		if err != nil {
			t.Fatalf("prisma fk query failed: %v", err)
		}
		if len(res.Rows) == 0 {
			t.Fatalf("expected >= 1 FK row for orm_child, got 0")
		}
	})

	t.Run("activerecord_tables_current_schemas", func(t *testing.T) {
		sql := `SELECT c.relname FROM pg_class c
			LEFT JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = ANY(current_schemas(false)) AND c.relkind IN ('r', 'p')
			ORDER BY c.relname`
		res, err := coord.ExecuteSessionSQLContext(ctx, sess, sql)
		if err != nil {
			t.Fatalf("activerecord tables query failed: %v", err)
		}
		if len(res.Rows) < 2 {
			t.Fatalf("expected >= 2 tables from current_schemas, got %d (%+v)", len(res.Rows), res.Rows)
		}
	})

	t.Run("activerecord_columns_regclass_and_col_description", func(t *testing.T) {
		sql := `SELECT a.attname, format_type(a.atttypid, a.atttypmod) AS sql_type,
				pg_get_expr(d.adbin, d.adrelid) AS default_expr, a.attnotnull, a.atttypid, a.atttypmod,
				c.collname, col_description(a.attrelid, a.attnum) AS comment, a.attidentity, a.attgenerated
			FROM pg_attribute a
			LEFT JOIN pg_attrdef d ON a.attrelid = d.adrelid AND a.attnum = d.adnum
			LEFT JOIN pg_type t ON a.atttypid = t.oid
			LEFT JOIN pg_collation c ON a.attcollation = c.oid
			WHERE a.attrelid = 'orm_child'::regclass AND a.attnum > 0 AND NOT a.attisdropped
			ORDER BY a.attnum`
		res, err := coord.ExecuteSessionSQLContext(ctx, sess, sql)
		if err != nil {
			t.Fatalf("activerecord columns query failed: %v", err)
		}
		if len(res.Rows) != 3 {
			t.Fatalf("expected 3 columns for orm_child, got %d (%+v)", len(res.Rows), res.Rows)
		}
	})

	t.Run("activerecord_primary_key_any_indkey", func(t *testing.T) {
		sql := `SELECT a.attname
			FROM pg_index i
			JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
			WHERE i.indrelid = 'orm_child'::regclass AND i.indisprimary`
		res, err := coord.ExecuteSessionSQLContext(ctx, sess, sql)
		if err != nil {
			t.Fatalf("activerecord pk query failed: %v", err)
		}
		if len(res.Rows) != 1 || res.Rows[0]["attname"] != "id" {
			t.Fatalf("expected primary key 'id', got %+v", res.Rows)
		}
	})

	t.Run("jdbc_liquibase_pg_catalog_prefixed_functions_and_description", func(t *testing.T) {
		sql := `SELECT c.relname, c.relkind, n.nspname, d.description
			FROM pg_catalog.pg_namespace n
			JOIN pg_catalog.pg_class c ON c.relnamespace = n.oid
			LEFT JOIN pg_catalog.pg_description d ON (c.oid = d.objoid AND d.objsubid = 0 AND d.classoid = 'pg_class'::regclass)
			WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p', 'v')
			ORDER BY c.relname`
		res, err := coord.ExecuteSessionSQLContext(ctx, sess, sql)
		if err != nil {
			t.Fatalf("jdbc tables+description query failed: %v", err)
		}
		if len(res.Rows) < 2 {
			t.Fatalf("expected >= 2 tables, got %d", len(res.Rows))
		}

		sql2 := `SELECT a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod) AS typ,
				pg_catalog.pg_get_expr(ad.adbin, ad.adrelid) AS def
			FROM pg_catalog.pg_attribute a
			JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
			LEFT JOIN pg_catalog.pg_attrdef ad ON ad.adrelid = a.attrelid AND ad.adnum = a.attnum
			WHERE c.relname = 'orm_child' AND a.attnum > 0 AND NOT a.attisdropped
			ORDER BY a.attnum`
		res2, err := coord.ExecuteSessionSQLContext(ctx, sess, sql2)
		if err != nil {
			t.Fatalf("jdbc pg_catalog-prefixed functions query failed: %v", err)
		}
		if len(res2.Rows) != 3 {
			t.Fatalf("expected 3 columns, got %d (%+v)", len(res2.Rows), res2.Rows)
		}
	})

	t.Run("liquibase_information_schema_constraints_and_key_column_usage", func(t *testing.T) {
		sql := `SELECT tc.constraint_name, tc.constraint_type, tc.table_name, kcu.column_name
			FROM information_schema.table_constraints tc
			JOIN information_schema.key_column_usage kcu
			  ON tc.constraint_name = kcu.constraint_name AND tc.table_schema = kcu.table_schema
			WHERE tc.table_schema = 'public' AND tc.table_name = 'orm_child'
			ORDER BY tc.constraint_name`
		res, err := coord.ExecuteSessionSQLContext(ctx, sess, sql)
		if err != nil {
			t.Fatalf("liquibase information_schema constraint query failed: %v", err)
		}
		if len(res.Rows) == 0 {
			t.Fatalf("expected >= 1 constraint row for orm_child, got 0")
		}
	})
}
