package engine_test

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func TestMetabaseTableSyncQuery(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	_, err := coord.ExecuteSessionSQL("s1", "CREATE TABLE customers (id INT PRIMARY KEY, name VARCHAR(100), country VARCHAR(50));")
	if err != nil {
		t.Fatalf("create table failed: %v", err)
	}
	_, err = coord.ExecuteSessionSQL("s1", "CREATE TABLE orders (id INT PRIMARY KEY, customer_id INT, total_amount DECIMAL(10,2));")
	if err != nil {
		t.Fatalf("create orders failed: %v", err)
	}
	_, _ = coord.ExecuteSessionSQL("s1", "INSERT INTO customers VALUES (1, 'Alice', 'USA'), (2, 'Bob', 'Korea');")
	_, _ = coord.ExecuteSessionSQL("s1", "INSERT INTO orders VALUES (101, 1, 100.0), (102, 1, 200.0), (103, 2, 50.0);")

	q := `SELECT "n"."nspname" AS "schema", "c"."relname" AS "name", CASE "c"."relkind" WHEN 'r' THEN 'TABLE' WHEN 'p' THEN 'PARTITIONED TABLE' WHEN 'v' THEN 'VIEW' WHEN 'f' THEN 'FOREIGN TABLE' WHEN 'm' THEN 'MATERIALIZED VIEW' ELSE NULL END AS "type", "d"."description" AS "description", NULLIF("stat"."n_live_tup", -1) AS "estimated_row_count" FROM "pg_catalog"."pg_class" AS "c" INNER JOIN "pg_catalog"."pg_namespace" AS "n" ON "c"."relnamespace" = "n"."oid" LEFT JOIN "pg_catalog"."pg_description" AS "d" ON ("c"."oid" = "d"."objoid") AND ("d"."objsubid" = 0) AND ("d"."classoid" = 'pg_class'::regclass) LEFT JOIN "pg_stat_user_tables" AS "stat" ON ("n"."nspname" = "stat"."schemaname") AND ("c"."relname" = "stat"."relname") WHERE ("c"."relnamespace" = "n"."oid") AND ("n"."nspname" !~ '^pg_') AND ("n"."nspname" <> 'information_schema') AND c.relkind in ('r', 'p', 'v', 'f', 'm') AND ("n"."nspname" IN ('public', 'dbo')) ORDER BY "type" ASC, "schema" ASC, "name" ASC`

	res, err := coord.ExecuteSessionSQL("s1", q)
	if err != nil {
		t.Fatalf("ExecuteSessionSQL failed: %v", err)
	}
	if len(res.Rows) == 0 {
		t.Fatalf("expected rows, got 0")
	}

	resSchema, err := coord.ExecuteSessionSQL("s1", "SELECT current_schema();")
	if err != nil {
		t.Fatalf("current_schema failed: %v", err)
	}
	if len(resSchema.Rows) != 1 {
		t.Fatalf("expected 1 row for current_schema, got %d", len(resSchema.Rows))
	}

	qJoin := `SELECT "Customers"."country" AS "Customers__country", COUNT(*) AS "count" FROM "orders" LEFT JOIN (SELECT "customers"."id" AS "id", "customers"."name" AS "name", "customers"."country" AS "country" FROM "customers") AS "Customers" ON "orders"."customer_id" = "Customers"."id" GROUP BY "Customers"."country" ORDER BY "Customers"."country" ASC`

	resJoin, err := coord.ExecuteSessionSQL("s1", qJoin)
	if err != nil {
		t.Fatalf("qJoin failed: %v", err)
	}
	t.Logf("Join Cols: %v", resJoin.Columns)
	for i, r := range resJoin.Rows {
		t.Logf("Join Row %d: %v", i, r)
	}

	// 4. MSSQL Table Discovery Query
	qMssqlTables := `SELECT
  NULL AS [role],
  s.name AS [schema],
  o.name AS [table],
  HAS_PERMS_BY_NAME(QUOTENAME(s.name) + '.' + QUOTENAME(o.name), 'OBJECT', 'SELECT') AS [select],
  HAS_PERMS_BY_NAME(QUOTENAME(s.name) + '.' + QUOTENAME(o.name), 'OBJECT', 'UPDATE') AS [update],
  HAS_PERMS_BY_NAME(QUOTENAME(s.name) + '.' + QUOTENAME(o.name), 'OBJECT', 'INSERT') AS [insert],
  HAS_PERMS_BY_NAME(QUOTENAME(s.name) + '.' + QUOTENAME(o.name), 'OBJECT', 'DELETE') AS [delete]
FROM sys.objects o
JOIN sys.schemas s ON o.schema_id = s.schema_id
WHERE o.type IN ('U', 'V')`

	resMssql, err := coord.ExecuteSessionSQL("s1", qMssqlTables)
	if err != nil {
		t.Fatalf("MSSQL table discovery failed: %v", err)
	}
	if len(resMssql.Rows) < 2 {
		t.Fatalf("expected at least 2 tables, got %d", len(resMssql.Rows))
	}
	if resMssql.Columns[1] != "schema" || resMssql.Columns[2] != "table" {
		t.Fatalf("unexpected columns: %v", resMssql.Columns)
	}

	// 5. MSSQL JDBC Metadata Temp Table Batch
	qMssqlColumns := `DECLARE @mssqljdbc_temp_sp_columns_result TABLE(TABLE_QUALIFIER SYSNAME, TABLE_OWNER SYSNAME, TABLE_NAME SYSNAME, COLUMN_NAME SYSNAME, DATA_TYPE SMALLINT, TYPE_NAME SYSNAME, PRECISION INT, LENGTH INT, SCALE SMALLINT, RADIX SMALLINT, NULLABLE SMALLINT, REMARKS VARCHAR(254), COLUMN_DEF NVARCHAR(4000), SQL_DATA_TYPE SMALLINT, SQL_DATETIME_SUB SMALLINT, CHAR_OCTET_LENGTH INT, ORDINAL_POSITION INT, IS_NULLABLE VARCHAR(254), SS_IS_SPARSE SMALLINT, SS_IS_COLUMN_SET SMALLINT, SS_IS_COMPUTED SMALLINT, SS_IS_IDENTITY SMALLINT, SS_UDT_CATALOG_NAME NVARCHAR(128), SS_UDT_SCHEMA_NAME NVARCHAR(128), SS_UDT_ASSEMBLY_TYPE_NAME NVARCHAR(max), SS_XML_SCHEMACOLLECTION_CATALOG_NAME NVARCHAR(128), SS_XML_SCHEMACOLLECTION_SCHEMA_NAME NVARCHAR(128), SS_XML_SCHEMACOLLECTION_NAME NVARCHAR(128), SS_DATA_TYPE TINYINT);
INSERT INTO @mssqljdbc_temp_sp_columns_result EXEC sp_columns_170  'orders' , 'dbo' , 'master' , '%' , 2 , 3 ;
SELECT TABLE_QUALIFIER AS TABLE_CAT, TABLE_OWNER AS TABLE_SCHEM, TABLE_NAME, COLUMN_NAME, CAST(DATA_TYPE AS INT) AS DATA_TYPE, TYPE_NAME, PRECISION AS COLUMN_SIZE, LENGTH AS BUFFER_LENGTH, CAST(SCALE AS INT) AS DECIMAL_DIGITS, CAST(RADIX AS INT) AS NUM_PREC_RADIX, CAST(NULLABLE AS INT) AS NULLABLE, CAST(REMARKS AS VARCHAR) AS REMARKS, COLUMN_DEF, CAST(SQL_DATA_TYPE AS INT) AS SQL_DATA_TYPE, CAST(SQL_DATETIME_SUB AS INT) AS SQL_DATETIME_SUB, CHAR_OCTET_LENGTH, ORDINAL_POSITION, IS_NULLABLE, CAST(NULL AS VARCHAR) AS SCOPE_CATALOG, CAST(NULL AS VARCHAR) AS SCOPE_SCHEMA, CAST(NULL AS VARCHAR) AS SCOPE_TABLE, CAST(SS_DATA_TYPE AS SMALLINT) AS SOURCE_DATA_TYPE, CASE SS_IS_IDENTITY WHEN 0 THEN 'NO' WHEN 1 THEN 'YES' WHEN '' THEN '' END AS IS_AUTOINCREMENT, CASE SS_IS_COMPUTED WHEN 0 THEN 'NO' WHEN 1 THEN 'YES' WHEN '' THEN '' END AS IS_GENERATEDCOLUMN, SS_IS_SPARSE, SS_IS_COLUMN_SET, SS_UDT_CATALOG_NAME, SS_UDT_SCHEMA_NAME, SS_UDT_ASSEMBLY_TYPE_NAME, SS_XML_SCHEMACOLLECTION_CATALOG_NAME, SS_XML_SCHEMACOLLECTION_SCHEMA_NAME, SS_XML_SCHEMACOLLECTION_NAME FROM @mssqljdbc_temp_sp_columns_result ORDER BY TABLE_CAT, TABLE_SCHEM, TABLE_NAME, ORDINAL_POSITION;`

	resMssqlCols, err := coord.ExecuteSessionSQL("s1", qMssqlColumns)
	if err != nil {
		t.Fatalf("MSSQL columns batch failed: %v", err)
	}
	if len(resMssqlCols.Rows) != 3 {
		t.Fatalf("expected 3 columns for orders, got %d", len(resMssqlCols.Rows))
	}

	// 6. MSSQL sp_pkeys
	resPkeys, err := coord.ExecuteSessionSQL("s1", "EXEC sp_pkeys 'orders', 'dbo', NULL")
	if err != nil {
		t.Fatalf("sp_pkeys failed: %v", err)
	}
	if len(resPkeys.Rows) != 1 {
		t.Fatalf("expected 1 PK for orders, got %d", len(resPkeys.Rows))
	}
}

func TestMetabaseLiquibaseGetSchemasQuery(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	q := `SELECT nspname AS "TABLE_SCHEM", current_database() AS "TABLE_CATALOG" 
FROM pg_catalog.pg_namespace  
WHERE nspname <> 'pg_toast' 
  AND (nspname !~ '^pg_temp_'  OR nspname = (pg_catalog.current_schemas(true))[1]) 
  AND (nspname !~ '^pg_toast_temp_'  OR nspname = replace((pg_catalog.current_schemas(true))[1], 'pg_temp_', 'pg_toast_temp_'))  
ORDER BY "TABLE_SCHEM"`

	res, err := coord.ExecuteSessionSQL("s1", q)
	if err != nil {
		t.Fatalf("Liquibase getSchemas query failed: %v", err)
	}
	if len(res.Rows) == 0 {
		t.Fatalf("expected at least 1 schema, got 0")
	}
	t.Logf("Found %d schemas: %v", len(res.Rows), res.Rows)
}

func TestMetabaseIdentityMigrationAndInsert(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	// 1. Create table with plain NOT NULL id
	_, err := coord.ExecuteSessionSQL("s1", "CREATE TABLE permissions_group (id integer NOT NULL, name character varying(255) NOT NULL);")
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	// 2. ALTER TABLE ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY
	alterSQL := `ALTER TABLE public.permissions_group ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.permissions_group_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);`
	_, err = coord.ExecuteSessionSQL("s1", alterSQL)
	if err != nil {
		t.Fatalf("ALTER TABLE ALTER COLUMN ADD GENERATED failed: %v", err)
	}

	// 2.5. ALTER TABLE ADD CONSTRAINT PRIMARY KEY (id)
	pkSQL := "ALTER TABLE ONLY public.permissions_group ADD CONSTRAINT permissions_group_pkey PRIMARY KEY (id);"
	_, err = coord.ExecuteSessionSQL("s1", pkSQL)
	if err != nil {
		t.Fatalf("ALTER TABLE ADD PRIMARY KEY failed: %v", err)
	}

	// 3. INSERT without specifying id
	insertSQL := "INSERT INTO public.permissions_group (name) VALUES ('All Users'), ('Administrators');"
	resInsert, err := coord.ExecuteSessionSQL("s1", insertSQL)
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	if resInsert.RowsAffected != 2 {
		t.Fatalf("expected 2 rows affected, got %d", resInsert.RowsAffected)
	}

	// 4. Verify IDs were auto-generated
	resSelect, err := coord.ExecuteSessionSQL("s1", "SELECT id, name FROM permissions_group ORDER BY id ASC;")
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(resSelect.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(resSelect.Rows))
	}
	t.Logf("Rows: %+v", resSelect.Rows)
}

func TestMetabaseDataPermissionsInsertSelectWithCaseExists(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	setup := []string{
		`CREATE TABLE permissions_group (id INT PRIMARY KEY, name VARCHAR(255))`,
		`CREATE TABLE metabase_database (id INT PRIMARY KEY)`,
		`CREATE TABLE permissions (id INT PRIMARY KEY, object VARCHAR(254), group_id INT)`,
		`CREATE TABLE data_permissions (group_id INT, perm_type VARCHAR(64), db_id INT, perm_value VARCHAR(64))`,
		`INSERT INTO permissions_group (id, name) VALUES (1, 'All Users'), (2, 'Administrators')`,
		`INSERT INTO metabase_database (id) VALUES (7)`,
	}
	for i, s := range setup {
		if _, err := coord.ExecuteSessionSQL("s1", s); err != nil {
			t.Fatalf("setup %d failed: %v", i, err)
		}
	}

	// Shape of Metabase migration v50.2024-01-10T03:27:30: NOT EXISTS conjunct plus
	// CASE WHEN [NOT] EXISTS (...) used as a boolean condition in the same WHERE.
	q := `INSERT INTO data_permissions (group_id, perm_type, db_id, perm_value)
SELECT pg.id, 'perms/data-access', md.id,
       CASE WHEN EXISTS (SELECT 1 FROM permissions p WHERE p.group_id = pg.id AND p.object = concat('/db/', md.id, '/')) THEN 'unrestricted'
            WHEN NOT EXISTS (SELECT 1 FROM permissions p WHERE p.group_id = pg.id AND p.object LIKE concat('/db/', md.id, '/schema/%')) THEN 'no-self-service'
       END
FROM permissions_group pg
CROSS JOIN metabase_database md
WHERE pg.name != 'Administrators'
  AND NOT EXISTS (SELECT 1 FROM data_permissions dp WHERE dp.group_id = pg.id AND dp.db_id = md.id AND dp.perm_type = 'perms/data-access')
  AND CASE
        WHEN EXISTS (SELECT 1 FROM permissions p WHERE p.group_id = pg.id AND p.object = concat('/db/', md.id, '/')) THEN TRUE
        WHEN NOT EXISTS (SELECT 1 FROM permissions p WHERE p.group_id = pg.id AND p.object LIKE concat('/db/', md.id, '/schema/%')) THEN TRUE
        ELSE FALSE
      END`
	if _, err := coord.ExecuteSessionSQL("s1", q); err != nil {
		t.Fatalf("INSERT ... SELECT with CASE WHEN EXISTS failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL("s1", `SELECT group_id, perm_value FROM data_permissions`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0]["group_id"]) != "1" || fmt.Sprint(res.Rows[0]["perm_value"]) != "no-self-service" {
		t.Fatalf("unexpected rows: %+v", res.Rows)
	}
}

func TestMetabaseInsertWithCTESelect(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	for _, s := range []string{
		`CREATE TABLE data_permissions (group_id INT, perm_type VARCHAR(64), db_id INT, perm_value VARCHAR(64))`,
		`INSERT INTO data_permissions (group_id, perm_type, db_id, perm_value) VALUES (1, 'perms/view-data', 5, 'unrestricted')`,
	} {
		if _, err := coord.ExecuteSessionSQL("s1", s); err != nil {
			t.Fatal(err)
		}
	}

	q := `INSERT INTO data_permissions (group_id, perm_type, db_id, perm_value)
WITH ConsistentPermissions AS (
  SELECT group_id, db_id, MIN(perm_value) AS common_value
  FROM data_permissions
  WHERE perm_type = 'perms/view-data'
  GROUP BY group_id, db_id
  HAVING COUNT(DISTINCT perm_value) = 1
)
SELECT cp.group_id, 'perms/view-data-db', cp.db_id, cp.common_value
FROM ConsistentPermissions cp`
	if _, err := coord.ExecuteSessionSQL("s1", q); err != nil {
		t.Fatalf("INSERT ... WITH ... SELECT failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL("s1", `SELECT perm_value FROM data_permissions WHERE perm_type = 'perms/view-data-db'`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0]["perm_value"]) != "unrestricted" {
		t.Fatalf("unexpected rows: %+v", res.Rows)
	}
}

func TestMetabaseDeleteTupleInSubquery(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	setup := []string{
		`CREATE TABLE data_permissions (group_id INT, perm_type VARCHAR(64), db_id INT, table_id INT, perm_value VARCHAR(64))`,
		`INSERT INTO data_permissions (group_id, perm_type, db_id, table_id, perm_value) VALUES (1, 'perms/view-data', 5, NULL, 'unrestricted')`,
		`INSERT INTO data_permissions (group_id, perm_type, db_id, table_id, perm_value) VALUES (1, 'perms/view-data', 5, 10, 'unrestricted')`,
		`INSERT INTO data_permissions (group_id, perm_type, db_id, table_id, perm_value) VALUES (2, 'perms/view-data', 5, 10, 'unrestricted')`,
	}
	for i, s := range setup {
		if _, err := coord.ExecuteSessionSQL("s1", s); err != nil {
			t.Fatalf("setup %d failed: %v", i, err)
		}
	}

	delSQL := `DELETE FROM data_permissions
WHERE (group_id, db_id) IN (
  SELECT group_id, db_id
  FROM data_permissions
  WHERE table_id IS NULL AND perm_type = 'perms/view-data'
)
AND perm_type = 'perms/view-data'
AND table_id IS NOT NULL`
	if _, err := coord.ExecuteSessionSQL("s1", delSQL); err != nil {
		t.Fatalf("DELETE tuple IN failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL("s1", `SELECT group_id, table_id FROM data_permissions ORDER BY group_id`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 remaining rows, got %+v", res.Rows)
	}
}

func TestMetabaseCollectionArchivedDirectly(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	setup := []string{
		`CREATE TABLE collection (id INT PRIMARY KEY, location VARCHAR(255), archived BOOLEAN, archived_directly BOOLEAN)`,
		`INSERT INTO collection (id, location, archived, archived_directly) VALUES (1, '/', false, true), (2, '/1/', true, true), (3, '/1/2/', true, true)`,
	}
	for i, s := range setup {
		if _, err := coord.ExecuteSessionSQL("s1", s); err != nil {
			t.Fatalf("setup %d failed: %v", i, err)
		}
	}

	q := `WITH CollectionWithParentID AS (
  SELECT
    id,
    archived,
    CASE
      WHEN location = '/' THEN NULL
      ELSE RIGHT(TRIM(TRAILING '/' FROM location), POSITION('/' IN REVERSE(TRIM(TRAILING '/' FROM location))) - 1)::INTEGER
    END AS parent_id
  FROM collection
)
UPDATE collection c
SET archived_directly = (
  cp.parent_id IS NULL
  OR NOT EXISTS (
    SELECT 1
    FROM CollectionWithParentID pp
    WHERE pp.id = cp.parent_id
    AND pp.archived = true
  )
)
FROM CollectionWithParentID cp
WHERE c.id = cp.id`
	if _, err := coord.ExecuteSessionSQL("s1", q); err != nil {
		t.Fatalf("CTE UPDATE FROM failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL("s1", `SELECT id, archived_directly FROM collection ORDER BY id`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	t.Logf("rows=%+v", res.Rows)
}

func TestMetabaseUpdateAliasCorrelatedExists(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	setup := []string{
		`CREATE TABLE data_permissions (id INT PRIMARY KEY, group_id INT, db_id INT, table_id INT, perm_type VARCHAR(64), perm_value VARCHAR(64))`,
		`INSERT INTO data_permissions (id, group_id, db_id, table_id, perm_type, perm_value) VALUES (1, 1, 5, 10, 'perms/download-results', 'full')`,
		`INSERT INTO data_permissions (id, group_id, db_id, table_id, perm_type, perm_value) VALUES (2, 1, 5, 10, 'perms/view-data', 'blocked')`,
	}
	for i, s := range setup {
		if _, err := coord.ExecuteSessionSQL("s1", s); err != nil {
			t.Fatalf("setup %d failed: %v", i, err)
		}
	}

	q := `UPDATE data_permissions as update_dp SET perm_value = 'no' WHERE update_dp.perm_type = 'perms/download-results'
  AND update_dp.perm_value <> 'no'
  AND EXISTS (
    SELECT 1 FROM data_permissions as dp
    WHERE dp.group_id = update_dp.group_id
      AND dp.db_id = update_dp.db_id
      AND dp.table_id = update_dp.table_id
      AND dp.perm_type = 'perms/view-data'
      AND dp.perm_value = 'blocked'
  )`
	if _, err := coord.ExecuteSessionSQL("s1", q); err != nil {
		t.Fatalf("UPDATE AS alias with correlated EXISTS failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL("s1", `SELECT perm_value FROM data_permissions WHERE id = 1`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0]["perm_value"]) != "no" {
		t.Fatalf("expected perm_value='no', got %+v", res.Rows)
	}
}

func TestMetabaseWindowCaseOrderBy(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	setup := []string{
		`CREATE TABLE metabase_table (id INT PRIMARY KEY, db_id INT, schema VARCHAR(64), name VARCHAR(64), active BOOLEAN, created_at INT, is_defective_duplicate BOOLEAN)`,
		`INSERT INTO metabase_table (id, db_id, schema, name, active, created_at, is_defective_duplicate) VALUES (1, 1, 'public', 't', true, 100, false), (2, 1, 'public', 't', false, 200, false)`,
	}
	for i, s := range setup {
		if _, err := coord.ExecuteSessionSQL("s1", s); err != nil {
			t.Fatalf("setup %d failed: %v", i, err)
		}
	}

	q := `UPDATE metabase_table mt SET is_defective_duplicate = TRUE WHERE mt.id IN ( SELECT id FROM ( SELECT mt.id, ROW_NUMBER() OVER ( PARTITION BY mt.db_id, COALESCE(mt.schema, ''), mt.name ORDER BY CASE WHEN mt.active THEN 0 ELSE 1 END, mt.created_at ) AS row_num FROM metabase_table mt ) x WHERE x.row_num > 1 )`
	if _, err := coord.ExecuteSessionSQL("s1", q); err != nil {
		t.Fatalf("UPDATE window derived table failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL("s1", `SELECT id, is_defective_duplicate FROM metabase_table ORDER BY id`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	t.Logf("rows=%+v", res.Rows)
}

func TestMetabasePermissionsInsertSelect(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	stmts := []string{
		`CREATE TABLE public.permissions_group (id integer NOT NULL, name character varying(255) NOT NULL);`,
		`ALTER TABLE public.permissions_group ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (SEQUENCE NAME public.permissions_group_id_seq START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1);`,
		`ALTER TABLE ONLY public.permissions_group ADD CONSTRAINT permissions_group_pkey PRIMARY KEY (id);`,
		`--
-- Name: permissions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.permissions (
    id integer NOT NULL,
    object character varying(254) NOT NULL,
    group_id integer NOT NULL
);`,
		`--
-- Name: permissions_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.permissions ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.permissions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);`,
		`ALTER TABLE ONLY public.permissions ADD CONSTRAINT permissions_group_id_object_key UNIQUE (group_id, object);`,
		`ALTER TABLE ONLY public.permissions ADD CONSTRAINT permissions_pkey PRIMARY KEY (id);`,
		`INSERT INTO public.permissions_group (name) VALUES ('All Users'), ('Administrators');`,
		`-- v43.00-006;
INSERT INTO public.permissions (group_id, object) SELECT
  admin_group.id AS group_id,
  '/' AS object
FROM (
  SELECT id
  FROM public.permissions_group
  WHERE name = 'Administrators'
) admin_group;`,
	}
	for i, s := range stmts {
		if _, err := coord.ExecuteSessionSQL("s1", s); err != nil {
			t.Fatalf("stmt %d failed: %v\nSQL: %s", i, err, s)
		}
	}
}

func TestMetabasePgSettingsMaxIndexKeys(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	res, err := coord.ExecuteSessionSQL("s1", `SELECT setting FROM pg_catalog.pg_settings WHERE name='max_index_keys'`)
	if err != nil {
		t.Fatalf("pg_settings query failed: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0]["setting"]) != "32" {
		t.Fatalf("expected max_index_keys=32, got %+v", res.Rows)
	}
}

func TestMetabaseDropAndRecreateConstraint(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	stmts := []string{
		`CREATE TABLE parent_tbl (id INT PRIMARY KEY);`,
		`CREATE TABLE child_tbl (id INT PRIMARY KEY, model_id INT, CONSTRAINT fk_action_model_id FOREIGN KEY (model_id) REFERENCES parent_tbl(id));`,
		`ALTER TABLE child_tbl DROP CONSTRAINT fk_action_model_id;`,
		`ALTER TABLE child_tbl ADD CONSTRAINT fk_action_model_id FOREIGN KEY (model_id) REFERENCES parent_tbl(id);`,
		`ALTER TABLE child_tbl ADD CONSTRAINT chk_model_pos CHECK (model_id >= 0);`,
		`ALTER TABLE child_tbl DROP CONSTRAINT chk_model_pos;`,
		`ALTER TABLE child_tbl ADD CONSTRAINT chk_model_pos CHECK (model_id >= 0);`,
	}
	for i, s := range stmts {
		if _, err := coord.ExecuteSessionSQL("s1", s); err != nil {
			t.Fatalf("stmt %d failed: %v\nSQL: %s", i, err, s)
		}
	}
}

