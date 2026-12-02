# Official Vaultwarden Integration & Deployment Guide with LionSQL (`guide/VAULTWARDEN_INTEGRATION_GUIDE.md`)

> - **Document Version**: v1.3.0
> - **Initial Created**: 2026-11-01
> - **Last Updated**: 2026-11-30
> - **Target Release**: LionSQL v0.95.0+
> - **Integration Target**: Vaultwarden (Stock official Docker image `vaultwarden/server:latest` without modifications)
> - **Supported Wire Protocol**:
>   - **PostgreSQL Wire Protocol v3** (Default TCP `:5433`)
> - **Reference Documents**:
>   - Integration Report: [`notes/VAULTWARDEN_INTEGRATION_REPORT.ko.md`](../notes/reports/VAULTWARDEN_INTEGRATION_REPORT.ko.md)
>   - Modular Architecture Plan: [`notes/MODULAR_ARCHITECTURE_PLAN.ko.md`](../notes/plans/archive/MODULAR_ARCHITECTURE_PLAN.ko.md)
> - **한국어 문서**: [`guide/VAULTWARDEN_INTEGRATION_GUIDE.ko.md`](VAULTWARDEN_INTEGRATION_GUIDE.ko.md)

---

## 1. Overview and Architectural Advantages

**Vaultwarden** is a lightweight, alternative Bitwarden-compatible server written in Rust using the Rocket web framework and Diesel ORM (with PostgreSQL backend support). It is fully compatible with official Bitwarden desktop, browser extension, CLI, and mobile clients.

LionSQL operates as an autonomous, single-binary, **Zero-Sidecar OLTP database engine** with no external daemon dependencies (no PgBouncer, Redis, or etcd), fully serving the **PostgreSQL Wire Protocol (`:5433`)**.

Using LionSQL as the backend RDBMS for Vaultwarden delivers distinct enterprise advantages:

1. **Zero Source Code Changes**:
   - Runs stock official Vaultwarden Docker containers (`vaultwarden/server:latest`) or binaries without modifying a single line of application source code or migration SQL.
   - Fully satisfies Diesel ORM's strict binary serialization requirements (such as 8-byte integer timestamp OID 1114) and introspective system catalog queries.
2. **100% Automatic Execution of 47 Diesel Migrations**:
   - All 47 PostgreSQL migrations run cleanly on first startup without errors, automatically creating all 29 relational tables.
3. **Composite Primary Key & Conflict Resolution Support**:
   - Seamlessly handles `ON CONFLICT DO UPDATE` over composite primary keys such as `devices (uuid, user_uuid)`, ensuring smooth multi-device token synchronization.
4. **Minimal Footprint & Single Standalone Binary**:
   - Replaces heavy database containers with LionSQL's compact footprint, powered by sub-microsecond VDBE execution and WiredTiger lock-free B+Tree storage.

---

## 2. Quick Start: Docker Compose Setup

The most streamlined deployment method uses Docker Compose.

### Sample `docker-compose.yml`

```yaml
version: '3.8'

services:
  lionsql:
    image: lionsql:latest  # or local host-built binary
    container_name: lionsql
    restart: unless-stopped
    ports:
      - "5433:5433"   # PostgreSQL Wire Protocol
      - "8090:8090"   # LionSQL Web Studio & REST API
    volumes:
      - ./data/lionsql:/data
    command: ["lionsql", "-dir", "/data", "-engine", "wiredtiger", "-pg", "0.0.0.0:5433", "-admin-pass", "VaultwardenDBPass2026!"]

  vaultwarden:
    image: vaultwarden/server:latest
    container_name: vaultwarden
    restart: unless-stopped
    depends_on:
      - lionsql
    ports:
      - "8443:80"     # Vaultwarden Web Vault HTTPS (https://localhost:8443)
    environment:
      - DATABASE_URL=postgresql://admin:VaultwardenDBPass2026!@lionsql:5433/vaultwarden
      - SIGNUPS_ALLOWED=true
      - WEBSOCKET_ENABLED=true
      - ROCKET_TLS={certs="/ssl/cert.pem",key="/ssl/key.pem"}
    volumes:
      - ./data/vaultwarden:/data
      - ./ssl:/ssl:ro
```

---

## 3. Manual Deployment Instructions

### 3.1 Start LionSQL Server
Launch LionSQL with the WiredTiger storage engine and PostgreSQL wire listener:

```bash
mkdir -p data_vaultwarden
./bin/lionsql -dir data_vaultwarden -engine wiredtiger -pg 0.0.0.0:5433 -admin-pass="VaultwardenDBPass2026!"
```

### 3.2 Launch Vaultwarden Container (HTTPS Recommended)

Bitwarden clients (Web Vault, Chrome/Firefox/Safari extensions, mobile apps) strictly require **HTTPS connections** due to Web Crypto API (`window.crypto.subtle`) security constraints. Connecting over insecure `http://` causes clients to throw `Insecure URL not allowed. All URLs must use HTTPS.`. It is strongly recommended to enable Vaultwarden's built-in Rocket TLS engine.

#### 1) Generate SSL Certificate (Host Terminal)
```bash
mkdir -p data_vaultwarden/ssl
openssl req -x509 -newkey rsa:2048 -nodes \
  -keyout data_vaultwarden/ssl/key.pem \
  -out data_vaultwarden/ssl/cert.pem \
  -days 3650 \
  -subj "/CN=localhost" \
  -addext "subjectAltName=DNS:localhost,IP:127.0.0.1"
```

> [!TIP]
> Modern Chromium browsers and Web Vault (2026.7.0+) reject plain `http://` and block untrusted self-signed certificates (`net::ERR_CERT_AUTHORITY_INVALID`). For local browser access, generate a locally trusted certificate using [`mkcert`](https://github.com/FiloSottile/mkcert) or add `cert.pem` to your OS trust store.

#### 2) Launch Container
Connect Vaultwarden to the host LionSQL instance:

```bash
docker run -d --name vaultwarden \
  -v "$(pwd)/data_vaultwarden/vw-data:/data" \
  -v "$(pwd)/data_vaultwarden/ssl:/ssl:ro" \
  -e DATABASE_URL="postgresql://admin:VaultwardenDBPass2026!@host.docker.internal:5433/vaultwarden" \
  -e SIGNUPS_ALLOWED="true" \
  -e ROCKET_TLS='{certs="/ssl/cert.pem",key="/ssl/key.pem"}' \
  -p 8443:80 \
  vaultwarden/server:latest
```

#### 3) Port Mapping and Access URL
* **Port Mapping Mechanics (`-p 8443:80`)**: Vaultwarden's internal web server (Rocket) listens on port 80 by default. When `ROCKET_TLS` is activated, container port 80 automatically switches to an HTTPS endpoint. To avoid requiring superuser (root) privileges on the host and prevent port collisions with existing local web servers (ports 80 and 443), host port `8443` is mapped to container port `80` (`-p 8443:80`).
* **Connection URL**: Access the Web Vault and configure Bitwarden clients using **`https://localhost:8443`**. (To bind directly to the standard HTTPS port, use `-p 443:80` with elevated privileges.)

> **Important**: Vaultwarden persists RSA keys and attachments inside `/data`. Without a persistent volume mount (`-v ...:/data`), the container halts immediately with `[ERROR] No persistent volume!`.

Upon launch, Vaultwarden's output confirms pending Diesel migrations and starts the HTTPS listener:
```
[INFO] Running all pending migrations...
[INFO] Executing migration: 2019-09-12-100000_create_tables
[INFO] Executing migration: ...
[INFO] Executing migration: 2026-10-07-120000_add_org_policy_revision_date
[INFO] Rocket has launched from https://0.0.0.0:80
```

---

## 4. Maintenance and Backup

Because LionSQL adheres to a unified single-directory architecture, maintenance is simple and reliable.

### 4.1 Offline Snapshot Backup
With LionSQL cleanly stopped or during a maintenance window, archive the data directory:
```bash
tar -czvf vaultwarden_backup_$(date +%Y%m%d).tar.gz data_vaultwarden/
```

### 4.2 Health Inspection via CLI or Web Studio
Inspect schema migration status using standard PostgreSQL CLI (`psql`) or LionSQL Web Studio (`http://localhost:8090/_/` or `:8091`):

```bash
psql -h 127.0.0.1 -p 5433 -U admin -d vaultwarden -c "SELECT count(*) FROM __diesel_schema_migrations;"
# Output: 47
```

---

## 5. Troubleshooting & FAQ

### Q: Bitwarden client displays "Insecure URL not allowed. All URLs must use HTTPS."
* **Cause**: Bitwarden Web Vault and extension rely on browser Web Crypto API (`window.crypto.subtle`) for end-to-end encryption. W3C specifications disable this API in non-secure contexts (`http://`), prompting the client to reject the URL.
* **Resolution**:
  1. Configure `ROCKET_TLS` and SSL certificates as described in Section 3.2, then connect to `https://localhost:8443`.
  2. On initial browser visit, bypass the self-signed warning via `[Advanced] -> [Proceed to localhost (unsafe)]`.
  3. To trust the certificate on macOS without browser warnings:
     ```bash
     security add-trusted-cert -d -r trustRoot -k ~/Library/Keychains/login.keychain-db data_vaultwarden/ssl/cert.pem
     ```

### Q: Container exits immediately with "No persistent volume!"
* **Cause**: Modern Vaultwarden container releases require an explicit persistent volume to guard against accidental data loss.
* **Resolution**: Ensure `-v $(pwd)/vw-data:/data` is present in your docker command, or supply `-e I_REALLY_WANT_VOLATILE_STORAGE=true` for ephemeral testing.

### Q: Does LionSQL handle multi-action `ALTER TABLE` statements?
Yes. LionSQL natively splits and executes compound `ALTER TABLE` statements (e.g. `ALTER COLUMN ... TYPE ..., ALTER COLUMN ... SET NOT NULL`) sequentially, guaranteeing complete compatibility with Diesel ORM migrations.

### Q: Are timestamps properly synchronized across official clients?
Yes. LionSQL maps PostgreSQL datetime types to OID 1114 (`TIMESTAMP`) with 8-byte binary integer encoding (microseconds since 2000-01-01), preventing deserialization panics in Rust client runtimes. Configure client server URL to `https://<host>:8443`.
