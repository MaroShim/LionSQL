package engine_test

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func TestLogicalNamespace_Stage1_DatabaseIsolation(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	// 1. Default DB (master): create employees(id, name) and insert Alice
	if _, err := coord.ExecuteSessionSQL("sess-main", `
		CREATE TABLE employees (id INT PRIMARY KEY, name VARCHAR(50));
		INSERT INTO employees (id, name) VALUES (1, 'Alice');
	`); err != nil {
		t.Fatalf("default DB setup failed: %v", err)
	}

	// 2. Create isolated logical database and switch to it
	if _, err := coord.ExecuteSessionSQL("sess-test", `
		CREATE DATABASE grove_p1_test;
		USE grove_p1_test;
	`); err != nil {
		t.Fatalf("CREATE DATABASE / USE failed: %v", err)
	}

	// Duplicate CREATE DATABASE without IF NOT EXISTS must fail; with IF NOT EXISTS must succeed
	if _, err := coord.ExecuteSessionSQL("sess-test", `CREATE DATABASE grove_p1_test;`); err == nil {
		t.Fatalf("expected error on duplicate CREATE DATABASE")
	}
	if _, err := coord.ExecuteSessionSQL("sess-test", `CREATE DATABASE IF NOT EXISTS grove_p1_test;`); err != nil {
		t.Fatalf("CREATE DATABASE IF NOT EXISTS failed: %v", err)
	}

	// 3. Create employees with DIFFERENT schema in grove_p1_test -> zero collision
	if _, err := coord.ExecuteSessionSQL("sess-test", `
		CREATE TABLE departments (id INT PRIMARY KEY, title VARCHAR(50));
		CREATE TABLE employees (id INT PRIMARY KEY, employee_number VARCHAR(50), dept_id INT);
		INSERT INTO departments (id, title) VALUES (10, 'Engineering');
		INSERT INTO employees (id, employee_number, dept_id) VALUES (1, 'EMP-001', 10);
	`); err != nil {
		t.Fatalf("isolated DB DDL/DML failed: %v", err)
	}

	// 4. Verify PK-bypass & JOIN in isolated DB
	resPK, err := coord.ExecuteSessionSQL("sess-test", `SELECT employee_number FROM employees WHERE id = 1;`)
	if err != nil || len(resPK.Rows) != 1 || resPK.Rows[0]["employee_number"] != "EMP-001" {
		t.Fatalf("isolated DB PK lookup failed: err=%v rows=%+v", err, resPK)
	}

	resJoin, err := coord.ExecuteSessionSQL("sess-test", `
		SELECT e.employee_number, d.title
		FROM employees e
		JOIN departments d ON e.dept_id = d.id
		WHERE e.id = 1;
	`)
	if err != nil || len(resJoin.Rows) != 1 || resJoin.Rows[0]["title"] != "Engineering" {
		t.Fatalf("isolated DB JOIN failed: err=%v rows=%+v", err, resJoin)
	}

	// 5. Update & Delete in isolated DB must not touch default DB
	if _, err := coord.ExecuteSessionSQL("sess-test", `UPDATE employees SET employee_number = 'EMP-999' WHERE id = 1;`); err != nil {
		t.Fatalf("isolated DB UPDATE failed: %v", err)
	}

	// 6. Verify default DB employees is completely untouched
	resMain, err := coord.ExecuteSessionSQL("sess-main", `SELECT name FROM employees WHERE id = 1;`)
	if err != nil || len(resMain.Rows) != 1 || resMain.Rows[0]["name"] != "Alice" {
		t.Fatalf("default DB employees corrupted: err=%v rows=%+v", err, resMain)
	}

	// 7. Explicit 3-tier reference from default DB
	res3Tier, err := coord.ExecuteSessionSQL("sess-main", `SELECT employee_number FROM grove_p1_test.dbo.employees WHERE id = 1;`)
	if err != nil || len(res3Tier.Rows) != 1 || res3Tier.Rows[0]["employee_number"] != "EMP-999" {
		t.Fatalf("3-tier reference failed: err=%v rows=%+v", err, res3Tier)
	}

	// 8. DROP DATABASE removes isolated tables but preserves default DB
	if _, err := coord.ExecuteSessionSQL("sess-main", `DROP DATABASE grove_p1_test;`); err != nil {
		t.Fatalf("DROP DATABASE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("sess-main", `SELECT * FROM grove_p1_test.dbo.departments;`); err == nil {
		t.Fatalf("expected error querying dropped database table")
	}
	resMainAfter, err := coord.ExecuteSessionSQL("sess-main", `SELECT name FROM employees WHERE id = 1;`)
	if err != nil || len(resMainAfter.Rows) != 1 || resMainAfter.Rows[0]["name"] != "Alice" {
		t.Fatalf("default DB affected by DROP DATABASE: err=%v rows=%+v", err, resMainAfter)
	}
}

func TestLogicalNamespace_Stage2_CatalogMetadataIsolation(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("sess-main", `
		CREATE TABLE employees (id INT PRIMARY KEY, name VARCHAR(50));
		CREATE TABLE main_only (id INT PRIMARY KEY);
	`); err != nil {
		t.Fatalf("default DB setup failed: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL("sess-test", `
		CREATE DATABASE meta_iso_db;
		USE meta_iso_db;
		CREATE TABLE departments (id INT PRIMARY KEY, title VARCHAR(50));
		CREATE TABLE employees (id INT PRIMARY KEY, employee_number VARCHAR(50));
	`); err != nil {
		t.Fatalf("isolated DB setup failed: %v", err)
	}

	collectCol := func(res *engine.QueryResult, keys ...string) map[string]bool {
		out := make(map[string]bool)
		for _, r := range res.Rows {
			for _, k := range keys {
				if v, ok := r[k]; ok && v != nil {
					out[v.(string)] = true
					break
				}
			}
		}
		return out
	}

	// 1. SHOW TABLES isolation + DisplayName
	resShowIso, err := coord.ExecuteSessionSQL("sess-test", `SHOW TABLES;`)
	if err != nil {
		t.Fatalf("SHOW TABLES (isolated) failed: %v", err)
	}
	isoTables := collectCol(resShowIso, "Tables_in_meta_iso_db")
	if !isoTables["departments"] || !isoTables["employees"] || isoTables["main_only"] {
		t.Fatalf("unexpected SHOW TABLES in isolated DB: %v", isoTables)
	}
	for k := range isoTables {
		if strings.HasPrefix(k, "__db_") {
			t.Fatalf("internal prefix leaked in SHOW TABLES: %s", k)
		}
	}

	resShowMain, err := coord.ExecuteSessionSQL("sess-main", `SHOW TABLES;`)
	if err != nil {
		t.Fatalf("SHOW TABLES (main) failed: %v", err)
	}
	mainTables := collectCol(resShowMain, resShowMain.Columns...)
	if !mainTables["employees"] || !mainTables["main_only"] || mainTables["departments"] {
		t.Fatalf("unexpected SHOW TABLES in main DB: %v", mainTables)
	}

	// 2. SHOW DATABASES includes meta_iso_db
	resDBs, err := coord.ExecuteSessionSQL("sess-main", `SHOW DATABASES;`)
	if err != nil {
		t.Fatalf("SHOW DATABASES failed: %v", err)
	}
	dbs := collectCol(resDBs, "Database")
	if !dbs["meta_iso_db"] {
		t.Fatalf("expected meta_iso_db in SHOW DATABASES, got: %v", dbs)
	}

	// 3. information_schema.tables & information_schema.columns
	resISTIso, err := coord.ExecuteSessionSQL("sess-test", `SELECT table_name FROM information_schema.tables;`)
	if err != nil {
		t.Fatalf("information_schema.tables (isolated) failed: %v", err)
	}
	istIso := collectCol(resISTIso, "table_name")
	if !istIso["departments"] || !istIso["employees"] || istIso["main_only"] {
		t.Fatalf("unexpected information_schema.tables in isolated DB: %v", istIso)
	}

	resISCIso, err := coord.ExecuteSessionSQL("sess-test", `SELECT column_name FROM information_schema.columns WHERE table_name = 'employees';`)
	if err != nil {
		t.Fatalf("information_schema.columns (isolated) failed: %v", err)
	}
	iscIso := collectCol(resISCIso, "column_name")
	if !iscIso["id"] || !iscIso["employee_number"] || iscIso["name"] {
		t.Fatalf("unexpected information_schema.columns in isolated DB: %v", iscIso)
	}

	resISCMain, err := coord.ExecuteSessionSQL("sess-main", `SELECT column_name FROM information_schema.columns WHERE table_name = 'employees';`)
	if err != nil {
		t.Fatalf("information_schema.columns (main) failed: %v", err)
	}
	iscMain := collectCol(resISCMain, "column_name")
	if !iscMain["id"] || !iscMain["name"] || iscMain["employee_number"] {
		t.Fatalf("unexpected information_schema.columns in main DB: %v", iscMain)
	}

	// 4. sys.tables
	resSysIso, err := coord.ExecuteSessionSQL("sess-test", `SELECT name FROM sys.tables;`)
	if err != nil {
		t.Fatalf("sys.tables (isolated) failed: %v", err)
	}
	sysIso := collectCol(resSysIso, "name")
	if !sysIso["departments"] || !sysIso["employees"] || sysIso["main_only"] {
		t.Fatalf("unexpected sys.tables in isolated DB: %v", sysIso)
	}

	// 5. sp_tables, sp_columns, sp_pkeys
	resSpTbl, err := coord.ExecuteSessionSQL("sess-test", `EXEC sp_tables;`)
	if err != nil {
		t.Fatalf("sp_tables failed: %v", err)
	}
	spTbls := collectCol(resSpTbl, "TABLE_NAME")
	if !spTbls["departments"] || !spTbls["employees"] || spTbls["main_only"] {
		t.Fatalf("unexpected sp_tables in isolated DB: %v", spTbls)
	}

	resSpCol, err := coord.ExecuteSessionSQL("sess-test", `EXEC sp_columns 'employees';`)
	if err != nil {
		t.Fatalf("sp_columns failed: %v", err)
	}
	spCols := collectCol(resSpCol, "COLUMN_NAME")
	if !spCols["id"] || !spCols["employee_number"] || spCols["name"] {
		t.Fatalf("unexpected sp_columns in isolated DB: %v", spCols)
	}

	resSpPK, err := coord.ExecuteSessionSQL("sess-test", `EXEC sp_pkeys 'employees';`)
	if err != nil {
		t.Fatalf("sp_pkeys failed: %v", err)
	}
	if len(resSpPK.Rows) != 1 || resSpPK.Rows[0]["TABLE_NAME"] != "employees" || resSpPK.Rows[0]["COLUMN_NAME"] != "id" {
		t.Fatalf("unexpected sp_pkeys in isolated DB: %+v", resSpPK.Rows)
	}
}

func TestLogicalNamespace_Stage3_CrossDBSelectJoinAndFKGuard(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("memengine open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("s_stage3", `
		CREATE DATABASE db1;
		CREATE DATABASE db2;
		USE db1;
		CREATE TABLE dbo.users (id INT PRIMARY KEY, name VARCHAR(50));
		INSERT INTO dbo.users VALUES (1, 'Alice'), (2, 'Bob');
		USE db2;
		CREATE TABLE dbo.orders (oid INT PRIMARY KEY, uid INT, amount INT);
		INSERT INTO dbo.orders VALUES (10, 1, 500), (11, 2, 300);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. Cross-DB SELECT / JOIN
	res, err := coord.ExecuteSessionSQL("s_stage3", `
		SELECT o.oid, u.name, o.amount
		FROM db2.dbo.orders o
		JOIN db1.dbo.users u ON o.uid = u.id
		ORDER BY o.oid;
	`)
	if err != nil {
		t.Fatalf("cross-DB SELECT/JOIN failed: %v", err)
	}
	if len(res.Rows) != 2 || res.Rows[0]["name"] != "Alice" || res.Rows[1]["name"] != "Bob" {
		t.Fatalf("unexpected cross-DB join rows: %+v", res.Rows)
	}

	// 2. Cross-DB FOREIGN KEY guard (CREATE TABLE) -> Msg 1763
	if _, err := coord.ExecuteSessionSQL("s_stage3", `
		USE db2;
		CREATE TABLE dbo.cross_fk_bad (
			id INT PRIMARY KEY,
			uid INT REFERENCES db1.dbo.users(id)
		);
	`); err == nil || !strings.Contains(err.Error(), "Msg 1763") {
		t.Fatalf("expected Msg 1763 for cross-DB FK in CREATE TABLE, got: %v", err)
	}

	// 3. Cross-DB FOREIGN KEY guard (ALTER TABLE ADD FOREIGN KEY) -> Msg 1763
	if _, err := coord.ExecuteSessionSQL("s_stage3", `
		USE db2;
		ALTER TABLE dbo.orders ADD CONSTRAINT fk_cross FOREIGN KEY (uid) REFERENCES db1.dbo.users(id);
	`); err == nil || !strings.Contains(err.Error(), "Msg 1763") {
		t.Fatalf("expected Msg 1763 for cross-DB FK in ALTER TABLE, got: %v", err)
	}

	// 4. Same-DB FOREIGN KEY (3-tier explicit db2.dbo.orders_local) -> succeeds
	if _, err := coord.ExecuteSessionSQL("s_stage3", `
		USE db2;
		CREATE TABLE dbo.same_db_fk_ok (
			id INT PRIMARY KEY,
			oid INT REFERENCES db2.dbo.orders(oid)
		);
	`); err != nil {
		t.Fatalf("expected same-DB 3-tier FK to succeed, got: %v", err)
	}
}
