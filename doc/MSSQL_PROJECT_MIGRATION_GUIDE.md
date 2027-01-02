# Microsoft SQL Server Project to LionSQL Migration Guide (`doc/MSSQL_PROJECT_MIGRATION_GUIDE.md`)

> - **Document Version**: v0.99.2
> - **Initial Date**: 2026-12-01
> - **Last Updated**: 2027-01-02
> - **Korean Version**: [`MSSQL_PROJECT_MIGRATION_GUIDE.ko.md`](MSSQL_PROJECT_MIGRATION_GUIDE.ko.md)
> - **Target Stack**: Microsoft SQL Server 2016 - 2022 -> LionSQL (WiredTiger MVCC / In-Memory OCC)
> - **Related Docs**:
>   - T-SQL practical checklist: [`MSSQL_MIGRATION_CHECKLIST.md`](MSSQL_MIGRATION_CHECKLIST.md)
>   - Bulk data loading: [`DATA_IMPORT_AND_MIGRATION.md`](DATA_IMPORT_AND_MIGRATION.md)
>   - T-SQL compatibility matrix: [`TSQL_COMPATIBILITY_MATRIX.md`](TSQL_COMPATIBILITY_MATRIX.md)
>   - Official limits and constraints: [`LIMITATIONS.md`](LIMITATIONS.md)

---

## 1. Overview and Architecture Changes

LionSQL embeds **Microsoft SQL Server TDS 7.x/8.0 (`:1433`)** and a **T-SQL VDBE bytecode VM**. Existing SQL Server workloads can migrate stored procedures (`CREATE PROCEDURE`), `#temp` local temp tables, `@tbl` table variables, `TRY...CATCH`, and `FORWARD_ONLY` cursors with minimal changes.

### 1.1. Infrastructure and Logical DB Model
| Component | Legacy SQL Server | After Migrating to LionSQL |
| :--- | :--- | :--- |
| **Engine & Licensing** | Windows/Linux SQL Server instance | Single Go binary (no external daemons) |
| **Multi-DB (`USE <db>`)** | Physically separate `.mdf`/`.ldf` files | **Single storage kernel + logical 3-tier keys (`db.schema.table`)** |
| **Host Emulation** | Windows / Linux | TDS and `sys.dm_os_host_info` always report Windows 10.0 for SSMS/SMO compatibility |
| **Cross-DB Joins** | Cross-DB instance queries | Sub-microsecond local joins inside one engine (no 2PC) |

> `USE [SalesDB]` switches session context cleanly without errors. Strip physical filegroup clauses (`ON [PRIMARY]`, `TEXTIMAGE_ON`) during DDL cleanup.

### 1.2. Two-Step Compatibility Verification (`lionsql check` + `-dev`)
1. **Offline Pre-Migration Check (before starting the server)**:
   ```bash
   lionsql check -dialect tsql dump.sql
   lionsql check -dialect tsql -json -strict ./migrations/
   ```
   Reports `native`, `fallback`, `stub`, and `error` counts with exact `file:line` findings using an ephemeral in-memory instance ([`OPERATIONS.md`](OPERATIONS.md) Section 9).
2. **Runtime Fallback Tracing (during live app testing)**:
   Start LionSQL with `-dev` to emit `[COMPAT-TRACE]` lines whenever a statement relies on `antlr_fallback`, `plpgsql_stub`, `pg_trigger_rewrite`, or `dml_slow_fallback` ([`OPERATIONS.md`](OPERATIONS.md) Section 8.1).

---

## 2. Application Drivers and Client Tools

| Stack / Driver | Example Connection String | Notes |
| :--- | :--- | :--- |
| **.NET (`Microsoft.Data.SqlClient`)** | `Server=127.0.0.1,1433;Database=master;User Id=sa;Password=AdminPass;Encrypt=False;TrustServerCertificate=True;` | Pass `Encrypt=False` for non-TLS local/private environments |
| **Go (`go-mssqldb`)** | `sqlserver://sa:AdminPass@127.0.0.1:1433?database=master&encrypt=disable` | New Go services can also use `pgx/v5` (`:5433`) |
| **Node.js (`mssql` / `tedious`)** | `options: { encrypt: false, trustServerCertificate: true }` | TDS 7.4 negotiation compatible |
| **JDBC (`mssql-jdbc`)** | `jdbc:sqlserver://127.0.0.1:1433;databaseName=master;encrypt=false;trustServerCertificate=true;` | Use `SELECT 1` for validation query |
| **SSMS / DBeaver** | Server: `127.0.0.1,1433` / Encryption: Optional | Object Explorer metadata views emulated |

---

## 3. Schema (DDL) and Data Type Mapping

See [`MSSQL_MIGRATION_CHECKLIST.md`](MSSQL_MIGRATION_CHECKLIST.md) for the full type table.

### 3.1. Supported Core Elements
- `INT`, `BIGINT`, `SMALLINT`, `TINYINT`, `BIT`, `DECIMAL(p,s)`, `FLOAT`, `VARCHAR`, `NVARCHAR`, `DATETIME`, `DATETIME2`, `DATE`, `TIME`, `VARBINARY`, `UNIQUEIDENTIFIER`
- `IDENTITY(1, 1)` with `@@IDENTITY` / `SCOPE_IDENTITY()`
- `PRIMARY KEY`, `UNIQUE`, `FOREIGN KEY ... ON DELETE CASCADE`, `DEFAULT` constraints

### 3.2. DDL Constructs to Convert or Remove
- **Unsupported types**:
  - `XML` -> `JSON` / `VARCHAR(MAX)` (`FOR JSON`, `JSON_VALUE`, `OPENJSON`)
  - `GEOGRAPHY` / `GEOMETRY` / `HIERARCHYID` -> lat/lon `FLOAT` columns or path strings (`VARCHAR`)
- **Physical storage hints**:
  - Review and simplify `CLUSTERED` / `NONCLUSTERED`, `PAD_INDEX`, `FILLFACTOR`, `ON [PRIMARY]`.
- **Physical limits (`Invariant 13`)**:
  - Matches SQL Server limits: **1,024 columns** per table, **8,060 bytes** inline fixed row size, **16 MB** logical row size.
  - `ALTER TABLE ... DROP COLUMN` fails closed on tables with **`>= 10,000` rows** (use **Copy-and-Switch**); tables with `< 10,000` rows allow dropping any column via inline re-encoding.

---

## 4. T-SQL Stored Procedures, Views, and Triggers

### 4.1. High Compatibility (Usually Zero Changes)
- Variable declarations and assignments (`DECLARE @x INT = 1; SET @x += 1;`)
- Control flow (`IF ... ELSE`, `WHILE ... BREAK/CONTINUE`)
- Error handling (`BEGIN TRY ... END TRY BEGIN CATCH ... END CATCH`, `THROW`, `RAISERROR`)
- Transactions (`BEGIN TRAN`, `COMMIT TRAN`, `ROLLBACK TRAN`, `SAVE TRAN`, `@@TRANCOUNT`)
- `#temp` local temp tables and `@tbl` table variables (in-memory bypass in WiredTiger mode)
- `FORWARD_ONLY` / `FAST_FORWARD` cursors (`DECLARE ... CURSOR`, `OPEN`, `FETCH NEXT`, `@@FETCH_STATUS`, `CLOSE`, `DEALLOCATE`)

### 4.2. Patterns Needing Review
1. **Legacy XML (`FOR XML PATH`, `.nodes()`, `.value()`)**: XML DML is Spec-Out. Replace `FOR XML PATH('')` string aggregation with `STRING_AGG()`, and structured output with `FOR JSON PATH` / `OPENJSON`.
2. **Complex `MERGE` and window framing**: Split multi-branch `MERGE` statements into explicit `UPDATE` + `INSERT` for clearer concurrency handling; verify `ROWS BETWEEN ...` framing queries.
3. **`FULL OUTER JOIN`**: Rewrite as `LEFT OUTER JOIN ... UNION ... RIGHT OUTER JOIN`.
4. **CLR / `xp_cmdshell` / Linked Servers / SQL Agent**: Not supported; migrate scheduled jobs to LionSQL's built-in cron scheduler (`doc/CRON_AND_MAILER.md`) or external workers.
5. **Lock hints (`WITH (NOLOCK)`, `UPDLOCK`, `ROWLOCK`)**: LionSQL uses non-blocking MVCC/OCC instead of 2PL locks; ensure hot write paths retry on write conflicts (`40001`).

---

## 5. Bulk Data Migration

1. Extract CSV from SQL Server (use RFC 4180 CSV escaping for strings containing commas/newlines):
   ```bash
   bcp "SalesDB.dbo.Orders" out "orders.csv" -c -t"," -r"\n" -S mssql-host -U sa -P YourPassword
   ```
2. Bulk-load via LionSQL PGWire (`:5433`):
   ```bash
   psql -h 127.0.0.1 -p 5433 -U admin -d master -c "\copy orders FROM 'orders.csv' WITH (FORMAT csv, HEADER false)"
   ```
3. TDS `0x07 BCP` (e.g., .NET `SqlBulkCopy`) is also wired directly to LionSQL's `BatchInsertRows` pipeline.

---

## 6. Step-by-Step Migration Checklist

1. **Inventory**: Export procedures/views/triggers from `sys.sql_modules`; flag `XML`, `FOR XML`, `FULL OUTER JOIN`, `NOLOCK`/`UPDLOCK`, and Linked Server references.
2. **Compile**: Run DDL and `CREATE PROCEDURE` scripts against LionSQL (`:1433`) and verify zero Tier-1/Tier-2 parse errors.
3. **Concurrency**: Add write-conflict retry logic on hot paths that previously relied on `UPDLOCK`; test `SET XACT_ABORT ON` and `TRY...CATCH` rollback paths.
4. **Load & Cutover**: Verify row counts, `SUM`/`CHECKSUM`, and `IDENTITY` seeds; switch connection strings and verify metrics (`/_/`).
