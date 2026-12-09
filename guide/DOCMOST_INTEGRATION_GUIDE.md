# Official Deployment and Operation Guide for Docmost on LionSQL (`guide/DOCMOST_INTEGRATION_GUIDE.md`)

> - **Document Version**: v1.0.0
> - **Initial Created**: 2026-12-08
> - **Last Updated**: 2026-12-09
> - **Target Release**: LionSQL `main`
> - **Target Application**: Docmost (`docmost/docmost:latest`, Drizzle ORM + `postgres.js`, NestJS — Unmodified official image)
> - **Supported Protocol**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` or custom port such as `:15435`)
> - **Verified Storage Engine**:
>   - **Compact (`compact`)** & **WiredTiger B+Tree (`wiredtiger`)** (Verified end-to-end with live Docker + browser E2E and `pkg/engine/services_wt_compat_test.go`)
> - **한국어 문서**: [`guide/DOCMOST_INTEGRATION_GUIDE.ko.md`](DOCMOST_INTEGRATION_GUIDE.ko.md)

---

## 1. Overview & Compatibility Architecture

**Docmost** is an open-source collaborative wiki and documentation platform built on Node.js (NestJS) using Drizzle ORM and the `postgres.js` driver. It relies heavily on PostgreSQL features including unnamed-parameter SQL functions, `gen_uuid_v7()` defaults, partial unique indexes, recursive CTEs, nested `to_json(obj)` / `json_agg(agg)` row serialization, and `tsvector` + `ts_headline` full-text search.

With LionSQL as the backend RDBMS, you can run the official `docmost/docmost:latest` Docker image with zero source code modifications.

### Key Compatibility Features

1. **Migrations, Unnamed-Parameter Functions & `gen_uuid_v7()` Defaults**:
   - Parses PostgreSQL functions with unnamed type-only parameters such as `CREATE OR REPLACE FUNCTION f_unaccent(text) RETURNS text ...` and provides built-in `unaccent` / `f_unaccent`.
   - Generates canonical lowercase `8-4-4-4-12` UUIDv7/UUIDv4 values for `DEFAULT gen_uuid_v7()` and `gen_random_uuid()`, preserving `RETURNING *` and foreign-key parity.
2. **Partial Unique Indexes (`CREATE UNIQUE INDEX ... WHERE ...`)**:
   - Persists `IndexSchema.WhereClause` (such as `spaces_personal_creator_unique` with `WHERE ("is_personal" = true AND "deleted_at" IS NULL)`) and evaluates 3-valued logic across inserts, updates, deletes, index builds, and WAL replay.
3. **Nested `to_json(obj)` / `json_agg(agg)` & PGWire JSON/Boolean OID Fidelity**:
   - Expands row-alias serialization (`to_json(obj)`, `to_jsonb(obj)`, `row_to_json(obj)`, `coalesce(json_agg(agg), '[]')`) into `JSON_BUILD_OBJECT(..., '__OPT:NULL')` so `NULL` fields are preserved.
   - Infers `json(114)`, `jsonb(3802)`, and `bool(16)` OIDs accurately in PGWire `Describe` and `Execute` responses so `postgres.js` decodes objects, arrays, and booleans natively rather than as raw strings.
4. **Recursive CTEs, Correlated Subqueries & Array Subscripting**:
   - Correctly detects and rewrites double-quoted recursive CTEs (`with recursive "all_ancestors"`, `"page_hierarchy"`) and preserves `--` / `/* ... */` comments containing apostrophes.
   - Tracks `subqueryDepth` during subquery decorrelation so nested `IN (SELECT ...)` clauses inside `EXISTS (...)` are never pulled into the outer query's joins, and supports `(array_agg(... ORDER BY ... DESC NULLS LAST))[1]` 1-based array subscripting.
5. **Full-Text Search (`tsvector`, `ts_rank`, `ts_headline`)**:
   - Supports `tsv @@ to_tsquery(...)`, `ts_rank(...)`, and `ts_headline([config,] document, query [, options])` for highlighted search snippets.

---

## 2. Requirements & Setup

### 2.1 Build LionSQL Binary
```bash
# Build with WiredTiger disk B+Tree engine (Recommended)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go In-Memory OCC (compact) build (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 Pull Redis/Valkey and Official Docmost Images
Docmost requires a Redis-compatible store (Valkey 7.2+ or Redis 7+) for BullMQ background jobs and real-time state.

```bash
docker pull valkey/valkey:7.2-alpine
docker pull docmost/docmost:latest
```

---

## 3. Running & Connecting Docmost

### 3.1 Step 1: Start Valkey (Redis) Container
```bash
docker run -d \
  --name lionsql-valkey \
  -p 6379:6379 \
  valkey/valkey:7.2-alpine
```

### 3.2 Step 2: Start LionSQL Server

Bind `-pg` to `0.0.0.0:15435` (or `0.0.0.0:5433`) with `-dialect postgres` so the Docmost container can reach LionSQL on the host. When binding to a non-loopback address, LionSQL's Production Security Guard requires `-admin-pass`.

```bash
mkdir -p ./data_docmost
./bin/lionsql \
  -engine wiredtiger \
  -dialect postgres \
  -dir ./data_docmost \
  -pg 0.0.0.0:15435 \
  -tds "" \
  -http 127.0.0.1:18092 \
  -admin-pass=lionsql_test_pass_2026 \
  -dev
```

> [!NOTE]
> - Use `-engine compact` when running the pure-Go binary (built without `-tags wiredtiger`).
> - Remove `-dev` for production deployments and place LionSQL behind a TLS-terminating reverse proxy.

### 3.3 Step 3: Start Docmost Container

Provide a 64-character hex `APP_SECRET` and point `DATABASE_URL` to LionSQL's PostgreSQL listener (`host.docker.internal:15435`).

```bash
docker run -d \
  --name lionsql-docmost \
  -p 3005:3000 \
  -e APP_URL=http://localhost:3005 \
  -e APP_SECRET=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \
  -e DATABASE_URL=postgres://admin:lionsql_test_pass_2026@host.docker.internal:15435/lionsql \
  -e REDIS_URL=redis://host.docker.internal:6379/3 \
  -e STORAGE_DRIVER=local \
  docmost/docmost:latest
```

### 3.4 Step 4: Verify Setup
1. Watch the Docmost container logs until migrations complete:
   ```bash
   docker logs -f lionsql-docmost
   ```
   Wait for `Nest application successfully started` and `Listening on http://127.0.0.1:3000 / http://localhost:3005`.
2. Open `http://localhost:3005/` in your browser and complete the initial Workspace & Admin setup.
3. Verify Space creation, New Page creation/editing/reload persistence, and full-text search with highlighted snippets (`<b>...</b>`).

---

## 4. Regression Tests

LionSQL includes automated regression tests covering all Docmost SQL and PGWire compatibility requirements:

```bash
go test -race -v ./pkg/engine -run TestDocmost_
go test -race -v ./pkg/wire -run TestDocmost_
```

- [`pkg/engine/docmost_compat_test.go`](../pkg/engine/docmost_compat_test.go): Unnamed function parameters (`f_unaccent(text)`), `DEFAULT gen_uuid_v7()` with FK inserts, partial unique indexes (`spaces_personal_creator_unique`), `to_json(obj)` / `coalesce(json_agg(agg), '[]')`, `favorites` nested subqueries, quoted `WITH RECURSIVE` CTEs with comments, `(array_agg(... ORDER BY ... NULLS LAST))[1]`, and `ts_headline`.
- [`pkg/engine/services_wt_compat_test.go`](../pkg/engine/services_wt_compat_test.go): WiredTiger B+Tree regression tests for Docmost schemas, partial unique indexes, and CRUD workflows.
- [`pkg/wire/docmost_wire_test.go`](../pkg/wire/docmost_wire_test.go): `json(114)` / `jsonb(3802)` OID inference for scalar subqueries and `bool(16)` OID preservation in `resolveColumnOIDs`.

---

## 5. Production Tuning & Backup

### 5.1 Zero-Code Post-Hoc Tuning (`DURABILITY` / `TTL_COLUMN`)
Without modifying Docmost's source code, you can enforce automatic row expiration (TTL) on history or auxiliary tables:

```sql
-- Auto-expire page history rows after 90 days
ALTER TABLE page_history ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '90 days');
ALTER TABLE page_history SET (TTL_COLUMN = 'ttl_expires_at');
```

### 5.2 Online Hot Backup
```bash
curl -X POST http://127.0.0.1:18092/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_docmost"}'
```
