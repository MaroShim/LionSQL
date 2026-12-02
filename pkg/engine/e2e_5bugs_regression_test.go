package engine

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestE2E_RegressionFixes(t *testing.T) {
	coord, cleanup := setupTestCoord(t)
	defer cleanup()

	// 1. OrderBy reserved keyword column name ("order")
	t.Run("OrderByReservedKeywordQuoted", func(t *testing.T) {
		if _, err := coord.ExecuteSQL(`CREATE TABLE auth_strat (id INT PRIMARY KEY, "order" INT, name VARCHAR(50));`); err != nil {
			t.Fatalf("CREATE TABLE failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`INSERT INTO auth_strat (id, "order", name) VALUES (1, 20, 'b'), (2, 10, 'a');`); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
		res, err := coord.ExecuteSQL(`SELECT "auth_strat".* FROM "auth_strat" ORDER BY "order" ASC;`)
		if err != nil {
			t.Fatalf("ORDER BY quoted reserved keyword failed: %v", err)
		}
		if len(res.Rows) != 2 || res.Rows[0]["name"] != "a" || res.Rows[1]["name"] != "b" {
			t.Fatalf("unexpected rows: %+v", res.Rows)
		}
	})

	// 2. AggregateIterator MIN/MAX without COUNT/SUM/AVG (needCounts init)
	t.Run("AggregateMinMaxOnly", func(t *testing.T) {
		if _, err := coord.ExecuteSQL(`CREATE TABLE knex_mig (id INT PRIMARY KEY, batch INT);`); err != nil {
			t.Fatalf("CREATE TABLE failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`INSERT INTO knex_mig (id, batch) VALUES (1, 3), (2, 7), (3, 5);`); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
		res, err := coord.ExecuteSQL(`SELECT MAX("batch") AS max_batch, MIN("batch") AS min_batch FROM "knex_mig";`)
		if err != nil {
			t.Fatalf("MAX/MIN failed: %v", err)
		}
		if len(res.Rows) != 1 || res.Rows[0]["max_batch"] != int64(7) || res.Rows[0]["min_batch"] != int64(3) {
			t.Fatalf("unexpected MAX/MIN result: %+v", res.Rows)
		}
	})

	// 3. ExecutePointLookup with table.* wildcard projection
	t.Run("PointLookupTableWildcard", func(t *testing.T) {
		if _, err := coord.ExecuteSQL(`CREATE TABLE locales_tbl (code VARCHAR(10) PRIMARY KEY, name VARCHAR(50));`); err != nil {
			t.Fatalf("CREATE TABLE failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`INSERT INTO locales_tbl (code, name) VALUES ('en', 'English');`); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
		res, err := coord.ExecutePointLookup("pg-test", "locales_tbl", storage.StringValue("en"), []string{`"locales_tbl".*`})
		if err != nil {
			t.Fatalf("ExecutePointLookup table.* failed: %v", err)
		}
		if len(res.Rows) != 1 || res.Rows[0]["name"] != "English" {
			t.Fatalf("unexpected PointLookup result: %+v", res.Rows)
		}
	})

	// 4. Gitea TDS GetUserOrgsList derived table query
	t.Run("GiteaTDS_GetUserOrgsList", func(t *testing.T) {
		for _, ddl := range []string{
			`CREATE TABLE [user] (id INT PRIMARY KEY, name VARCHAR(50), full_name VARCHAR(50), visibility INT, avatar VARCHAR(50), avatar_email VARCHAR(50), use_custom_avatar INT, type INT);`,
			`CREATE TABLE [team] (id INT PRIMARY KEY, org_id INT);`,
			`CREATE TABLE [team_user] (id INT PRIMARY KEY, team_id INT, uid INT);`,
			`CREATE TABLE [repository] (id INT PRIMARY KEY, owner_id INT, is_private INT);`,
			`CREATE TABLE [access] (id INT PRIMARY KEY, repo_id INT, user_id INT, mode INT);`,
			`CREATE TABLE [team_repo] (id INT PRIMARY KEY, team_id INT, repo_id INT);`,
			`CREATE TABLE [org_user] (id INT PRIMARY KEY, org_id INT, uid INT);`,
		} {
			if _, err := coord.ExecuteSQL(ddl); err != nil {
				t.Fatalf("DDL %q failed: %v", ddl, err)
			}
		}
		q := `SELECT [user].id,[user].name,[user].full_name,[user].visibility,[user].avatar,[user].avatar_email,[user].use_custom_avatar, count(distinct repo_id) as org_count FROM [user] INNER JOIN [team] ON [team].org_id = [user].id INNER JOIN [team_user] ON [team].id = [team_user].team_id LEFT JOIN (SELECT id as repo_id, owner_id as repo_owner_id FROM repository WHERE ([repository].is_private=0 AND [repository].owner_id NOT IN (SELECT id FROM [user] WHERE type=1 AND visibility IN (2))) OR [repository].id IN (SELECT repo_id FROM [access] WHERE [access].user_id=1 AND [access].mode>0) OR [repository].id IN (SELECT [team_repo].repo_id FROM team_repo INNER JOIN team_user ON [team_user].team_id = [team_repo].team_id WHERE [team_user].uid=1) OR [repository].owner_id=1 OR ([repository].is_private=0 AND [repository].owner_id IN (SELECT [org_user].org_id FROM org_user WHERE [org_user].uid=1))) [repository] ON [repository].repo_owner_id = [team].org_id WHERE ([team_user].uid = 1) GROUP BY [user].id,[user].name,[user].full_name,[user].visibility,[user].avatar,[user].avatar_email,[user].use_custom_avatar ORDER BY [user].[name] ASC`
		res, err := coord.ExecuteSessionSQL("tds-gitea", q)
		if err != nil {
			t.Fatalf("Gitea GetUserOrgsList failed: %v", err)
		}
		_ = res
	})

	// 5. Gitea TDS unquoted `next` column name in WHERE clause
	t.Run("UnquotedNextColumnInWhere", func(t *testing.T) {
		if _, err := coord.ExecuteSQL(`CREATE TABLE [action_schedule_spec] ([id] INT PRIMARY KEY, [next] BIGINT);`); err != nil {
			t.Fatalf("CREATE TABLE failed: %v", err)
		}
		res, err := coord.ExecuteSessionSQL("tds-gitea", `SELECT [id], [next] FROM [action_schedule_spec] WHERE next<=1796207197 ORDER BY [id] DESC OFFSET 0 ROWS FETCH NEXT 50 ROWS ONLY`)
		if err != nil {
			t.Fatalf("SELECT with unquoted next column failed: %v", err)
		}
		_ = res
	})
}
