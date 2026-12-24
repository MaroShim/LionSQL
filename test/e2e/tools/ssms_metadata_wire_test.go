package tools_test

import (
	"context"
	"testing"
	"time"

	"lionsql/test/e2e/harness"
)

// TestE2E_SSMSAndDBeaver_MetadataWireTypes verifies over real TDS and PGWire sockets that:
// 1. User tables appear under master, not template DBs (model/msdb/tempdb), in sys.tables (SSMS).
// 2. sys.columns boolean metadata columns (is_nullable, is_identity, is_computed) decode as native bool (BIT),
//    preventing SSMS SqlClient "String was not recognized as a valid Boolean" errors.
// 3. Beekeeper / DBeaver / DbGate introspection (information_schema, pg_catalog.pg_class hash_code_columns,
//    sys.indexes) and TOP 1000 / LIMIT-OFFSET / FETCH NEXT data-grid reads return valid typed values across both engines.
func TestE2E_SSMSAndDBeaver_MetadataWireTypes(t *testing.T) {
	storageEngines := []harness.StorageType{
		harness.StorageMemEngine,
	}
	if harness.IsWiredTigerAvailable() {
		storageEngines = append(storageEngines, harness.StorageWiredTiger)
	}

	for _, sType := range storageEngines {
		t.Run(string(sType), func(t *testing.T) {
			server := harness.StartDualServer(t, sType)
			defer server.Cleanup()

			pgDB, tdsDB := server.OpenClients(t)
			defer pgDB.Close()
			defer tdsDB.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			_, err := tdsDB.ExecContext(ctx, `
				CREATE TABLE ssms_meta_probe (
					id INT PRIMARY KEY,
					title VARCHAR(100) NOT NULL,
					is_enabled BIT NULL,
					amount DECIMAL(12,2) NOT NULL
				);
			`)
			if err != nil {
				t.Fatalf("[%s] CREATE TABLE failed: %v", sType, err)
			}
			if _, err := tdsDB.ExecContext(ctx, `CREATE INDEX idx_ssms_meta_title ON ssms_meta_probe (title);`); err != nil {
				t.Fatalf("[%s] CREATE INDEX failed: %v", sType, err)
			}
			_, err = tdsDB.ExecContext(ctx, `
				INSERT INTO ssms_meta_probe (id, title, is_enabled, amount)
				VALUES (1, 'alpha', 1, 10.50), (2, 'beta', 0, 20.25);
			`)
			if err != nil {
				t.Fatalf("[%s] INSERT failed: %v", sType, err)
			}

			tdsConn, err := tdsDB.Conn(ctx)
			if err != nil {
				t.Fatalf("[%s] tdsDB.Conn failed: %v", sType, err)
			}
			defer tdsConn.Close()

			// 1. Verify sys.tables isolates master from template DBs (USE model vs USE master, matching SSMS Object Explorer)
			countSysTables := func(dbName string) int {
				t.Helper()
				if _, err := tdsConn.ExecContext(ctx, "USE ["+dbName+"];"); err != nil {
					t.Fatalf("[%s] USE [%s] failed: %v", sType, dbName, err)
				}
				r, err := tdsConn.QueryContext(ctx, `SELECT name FROM sys.tables WHERE name = 'ssms_meta_probe';`)
				if err != nil {
					t.Fatalf("[%s] %s sys.tables query failed: %v", sType, dbName, err)
				}
				defer r.Close()
				cnt := 0
				for r.Next() {
					var tblName string
					if err := r.Scan(&tblName); err != nil {
						t.Fatalf("[%s] %s sys.tables scan failed: %v", sType, dbName, err)
					}
					cnt++
				}
				if err := r.Err(); err != nil {
					t.Fatalf("[%s] %s sys.tables rows err: %v", sType, dbName, err)
				}
				return cnt
			}

			if masterCount := countSysTables("master"); masterCount != 1 {
				t.Fatalf("[%s] expected ssms_meta_probe in master sys.tables, got count=%d", sType, masterCount)
			}
			if modelCount := countSysTables("model"); modelCount != 0 {
				t.Fatalf("[%s] expected 0 user tables in model sys.tables, got count=%d", sType, modelCount)
			}
			if _, err := tdsConn.ExecContext(ctx, `USE [master];`); err != nil {
				t.Fatalf("[%s] USE [master] failed: %v", sType, err)
			}

			// 2. Verify sys.columns boolean flags decode as native bool over TDS
			rows, err := tdsDB.QueryContext(ctx, `
				SELECT c.name, c.is_nullable, c.is_identity, c.is_computed
				FROM sys.columns c
				JOIN sys.tables t ON c.object_id = t.object_id
				WHERE t.name = 'ssms_meta_probe'
				ORDER BY c.column_id;
			`)
			if err != nil {
				t.Fatalf("[%s] sys.columns query failed: %v", sType, err)
			}
			defer rows.Close()

			colTypes, err := rows.ColumnTypes()
			if err != nil {
				t.Fatalf("[%s] ColumnTypes failed: %v", sType, err)
			}
			for _, idx := range []int{1, 2, 3} {
				if got := colTypes[idx].DatabaseTypeName(); got != "BIT" {
					t.Fatalf("[%s] sys.columns col[%d] (%s) DatabaseTypeName = %q, want BIT",
						sType, idx, colTypes[idx].Name(), got)
				}
			}

			seenCols := 0
			for rows.Next() {
				var colName string
				var isNullable, isIdentity, isComputed bool
				if err := rows.Scan(&colName, &isNullable, &isIdentity, &isComputed); err != nil {
					t.Fatalf("[%s] Scan sys.columns boolean flags failed: %v", sType, err)
				}
				seenCols++
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("[%s] sys.columns rows error: %v", sType, err)
			}
			if seenCols != 4 {
				t.Fatalf("[%s] expected 4 columns for ssms_meta_probe, got %d", sType, seenCols)
			}

			// 3. Verify SSMS "Select Top 1000 Rows" data grid & DBeaver PGWire query
			gridRows, err := tdsDB.QueryContext(ctx, `SELECT TOP 1000 id, title, is_enabled FROM ssms_meta_probe ORDER BY id;`)
			if err != nil {
				t.Fatalf("[%s] TOP 1000 query failed: %v", sType, err)
			}
			defer gridRows.Close()
			gridCount := 0
			for gridRows.Next() {
				var id int64
				var title string
				var enabled bool
				if err := gridRows.Scan(&id, &title, &enabled); err != nil {
					t.Fatalf("[%s] TOP 1000 row scan failed: %v", sType, err)
				}
				gridCount++
			}
			if gridCount != 2 {
				t.Fatalf("[%s] TOP 1000 expected 2 rows, got %d", sType, gridCount)
			}

			var pgCount int
			if err := pgDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM ssms_meta_probe WHERE is_enabled = true;`).Scan(&pgCount); err != nil {
				t.Fatalf("[%s] PGWire boolean check failed: %v", sType, err)
			}
			if pgCount != 1 {
				t.Fatalf("[%s] PGWire expected 1 enabled row, got %d", sType, pgCount)
			}

			// 4. Beekeeper Studio introspection & data-grid paging (PGWire + TDS)
			var bkTblType string
			if err := pgDB.QueryRowContext(ctx, `SELECT table_type FROM information_schema.tables WHERE table_name = 'ssms_meta_probe';`).Scan(&bkTblType); err != nil {
				t.Fatalf("[%s] Beekeeper PGWire information_schema.tables failed: %v", sType, err)
			}
			bkCols, err := pgDB.QueryContext(ctx, `SELECT column_name, data_type FROM information_schema.columns WHERE table_name = 'ssms_meta_probe' ORDER BY ordinal_position;`)
			if err != nil {
				t.Fatalf("[%s] Beekeeper PGWire information_schema.columns failed: %v", sType, err)
			}
			defer bkCols.Close()
			bkColCount := 0
			for bkCols.Next() {
				var cName, dType string
				if err := bkCols.Scan(&cName, &dType); err != nil {
					t.Fatalf("[%s] Beekeeper PGWire column scan failed: %v", sType, err)
				}
				bkColCount++
			}
			if bkColCount != 4 {
				t.Fatalf("[%s] Beekeeper PGWire expected 4 columns, got %d", sType, bkColCount)
			}

			var bkPgID int64
			var bkPgTitle string
			var bkPgEnabled bool
			if err := pgDB.QueryRowContext(ctx, `SELECT id, title, is_enabled FROM ssms_meta_probe ORDER BY id LIMIT 1 OFFSET 1;`).Scan(&bkPgID, &bkPgTitle, &bkPgEnabled); err != nil {
				t.Fatalf("[%s] Beekeeper PGWire paged grid failed: %v", sType, err)
			}
			if bkPgID != 2 || bkPgTitle != "beta" || bkPgEnabled {
				t.Fatalf("[%s] Beekeeper PGWire paged grid mismatch: (%d, %q, %v)", sType, bkPgID, bkPgTitle, bkPgEnabled)
			}

			var bkTdsID int64
			var bkTdsTitle string
			var bkTdsEnabled bool
			if err := tdsConn.QueryRowContext(ctx, `SELECT id, title, is_enabled FROM ssms_meta_probe ORDER BY id OFFSET 1 ROWS FETCH NEXT 1 ROWS ONLY;`).Scan(&bkTdsID, &bkTdsTitle, &bkTdsEnabled); err != nil {
				t.Fatalf("[%s] Beekeeper TDS paged grid failed: %v", sType, err)
			}
			if bkTdsID != 2 || bkTdsTitle != "beta" || bkTdsEnabled {
				t.Fatalf("[%s] Beekeeper TDS paged grid mismatch: (%d, %q, %v)", sType, bkTdsID, bkTdsTitle, bkTdsEnabled)
			}

			// 5. DbGate PGWire pg_class + pg_namespace hash_code introspection & TDS sys.indexes check
			qDbGatePG := `SELECT n.nspname AS "schema_name", c.relname AS "pure_name", MD5(COALESCE((SELECT string_agg(a.attname, ',') FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid), '')) AS "hash_code_columns", MD5(COALESCE((SELECT string_agg(con.conname, ',') FROM pg_catalog.pg_constraint con WHERE con.conrelid = c.oid), '')) AS "hash_code_constraints" FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r', 'p', 'f');`
			dgRows, err := pgDB.QueryContext(ctx, qDbGatePG)
			if err != nil {
				t.Fatalf("[%s] DbGate PGWire pg_class introspection failed: %v", sType, err)
			}
			defer dgRows.Close()
			foundDbGateTable := false
			for dgRows.Next() {
				var schemaName, pureName, hashCols, hashCons string
				if err := dgRows.Scan(&schemaName, &pureName, &hashCols, &hashCons); err != nil {
					t.Fatalf("[%s] DbGate PGWire pg_class scan failed: %v", sType, err)
				}
				if pureName == "ssms_meta_probe" && hashCols != "" {
					foundDbGateTable = true
				}
			}
			if !foundDbGateTable {
				t.Fatalf("[%s] DbGate PGWire pg_class did not return ssms_meta_probe with non-empty hash_code_columns", sType)
			}

			idxRows, err := tdsConn.QueryContext(ctx, `SELECT name, is_unique, is_primary_key FROM sys.indexes WHERE is_primary_key = 0;`)
			if err != nil {
				t.Fatalf("[%s] DbGate TDS sys.indexes query failed: %v", sType, err)
			}
			defer idxRows.Close()
			foundIdx := false
			for idxRows.Next() {
				var idxName string
				var isUnique, isPK bool
				if err := idxRows.Scan(&idxName, &isUnique, &isPK); err != nil {
					t.Fatalf("[%s] DbGate TDS sys.indexes scan failed: %v", sType, err)
				}
				if idxName == "idx_ssms_meta_title" && !isUnique && !isPK {
					foundIdx = true
				}
			}
			if !foundIdx {
				t.Fatalf("[%s] DbGate TDS sys.indexes did not return idx_ssms_meta_title", sType)
			}

			// 6. SMO sys.all_columns scripting query (generated_always_type + graph_type)
			smoCols, err := tdsConn.QueryContext(ctx, `
				SELECT clmns.name AS [Name]
				FROM sys.tables AS tbl
				INNER JOIN sys.all_columns AS clmns ON clmns.object_id=tbl.object_id
				WHERE (CAST(clmns.is_sparse AS bit)='0' and clmns.generated_always_type='0' and (ISNULL(clmns.graph_type, 0)='0' or ISNULL(clmns.graph_type, 0)='2'))
				  and (tbl.name='ssms_meta_probe' and SCHEMA_NAME(tbl.schema_id)='dbo')
				ORDER BY clmns.column_id ASC;
			`)
			if err != nil {
				t.Fatalf("[%s] SMO sys.all_columns query failed: %v", sType, err)
			}
			defer smoCols.Close()
			smoColCount := 0
			for smoCols.Next() {
				var colName string
				if err := smoCols.Scan(&colName); err != nil {
					t.Fatalf("[%s] SMO sys.all_columns scan failed: %v", sType, err)
				}
				smoColCount++
			}
			if smoColCount != 4 {
				t.Fatalf("[%s] SMO sys.all_columns expected 4 columns, got %d", sType, smoColCount)
			}

			// 7. SMO Server Properties Batch without Collation column: SqlCharSet/SqlSortOrder must fit in Int16 (no shift from ComparisonStyle)
			smoSrvRows, err := tdsConn.QueryContext(ctx, `
				declare @HkeyLocal nvarchar(18);
				declare @SmoAuditLevel int;
				SELECT 0 AS [AuditLevel], -1 AS [NumberOfLogFiles], 2 AS [LoginMode], '' AS [MailProfile],
				       '' AS [BackupDirectory], 1000 AS [PerfMonMode], '' AS [InstallDataDirectory],
				       'MSSQLSERVER' AS [ServiceName], '' AS [ErrorLogPath], '' AS [RootDirectory],
				       CAST(0 AS bit) AS [IsCaseSensitive], 38 AS [MaxPrecision], CAST(0 AS bit) AS [IsFullTextInstalled],
				       '15.0' AS [VersionString], 'Developer' AS [Edition], 'RTM' AS [ProductLevel], '' AS [ProductUpdateLevel],
				       CAST(0 AS bit) AS [IsSingleUser], 3 AS [EngineEdition], CAST(0 AS bit) AS [IsClustered],
				       'MSSQLSERVER' AS [NetName], 'MSSQLSERVER' AS [ComputerNamePhysicalNetBIOS], 2 AS [ServiceStartMode],
				       '' AS [MasterDBLogPath], '' AS [MasterDBPath], '' AS [DefaultFile], '' AS [DefaultLog],
				       '15.0' AS [ResourceVersionString], GETDATE() AS [ResourceLastUpdateDateTime],
				       872479760 AS [CollationID], 196609 AS [ComparisonStyle], 0 AS [SqlCharSet], 'iso_1' AS [SqlCharSetName],
				       0 AS [SqlSortOrder], 'nocase' AS [SqlSortOrderName], 'v4' AS [BuildClrVersionString], '' AS [ServiceAccount],
				       CAST(0 AS bit) AS [NamedPipesEnabled], CAST(1 AS bit) AS [TcpEnabled], '' AS [InstallSharedDirectory],
				       '' AS [SqlDomainGroup], 0 AS [PolicyHealthState], 0 AS [FilestreamLevel], '' AS [FilestreamShareName],
				       -1 AS [TapeLoadWaitTime], CAST(0 AS bit) AS [IsHadrEnabled], 0 AS [HadrManagerStatus],
				       '' AS [ClusterName], 4 AS [ClusterQuorumType], 3 AS [ClusterQuorumState],
				       0x01 AS [ServiceAccountSid], CAST(0 AS bit) AS [IsPolyBaseInstalled],
				       'MSSQLSERVER' AS [Name], '' AS [InstanceName], 1 AS [Status], '\\' AS [PathSeparator],
				       0 AS [IsContainedAuthentication], CAST(null AS int) AS [ServerType];
			`)
			if err != nil {
				t.Fatalf("[%s] SMO Server Properties Batch failed: %v", sType, err)
			}
			defer smoSrvRows.Close()
			if !smoSrvRows.Next() {
				t.Fatalf("[%s] SMO Server Properties Batch returned 0 rows", sType)
			}
			srvCols, err := smoSrvRows.Columns()
			if err != nil {
				t.Fatalf("[%s] SMO Server Properties Columns failed: %v", sType, err)
			}
			if len(srvCols) != 58 {
				t.Fatalf("[%s] SMO Server Properties expected 58 columns (no Collation), got %d", sType, len(srvCols))
			}
			dest := make([]any, len(srvCols))
			ptrs := make([]any, len(srvCols))
			for i := range dest {
				ptrs[i] = &dest[i]
			}
			if err := smoSrvRows.Scan(ptrs...); err != nil {
				t.Fatalf("[%s] SMO Server Properties Scan failed: %v", sType, err)
			}
			for i, colName := range srvCols {
				if colName == "SqlCharSet" || colName == "SqlSortOrder" {
					v, ok := dest[i].(int64)
					if !ok || v < -32768 || v > 32767 {
						t.Fatalf("[%s] %s at col[%d] = %#v (%T), overflows Int16", sType, colName, i, dest[i], dest[i])
					}
				}
			}
		})
	}
}
