package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestThreeTierNamespace_CompositeKeyParity(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	sessID := "three-tier-parity"

	for _, q := range []string{
		`CREATE DATABASE SalesDB`,
		`CREATE DATABASE AuthDB`,
	} {
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("%q failed: %v", q, err)
		}
	}

	t.Run("CrossDB_SameTableName_CRUD_Index_And_Join", func(t *testing.T) {
		stmts := []string{
			`CREATE TABLE SalesDB.dbo.users (id INT PRIMARY KEY, name VARCHAR(50))`,
			`CREATE TABLE AuthDB.dbo.users (id INT PRIMARY KEY, role VARCHAR(50))`,
			`INSERT INTO SalesDB.dbo.users (id, name) VALUES (1, 'Alice')`,
			`INSERT INTO AuthDB.dbo.users (id, role) VALUES (1, 'admin')`,
			`CREATE INDEX idx_sales_users_name ON SalesDB.dbo.users (name)`,
			`UPDATE SalesDB.dbo.users SET name = 'AliceUpdated' WHERE id = 1`,
		}
		for _, q := range stmts {
			if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
				t.Fatalf("SQL failed %q: %v", q, err)
			}
		}

		resSales, err := coord.ExecuteSessionSQL(sessID, `SELECT name FROM SalesDB.dbo.users WHERE id = 1`)
		if err != nil || len(resSales.Rows) != 1 || resSales.Rows[0]["name"] != "AliceUpdated" {
			t.Fatalf("SalesDB.dbo.users mismatch: res=%+v err=%v", resSales, err)
		}

		resAuth, err := coord.ExecuteSessionSQL(sessID, `SELECT role FROM AuthDB.dbo.users WHERE id = 1`)
		if err != nil || len(resAuth.Rows) != 1 || resAuth.Rows[0]["role"] != "admin" {
			t.Fatalf("AuthDB.dbo.users mismatch: res=%+v err=%v", resAuth, err)
		}

		resJoin, err := coord.ExecuteSessionSQL(sessID, `SELECT s.name, a.role FROM SalesDB.dbo.users s JOIN AuthDB.dbo.users a ON s.id = a.id`)
		if err != nil || len(resJoin.Rows) != 1 {
			t.Fatalf("cross-DB JOIN failed: res=%+v err=%v", resJoin, err)
		}
	})

	t.Run("UseDB_1_2_3_Tier_Consistency", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sessID, `USE SalesDB`); err != nil {
			t.Fatalf("USE SalesDB failed: %v", err)
		}
		for _, q := range []string{
			`SELECT name FROM users WHERE id = 1`,
			`SELECT name FROM dbo.users WHERE id = 1`,
			`SELECT name FROM [SalesDB].[dbo].[users] WHERE id = 1`,
			`SELECT name FROM public.users WHERE id = 1`,
		} {
			res, err := coord.ExecuteSessionSQL(sessID, q)
			if err != nil || len(res.Rows) != 1 || res.Rows[0]["name"] != "AliceUpdated" {
				t.Fatalf("after USE SalesDB, %q failed: res=%+v err=%v", q, res, err)
			}
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `USE master`); err != nil {
			t.Fatalf("USE master failed: %v", err)
		}
	})

	t.Run("DefaultDB_3Tier_AlterTruncateAndDrop_Isolation", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sessID, `ALTER TABLE AuthDB.dbo.users ADD email VARCHAR(64)`); err != nil {
			t.Fatalf("ALTER TABLE AuthDB.dbo.users failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `UPDATE AuthDB.dbo.users SET email = 'a@b.c' WHERE id = 1`); err != nil {
			t.Fatalf("UPDATE AuthDB.dbo.users email failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `DELETE FROM AuthDB.dbo.users WHERE id = 1`); err != nil {
			t.Fatalf("DELETE FROM AuthDB.dbo.users failed: %v", err)
		}
		if resSales, err := coord.ExecuteSessionSQL(sessID, `SELECT name FROM SalesDB.dbo.users WHERE id = 1`); err != nil || len(resSales.Rows) != 1 {
			t.Fatalf("DELETE on AuthDB affected SalesDB: res=%+v err=%v", resSales, err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `DROP INDEX idx_sales_users_name ON SalesDB.dbo.users`); err != nil {
			t.Fatalf("DROP INDEX on SalesDB.dbo.users failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `TRUNCATE TABLE AuthDB.dbo.users`); err != nil {
			t.Fatalf("TRUNCATE TABLE AuthDB.dbo.users failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `DROP TABLE AuthDB.dbo.users`); err != nil {
			t.Fatalf("DROP TABLE AuthDB.dbo.users failed: %v", err)
		}
		if resSales2, err := coord.ExecuteSessionSQL(sessID, `SELECT name FROM SalesDB.dbo.users WHERE id = 1`); err != nil || len(resSales2.Rows) != 1 {
			t.Fatalf("DROP TABLE AuthDB.dbo.users broke SalesDB.dbo.users: res=%+v err=%v", resSales2, err)
		}
	})

	t.Run("DefaultDB_3Tier_View_And_InsertSelect", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE SalesDB.dbo.users_bak (id INT PRIMARY KEY, name VARCHAR(50))`); err != nil {
			t.Fatalf("CREATE TABLE users_bak failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `INSERT INTO SalesDB.dbo.users_bak (id, name) SELECT id, name FROM SalesDB.dbo.users`); err != nil {
			t.Fatalf("INSERT INTO 3-tier SELECT FROM 3-tier failed: %v", err)
		}
		if res, err := coord.ExecuteSessionSQL(sessID, `SELECT name FROM SalesDB.dbo.users_bak WHERE id = 1`); err != nil || len(res.Rows) != 1 || res.Rows[0]["name"] != "AliceUpdated" {
			t.Fatalf("users_bak verify failed: res=%+v err=%v", res, err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `CREATE VIEW SalesDB.dbo.v_sales_users AS SELECT id, name FROM SalesDB.dbo.users`); err != nil {
			t.Fatalf("CREATE VIEW 3-tier failed: %v", err)
		}
		if res, err := coord.ExecuteSessionSQL(sessID, `SELECT name FROM SalesDB.dbo.v_sales_users WHERE id = 1`); err != nil || len(res.Rows) != 1 {
			t.Fatalf("SELECT FROM 3-tier VIEW failed: res=%+v err=%v", res, err)
		}
		if res, err := coord.ExecuteSessionSQL(sessID, `SELECT COUNT(*) AS cnt FROM sys.views WHERE name = 'v_sales_users'`); err != nil || len(res.Rows) != 1 {
			t.Fatalf("sys.views logical name lookup failed: res=%+v err=%v", res, err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `DROP VIEW SalesDB.dbo.v_sales_users`); err != nil {
			t.Fatalf("DROP VIEW 3-tier failed: %v", err)
		}
	})

	t.Run("DefaultDB_3Tier_Subquery_And_StoredProc", func(t *testing.T) {
		if resSub, err := coord.ExecuteSessionSQL(sessID, `SELECT name FROM SalesDB.dbo.users WHERE id IN (SELECT id FROM SalesDB.dbo.users_bak)`); err != nil || len(resSub.Rows) != 1 {
			t.Fatalf("3-tier IN subquery failed: res=%+v err=%v", resSub, err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `CREATE PROCEDURE sp_read_sales_user @uid INT AS BEGIN SELECT name FROM SalesDB.dbo.users WHERE id = @uid; END`); err != nil {
			t.Fatalf("CREATE PROCEDURE reading 3-tier table failed: %v", err)
		}
		if res, err := coord.ExecuteSessionSQL(sessID, `EXEC sp_read_sales_user @uid = 1`); err != nil || len(res.Rows) != 1 || res.Rows[0]["name"] != "AliceUpdated" {
			t.Fatalf("EXEC sp_read_sales_user failed: res=%+v err=%v", res, err)
		}
	})

	t.Run("DefaultDB_3Tier_CaseAndBrackets", func(t *testing.T) {
		for _, q := range []string{
			`SELECT name FROM [SALESDB].[DBO].[USERS] WHERE id = 1`,
			`SELECT name FROM salesdb.dbo.users WHERE id = 1`,
			`SELECT name FROM "SalesDB"."dbo"."users" WHERE id = 1`,
		} {
			if res, err := coord.ExecuteSessionSQL(sessID, q); err != nil || len(res.Rows) != 1 || res.Rows[0]["name"] != "AliceUpdated" {
				t.Fatalf("case/bracket %q failed: res=%+v err=%v", q, res, err)
			}
		}
	})

	t.Run("DefaultDB_3Tier_WithExplicitMaster_Equivalence", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE default_items (id INT PRIMARY KEY, v VARCHAR(20))`); err != nil {
			t.Fatalf("CREATE TABLE default_items failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `INSERT INTO default_items (id, v) VALUES (1, 'ok')`); err != nil {
			t.Fatalf("INSERT default_items failed: %v", err)
		}
		for _, q := range []string{
			`SELECT v FROM dbo.default_items WHERE id = 1`,
			`SELECT v FROM master.dbo.default_items WHERE id = 1`,
			`SELECT v FROM [master].[dbo].[default_items] WHERE id = 1`,
		} {
			if res, err := coord.ExecuteSessionSQL(sessID, q); err != nil || len(res.Rows) != 1 || res.Rows[0]["v"] != "ok" {
				t.Fatalf("default DB equivalence %q failed: res=%+v err=%v", q, res, err)
			}
		}
	})

	t.Run("OmittedSegments_And_UseDB_View", func(t *testing.T) {
		for _, q := range []string{
			`CREATE TABLE ..omitted_db_tbl (id INT PRIMARY KEY)`,
			`INSERT INTO ..omitted_db_tbl VALUES (1)`,
			`DROP TABLE ..omitted_db_tbl`,
			`CREATE VIEW SalesDB.dbo.v_sales_direct AS SELECT id, name FROM SalesDB.dbo.users`,
		} {
			if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
				t.Fatalf("SQL failed %q: %v", q, err)
			}
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `USE SalesDB`); err != nil {
			t.Fatalf("USE SalesDB failed: %v", err)
		}
		if res, err := coord.ExecuteSessionSQL(sessID, `SELECT name FROM v_sales_direct WHERE id = 1`); err != nil || len(res.Rows) != 1 {
			t.Fatalf("SELECT unqualified view inside USE SalesDB failed: res=%+v err=%v", res, err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `DROP VIEW v_sales_direct`); err != nil {
			t.Fatalf("DROP VIEW unqualified inside USE SalesDB failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, `USE master`); err != nil {
			t.Fatalf("USE master failed: %v", err)
		}
	})
}
