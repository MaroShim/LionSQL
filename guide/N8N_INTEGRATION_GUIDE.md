# Official n8n Deployment & Operations Guide on LionSQL (`guide/N8N_INTEGRATION_GUIDE.md`)

> - **Document Version**: v1.0.0
> - **Initial Created**: 2026-12-08
> - **Last Updated**: 2026-12-09
> - **Target Release**: LionSQL `main`
> - **Target Application**: n8n (`docker.n8n.io/n8nio/n8n:latest`, TypeORM + `pg` driver — zero source modification)
> - **Supported Wire Protocol**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` or custom port e.g. `:15436`)
> - **Verified Storage Engine**:
>   - **Compact (`compact`)** & **WiredTiger B+Tree (`wiredtiger`)** (Verified end-to-end with live Docker, 200+ TypeORM migrations, and `pkg/engine/services_wt_compat_test.go`)
> - **한국어 가이드**: [`guide/N8N_INTEGRATION_GUIDE.ko.md`](N8N_INTEGRATION_GUIDE.ko.md)

---

## 1. Overview & Compatibility Architecture

**n8n** is an open-source workflow automation platform built on Node.js with TypeORM and the `node-postgres` (`pg`) driver. On startup, it executes over 200 sequential TypeORM migrations and relies heavily on `pg_catalog` / `information_schema` introspection, in-transaction DDL+DML sequences, partial unique indexes, nested `json_agg(json_build_object(...))` collection queries, `JSONB_SET`, and `BEFORE TRUNCATE` triggers.

Running the official `docker.n8n.io/n8nio/n8n:latest` image directly on LionSQL requires **zero source-code modifications**.

### Key Compatibility Highlights

1. **TypeORM 200+ Migrations & In-Transaction DDL+DML Consistency**:
   - Uncommitted local rows (`tx.local`) are automatically remapped to the updated schema after in-transaction `ADD COLUMN`, `DROP COLUMN`, or `ALTER COLUMN TYPE` before subsequent `UPDATE` or `Scan` operations.
   - Supports `DROP CONSTRAINT "PK_..."`, `ADD CONSTRAINT ... PRIMARY KEY USING INDEX ...`, composite indexes containing `COALESCE(...)` expressions, `BEFORE TRUNCATE` triggers, and `setval(seq, NULL)`.
2. **PostgreSQL `INSERT INTO ... AS <alias>` & Unquoted Keyword Aliases**:
   - Supports TypeORM's `INSERT INTO "public"."deployment_key" AS "DeploymentKey"(...) ON CONFLICT DO NOTHING RETURNING ...` syntax as well as unquoted keyword aliases such as `AS count`.
3. **Partial Index Planner Isolation & Nested JSON Builders**:
   - Partial unique indexes (`CREATE UNIQUE INDEX ... WHERE ...`) are isolated from general `SELECT` index scans so queries with non-matching predicates never miss rows.
   - `JSONB_SET(..., '{userActivated}', 'false', true)` preserves native JSON booleans/numbers, nested `json_build_object(..., 'project', json_build_object(...))` avoids double-encoding, and PGWire emits `json(114)` / `jsonb(3802)` OIDs so `node-postgres` decodes nested objects cleanly.

---

## 2. Prerequisites

### 2.1 Build the LionSQL Binary
```bash
# Build with WiredTiger disk B+Tree engine (Recommended)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go In-Memory OCC (compact) build (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 Start LionSQL (PostgreSQL Wire)
```bash
mkdir -p ./n8n_data
./bin/lionsql \
  -dev \
  -admin-pass=lionsql_test_pass_2026 \
  -pg 0.0.0.0:15436 \
  -tds "" \
  -http 127.0.0.1:18093 \
  -dir ./n8n_data \
  -engine wiredtiger \
  -dialect postgres
```

> [!NOTE]
> - Bind `-pg 0.0.0.0:15436` so the `lionsql-n8n` Docker container can connect via `host.docker.internal`.
> - Use `-engine compact` when running the pure-Go binary, and remove `-dev` in production.

---

## 3. Launch the n8n Container

```bash
docker run --rm --name lionsql-n8n \
  -p 5678:5678 \
  -e DB_TYPE=postgresdb \
  -e DB_POSTGRESDB_HOST=host.docker.internal \
  -e DB_POSTGRESDB_PORT=15436 \
  -e DB_POSTGRESDB_DATABASE=lionsql \
  -e DB_POSTGRESDB_USER=admin \
  -e DB_POSTGRESDB_PASSWORD=lionsql_test_pass_2026 \
  -e N8N_SECURE_COOKIE=false \
  -e GENERIC_TIMEZONE=Asia/Seoul \
  docker.n8n.io/n8nio/n8n:latest
```

---

## 4. Verification

1. Open `http://localhost:5678` in your browser and complete the initial owner account setup.
2. Create a new workflow (`+` -> **New workflow**), add a **Manual Trigger** connected to an **Edit Fields (Set)** node (`message` = `hello lionsql`).
3. Save and click **Execute workflow**; confirm the node output shows `message: hello lionsql`.
4. Open the **Executions** tab (`ID#1`) and verify the completed execution record and output remain persisted in LionSQL.

---

## 5. Production Tuning & Backup

### 5.1 Zero-Code Post-Hoc Tuning (`DURABILITY` / `TTL_COLUMN`)
As workflows run repeatedly, n8n's `execution_entity` and `execution_data` tables grow rapidly. You can configure automatic row expiration (TTL) or relaxed durability directly in LionSQL without modifying n8n:

```sql
-- Auto-expire workflow execution history after 30 days (no INSERT changes needed)
ALTER TABLE execution_entity ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '30 days');
ALTER TABLE execution_entity SET (TTL_COLUMN = 'ttl_expires_at');

-- Optional: switch high-churn ephemeral execution data to memory-only durability
-- ALTER TABLE execution_data SET (DURABILITY = 'MEMORY_ONLY');
```

### 5.2 Online Hot Backup
```bash
curl -X POST http://127.0.0.1:18093/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_n8n"}'
```
