# LionSQL Compatibility Specification & Matrix (`COMPATIBILITY.md`)

> - **Created**: 2026-11-06
> - **Last Updated**: 2026-12-13 (`v0.97.0` Baseline)
> [한국어 문서 (Korean Version)](COMPATIBILITY.ko.md)

LionSQL seamlessly converges the Microsoft SQL Server T-SQL ecosystem with the PostgreSQL client/driver ecosystem within a single standalone static executable.  
This document serves as an immediate, dedicated technical reference for developers, DBAs, and software architects detailing **official target baseline versions, supported wire protocols, system introspection handshake values, and empirical verification matrices**.

---

## 1. Target Compatibility Baselines

| Ecosystem | Official Target Baseline | Supported Wire Protocols | Notes |
| :--- | :--- | :--- | :--- |
| **Microsoft SQL Server** | **SQL Server 2019 (Version 15.0)** | **TDS 7.4** (Default)<br>**TDS 8.0** (Direct TLS) | Full client compatibility across SQL Server 2012 - 2022 (`CI_AS` / `PAD SPACE` parity) |
| **PostgreSQL** | **PostgreSQL 14 - 16 Parity** | **PostgreSQL Wire v3** | Strict binary protocol pass including `jackc/pgx/v5` (`COLLATE "C"` / CS / `NO PAD`) |
| **REST & BaaS API** | **OpenAPI / JSON Standard** | **HTTP/1.1 REST & SSE** | Integrated single-binary SPA web server (`--app`) |

---

## 2. System Version & Handshake Introspection Values

Real-world response values returned when GUI tools (SSMS, DBeaver, Beekeeper Studio) perform introspection:

```sql
-- 1. SQL Server Version Query
SELECT @@VERSION;
-- Response: Microsoft SQL Server 2019 (RTM) - 15.0.2000.5 (X64) / LionSQL Embedded Engine

-- 2. SQL Server Properties
SELECT 
    SERVERPROPERTY('ProductVersion') AS ProductVersion,     -- '15.0.2000.5'
    SERVERPROPERTY('ProductMajorVersion') AS MajorVersion,  -- '15'
    SERVERPROPERTY('EngineEdition') AS EngineEdition,       -- 3 (Enterprise / Developer)
    SERVERPROPERTY('Collation') AS Collation;               -- 'SQL_Latin1_General_CP1_CI_AS'

-- 3. PostgreSQL Version Query (Port :5433)
SELECT version();
-- Response: PostgreSQL 15.0 (LionSQL Dual-Engine OLTP)
```

---

## 3. Core SQL, PostgreSQL & T-SQL Compatibility Matrix

### 3.1. Modern T-SQL & PostgreSQL SQL Features
* **Modern String & Regex Functions**: `STRING_SPLIT()`, `STRING_AGG() [WITHIN GROUP]`, `TRIM()`, `CONCAT()`, `CONCAT_WS()`, `TRANSLATE()`, `FORMAT()`, `QUOTENAME()`, `ILIKE` / `NOT ILIKE`, POSIX regex operators (`~`, `!~`, `~*`, `!~*`), `REGEXP_LIKE()`, `PATINDEX()`.
* **Full-Text Search (PostgreSQL)**: `tsvector`, `tsquery`, `to_tsvector()`, `to_tsquery()`, `plainto_tsquery()`, `ts_rank()`, `@@` match operator.
* **Compression & Binary Functions**: `COMPRESS()`, `DECOMPRESS()`, `HASHBYTES()`, `CHECKSUM()`.
* **Native JSON & JSONB Functions**: `ISJSON()`, `JSON_VALUE()`, `JSON_QUERY()`, `JSON_MODIFY()`, `#>` / `#>>` path operators, functional JSON expression indexes.
* **Date & Time Functions**: `DATEADD()`, `DATEDIFF()`, `DATEPART()`, `EOMONTH()`, `GETDATE()`, `SYSDATETIME()`, `TIMESTAMPTZ` (OID `1184`) / `TIMETZ` preservation with timezone-aware UTC normalization.
* **System Session & Timestamp Variables**: `@@DATEFIRST`, `@@DBTS`, `@@ROWCOUNT`, `@@ERROR`, `@@TRANCOUNT`, `@@SPID`, `@@SERVERNAME`, `@@VERSION`, `SET DIALECT`.
* **Conversion & Safe Evaluation**: `CONVERT()`, `TRY_CONVERT()`, `CAST()`, `TRY_CAST()`, `PARSE()`.
* **Window & Analytic Functions**: `ROW_NUMBER()`, `RANK()`, `DENSE_RANK()`, `NTILE()`, `FIRST_VALUE()`, `LAST_VALUE()`, `OVER (PARTITION BY ... ORDER BY ...)`.
* **DML, Upsert & Partitioning**: `INSERT ... ON CONFLICT DO UPDATE/NOTHING`, `RETURNING` / `OUTPUT INSERTED|DELETED`, `MERGE`, `ARRAY[...]` literals and `UNNEST()` (including multi-array; `arr[1]` subscripting and `&&` overlap scheduled for `v1.2.0`), `CREATE/ALTER/DROP SEQUENCE` (`nextval`, `currval`, `setval`, `lastval`), `RANGE` / `LIST` declarative partitioning (`ALTER TABLE ... PARTITION BY`, up to 1,024 partitions).

### 3.2. Logical Multi-Database Isolation, Durability & Procedural Engine
* **Model B Logical 3-Tier Namespace (`Database.Schema.Table`)**: Tolerant `USE <dbname>`, logical catalog isolation (`__db_<dbname>_<schema>_<table>`), local cross-database joins, and `Msg 1763` guardrail for cross-DB foreign keys.
* **Per-Table Durability & Row TTL**: 3-tier durability (`SYNC_ALWAYS` / `SYNC_EVERY_SEC` / `MEMORY_ONLY`), `TTL_COLUMN` auto-expiring rows with background sweeper, `ALTER TABLE SET (DURABILITY, TTL_COLUMN)`, and 10,000-row threshold `DROP COLUMN` policy.
* **Control Flow & Exception Blocks (VDBE Bytecode Engine)**: `IF...ELSE`, `WHILE`, `BEGIN...END`, `RETURN`, `GOTO`, `BEGIN TRY ... END TRY BEGIN CATCH ... END CATCH` (`ERROR_NUMBER()`, `ERROR_MESSAGE()`, `ERROR_SEVERITY()`).
* **Variables, Triggers & Cursors**: Local variables (`DECLARE @var`), table variables (`DECLARE @tbl TABLE`), `BEFORE` / `AFTER` triggers, inline cursors (`DECLARE CURSOR FOR ... OPEN ... FETCH ... CLOSE ... DEALLOCATE`).
* **Dynamic SQL Execution**: `sp_executesql` RPC calls (full ordinal positional and named parameter bindings).

---

## 4. Verified Client Tools & ORM Frameworks

### 4.1. Formally Verified GUI Clients
- **SQL Server Tools (Port :1433)**: SQL Server Management Studio (SSMS 18/19/20 - Full Object Explorer sub-node expansion for Columns/Keys/Indexes/Triggers/Statistics and 3-part qualified table normalization for Select Top 1000 / Edit Top 200), `sqlcmd`, DBeaver, Beekeeper Studio, DbGate.
- **PostgreSQL Tools (Port :5433)**: `psql` (interactive meta-commands `\l`, `\dt`, `\d`, `\di`, `\df`, `\dn`, `\du`, `\dx`), pgAdmin 4, DBeaver, Metabase BI.

### 4.2. Formally Verified Drivers & ORMs
- **Go**: `database/sql`, `github.com/microsoft/go-mssqldb` (v1.11+), `jackc/pgx/v5`, `lib/pq`, GORM, Ent, SQLBoiler, XORM.
- **Ruby**: Rails 8 ActiveRecord (`pg` adapter).
- **.NET (C#)**: Entity Framework Core (EF Core 8/9), Dapper, `Microsoft.Data.SqlClient`.
- **Node.js / TypeScript**: Prisma ORM, TypeORM, Drizzle ORM, `mssql`, `pg`.
- **Rust**: Diesel ORM, SQLx.
- **Python**: SQLAlchemy, `psycopg2`, `pyodbc`.

---

## 5. Real-World Applications & Oracle Suites Verified

### 5.1. Production Open-Source Applications (E2E & Dual-Wire Verified)
1. **Metabase BI** (`PGWire` & `TDS`): Dual-wire introspection, visual query builder, MBQL aggregations, joins, and time-series queries.
2. **Redmine** (`Rails 8 ActiveRecord`, `PGWire`): 48+ tables, ActiveRecord schema migrations, `NOT EXISTS` correlated subqueries, and UI E2E.
3. **Vaultwarden** (`Rust Diesel`, `PGWire`): 47 sequential migrations, composite primary keys, and Bitwarden REST API pass.
4. **Apache Answer** (`Go`, `PGWire`): 35 tables, batch identity generation, and Q&A platform pass.
5. **Gitea** (`Go XORM`, `TDS :1433` & `PGWire :5433`): Dual-wire protocol across 116 tables.
6. **Woodpecker CI & Vikunja** (`PGWire` / `TDS`): Recursive CTEs, composite OR index branching, and DML command tags.
7. **Grafana** (`PGWire`): 785 migrations, `bytea` envelope encryption, and dual datasource dashboards.
8. **Casdoor** (`Go`, `TDS` & `PGWire`): 44 tables, composite primary keys, and OIDC/OAuth2/RBAC integration.
9. **GoCD** (`Java`, `TDS` & `PGWire`): Pipeline/stage metadata queries and dashboard E2E.
10. **Wiki.js** (`Node.js Knex`, `PGWire`): Content schema migrations and live UI verification.
11. **Umami** (`Prisma ORM`, `PGWire`): Web analytics schema migrations and aggregation queries.
12. **IOTA SDK ERP** (`Go pgx/v5`, `PGWire`): Strict binary protocols and 47 sequential accounting migrations.
13. **n8n** (`TypeORM`, `PGWire`): Workflow/execution schema migrations, `RETURNING`, and UI E2E.
14. **Docmost, Outline & Plane** (`TypeORM` / `Prisma` / `Django`, `PGWire`): JSON/JSONB `#>`/`#>>` path queries, FTS `tsvector`/`tsquery`, `BEFORE` triggers, and E2E flows.
15. **Multi-Service Single-Instance Isolation**: Simultaneous multi-app logical DB isolation (`Model B`) on one LionSQL instance across PGWire & TDS (`3ec1f3d1`).
16. **DuckDB HTAP Integration**: Zero-copy Arrow/Parquet analytical offloading (`guide/DUCKDB_INTEGRATION_GUIDE.md`).

### 5.2. Automated Differential Oracle & Conformance Suites (`v0.97.0`)
- **External Differential Oracle (Gate 6, `cmd/speckit_oracle`)**:
  - **PostgreSQL 16**: `99.97%` (1m Gate 6, `17,935 ops`, `val_mismatch=0`) / `99.96%` (10m `-seed 0`, `164,296 ops`, `val_mismatch=0`).
  - **SQL Server**: `99.97%` (1m Gate 6, `11,159 ops`, `val_mismatch=0`) / `99.77%` (10m `-seed 0`, `107,949 ops`).
- **SQLite SQLLogicTest & Procedural Corpora**: Official SLT suite (`test/slt`) 100% pass + 1,289 procedural suites (`test/slt_proc`, Babelfish & external T-SQL corpora).
- **Durability & Concurrency Sentinels**: 32-worker `-race` chaos (`10,240 ops`), `kill -9` crash recovery (Memory & WiredTiger), and Dual-Engine `spec_fuzz` (`0` discrepancies).

---

## 6. Related References

- Comprehensive CLI & Configuration Reference: **[`doc/REFERENCE_MANUAL.md`](doc/REFERENCE_MANUAL.md)**
- TDS Protocol Empirical Verification Report: **[`notes/reports/TDS_COMPATIBILITY_REPORT.md`](notes/reports/TDS_COMPATIBILITY_REPORT.md)**
- PGWire Protocol Empirical Verification Report: **[`notes/reports/PGWIRE_COMPATIBILITY_REPORT.md`](notes/reports/PGWIRE_COMPATIBILITY_REPORT.md)**
- Production Open-Source Integration Guides: **[`guide/README.md`](guide/README.md)**
