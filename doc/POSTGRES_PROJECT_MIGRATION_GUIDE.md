# PostgreSQL Project to LionSQL Migration Guide (`doc/POSTGRES_PROJECT_MIGRATION_GUIDE.md`)

> - **Document Version**: v0.99.2
> - **Initial Date**: 2026-12-01
> - **Last Updated**: 2027-01-02
> - **Korean Version**: [`POSTGRES_PROJECT_MIGRATION_GUIDE.ko.md`](POSTGRES_PROJECT_MIGRATION_GUIDE.ko.md)
> - **Target Stack**: PostgreSQL 12 - 17 -> LionSQL (WiredTiger MVCC / In-Memory OCC)
> - **Related Docs**:
>   - Bulk data loading: [`DATA_IMPORT_AND_MIGRATION.md`](DATA_IMPORT_AND_MIGRATION.md)
>   - SQL compatibility guide: [`SQL_COMPATIBILITY_GUIDE.md`](SQL_COMPATIBILITY_GUIDE.md)
>   - Official limits and constraints: [`LIMITATIONS.md`](LIMITATIONS.md)
>   - Client tool integration: [`CLIENT_TOOL_INTEGRATION.md`](CLIENT_TOOL_INTEGRATION.md)

---

## 1. Overview and Architecture Changes

LionSQL natively implements **PostgreSQL Wire Protocol v3 (`:5433`)**, so existing PostgreSQL applications can migrate without swapping wire drivers by updating the connection string and adjusting a small set of SQL/procedural constructs.

### 1.1. Infrastructure Simplification (Zero-Sidecar)
| Component | Legacy PostgreSQL Stack | After Migrating to LionSQL |
| :--- | :--- | :--- |
| **DB Engine** | `postgres` daemon + extensions | Single binary (`lionsql -engine wiredtiger`) |
| **Connection Pooler** | PgBouncer / pgpool-II | **Not required** (built-in session pool and multiplexing) |
| **Admin UI / API** | pgAdmin + PostgREST | **Built-in** (HTTP `:8090` Web Studio `/_/` and REST API) |
| **Multi-DB Layout** | Physically separate databases | Unified storage kernel + logical 3-tier keys (`db.schema.table`, tolerant `USE <dbname>`) |

### 1.2. Two-Step Compatibility Verification (`lionsql check` + `-dev`)
1. **Offline Pre-Migration Check (before starting the server)**:
   ```bash
   lionsql check -dialect postgres dump.sql
   lionsql check -dialect postgres -json -strict ./migrations/
   ```
   Reports `native`, `fallback`, `stub`, and `error` counts with exact `file:line` findings using an ephemeral in-memory instance ([`OPERATIONS.md`](OPERATIONS.md) Section 9).
2. **Runtime Fallback Tracing (during live app testing)**:
   Start LionSQL with `-dev` to emit `[COMPAT-TRACE]` lines whenever a statement relies on `antlr_fallback`, `plpgsql_stub`, `pg_trigger_rewrite`, or `dml_slow_fallback` ([`OPERATIONS.md`](OPERATIONS.md) Section 8.1).

---

## 2. Application Drivers and ORMs

### 2.1. Connection String
LionSQL listens on `:5433` for PostgreSQL wire protocol v3. Pass `sslmode=disable` when TLS is not enabled on local or private networks.

```text
# Existing PostgreSQL
postgres://app_user:secret@pg-prod.internal:5432/myapp?sslmode=require

# LionSQL (default PGWire :5433)
postgres://admin:AdminPass@127.0.0.1:5433/postgres?sslmode=disable
```

### 2.2. Language / ORM Notes
- **Go (`pgx/v5`, `lib/pq`, `database/sql`)**: Both Simple and Extended (`Parse`/`Bind`/`Execute`) protocols are supported. Idle client connections are safely bounded by LionSQL's internal session pool.
- **Node.js / TypeScript (`pg`, Prisma, Drizzle, TypeORM)**: Keep `provider = "postgresql"` in `schema.prisma` and point `DATABASE_URL` to `:5433`. Review generated migration SQL for unsupported extensions (`CREATE EXTENSION ...`) or large-table `DROP COLUMN` statements (see Section 3).
- **Python (`psycopg`, `psycopg2`, `SQLAlchemy`) / Java (`postgresql` JDBC)**: Standard drivers work directly; verify any custom queries against internal `pg_*` views.

---

## 3. Schema (DDL) and Data Type Mapping

### 3.1. Data Type Mapping
| PostgreSQL Type | LionSQL Mapping | Notes |
| :--- | :--- | :--- |
| `SMALLINT` / `INT2` | `SMALLINT` / `INT` | Full compatibility |
| `INTEGER` / `INT4` / `BIGINT` / `INT8` | `INT` / `BIGINT` | 64-bit internal integer representation |
| `SERIAL` / `BIGSERIAL` | `INT IDENTITY(1, 1)` | Prefer `IDENTITY(1, 1)` over `GENERATED ALWAYS AS IDENTITY` |
| `VARCHAR(n)` / `CHAR(n)` / `TEXT` | `VARCHAR(n)` / `VARCHAR(MAX)` | Unified UTF-8 encoding |
| `NUMERIC(p, s)` / `DECIMAL(p, s)` | `DECIMAL(p, s)` / `FLOAT` | Verify precision/scale for financial workloads |
| `BOOLEAN` / `BOOL` | `BIT` / `BOOL` | `TRUE` / `FALSE` compatible |
| `TIMESTAMP` / `TIMESTAMPTZ` / `DATE` | `DATETIME` / `DATE` | Normalized to UTC timestamps |
| `UUID` | `UNIQUEIDENTIFIER` / `VARCHAR(36)` | Supports `gen_random_uuid()` and `NEWID()` |
| `BYTEA` | `VARBINARY` | `\x...` hex input/output compatible |
| `JSON` / `JSONB` | `JSON` / `VARCHAR` | Supports `ISJSON`, `JSON_VALUE`, `JSON_QUERY`, `OPENJSON` |
| `ARRAY`, `ENUM`, `TSVECTOR` | **Not supported** | Replace with child tables, `VARCHAR` + `CHECK`, or JSON arrays |

### 3.2. DDL Cleanup Checklist
1. Extract schema:
   ```bash
   pg_dump -h pg.example.com -U postgres -d myapp --schema-only --no-owner --no-privileges > schema_pg.sql
   ```
2. Clean up:
   - Remove `CREATE EXTENSION IF NOT EXISTS ...;` (`uuid-ossp`, `pgcrypto`, `pg_trgm`, etc.).
   - Convert `CREATE TYPE ... AS ENUM (...)` to `VARCHAR(64)` with `CHECK (status IN (...))`.
   - Convert `SERIAL` / custom sequence defaults to `IDENTITY(1, 1)` or explicit `CREATE SEQUENCE`.
   - Strip PG-specific storage/index options (`TABLESPACE`, `WITH (fillfactor=...)`, `USING gin` / `USING gist`).
   - **Physical Limits** (`LIMITATIONS.md`): max **1,024 columns** per table, **8,060 bytes** inline fixed row size, **16 MB** logical row size, **1,700 bytes** index key size.
   - **Large-Table `DROP COLUMN` Policy (`Invariant 13`)**: Empty and small tables (`< 10,000` rows) support dropping any column position. Tables with `>= 10,000` rows fail closed on `DROP COLUMN` to prevent long locks/memory spikes; use **Copy-and-Switch** instead.

---

## 4. SQL Syntax and Procedural Logic

### 4.1. Supported Out of the Box
- `::` type casts (`'123'::INT`, `now()::DATE`)
- `INSERT ... ON CONFLICT (...) DO UPDATE SET ...` / `DO NOTHING`
- `INSERT/UPDATE/DELETE ... RETURNING ...` and writable CTEs (`WITH moved AS (DELETE ... RETURNING *) INSERT INTO ... SELECT * FROM moved`)
- `COALESCE`, `IFNULL`, `NULLIF`, `CURRENT_DATE`, `CURRENT_TIME`, `MOD(n, m)`
- `ILIKE`, `DISTINCT ON (...)`, `FILTER (WHERE ...)`, `LATERAL` joins (native PGWire v3 support)
- `LIMIT n OFFSET m` pagination

### 4.2. Items Requiring Conversion
1. **PL/pgSQL functions and triggers (`LANGUAGE plpgsql`)**:
   - LionSQL does not embed a PL/pgSQL interpreter (Spec-Out); its procedural engine is standardized on the **T-SQL VDBE VM**.
   - Option A: Rewrite as T-SQL `CREATE PROCEDURE ...`.
   - Option B (recommended): Move trigger/procedural side effects into application-level ACID transactions (`BEGIN ... COMMIT`).
2. **PostgreSQL-specific operators/joins**:
   - `FULL OUTER JOIN` -> rewrite as `LEFT JOIN ... UNION ... RIGHT JOIN`.
   - Complex `JSONB` operators (`@>`, `?`, `?|`) -> verify or combine with `JSON_VALUE`, `JSON_QUERY`, and `OPENJSON`.

---

## 5. Bulk Data Migration

Stream directly between PostgreSQL and LionSQL over Unix pipes without intermediate disk files (see [`DATA_IMPORT_AND_MIGRATION.md`](DATA_IMPORT_AND_MIGRATION.md)):

```bash
psql -h pg.example.com -U postgres -d myapp -c "\copy users TO STDOUT WITH (FORMAT csv, HEADER true)" | \
psql -h 127.0.0.1 -p 5433 -U admin -d postgres -c "\copy users FROM STDIN WITH (FORMAT csv, HEADER true)"
```

- Load parent tables before child tables when `FOREIGN KEY` constraints are enabled.
- After loading explicit `IDENTITY` IDs, synchronize sequence/identity values past `MAX(id)`.
- Verify row counts (`COUNT(*)`) and range checksums against the source database.

---

## 6. Concurrency and Isolation Model Differences

PostgreSQL's default `READ COMMITTED` blocks competing row updates via row locks. LionSQL (WiredTiger MVCC / In-Memory OCC) uses **non-blocking Snapshot Isolation / optimistic concurrency control**:

- **Reads never block writes**, and **writes never block reads**.
- **Write-write conflicts**: The second concurrent explicit transaction touching the same key fails fast with **`SQLSTATE 40001` (`Serialization Failure`)** instead of blocking.
- **Required application handling**: Wrap explicit `BEGIN ... COMMIT` blocks in a **retry loop with jittered backoff on `SQLSTATE 40001`**.

---

## 7. Step-by-Step Migration Checklist

1. **Audit**: Inventory unsupported types (`ARRAY`, `ENUM`, `TSVECTOR`), PL/pgSQL functions/triggers, `MATERIALIZED VIEW`, and `LISTEN/NOTIFY`.
2. **Schema**: Apply converted DDL to a local LionSQL (`-engine wiredtiger`) instance with zero errors; check 8,060B inline row and 1,700B index key limits.
3. **App & Tests**: Point connection strings to `:5433`, run integration tests, and confirm `40001` retry handling on hot write paths.
4. **Rehearsal & Cutover**: Measure `psql \copy` load time in staging, freeze writes, run final load, verify row counts/checksums, and switch traffic.
