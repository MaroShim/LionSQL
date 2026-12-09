# Official Deployment and Operation Guide for Redmine on LionSQL (`guide/REDMINE_INTEGRATION_GUIDE.md`)

> - **Document Version**: v1.0.0
> - **Initial Created**: 2026-12-08
> - **Last Updated**: 2026-12-09
> - **Target Release**: LionSQL `main` (`b34d7bc1`+)
> - **Target Application**: Redmine `7.0.4.stable` (`redmine:latest`, Rails `8.1.4.1`, Ruby `4.0.10`, `pg-1.6.3`, Puma `8.1.4` — Unmodified official image)
> - **Supported Protocol**:
>   - **PostgreSQL Wire Protocol v3** (Default TCP `:5433`)
> - **Verified Storage Engine**:
>   - **In-Memory OCC (`compact` / `memory`)** & **WiredTiger B+Tree (`wiredtiger`)** (Verified end-to-end with live Docker + browser E2E and `pkg/engine/services_wt_compat_test.go`)
> - **한국어 문서**: [`guide/REDMINE_INTEGRATION_GUIDE.ko.md`](REDMINE_INTEGRATION_GUIDE.ko.md)

---

## 1. Overview & Compatibility Architecture

**Redmine** is a widely used open-source project management and issue-tracking web application built on Ruby on Rails. It uses ActiveRecord ORM with the `pg` driver to run schema migrations, `SchemaDumper` catalog introspection, and relational queries.

With LionSQL as the backend RDBMS, you can run the official `redmine:latest` Docker image with zero source code modifications.

### Key Compatibility Features

1. **Full Rails 8 ActiveRecord Migration & `SchemaDumper` Support**:
   - Executes all schema migrations cleanly from `1 Setup` through `20260520164915 AddPrivateByDefaultToTrackers`, as well as `SchemaDumper` (`foreign_keys`, `indexes`).
   - Natively supports the `max_identifier_length` (`63`) read-only parameter, the `format_type(oid, typmod)` catalog function, `pg_index` primary key lookups (`attname`, `indisprimary`, `::regclass`), and `pg_get_indexdef` / `columns` array metadata.
2. **Transaction & DDL Consistency**:
   - Handles `ROLLBACK` outside an active transaction as a benign no-op per PostgreSQL behavior.
   - Supports in-transaction `UPDATE` combined with `DROP COLUMN` via commit-time schema remapping (`remapRowToSchema`).
3. **Complex Subqueries & `DISTINCT` Ordering**:
   - Supports `SELECT DISTINCT table.* ... ORDER BY table.col` and `IN (SELECT DISTINCT col FROM tbl)` subquery decorrelation.

---

## 2. Requirements & Setup

### 2.1 Build LionSQL Binary
```bash
# Build with WiredTiger disk B+Tree engine (Recommended)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go In-Memory OCC (compact/memory) build (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 Pull Official Redmine Docker Image
```bash
docker pull redmine:latest
```

---

## 3. Running & Connecting Redmine

### 3.1 Step 1: Start LionSQL Server

Bind `-pg` to `0.0.0.0:5433` so the Redmine container can reach LionSQL on the host. When binding to a non-loopback address (`0.0.0.0`), LionSQL's Production Security Guard requires `-admin-pass` or `LIONSQL_ADMIN_PASS`.

```bash
./bin/lionsql \
  -engine wiredtiger \
  -dir ./data_redmine \
  -pg 0.0.0.0:5433 \
  -tds "" \
  -http 127.0.0.1:8090 \
  -admin-pass=<your-admin-password> \
  -dev
```

> [!NOTE]
> - `-tds ""` disables the TDS (`:1433`) listener when only PGWire is needed.
> - Use `-engine compact` when running the pure-Go binary, and remove `-dev` in production.
> - On Linux with Docker `--network host`, you may bind `-pg 127.0.0.1:5433` instead.

### 3.2 Step 2: Start Redmine Container

The official Redmine image defaults `REDMINE_DB_PORT` to `5432` if omitted, so explicitly pass `REDMINE_DB_PORT=5433` to match LionSQL's default PGWire port.

```bash
docker run -d \
  --name lionsql-redmine \
  -p 3000:3000 \
  -e REDMINE_DB_POSTGRES=host.docker.internal \
  -e REDMINE_DB_PORT=5433 \
  -e REDMINE_DB_DATABASE=redmine \
  -e REDMINE_DB_USERNAME=postgres \
  -e REDMINE_DB_PASSWORD=<your-admin-password> \
  -e REDMINE_SECRET_KEY_BASE=<your-secret-key-base> \
  redmine:latest
```

Follow the container logs to confirm migrations complete and Puma starts listening:

```bash
docker logs -f lionsql-redmine
```

Once initialized, Puma serves HTTP traffic on `http://0.0.0.0:3000`.

---

## 4. E2E & Web UI Verification

### 4.1 HTTP Health Check
```bash
curl -I http://127.0.0.1:3000/
curl -I http://127.0.0.1:3000/login
```
Both endpoints should return `HTTP/1.1 200 OK`.

### 4.2 Browser Setup, Default Configuration & Issue Creation
1. Open `http://127.0.0.1:3000/login` in a browser.
2. Sign in with the default administrator credentials (`admin` / `admin`) and update the password when prompted.
3. Navigate to **Administration** and click **Load the default configuration** to seed default trackers (`Bug`, `Feature`, `Support`), issue statuses, roles, and priorities (`Default configuration successfully loaded.`).
4. Create a new project (e.g., `lionsql-e2e`).
5. Open **New issue** inside the project, create issue `#1`, and reload the page to verify persistence.

---

## 5. Troubleshooting

### Q1: LionSQL refuses to start with `-pg 0.0.0.0:5433` due to missing password
- **Cause**: LionSQL's Production Security Guard requires `-admin-pass` or `LIONSQL_ADMIN_PASS` whenever a listener binds to a non-loopback address such as `0.0.0.0`.
- **Fix**: Pass `-admin-pass=<your-admin-password>` to `lionsql` and set `REDMINE_DB_PASSWORD` to the same value.

### Q2: Redmine container fails to connect to `host.docker.internal:5433`
- **Cause**: Either LionSQL is bound only to `127.0.0.1:5433`, or `REDMINE_DB_PORT=5433` was omitted (causing Redmine to try `5432`).
- **Fix**: Start LionSQL with `-pg 0.0.0.0:5433` and ensure `-e REDMINE_DB_PORT=5433` is passed to `docker run`.

### Q3: Migration fails with `max_identifier_length`, `format_type`, or `pg_index` errors
- **Cause**: Running an older LionSQL binary built prior to the Rails 8 ActiveRecord `SchemaDumper` compatibility fixes.
- **Fix**: Rebuild `bin/lionsql` from `main` (`b34d7bc1` or later) and restart.

---

## 6. Production Tuning & Backup

### 6.1 Zero-Code Post-Hoc Tuning (`DURABILITY` / `TTL_COLUMN`)
Short-lived session or token tables (`tokens`) can be configured with automatic row expiration (TTL) directly in LionSQL without modifying Redmine:

```sql
-- Auto-expire session/API tokens after 30 days
ALTER TABLE tokens ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '30 days');
ALTER TABLE tokens SET (TTL_COLUMN = 'ttl_expires_at');
```

### 6.2 Online Hot Backup
```bash
curl -X POST http://127.0.0.1:8090/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_redmine"}'
```
