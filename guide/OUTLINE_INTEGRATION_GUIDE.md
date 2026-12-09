# Official Deployment and Operation Guide for Outline on LionSQL (`guide/OUTLINE_INTEGRATION_GUIDE.md`)

> - **Document Version**: v1.0.0
> - **Initial Created**: 2026-12-08
> - **Last Updated**: 2026-12-09
> - **Target Release**: LionSQL `main` (`d7732fff`+)
> - **Target Application**: Outline (`outlinewiki/outline:latest`, Sequelize ORM + `pg`, Node.js — Unmodified official image)
> - **Supported Protocol**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` or custom port such as `:15433`)
> - **Verified Storage Engine**:
>   - **Compact (`compact`)** & **WiredTiger B+Tree (`wiredtiger`)** (Verified end-to-end with live Docker + browser E2E and `pkg/engine/services_wt_compat_test.go`)
> - **한국어 문서**: [`guide/OUTLINE_INTEGRATION_GUIDE.ko.md`](OUTLINE_INTEGRATION_GUIDE.ko.md)

---

## 1. Overview & Compatibility Architecture

**Outline** is a popular open-source team knowledge base and collaborative wiki built on Node.js. It uses Sequelize ORM with the `pg` driver to run schema migrations, multi-join derived table queries, JSONB path operations, and PostgreSQL `tsvector`-based full-text search.

With LionSQL as the backend RDBMS, you can run the official `outlinewiki/outline:latest` Docker image with zero source code modifications.

### Key Compatibility Features

1. **Full Sequelize Migration & Catalog Introspection Support**:
   - Executes all initial migrations cleanly, including `CREATE TYPE ... AS ENUM`, `CREATE INDEX CONCURRENTLY`, `ALTER TABLE ... VALIDATE CONSTRAINT`, `CREATE OR REPLACE FUNCTION ... RETURNS trigger ... LANGUAGE plpgsql`, and `CREATE OR REPLACE TRIGGER ... EXECUTE PROCEDURE ...()`.
   - Natively supports `showIndex` catalog queries, `pg_get_indexdef`, and `array_agg(a.attname)` (`_name` OID `1003`) array metadata.
2. **Derived Tables, Multi-Dot Aliases & Nested `JOIN` Accuracy**:
   - Handles Sequelize's `FROM (SELECT ... LIMIT ... OFFSET ...) AS "document"` derived tables combined with multiple `LEFT OUTER JOIN` clauses.
   - Preserves multi-dot column and table aliases such as `"collection->memberships"."id" AS "collection.memberships.id"` without stripping schema prefixes.
   - Supports nested parenthesized `JOIN (...)` syntax, JSON path operators `#>` / `#>>`, and `TypeJSON` OIDs (`3802`/`114`).
3. **Lightweight PostgreSQL Full-Text Search (FTS) & `BEFORE` Triggers**:
   - Natively evaluates `tsvector @@ tsquery` (`TokenTSMatch`), `to_tsvector`, `setweight`, `tsvector || tsvector`, `to_tsquery`, `plainto_tsquery`, `phraseto_tsquery`, `websearch_to_tsquery`, `ts_rank`, `ts_rank_cd`, `numnode`, and `array_to_string`.
   - Executes PL/pgSQL `BEFORE INSERT OR UPDATE` trigger assignments (`NEW.<col> := <expr>`) such as `documents_search_trigger()` across both simple and PGWire extended/prepared queries so `"searchVector"` is updated synchronously on every document write.

---

## 2. Requirements & Setup

### 2.1 Build LionSQL Binary
```bash
# Build with WiredTiger disk B+Tree engine (Recommended)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go In-Memory OCC (compact) build (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 Pull Redis/Valkey and Official Outline Images
Outline requires a Redis-compatible store (Valkey 7.2+ or Redis 7+) for sessions and background queues.

```bash
docker pull valkey/valkey:7.2-alpine
docker pull outlinewiki/outline:latest
```

---

## 3. Running & Connecting Outline

### 3.1 Step 1: Start Valkey (Redis) Container
```bash
docker run -d \
  --name lionsql-valkey \
  -p 6379:6379 \
  valkey/valkey:7.2-alpine
```

### 3.2 Step 2: Start LionSQL Server

Bind `-pg` to `0.0.0.0:15433` (or `0.0.0.0:5433`) with `-dialect postgres` so the Outline container can reach LionSQL on the host. When binding to a non-loopback address, LionSQL's Production Security Guard requires `-admin-pass`.

```bash
mkdir -p ./data_outline
./bin/lionsql \
  -engine wiredtiger \
  -dialect postgres \
  -dir ./data_outline \
  -pg 0.0.0.0:15433 \
  -tds "" \
  -http 127.0.0.1:18090 \
  -admin-pass=lionsql_test_pass_2026 \
  -dev
```

> [!NOTE]
> - `-tds ""` disables the TDS (`:1433`) listener when only PGWire is needed.
> - Use `-engine compact` when running the pure-Go binary, and remove `-dev` in production.
> - On Linux with Docker `--network host`, you may bind `-pg 127.0.0.1:15433` instead.

### 3.3 Step 3: Start Outline Container

For local HTTP testing (`http://localhost:3001`), set `PGSSLMODE=disable` and `FORCE_HTTPS=false`, and provide 64-character hex values for `SECRET_KEY` and `UTILS_SECRET`.

```bash
docker run -d \
  --name lionsql-outline \
  -p 3001:3001 \
  -e DATABASE_URL=postgres://admin:lionsql_test_pass_2026@host.docker.internal:15433/lionsql \
  -e PGSSLMODE=disable \
  -e FORCE_HTTPS=false \
  -e REDIS_URL=redis://host.docker.internal:6379/1 \
  -e SECRET_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \
  -e UTILS_SECRET=abcdef0123456789abcdef0123456789abcdef0123456789abcdef01234567 \
  -e URL=http://localhost:3001 \
  -e PORT=3001 \
  -e NODE_ENV=production \
  -e FILE_STORAGE=local \
  -e FILE_STORAGE_LOCAL_ROOT_DIR=/tmp/outline-data \
  outlinewiki/outline:latest
```

---

## 4. Verification

1. **Check Migration & Startup Logs**:
   ```bash
   docker logs -f lionsql-outline
   ```
   Wait for Sequelize migrations to finish and `Listening on http://localhost:3001` to appear.
2. **Verify UI & Core Workflows**:
   - Open `http://localhost:3001` in your browser, sign in / create the initial workspace.
   - Create a new document (`New doc`), edit its title and body, and verify sidebar navigation.
   - Use the search bar to verify full-text search (`documents.search`) returns newly created and updated documents immediately.

---

## 5. Production Tuning & Backup

### 5.1 Zero-Code Post-Hoc Tuning (`DURABILITY` / `TTL_COLUMN`)
To prevent audit log tables (`events`) from growing unbounded, you can apply TTL expiration directly in LionSQL without modifying Outline:

```sql
-- Auto-expire audit events after 90 days
ALTER TABLE events ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '90 days');
ALTER TABLE events SET (TTL_COLUMN = 'ttl_expires_at');
```

### 5.2 Online Hot Backup
```bash
curl -X POST http://127.0.0.1:18090/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_outline"}'
```
