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

	t.Run("directus_information_schema_columns_left_join_tables", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT c.table_name
			  , c.column_name
			  , c.column_default as default_value
			  , c.data_type
			  , c.character_maximum_length as max_length
			  , c.is_generated = 'ALWAYS' is_generated
			  , CASE WHEN c.is_identity = 'YES' THEN true ELSE false END is_identity
			  , CASE WHEN c.is_nullable = 'YES' THEN true ELSE false END is_nullable
			FROM
			  information_schema.columns c
			LEFT JOIN information_schema.tables t
			  ON c.table_name = t.table_name
			WHERE
			  t.table_type = 'BASE TABLE'
			  AND c.table_schema IN ('public');`)
		if err != nil {
			t.Fatalf("directus columns+tables join failed: %v", err)
		}
		if len(res.Rows) != 5 {
			t.Fatalf("expected 5 columns across orm_parent and orm_child, got %d: %+v", len(res.Rows), res.Rows)
		}
		for _, r := range res.Rows {
			if r["table_name"] == nil || r["column_name"] == nil {
				t.Fatalf("expected table_name and column_name, got %+v", r)
			}
		}
	})

	t.Run("directus_pg_index_primary_keys", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT relname as table_name
			  , pg_attribute.attname as column_name
			FROM pg_index
			  , pg_class
			  , pg_attribute
			  , pg_namespace
			WHERE
			  indrelid = pg_class.oid
			  AND nspname IN ('public')
			  AND pg_class.relnamespace = pg_namespace.oid
			  AND pg_attribute.attrelid = pg_class.oid
			  AND pg_attribute.attnum = ANY (pg_index.indkey)
			  AND indisprimary
			  AND indnatts = 1
			  AND relkind != 'S'`)
		if err != nil {
			t.Fatalf("directus pg_index primary keys query failed: %v", err)
		}
		if len(res.Columns) != 2 || res.Columns[0] != "table_name" || res.Columns[1] != "column_name" {
			t.Fatalf("expected columns [table_name column_name], got %v", res.Columns)
		}
		if len(res.Rows) != 2 {
			t.Fatalf("expected 2 primary key rows, got %d: %+v", len(res.Rows), res.Rows)
		}
		seen := map[string]string{}
		for _, r := range res.Rows {
			tbl, _ := r["table_name"].(string)
			col, _ := r["column_name"].(string)
			if tbl == "" || col == "" {
				t.Fatalf("expected non-empty table_name and column_name, got %+v", r)
			}
			seen[tbl] = col
		}
		if seen["orm_parent"] != "id" || seen["orm_child"] != "id" {
			t.Fatalf("unexpected primary keys map: %+v", seen)
		}
	})

	t.Run("directus_pg_class_regnamespace_in", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT rel.relname AS name
			FROM pg_class rel
			WHERE rel.relnamespace IN ('public'::regnamespace)
			  AND rel.relkind = 'r'
			  AND rel.relname = 'orm_child'
			ORDER BY rel.relname`)
		if err != nil {
			t.Fatalf("pg_class regnamespace query failed: %v", err)
		}
		if len(res.Rows) != 1 || res.Rows[0]["name"] != "orm_child" {
			t.Fatalf("expected 1 row {name: orm_child}, got %+v", res.Rows)
		}
	})

	t.Run("directus_pg_attribute_column_info", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT
			  att.attname AS name,
			  rel.relname AS table,
			  rel.relnamespace::regnamespace::text AS schema,
			  att.atttypid::regtype::text AS data_type,
			  NOT att.attnotnull AS is_nullable,
			  att.attgenerated = 's' AS is_generated,
			  CASE att.atttypid
			    WHEN 21 THEN 16
			    WHEN 23 THEN 32
			    WHEN 20 THEN 64
			    ELSE NULL
			  END AS numeric_precision
			FROM pg_attribute att
			LEFT JOIN pg_class rel ON att.attrelid = rel.oid
			LEFT JOIN LATERAL (
			  SELECT indexrelid FROM pg_index ix WHERE att.attrelid = ix.indrelid AND att.attnum = ALL(ix.indkey) LIMIT 1
			) ix ON true
			LEFT JOIN pg_class ix_rel ON ix_rel.oid = ix.indexrelid
			WHERE rel.relname = 'orm_child'
			  AND att.attnum > 0
			  AND NOT att.attisdropped`)
		if err != nil {
			t.Fatalf("directus pg_attribute columnInfo failed: %v", err)
		}
		if len(res.Rows) != 3 {
			t.Fatalf("expected 3 columns for orm_child, got %d: %+v", len(res.Rows), res.Rows)
		}
		for _, r := range res.Rows {
			if r["data_type"] == nil || r["data_type"] == "" {
				t.Fatalf("expected non-empty data_type, got %+v", r)
			}
			if r["schema"] != "public" {
				t.Fatalf("expected schema='public', got %+v", r)
			}
			if r["name"] == "amount" && r["data_type"] != "integer" {
				t.Fatalf("expected amount data_type='integer', got %+v", r)
			}
		}
	})

	t.Run("directus_derived_quoted_inner_alias_and_pg_database_size", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_introspect",
			`SELECT MAX("cnt") AS "max", SUM("cnt") AS "total" FROM (SELECT "id", COUNT(*) AS "cnt" FROM "orm_child" GROUP BY "id") AS "inner" LIMIT 1`)
		if err != nil {
			t.Fatalf("derived table with quoted \"inner\" alias failed: %v", err)
		}
		if len(res.Rows) != 1 {
			t.Fatalf("expected 1 row, got %+v", res.Rows)
		}

		szRes, err := coord.ExecuteSessionSQL("orm_introspect", `SELECT pg_database_size('master') AS size`)
		if err != nil {
			t.Fatalf("pg_database_size failed: %v", err)
		}
		if len(szRes.Rows) != 1 || szRes.Rows[0]["size"] == nil {
			t.Fatalf("expected non-nil pg_database_size row, got %+v", szRes.Rows)
		}
	})

	t.Run("directus_pg_attribute_default_and_pg_constraint_pk", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL("orm_introspect",
			`CREATE TABLE "orm_serial_tbl" ("id" serial PRIMARY KEY, "active" boolean DEFAULT true)`); err != nil {
			t.Fatalf("CREATE TABLE orm_serial_tbl failed: %v", err)
		}

		// 1. pg_get_expr(ad.adbin, ad.adrelid) AS default_value
		colRes, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT
			  att.attname AS name,
			  CASE WHEN att.attgenerated = '' THEN pg_get_expr(ad.adbin, ad.adrelid) ELSE null END AS default_value
			FROM pg_attribute att
			LEFT JOIN pg_class rel ON att.attrelid = rel.oid
			LEFT JOIN pg_attrdef ad ON (att.attrelid, att.attnum) = (ad.adrelid, ad.adnum)
			WHERE rel.relname = 'orm_serial_tbl' AND att.attnum > 0 AND NOT att.attisdropped
			ORDER BY att.attnum`)
		if err != nil {
			t.Fatalf("pg_get_expr default_value query failed: %v", err)
		}
		if len(colRes.Rows) != 2 {
			t.Fatalf("expected 2 columns, got %d: %+v", len(colRes.Rows), colRes.Rows)
		}
		if colRes.Rows[1]["default_value"] == nil {
			t.Fatalf("expected non-nil default_value for active boolean DEFAULT true, got %+v", colRes.Rows[1])
		}

		// 2. pg_constraint PK / FK / has_auto_increment
		conRes, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT
			  con.contype AS type,
			  rel.relname AS table,
			  att.attname AS column,
			  frel.relnamespace::regnamespace::text AS foreign_key_schema,
			  frel.relname AS foreign_key_table,
			  fatt.attname AS foreign_key_column,
			  CASE
			    WHEN con.contype = 'p' THEN pg_get_serial_sequence(att.attrelid::regclass::text, att.attname) != ''
			    ELSE NULL
			  END AS has_auto_increment
			FROM pg_constraint con
			LEFT JOIN pg_class rel ON con.conrelid = rel.oid
			LEFT JOIN pg_class frel ON con.confrelid = frel.oid
			LEFT JOIN pg_attribute att ON att.attrelid = con.conrelid AND att.attnum = con.conkey[1]
			LEFT JOIN pg_attribute fatt ON fatt.attrelid = con.confrelid AND fatt.attnum = con.confkey[1]
			WHERE con.connamespace IN ('public'::regnamespace)
			  AND rel.relname = 'orm_serial_tbl'`)
		if err != nil {
			t.Fatalf("pg_constraint query failed: %v", err)
		}
		if len(conRes.Rows) == 0 {
			t.Fatalf("expected >= 1 constraint row for orm_serial_tbl, got 0")
		}
		foundPK := false
		for _, r := range conRes.Rows {
			if r["type"] == "p" && r["table"] == "orm_serial_tbl" && r["column"] == "id" {
				foundPK = true
				if r["has_auto_increment"] != true {
					t.Fatalf("expected has_auto_increment=true for serial PK, got %+v", r)
				}
			}
		}
		if !foundPK {
			t.Fatalf("expected PK row for orm_serial_tbl.id, got %+v", conRes.Rows)
		}

		// 3. information_schema.columns column_default for serial & DEFAULT true
		infoRes, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT c.column_name, c.column_default AS default_value, c.is_identity
			FROM information_schema.columns c
			LEFT JOIN information_schema.tables t ON c.table_name = t.table_name
			WHERE t.table_type = 'BASE TABLE' AND c.table_name = 'orm_serial_tbl'
			ORDER BY c.ordinal_position`)
		if err != nil {
			t.Fatalf("information_schema.columns default_value failed: %v", err)
		}
		if len(infoRes.Rows) != 2 || infoRes.Rows[0]["default_value"] == nil || infoRes.Rows[1]["default_value"] == nil {
			t.Fatalf("expected non-nil default_value for orm_serial_tbl in information_schema.columns, got %+v", infoRes.Rows)
		}
	})

	t.Run("directus_regression_edge_cases", func(t *testing.T) {
		// 1. Composite PK excluded when indnatts = 1, while single-PK tables remain
		if _, err := coord.ExecuteSessionSQL("orm_introspect",
			`CREATE TABLE "orm_comp_pk" ("k1" int, "k2" int, PRIMARY KEY ("k1", "k2"))`); err != nil {
			t.Fatalf("CREATE TABLE orm_comp_pk failed: %v", err)
		}
		pkRes, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT relname AS table_name, pg_attribute.attname AS column_name
			FROM pg_index, pg_class, pg_attribute, pg_namespace
			WHERE indrelid = pg_class.oid
			  AND nspname IN ('public')
			  AND pg_class.relnamespace = pg_namespace.oid
			  AND pg_attribute.attrelid = pg_class.oid
			  AND pg_attribute.attnum = ANY (pg_index.indkey)
			  AND indisprimary AND indnatts = 1 AND relkind != 'S'`)
		if err != nil {
			t.Fatalf("pg_index indnatts=1 query failed: %v", err)
		}
		for _, r := range pkRes.Rows {
			if r["table_name"] == "orm_comp_pk" {
				t.Fatalf("composite PK table orm_comp_pk should be excluded when indnatts = 1, got %+v", r)
			}
		}

		// 2. pg_constraint FK & UNIQUE introspection (has_auto_increment = nil, FK targets populated)
		conFKRes, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT con.contype AS type, rel.relname AS table, att.attname AS column,
			       frel.relnamespace::regnamespace::text AS foreign_key_schema,
			       frel.relname AS foreign_key_table, fatt.attname AS foreign_key_column,
			       CASE WHEN con.contype = 'p' THEN pg_get_serial_sequence(att.attrelid::regclass::text, att.attname) != '' ELSE NULL END AS has_auto_increment
			FROM pg_constraint con
			LEFT JOIN pg_class rel ON con.conrelid = rel.oid
			LEFT JOIN pg_class frel ON con.confrelid = frel.oid
			LEFT JOIN pg_attribute att ON att.attrelid = con.conrelid AND att.attnum = con.conkey[1]
			LEFT JOIN pg_attribute fatt ON fatt.attrelid = con.confrelid AND fatt.attnum = con.confkey[1]
			WHERE con.connamespace IN ('public'::regnamespace) AND rel.relname = 'orm_child'`)
		if err != nil {
			t.Fatalf("pg_constraint FK query failed: %v", err)
		}
		foundNonSerialPK, foundFK := false, false
		for _, r := range conFKRes.Rows {
			if r["type"] == "p" && r["column"] == "id" {
				foundNonSerialPK = true
				if r["has_auto_increment"] != false {
					t.Fatalf("expected has_auto_increment=false for non-serial PK, got %+v", r)
				}
			}
			if r["type"] == "f" && r["column"] == "parent_id" && r["foreign_key_table"] == "orm_parent" && r["foreign_key_column"] == "id" && r["foreign_key_schema"] == "public" {
				foundFK = true
			}
		}
		if !foundNonSerialPK || !foundFK {
			t.Fatalf("expected both non-serial PK and FK rows for orm_child, got %+v", conFKRes.Rows)
		}

		// 3. ::regtype and ::regnamespace scalar casts (bidirectional + NULL)
		castRes, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT
			  'public'::regnamespace AS ns_pub,
			  'dbo'::regnamespace AS ns_dbo,
			  2200::regnamespace::text AS ns_pub_txt,
			  2201::regnamespace::text AS ns_dbo_txt,
			  16::regtype::text AS t_bool,
			  23::regtype::text AS t_int,
			  25::regtype::text AS t_text,
			  1043::regtype::text AS t_varchar,
			  1700::regtype::text AS t_num,
			  2950::regtype::text AS t_uuid,
			  3802::regtype::text AS t_jsonb,
			  NULL::regtype AS t_null,
			  pg_get_expr('true', 1) AS expr_val,
			  pg_get_expr(NULL, 1) AS expr_null,
			  pg_table_size('orm_child') AS tbl_sz,
			  pg_relation_size('orm_child') AS rel_sz,
			  pg_total_relation_size('orm_child') AS tot_sz`)
		if err != nil {
			t.Fatalf("regtype/regnamespace/pg_get_expr scalar query failed: %v", err)
		}
		if len(castRes.Rows) != 1 {
			t.Fatalf("expected 1 row, got %d", len(castRes.Rows))
		}
		cr := castRes.Rows[0]
		if cr["ns_pub"] != int64(2200) || cr["ns_dbo"] != int64(2201) ||
			cr["ns_pub_txt"] != "public" || cr["ns_dbo_txt"] != "dbo" ||
			cr["t_bool"] != "boolean" || cr["t_int"] != "integer" || cr["t_text"] != "text" ||
			cr["t_varchar"] != "character varying" || cr["t_num"] != "numeric" ||
			cr["t_uuid"] != "uuid" || cr["t_jsonb"] != "jsonb" || cr["t_null"] != nil ||
			cr["expr_val"] != "true" || cr["expr_null"] != nil ||
			cr["tbl_sz"] == nil || cr["rel_sz"] == nil || cr["tot_sz"] == nil {
			t.Fatalf("unexpected cast/builtin values: %+v", cr)
		}

		// 4. Quoted keyword derived aliases ("order", "group") + unquoted INNER JOIN compatibility
		dtRes, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT "order"."id" FROM (SELECT "id" FROM "orm_parent") AS "order"
			INNER JOIN (SELECT "id" FROM "orm_parent") AS "group" ON "order"."id" = "group"."id"`)
		if err != nil {
			t.Fatalf("quoted keyword derived aliases failed: %v", err)
		}
		if dtRes == nil {
			t.Fatalf("expected non-nil result")
		}

		// 5. T-SQL alias = col assignment on virtual catalog still works
		tsqlAliasRes, err := coord.ExecuteSessionSQL("orm_introspect",
			`SELECT MyTbl = table_name FROM information_schema.tables WHERE table_name = 'orm_parent'`)
		if err != nil || len(tsqlAliasRes.Rows) != 1 || tsqlAliasRes.Rows[0]["MyTbl"] != "orm_parent" {
			t.Fatalf("T-SQL alias = col on virtual catalog failed: err=%v rows=%+v", err, tsqlAliasRes)
		}
	})

	t.Run("directus_mssql_overview_sys_columns", func(t *testing.T) {
		res, err := coord.ExecuteSessionSQL("orm_introspect", `
			SELECT
				t.name AS table_name,
				c.name AS column_name,
				ty.name AS data_type,
				CASE WHEN c.is_nullable = 1 THEN 'YES' ELSE 'NO' END AS is_nullable,
				c.is_identity,
				c.is_computed AS is_generated,
				dc.definition AS default_value,
				CASE
					WHEN c.max_length = -1 THEN -1
					WHEN ty.name IN ('nvarchar', 'nchar', 'ntext') THEN c.max_length / 2
					WHEN ty.name IN ('varchar', 'char', 'text', 'binary', 'varbinary', 'image', 'sysname') THEN c.max_length
					ELSE NULL
				END AS max_length,
				CASE WHEN pk.column_id IS NOT NULL THEN 'PRIMARY' ELSE NULL END AS column_key
			FROM sys.columns AS c
			INNER JOIN sys.tables AS t ON t.object_id = c.object_id
			INNER JOIN sys.types AS ty ON ty.user_type_id = c.user_type_id
			LEFT JOIN sys.default_constraints AS dc ON dc.object_id = c.default_object_id
			LEFT JOIN (
				SELECT ic.object_id, MIN(ic.column_id) AS column_id
				FROM sys.indexes AS i
				INNER JOIN sys.index_columns AS ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
				WHERE i.is_primary_key = 1
				GROUP BY ic.object_id
				HAVING COUNT(*) = 1
			) AS pk ON pk.object_id = c.object_id AND pk.column_id = c.column_id
			ORDER BY t.name, c.column_id`)
		if err != nil {
			t.Fatalf("Directus MSSQL overview query failed: %v", err)
		}
		foundPK := false
		for _, r := range res.Rows {
			if r["table_name"] == "orm_parent" && r["column_name"] == "id" {
				if r["column_key"] == "PRIMARY" {
					foundPK = true
				} else {
					t.Fatalf("expected column_key='PRIMARY' for orm_parent.id, got %+v", r)
				}
			}
		}
		if !foundPK {
			t.Fatalf("expected orm_parent.id row with column_key='PRIMARY', got %+v", res.Rows)
		}

		// Directus MSSQL columnInfo() WITH CTE + [o].[name] AS [table], [c].[name] AS [name]
		colRes, err := coord.ExecuteSessionSQL("orm_introspect", `
			with [FilteredIndexInfo] as (SELECT 1 AS object_id)
			select
				[o].[name] AS [table],
				[c].[name] AS [name],
				[t].[name] AS [data_type],
				[c].[max_length] AS [max_length]
			from [master].[sys].[columns] [c]
			JOIN [sys].[types] [t] ON [c].[user_type_id] = [t].[user_type_id]
			JOIN [sys].[tables] [o] ON [o].[object_id] = [c].[object_id]
			JOIN [sys].[schemas] [s] ON [s].[schema_id] = [o].[schema_id]
			where [s].[schema_id] = 1`)
		if err != nil {
			t.Fatalf("Directus MSSQL columnInfo CTE query failed: %v", err)
		}
		foundParentID := false
		for _, r := range colRes.Rows {
			if r["table"] == "orm_parent" && r["name"] == "id" {
				foundParentID = true
				if r["data_type"] != "varchar" {
					t.Fatalf("expected data_type='varchar' for orm_parent.id, got %+v", r)
				}
			}
		}
		if !foundParentID {
			t.Fatalf("expected {table: orm_parent, name: id} in MSSQL columnInfo, got sample: %+v", colRes.Rows[:min(3, len(colRes.Rows))])
		}

		// Directus MSSQL uppercase UUID lookup with IN (...)
		if _, err := coord.ExecuteSessionSQL("orm_introspect",
			`CREATE TABLE [orm_uuid_tbl] ([id] uniqueidentifier not null, [name] nvarchar(50), CONSTRAINT [orm_uuid_pkey] PRIMARY KEY ([id]))`); err != nil {
			t.Fatalf("CREATE TABLE orm_uuid_tbl failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL("orm_introspect",
			`INSERT INTO [orm_uuid_tbl] ([id], [name]) VALUES ('a92f7112-4b2c-47ca-b2bd-6180145f96a6', 'Admin')`); err != nil {
			t.Fatalf("INSERT orm_uuid_tbl failed: %v", err)
		}
		uuidInRes, err := coord.ExecuteSessionSQL("orm_introspect",
			`SELECT TOP (9007199254740991) [orm_uuid_tbl].[id], [orm_uuid_tbl].[name] FROM [orm_uuid_tbl] WHERE [orm_uuid_tbl].[id] IN ('A92F7112-4B2C-47CA-B2BD-6180145F96A6', 'ABF8A154-5B1C-4A46-AC9C-7300570F4F17')`)
		if err != nil {
			t.Fatalf("UUID IN query failed: %v", err)
		}
		if len(uuidInRes.Rows) != 1 {
			t.Fatalf("expected 1 row for uppercase UUID IN lookup, got %d: %+v", len(uuidInRes.Rows), uuidInRes.Rows)
		}

		// Canonical lowercase UUID storage + case-insensitive = / JOIN + projection casing preservation
		if _, err := coord.ExecuteSessionSQL("orm_introspect",
			`INSERT INTO [orm_uuid_tbl] ([id], [name]) VALUES ('BFE6E398-E9AE-4F47-B9E5-D46362768D45', 'UpperInserted')`); err != nil {
			t.Fatalf("INSERT uppercase UUID failed: %v", err)
		}
		eqRes, err := coord.ExecuteSessionSQL("orm_introspect",
			`SELECT [id] FROM [orm_uuid_tbl] WHERE [id] = 'bfe6e398-e9ae-4f47-b9e5-d46362768d45'`)
		if err != nil || len(eqRes.Rows) != 1 || eqRes.Rows[0]["id"] != "bfe6e398-e9ae-4f47-b9e5-d46362768d45" {
			t.Fatalf("expected canonical lowercase UUID on = lookup, got err=%v rows=%+v", err, eqRes)
		}
		topUpperRes, err := coord.ExecuteSessionSQL("orm_introspect",
			`SELECT TOP (1) [id], [name] FROM [orm_uuid_tbl] WHERE [id] = 'A92F7112-4B2C-47CA-B2BD-6180145F96A6'`)
		if err != nil || len(topUpperRes.Rows) != 1 || topUpperRes.Rows[0]["name"] != "Admin" {
			t.Fatalf("expected 1 row for SELECT TOP (1) with uppercase UUID, got err=%v res=%+v", err, topUpperRes)
		}

		infoUpperRes, err := coord.ExecuteSessionSQL("orm_introspect",
			`SELECT [TABLE_NAME], [TABLE_SCHEMA] FROM [INFORMATION_SCHEMA].[TABLES] WHERE [TABLE_NAME] = 'orm_uuid_tbl'`)
		if err != nil || len(infoUpperRes.Rows) != 1 {
			t.Fatalf("uppercase INFORMATION_SCHEMA projection failed: err=%v res=%+v", err, infoUpperRes)
		}
		if len(infoUpperRes.Columns) != 2 || infoUpperRes.Columns[0] != "TABLE_NAME" || infoUpperRes.Columns[1] != "TABLE_SCHEMA" {
			t.Fatalf("expected preserved uppercase columns [TABLE_NAME TABLE_SCHEMA], got %v", infoUpperRes.Columns)
		}
		if infoUpperRes.Rows[0]["TABLE_NAME"] != "orm_uuid_tbl" {
			t.Fatalf("expected TABLE_NAME='orm_uuid_tbl', got %+v", infoUpperRes.Rows[0])
		}

		// Knex/MSSQL returning pattern: SELECT TOP(0) ... INTO #out; INSERT #out (id=1); DROP TABLE #out; repeated in same Tx
		if _, err := coord.ExecuteSessionSQL("orm_introspect", `BEGIN TRANSACTION`); err != nil {
			t.Fatalf("BEGIN TRANSACTION failed: %v", err)
		}
		for i := 0; i < 2; i++ {
			if _, err := coord.ExecuteSessionSQL("orm_introspect",
				`SELECT TOP (0) [t].[id] INTO #out FROM [orm_uuid_tbl] AS t WHERE 0 = 1`); err != nil {
				t.Fatalf("SELECT INTO #out iteration %d failed: %v", i, err)
			}
			if _, err := coord.ExecuteSessionSQL("orm_introspect",
				`INSERT INTO #out ([id]) VALUES ('a92f7112-4b2c-47ca-b2bd-6180145f96a6')`); err != nil {
				t.Fatalf("INSERT INTO #out iteration %d failed: %v", i, err)
			}
			if _, err := coord.ExecuteSessionSQL("orm_introspect", `DROP TABLE #out`); err != nil {
				t.Fatalf("DROP TABLE #out iteration %d failed: %v", i, err)
			}
		}
		if _, err := coord.ExecuteSessionSQL("orm_introspect", `COMMIT`); err != nil {
			t.Fatalf("COMMIT failed: %v", err)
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
