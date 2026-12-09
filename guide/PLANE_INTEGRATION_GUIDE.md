# Official Deployment and Operation Guide for Plane on LionSQL (`guide/PLANE_INTEGRATION_GUIDE.md`)

> - **Document Version**: v1.0.0
> - **Initial Created**: 2026-12-08
> - **Last Updated**: 2026-12-09
> - **Target Release**: LionSQL `main` (`f4908ff2`+)
> - **Target Application**: Plane Community Edition `0.23.1` (`makeplane/plane-backend:latest`, `makeplane/plane-frontend:latest`, `makeplane/plane-admin:latest`, Django `4.2.16` + `psycopg` — Unmodified official images)
> - **Supported Protocol**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` or custom port such as `:15434`)
> - **Verified Storage Engine**:
>   - **Compact (`compact`)** & **WiredTiger B+Tree (`wiredtiger`)** (Verified end-to-end with live Docker + browser E2E and `pkg/engine/services_wt_compat_test.go`)
> - **한국어 문서**: [`guide/PLANE_INTEGRATION_GUIDE.ko.md`](PLANE_INTEGRATION_GUIDE.ko.md)

---

## 1. Overview & Compatibility Architecture

**Plane** is an open-source project and issue-tracking platform composed of a Django REST backend (`plane-backend`), a Next.js web application (`plane-frontend`), and an initial setup/admin portal (`plane-admin` at `/god-mode`). Using Django ORM and the `psycopg` 3 driver, it executes schema migrations, server-side cursors, unhyphenated 32-char hex `::uuid` casts, scalar subqueries in `INSERT ... VALUES`, and `SELECT DISTINCT` aliased `ORDER BY` queries.

With LionSQL as the backend RDBMS, you can run the official `makeplane/plane-*` Docker images with zero source code modifications.

### Key Compatibility Features

1. **Django 4.2 Migrations & Server-Side Cursors**:
   - Handles `42P07` duplicate-object exception mapping, `timestamptz` introspection, and `DROP COLUMN ... CASCADE`.
   - Natively supports PGWire server-side cursors (`Declare` / `Describe(P)` / `pg_cursors`).
2. **Django `psycopg` `::uuid` Normalization & Index Lookup**:
   - Normalizes unhyphenated 32-char hex UUID casts such as `'27c0a153459d4e9fb110346c53e6ec3a'::uuid` into canonical `8-4-4-4-12` format across `PRIMARY KEY` lookups, secondary `UNIQUE INDEX` lookups (e.g. `uq_profiles_user_id`), and `INSERT ... RETURNING` foreign key validation (`project_identifiers.project_id`).
3. **`INSERT ... VALUES` Scalar Subqueries & `SELECT DISTINCT` Ordering**:
   - Evaluates scalar subqueries inside `INSERT ... VALUES` (e.g. `INSERT INTO "dashboard_widgets" ... VALUES (..., (SELECT U0."id" FROM "widgets" ...))`).
   - Validates `SELECT DISTINCT "issues"."created_at" AS "col1" ... ORDER BY "issues"."created_at"` (`42P10`) against both the underlying projection expression and its alias.

---

## 2. Requirements & Setup

### 2.1 Build LionSQL Binary
```bash
# Build with WiredTiger disk B+Tree engine (Recommended)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go In-Memory OCC (compact) build (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 Pull Valkey and Official Plane Images
```bash
docker pull valkey/valkey:7.2-alpine
docker pull makeplane/plane-backend:latest
docker pull makeplane/plane-frontend:latest
docker pull makeplane/plane-admin:latest
docker pull nginx:alpine
```

---

## 3. Running & Connecting Plane

### 3.1 Step 1: Start Valkey (Redis) Container
```bash
docker run -d \
  --name lionsql-valkey \
  -p 6379:6379 \
  valkey/valkey:7.2-alpine
```

### 3.2 Step 2: Start LionSQL Server

Bind `-pg` to `0.0.0.0:15434` (or `0.0.0.0:5433`) with `-dialect postgres` so the Plane backend container can reach LionSQL on the host.

```bash
mkdir -p ./data_plane
./bin/lionsql \
  -engine wiredtiger \
  -dialect postgres \
  -dir ./data_plane \
  -pg 0.0.0.0:15434 \
  -tds "" \
  -http 127.0.0.1:18091 \
  -admin-pass=lionsql_test_pass_2026 \
  -dev
```

> [!NOTE]
> - Use `-engine compact` when running the pure-Go binary (built without `-tags wiredtiger`).
> - Remove `-dev` in production deployments and configure online hot backups via `/api/backup`.

### 3.3 Step 3: Run Migrations & Start Plane Backend API

Run `python manage.py migrate` once, then start `gunicorn`.

```bash
docker run --rm \
  -e DATABASE_URL=postgres://admin:lionsql_test_pass_2026@host.docker.internal:15434/lionsql \
  -e REDIS_URL=redis://host.docker.internal:6379/2 \
  -e AMQP_URL=redis://host.docker.internal:6379/2 \
  -e SECRET_KEY=test-secret-key-for-lionsql-compat-check \
  makeplane/plane-backend:latest \
  python manage.py migrate

docker run -d \
  --name lionsql-plane-api \
  -p 8000:8000 \
  -e DATABASE_URL=postgres://admin:lionsql_test_pass_2026@host.docker.internal:15434/lionsql \
  -e REDIS_URL=redis://host.docker.internal:6379/2 \
  -e AMQP_URL=redis://host.docker.internal:6379/2 \
  -e SECRET_KEY=test-secret-key-for-lionsql-compat-check \
  -e DEBUG=1 \
  -e WEB_URL=http://localhost:3002 \
  -e CORS_ALLOWED_ORIGINS=http://localhost:3002 \
  makeplane/plane-backend:latest \
  gunicorn -w 2 -b 0.0.0.0:8000 plane.wsgi:application
```

### 3.4 Step 4: Start Plane Frontend, Admin (`/god-mode`), and Nginx Proxy

Use an Nginx reverse proxy on `:3002` so frontend, `/god-mode`, `/api/`, and `/auth/` share the same origin for session cookies and CSRF.

```bash
docker run -d \
  --name lionsql-plane-web \
  -p 3003:3000 \
  -e HOSTNAME=0.0.0.0 \
  -e PORT=3000 \
  -e NEXT_PUBLIC_API_BASE_URL=http://localhost:3002 \
  -e API_BASE_URL=http://host.docker.internal:8000 \
  makeplane/plane-frontend:latest \
  node web/server.js

docker run -d \
  --name lionsql-plane-admin \
  -p 3004:3000 \
  -e HOSTNAME=0.0.0.0 \
  -e PORT=3000 \
  -e NEXT_PUBLIC_API_BASE_URL=http://localhost:3002 \
  -e NEXT_PUBLIC_ADMIN_BASE_PATH=/god-mode \
  makeplane/plane-admin:latest \
  node admin/server.js
```

Write `/tmp/plane_nginx.conf`:
```nginx
server {
    listen 3002;
    server_name localhost;
    client_max_body_size 50M;

    location /api/ {
        proxy_pass http://host.docker.internal:8000/api/;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    location /auth/ {
        proxy_pass http://host.docker.internal:8000/auth/;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    location /god-mode {
        proxy_pass http://host.docker.internal:3004/god-mode;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }

    location / {
        proxy_pass http://host.docker.internal:3003/;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }
}
```

Start Nginx:
```bash
docker run -d \
  --name lionsql-plane-proxy \
  -p 3002:3002 \
  -v /tmp/plane_nginx.conf:/etc/nginx/conf.d/default.conf:ro \
  nginx:alpine
```

---

## 4. Verification

1. **Check API & `/god-mode` Health**:
   ```bash
   curl -sS -o /dev/null -w "web=%{http_code}\n" http://localhost:3002/
   curl -sS -o /dev/null -w "god_mode=%{http_code}\n" http://localhost:3002/god-mode/
   curl -sS http://localhost:3002/api/instances/
   ```
2. **Verify UI Workflows**:
   - Open `http://localhost:3002/`, click **Get started**, complete initial admin setup on `/god-mode/`, and sign in.
   - Create a workspace, create a project (`projects` + `project_identifiers` + `dashboard_widgets`), and create/list issues (`SELECT DISTINCT ... ORDER BY`).
