# LionSQL 100-Step User Acceptance Test (UAT) Checklist

This document defines a **100-step User Acceptance Test (UAT)** suite for validating **LionSQL** from the perspective of end users (DBAs, backend developers, and operators).

- **Korean version**: [UAT_CHECKLIST_100.ko.md](./UAT_CHECKLIST_100.ko.md)
- **Automated runner**: [`scripts/uat_100.sh`](../scripts/uat_100.sh)
- **Execution modes**:
  - `[AUTO]`: Executed and verified automatically by `scripts/uat_100.sh`
  - `[MANUAL]`: Verified manually using external GUI clients (SSMS, DBeaver, DbGate, Beekeeper Studio, Web Browser) or long-running soak/corruption harnesses

---

## 1. Installation, Startup & Configuration (1–10)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 1 | Single binary execution | Starts from a single `lionsql` binary with no external sidecars or daemons | `[AUTO]` |
| 2 | Empty data directory init | Automatically initializes catalog and storage files for a fresh `-data-dir` | `[AUTO]` |
| 3 | Storage engine selection | Starts cleanly under both `-engine=wiredtiger` and `-engine=compact` | `[AUTO]` |
| 4 | Default port binding | Listens on PGWire (`:5433`), TDS (`:1433`), and HTTP/Web Studio (`:8090`) | `[AUTO]` |
| 5 | Config generation & CLI precedence | `-init-config` generates valid JSON config; CLI flags override defaults | `[AUTO]` |
| 6 | Initial sample seeding (`-seed`) | Populates demo tables and records on an empty instance when `-seed` is passed | `[AUTO]` |
| 7 | Non-destructive re-seeding | Re-running `-seed` on an existing data directory preserves all existing tables and rows | `[AUTO]` |
| 8 | Graceful shutdown | `SIGTERM` flushes active state, closes listeners, and exits cleanly (`0`) | `[AUTO]` |
| 9 | Restart persistence | All committed schemas and rows survive a full stop and restart | `[AUTO]` |
| 10 | Self-diagnostics (`-doctor`) | `-doctor` passes environment/storage checks; invalid flags/paths fail cleanly | `[AUTO]` |

---

## 2. Authentication, Accounts & Access Control (11–20)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 11 | Initial admin login | Superuser (`admin@lionsql.local`) logs in via `/api/auth/login` and receives a JWT | `[AUTO]` |
| 12 | Invalid password rejection | Wrong password returns HTTP `401 Unauthorized` | `[AUTO]` |
| 13 | **Admin password change & restart persistence (P0)** | Changing password (`ALTER LOGIN sa ...`) immediately invalidates the old password and **persists across server restart** | `[AUTO]` |
| 14 | SQL login create & drop | `CREATE LOGIN` and `DROP LOGIN` succeed cleanly | `[AUTO]` |
| 15 | API key lifecycle | Creating (`/api/keys`), using, and revoking (`DELETE /api/keys/{id}`) API keys works; revoked keys return `401` | `[AUTO]` |
| 16 | Role-based access control | `read_only` API key is blocked (`403 Forbidden`) on write endpoints | `[AUTO]` |
| 17 | SQL injection defense | `' OR '1'='1` login attempts are rejected (`401`) | `[AUTO]` |
| 18 | Unauthenticated request blocking | Protected endpoints (`/api/sql`, `/api/tables`) return `401` without credentials | `[AUTO]` |
| 19 | Abrupt socket close & FD leak check | Rapidly opening/closing 40 raw TCP sockets causes zero FD leaks or health degradation | `[AUTO]` |
| 20 | Sensitive data redaction | Plaintext passwords do not appear in server logs or error responses | `[AUTO]` |

---

## 3. DDL & Schema Management (21–30)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 21 | Core table creation | `CREATE TABLE` succeeds with `INT`, `BIGINT`, `VARCHAR`, `NVARCHAR`, `DECIMAL`, `FLOAT`, `BIT`, `DATETIME` | `[AUTO]` |
| 22 | LOB & JSON columns | `VARCHAR(MAX)`, `NVARCHAR(MAX)`, `JSON`, and `TEXT` columns store and return payloads | `[AUTO]` |
| 23 | Inline row size limit (8,060B) | Tables exceeding the 8,060-byte inline row limit fail closed at `CREATE TABLE` | `[AUTO]` |
| 24 | Virtual database context (`USE`) | `USE SalesDB` / `USE [master]` switches session context and `DB_NAME()` without error | `[AUTO]` |
| 25 | 3-Tier namespace coexistence | `DB1.dbo.Users` and `DB2.dbo.Users` coexist in the same engine without collision | `[AUTO]` |
| 26 | Instant `ALTER TABLE ADD COLUMN` | Adding a column with `DEFAULT`/`NULL` updates metadata instantly and backfills existing rows | `[AUTO]` |
| 27 | `ALTER TABLE DROP COLUMN` policy | Small tables (`< 10,000` rows) allow `DROP COLUMN`; large tables (`>= 10,000` rows) are safely rejected | `[AUTO]` |
| 28 | Secondary index lifecycle | `CREATE INDEX`, `CREATE UNIQUE INDEX`, and `DROP INDEX` succeed without data loss | `[AUTO]` |
| 29 | Composite index & NULL ordering | Multi-column indexes sort `NULL` values consistently and return accurate results | `[AUTO]` |
| 30 | `DROP TABLE` & recreate | Dropping a table removes associated indexes and allows immediate recreation with the same name | `[AUTO]` |

---

## 4. Basic DML & ACID Transactions (31–40)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 31 | Single & multi-row `INSERT` | `INSERT INTO ... VALUES (...), (...)` and `INSERT INTO ... SELECT` work accurately | `[AUTO]` |
| 32 | Omitted columns & `DEFAULT` | Partial column inserts populate `DEFAULT` and `NULL` values correctly | `[AUTO]` |
| 33 | Conditional `UPDATE` | Filtered `UPDATE` and arithmetic self-updates (`SET bal = bal + 50`) work accurately | `[AUTO]` |
| 34 | Conditional `DELETE` & `TRUNCATE` | Filtered `DELETE` and `TRUNCATE TABLE` remove target rows cleanly | `[AUTO]` |
| 35 | Explicit `COMMIT` durability | `BEGIN TRANSACTION` -> DML -> `COMMIT` becomes immediately visible to other sessions | `[AUTO]` |
| 36 | Explicit `ROLLBACK` atomicity | `BEGIN TRANSACTION` -> DML -> `ROLLBACK` cleanly reverts all uncommitted changes | `[AUTO]` |
| 37 | Dirty read prevention | Uncommitted mutations in one session are invisible to concurrent readers | `[AUTO]` |
| 38 | Non-blocking read/write concurrency | 16 parallel reader/writer workers complete with zero lock contention errors | `[AUTO]` |
| 39 | Write conflict detection (OCC/MVCC) | Concurrent transactions modifying the same row detect conflict and roll back safely | `[AUTO]` |
| 40 | Integrity constraints | `PRIMARY KEY`, `UNIQUE`, `NOT NULL`, and `CHECK` violations fail immediately | `[AUTO]` |

---

## 5. Advanced SQL & Optimizer (CBO) (41–50)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 41 | Join variants | `INNER JOIN`, `LEFT OUTER JOIN`, `RIGHT JOIN`, `CROSS JOIN`, and self-joins return exact results | `[AUTO]` |
| 42 | Cross-database joins | `SELECT ... FROM DB1.dbo.Users JOIN DB2.dbo.Users` executes locally with zero 2PC overhead | `[AUTO]` |
| 43 | Aggregations & grouping | `COUNT`, `SUM`, `AVG`, `MIN`, `MAX` with `GROUP BY` and `HAVING` return exact results | `[AUTO]` |
| 44 | Subqueries & derived tables | `WHERE IN (SELECT ...)`, `EXISTS (...)`, and `FROM (SELECT ...) AS sub` execute accurately | `[AUTO]` |
| 45 | Common Table Expressions (`WITH`) | Single and chained CTEs execute cleanly | `[AUTO]` |
| 46 | Window functions | `ROW_NUMBER() OVER (PARTITION BY ... ORDER BY ...)` and `RANK()` return expected rankings | `[AUTO]` |
| 47 | Sorting & pagination | `ORDER BY`, `TOP N`, and `OFFSET n ROWS FETCH NEXT m ROWS ONLY` paginate accurately | `[AUTO]` |
| 48 | Set operators | `UNION`, `UNION ALL`, `INTERSECT`, and `EXCEPT` deduplicate/combine sets properly | `[AUTO]` |
| 49 | Conditional expressions | `CASE WHEN`, `COALESCE`, and `ISNULL` evaluate branches and fallbacks accurately | `[AUTO]` |
| 50 | Index scan vs full scan parity | Range predicates (`>`, `<`, `BETWEEN`, `LIKE`) match between indexed and unindexed scans | `[AUTO]` |

---

## 6. T-SQL Stored Procedures (VDBE VM) & Functions (51–60)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 51 | Procedure create & execute | `CREATE PROCEDURE` and `EXEC proc_name` execute cleanly | `[AUTO]` |
| 52 | Input & output parameters | Named `@param` inputs and `OUTPUT` parameters bind and return values accurately | `[AUTO]` |
| 53 | Control flow (`IF...ELSE`, `WHILE`) | Conditional branching and loops execute accurately inside procedures | `[AUTO]` |
| 54 | Exception handling (`TRY...CATCH`) | Runtime errors inside `TRY` transfer control cleanly to `CATCH` | `[AUTO]` |
| 55 | Atomic transactions in procedures | `BEGIN TRANSACTION` / `ROLLBACK` / `COMMIT` inside procedures maintain atomicity | `[AUTO]` |
| 56 | Multi-resultset procedures | Procedures emitting multiple `SELECT` statements return all result sets in order | `[AUTO]` |
| 57 | Bracketed names & hints (ANTLR4 fallback) | `[dbo].[MyProc]` and `WITH RECOMPILE` parse and execute via Tier-2 ANTLR4 fallback | `[AUTO]` |
| 58 | Scalar built-in functions | `LEN`, `SUBSTRING`, `CHARINDEX`, `UPPER`, `GETDATE()`, `ROUND` return expected values | `[AUTO]` |
| 59 | `ALTER` / `DROP PROCEDURE` | Modifying and dropping stored procedures updates/removes them cleanly | `[AUTO]` |
| 60 | Triggers | `AFTER INSERT/UPDATE/DELETE` triggers fire automatically on DML | `[AUTO]` |

---

## 7. PostgreSQL Wire Protocol (`:5433`) Compatibility (61–70)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 61 | `psql` CLI connection & queries | `psql` connects and executes queries cleanly | `[AUTO]` |
| 62 | Go `pgx` / `database/sql` driver | Standard `pgx` client connects and executes DDL/DML | `[AUTO]` |
| 63 | Prepared statements (`$1`, `$2`) | Parameterized queries bind and execute repeatedly with correct types | `[AUTO]` |
| 64 | Data type OID mapping | Integers, floats, booleans, strings, and timestamps decode natively | `[AUTO]` |
| 65 | Bulk row streaming | Streaming 500+ rows via cursor completes without truncation or memory spike | `[AUTO]` |
| 66 | Transaction blocks (`BEGIN`/`ROLLBACK`) | Driver/CLI `BEGIN` -> `ROLLBACK` / `COMMIT` blocks work atomically | `[AUTO]` |
| 67 | Error codes (`SQLSTATE`) | Invalid SQL returns standard PostgreSQL `ErrorResponse` | `[AUTO]` |
| 68 | `NULL` vs empty string `''` | `NULL` and `''` remain distinct across wire encoding | `[AUTO]` |
| 69 | Unicode / UTF-8 support | Multi-byte UTF-8 (e.g., Korean) inserts and queries roundtrip without corruption | `[AUTO]` |
| 70 | DBeaver (PostgreSQL driver) | Schema browser, column metadata, and data grid work in DBeaver | `[MANUAL]` |

---

## 8. MS SQL Server TDS Protocol (`:1433`) & Tooling (71–80)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 71 | TDS port & handshake | `:1433` accepts TDS connections from `go-mssqldb`/ODBC/JDBC | `[AUTO]` |
| 72 | SSMS Object Explorer | SSMS connects and expands databases, tables, and columns without error | `[MANUAL]` |
| 73 | Windows host emulation | `sys.dm_os_host_info` returns `host_platform = 'Windows'` | `[AUTO]` |
| 74 | `sp_executesql` parameterized execution | Named parameters (`@x`, `@_msparam_0`) execute accurately | `[AUTO]` |
| 75 | RPC vs SQL Batch symmetry | `EXEC proc` (Batch) and RPC calls return identical result sets | `[AUTO]` |
| 76 | `NextResultSet()` navigation | `go-mssqldb` iterates through multiple result sets without error | `[AUTO]` |
| 77 | System catalog views | `sys.tables`, `sys.columns`, `sys.types`, `sys.indexes`, `sys.databases` return accurate metadata | `[AUTO]` |
| 78 | `SERVERPROPERTY` & globals | `@@VERSION`, `@@ROWCOUNT`, `SERVERPROPERTY('EngineEdition')` return valid values | `[AUTO]` |
| 79 | DBeaver / DbGate / Beekeeper Studio | Third-party GUI tools browse schemas and run `OFFSET FETCH` / `TOP N` queries | `[MANUAL]` |
| 80 | Error propagation | Querying missing objects propagates structured errors cleanly | `[AUTO]` |

---

## 9. Web Studio (`:8090`) & REST / Built-in Services (81–90)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 81 | Web Studio (`/_/`) & health/metrics | `GET /_/`, `GET /api/health`, and `GET /metrics` return `200 OK` | `[AUTO]` |
| 82 | HTTP SQL API (`/api/sql`) | Executes SQL via REST and returns JSON columns, rows, and timings | `[AUTO]` |
| 83 | Table & schema APIs | `GET /api/tables` and `GET /api/tables/{name}/schema` return accurate catalog JSON | `[AUTO]` |
| 84 | Web Studio seed API safety | `POST /api/seed` aborts safely when user tables already exist (zero overwrite) | `[AUTO]` |
| 85 | REST record CRUD API | `/api/tables/{name}/records` supports `POST`/`GET`/`PATCH`/`DELETE` roundtrip | `[AUTO]` |
| 86 | Overview stats (`/api/overview`) | Dashboard stats endpoint returns valid telemetry | `[AUTO]` |
| 87 | Embedded SDK (`/sdk/lionsql.js`) | Serves embedded JS/TS client SDK cleanly | `[AUTO]` |
| 88 | Built-in Cron scheduler API | `/api/crons` lists and manages scheduled SQL jobs | `[AUTO]` |
| 89 | Built-in Mailer settings API | `/api/settings/mail` exposes and validates SMTP settings | `[AUTO]` |
| 90 | Browser Web Studio UI check | Manual browser verification of SQL editor, table viewer, pagination, and dark mode | `[MANUAL]` |

---

## 10. Crash Recovery, Backup/Restore, Replication & Load (91–100)

| No | Item | Acceptance Criteria | Mode |
|---:|---|---|---|
| 91 | **Hard crash (`kill -9`) recovery** | Committed rows survive `SIGKILL` and recover cleanly on restart | `[AUTO]` |
| 92 | Torn-frame WAL corruption defense | Partial WAL tail frames recover without losing prior committed transactions (`cmd/crashtest`) | `[MANUAL]` |
| 93 | Backup archive creation (`-backup`) | Produces a consistent backup archive file | `[AUTO]` |
| 94 | Backup restore (`-restore`) | Restoring into a fresh `-data-dir` recovers all tables and rows intact | `[AUTO]` |
| 95 | Primary-Replica WAL replication | `-replica-of` streams and applies Primary mutations to Replica | `[AUTO]` |
| 96 | Replica read-only enforcement | Replica serves `SELECT` queries while rejecting direct writes | `[AUTO]` |
| 97 | Multi-client concurrency stress | 16+ concurrent workers complete mixed read/write bursts with 0 races or panics | `[AUTO]` |
| 98 | 24-hour soak & leak check | No unbounded RSS memory or FD growth over 24h continuous load (Passed 2026-12-18: `memengine` 86,400.11s PASS; `wiredtiger` 17,276,547 ops, 0 errors, RSS/goroutine/FD/p99 ratios all `1.00`) | `[MANUAL]` |
| 99 | Schema dump (`-schema`) consistency | `-schema` outputs valid DDL matching all active tables | `[AUTO]` |
| 100 | Migration roundtrip checksum | Row counts and aggregate checksums match between Primary and restored instance | `[AUTO]` |
