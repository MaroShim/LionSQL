# LionSQL Umami Integration Guide (`UMAMI_INTEGRATION_GUIDE.md`)

> - **Document Version**: v1.2.0
> - **Initial Created**: 2026-11-01
> - **Last Updated**: 2026-11-16
> - **Target Release**: LionSQL v0.93.0+
> - **Target Application**: Umami v2 (Web Analytics Platform)
> - **Protocol**: **PostgreSQL Wire Protocol v3** (`TCP :5433`)
> - **한국어 문서**: [`guide/UMAMI_INTEGRATION_GUIDE.ko.md`](UMAMI_INTEGRATION_GUIDE.ko.md)

---

## 1. Overview

Umami is a privacy-focused open-source alternative to Google Analytics.
LionSQL natively supports the PostgreSQL Wire Protocol (TCP :5433), enabling you to run Umami directly against a single self-contained LionSQL executable without external database daemons or connection proxies.

---

## 2. Prerequisites

- LionSQL binary (`bin/lionsql`)
- Docker or Podman (for running the official Umami container)

---

## 3. Step-by-Step Setup

### Step 1: Start LionSQL Daemon
```bash
./bin/lionsql -dir data_umami -engine wiredtiger -pg 0.0.0.0:5433 -admin-pass="YourSecurePassword!"
```

### Step 2: Run Umami Container
Point the `DATABASE_URL` environment variable to LionSQL's PGWire listener (`host.docker.internal` allows the container to reach the host):

```bash
docker run -d --name umami \
  -p 3001:3000 \
  -e DATABASE_URL="postgresql://admin:YourSecurePassword!@host.docker.internal:5433/lionsql?sslmode=disable" \
  -e APP_SECRET="lionsql-umami-secret-key-32chars-min!" \
  ghcr.io/umami-software/umami:postgresql-latest
```

### Step 3: Access and Initial Login
Open `http://localhost:3001` in your browser and sign in with the default credentials:
- **Username**: `admin`
- **Password**: `umami`

---

## 4. Website Registration & Tracking Script

1. In the dashboard, navigate to **Settings** > **Websites** > **Add Website**.
2. Enter your site Name and Domain, then save.
3. Copy the tracking snippet and paste it into the `<head>` section of your website:
   ```html
   <script defer src="http://localhost:3001/script.js" data-website-id="<YOUR_WEBSITE_ID>"></script>
   ```

---

## 5. Production Tuning & Backup

### 5.1 Zero-Code Post-Hoc Tuning (`DURABILITY` / `TTL_COLUMN`)
Umami's `website_event` table grows continuously with site traffic. You can enforce automatic retention (TTL) directly in LionSQL without modifying Umami's schema migrations:

```sql
-- Auto-expire web analytics events after 90 days
ALTER TABLE website_event ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '90 days');
ALTER TABLE website_event SET (TTL_COLUMN = 'ttl_expires_at');
```

### 5.2 Online Hot Backup
```bash
curl -X POST http://127.0.0.1:8090/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_umami"}'
```
