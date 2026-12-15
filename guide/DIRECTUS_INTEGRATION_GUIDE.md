# Official Directus Integration & Operations Guide on LionSQL (`guide/DIRECTUS_INTEGRATION_GUIDE.md`)

> - **Document Version**: v1.0.0
> - **Initial Created**: 2026-12-15
> - **Last Updated**: 2026-12-15
> - **Target Release**: LionSQL `main`
> - **Target Application**: Directus (`directus/directus:latest` 12.6.0, Knex + `@directus/schema` + `pg` driver — zero source modifications)
> - **Supported Wire Protocol**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` or custom port e.g. `:15433`)
> - **Verified Storage Engine**:
>   - **Compact (`compact`)** (Verified end-to-end via live Docker `bootstrap` with 111 migrations + Data Studio login, collection creation, field creation, and item CRUD; `WiredTiger` shares the same PGWire, virtual catalog, and SQL layers)
> - **한국어 가이드**: [`guide/DIRECTUS_INTEGRATION_GUIDE.ko.md`](DIRECTUS_INTEGRATION_GUIDE.ko.md)

---

## 1. Overview & Compatibility Architecture

**Directus** is an open-source headless CMS and data platform that wraps a SQL database with instant REST/GraphQL APIs and a Data Studio UI. On startup, Directus executes 110+ Knex schema migrations and inspects `information_schema` and `pg_catalog` metadata via `@directus/schema`.

With LionSQL as the backend RDBMS, the official `directus/directus:latest` Docker image runs unmodified (Zero-Code Change) across bootstrap, schema modeling, and Data Studio CRUD workflows.

### Key Compatibility & Architectural Highlights

1. **110+ Knex Migrations & Schema Evolution**:
   - Native support for creating Directus system tables (`directus_collections`, `directus_fields`, `directus_relations`, `directus_policies`, `directus_users`, etc.), `ALTER TABLE ... ADD/DROP CONSTRAINT`, `ADD/DROP COLUMN`, `SERIAL` sequences, and column defaults.
2. **`@directus/schema` Metadata Introspection Parity**:
   - `information_schema.columns` LEFT JOIN `information_schema.tables` with `column_default`, `is_identity`, and `table_type = 'BASE TABLE'`.
   - `pg_attribute` + `pg_class` + `pg_attrdef` + `LEFT JOIN LATERAL (... FROM pg_index ...)` with `pg_get_expr(ad.adbin, ad.adrelid)` default expression evaluation.
   - `pg_constraint` PK/FK/Unique introspection with `has_auto_increment`, plus `pg_index` single-column PK (`indnatts = 1`) lookup.
   - Bidirectional `::regnamespace` (`'public'::regnamespace`, `rel.relnamespace::regnamespace::text`) and `::regtype` (`att.atttypid::regtype::text`) casts across both row and VDBE evaluators.
3. **Quoted Reserved-Keyword Aliases & PG System Functions**:
   - Supports quoted keyword aliases on derived tables such as `FROM (SELECT ...) AS "inner"` as well as `pg_database_size` and relation size functions.

---

## 2. Prerequisites

### 2.1 Build LionSQL Binary
```bash
# Recommended: build with WiredTiger disk B+Tree engine
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go In-Memory OCC (compact) only (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 Start LionSQL Server (PostgreSQL Wire)
```bash
mkdir -p ./directus_data
./bin/lionsql \
  -admin-pass=DirectusStrongPass!2026 \
  -pg 0.0.0.0:15433 \
  -tds "" \
  -http 127.0.0.1:18090 \
  -dir ./directus_data \
  -engine compact
```

> [!NOTE]
> - Bind PGWire to `0.0.0.0:15433` so the Docker container (`lionsql-directus`) can reach the host LionSQL process via `host.docker.internal`. External bindings require `-admin-pass`.
> - Use `-engine wiredtiger` when built with `-tags wiredtiger`. Add `-dev` only when troubleshooting wire queries.

---

## 3. Bootstrap & Start Directus Container

Run `node cli.js bootstrap` to initialize Directus system tables and the first admin account, followed by `node cli.js start`:

```bash
docker run --rm --name lionsql-directus \
  -p 8055:8055 \
  --entrypoint sh \
  -e DB_CLIENT=pg \
  -e DB_HOST=host.docker.internal \
  -e DB_PORT=15433 \
  -e DB_DATABASE=master \
  -e DB_USER=postgres \
  -e DB_PASSWORD="DirectusStrongPass!2026" \
  -e SECRET="replace-with-a-long-random-secret-key-at-least-32-chars" \
  -e ADMIN_EMAIL=admin@example.com \
  -e ADMIN_PASSWORD=admin \
  directus/directus:latest \
  -c "node cli.js bootstrap && node cli.js start"
```

> [!TIP]
> On subsequent restarts against an already bootstrapped data directory, run `-c "node cli.js start"` (or use the image's default entrypoint).

---

## 4. Access & Verification

1. Open `http://localhost:8055` in your browser and sign in with `admin@example.com` / `admin`.
2. Click **Create Collection**, enter a collection name (e.g., `articles`), and keep the default Primary Key (`id`, Auto-Incremented Integer).
3. Go to **Settings -> Data Model -> `articles` -> Create Field**, add an **Input** field (`title`, String), and save.
4. Go to **Content -> `articles`**, create an item (`title: Hello LionSQL`), update it to `Updated LionSQL`, and delete it to confirm full Data Studio CRUD operation.

---

## 5. Production Operations & Backup

### 5.1 Online Hot Backup
```bash
curl -X POST http://127.0.0.1:18090/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_directus"}'
```
