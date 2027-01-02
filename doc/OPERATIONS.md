# LionSQL Production Deployment & Operations Runbook

> - **Created**: 2026-09-22
> - **Last Updated**: 2026-10-19


This guide details deployment patterns, operational runbooks, process supervision, disaster recovery, and security hardening for LionSQL in production environments.

---

## 1. System Requirements & Capacity Planning

### 1.1. Hardware Guidelines

| Workload Tier | Concurrent Connections | CPU Cores | Memory (RAM) | Storage Architecture |
|---|---|---|---|---|
| **Edge / Dev** | 1 - 100 | 2 cores | 2 GB | Standard SSD |
| **Standard OLTP** | 100 - 2,000 | 4 - 8 cores | 8 - 16 GB | NVMe SSD (Ext4 / XFS) |
| **High-Throughput Enterprise** | 2,000 - 20,000+ | 16 - 64 cores | 32 - 128 GB | Dedicated NVMe Array (RAID 10) |

### 1.2. Memory Allocation Hierarchy
Total process memory consumption is governed by:
$$\text{Total Memory} \approx \text{WiredTiger Cache} + (\text{Active Workers} \times \text{work\_mem}) + (\text{Client Connections} \times 4\text{KB})$$
- **WiredTiger Cache**: Defaults to 500MB (dynamically adjustable in code or config).
- **Worker Execution Memory**: `MaxWorkers * work_mem`. For 32 workers at 64MB `work_mem`, maximum execution memory is capped at 2GB.
- **Client Connections**: Handled via lightweight Go goroutines (~4KB stack overhead per connection).

---

## 2. Deployment Models

### 2.1. Linux Systemd Service (Recommended for Bare-Metal & VMs)

Create `/etc/systemd/system/lionsql.service`:

```ini
[Unit]
Description=LionSQL High-Concurrency OLTP Database Server
After=network.target local-fs.target
Documentation=https://github.com/lionsql/lionsql

[Service]
Type=simple
User=lionsql
Group=lionsql
WorkingDirectory=/var/lib/lionsql
ExecStart=/usr/local/bin/lionsql \
    -dir=/var/lib/lionsql/data \
    -engine=wiredtiger \
    -http=127.0.0.1:8090 \
    -pg=0.0.0.0:5433 \
    -tds=0.0.0.0:1433 \
    -work-mem=64MB \
    -max-workers=64 \
    -max-idle-sessions=128 \
    -auth=true \
    -admin-email=admin@company.com \
    -admin-pass=EnvSecurePassString

Restart=always
RestartSec=5s
LimitNOFILE=65536
LimitNPROC=32768
TimeoutStopSec=30s
KillMode=mixed
KillSignal=SIGTERM

[Install]
WantedBy=multi-user.target
```

Enable and start the service:
```bash
sudo systemctl daemon-reload
sudo systemctl enable --now lionsql
sudo systemctl status lionsql
```

---

### 2.2. Docker Container Deployment

Create a `Dockerfile`:

```dockerfile
FROM golang:1.26-bookworm AS builder
WORKDIR /app
COPY . .
RUN apt-get update && apt-get install -y libwiredtiger-dev
RUN go build -tags wiredtiger -buildvcs=false -o /bin/lionsql ./cmd/lionsql

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y libwiredtiger0 ca-certificates curl && rm -rf /var/lib/apt/lists/*
COPY --from=builder /bin/lionsql /usr/local/bin/lionsql

EXPOSE 8090 5433 1433
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/lionsql"]
CMD ["-dir=/data", "-http=0.0.0.0:8090", "-pg=0.0.0.0:5433", "-tds=0.0.0.0:1433"]
```

Run via Docker Compose:

```yaml
version: '3.8'

services:
  lionsql:
    image: lionsql:latest
    container_name: lionsql-db
    restart: unless-stopped
    ports:
      - "8090:8090"
      - "5433:5433"
      - "1433:1433"
    volumes:
      - lionsql-data:/data
    environment:
      - LIONSQL_AUTH=true
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8090/api/health"]
      interval: 10s
      timeout: 3s
      retries: 3

volumes:
  lionsql-data:
```

---

## 3. Background Daemon Lifecycle Controls

LionSQL includes native daemon lifecycle commands without external process wrappers:

```bash
# 1. Start as background daemon
./bin/lionsql start -dev -dir=/var/lib/lionsql/data

# 2. Check running daemon status and PID
./bin/lionsql status -dir=/var/lib/lionsql/data

# 3. Graceful restart (re-reads configuration, preserves active data)
./bin/lionsql restart -dev -dir=/var/lib/lionsql/data

# 4. Stop running daemon cleanly
./bin/lionsql stop -dir=/var/lib/lionsql/data
```

### Clean Teardown & Signal Handling
When receiving `SIGTERM` or `SIGINT`:
1. Closes TDS and PostgreSQL wire protocol listeners immediately, stopping incoming handshakes.
2. Reaps active client transactions and issues HTTP server graceful shutdown with a 15-second drain window.
3. Flushes in-flight write buffers, checkpoints B+Tree indexes, and invokes `engine.Close()`.
4. Exits with return code `0`.

---

## 4. Disaster Recovery & Backup Automation

### 4.1. Automated Daily Snapshot Backup via Cron

Create `/etc/cron.daily/lionsql-backup`:

```bash
#!/usr/bin/env bash
set -euo pipefail

BACKUP_DIR="/var/backups/lionsql"
TIMESTAMP=$(date +"%Y%m%d_%H%M%S")
TARGET_FILE="${BACKUP_DIR}/lionsql_backup_${TIMESTAMP}.tar.gz"

mkdir -p "${BACKUP_DIR}"

# Trigger live snapshot via local HTTP API without taking write locks
curl -fsS -OJ http://127.0.0.1:8090/api/backup > "${TARGET_FILE}"

# Retention: Delete backups older than 14 days
find "${BACKUP_DIR}" -name "lionsql_backup_*.tar.gz" -type f -mtime +14 -delete
```

Ensure permissions:
```bash
chmod +x /etc/cron.daily/lionsql-backup
```

---

### 4.2. Disaster Recovery & Restore Procedure

In the event of hardware failure or catastrophic corruption:

1. Provision a clean host and install the LionSQL binary.
2. Retrieve the latest backup archive (`lionsql_backup_YYYYMMDD_HHMMSS.tar.gz`).
3. Restore using the CLI utility:
   ```bash
   /usr/local/bin/lionsql restore \
       -dir=/var/lib/lionsql/data \
       -source=/var/backups/lionsql/lionsql_backup_latest.tar.gz
   ```
4. Start the server service:
   ```bash
   sudo systemctl start lionsql
   ```
5. Verify health:
   ```bash
   curl -fsS http://127.0.0.1:8090/api/health
   ```

---

## 5. Security & Network Hardening

### 5.1. Network Binding & Reverse Proxy

For public production environments:
1. Bind LionSQL HTTP API (`-http`) to `127.0.0.1:8090`.
2. Terminate TLS/HTTPS and WebSockets using Nginx or Caddy.

Example Nginx reverse proxy configuration:

```nginx
server {
    listen 443 ssl http2;
    server_name db.yourcompany.com;

    ssl_certificate /etc/letsencrypt/live/db.yourcompany.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/db.yourcompany.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8090;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # WebSocket & Server-Sent Events (SSE) support
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 86400s;
    }
}
```

### 5.2. Firewall Rules

| Port | Protocol | Default Exposure | Purpose |
|---|---|---|---|
| `5433` | TCP | Private VPC / Internal | PostgreSQL Wire Protocol (psql, application ORMs) |
| `1433` | TCP | Private VPC / Internal | Microsoft TDS Protocol (SSMS, sqlcmd, drivers) |
| `8090` | TCP | Localhost / Reverse Proxy | Embedded Web Studio, REST API, Health & Metrics |

### 5.3. Production Pre-Flight Security & Port Hardening Checklist

> [!CAUTION]
> **Zero-Trust Production Lockdown Requirement**:
> In development, LionSQL defaults to binding all listeners to `127.0.0.1` and provisions a default administrator account (`admin@lionsql.local` / `1234567890`) to facilitate frictionless local onboarding. **Deploying these defaults directly to staging or production is strictly forbidden.**

Before exposing LionSQL to network traffic, verify and enforce the following mandatory pre-flight controls:

1. **Mandatory Superuser Credential Override**:
   - LionSQL logs a prominent startup warning if the default password is unchanged:
     `WARNING: DEFAULT SUPERUSER PASSWORD HAS NOT BEEN CHANGED! CHANGE PASSWORD IMMEDIATELY TO PREVENT UNAUTHORIZED ACCESS!`
   - Override the default credentials via CLI flags or environment variables:
     ```bash
     -admin-email="dba@company.com" -admin-pass="StrongUniquePassphrase123!#"
     # Or via environment variables:
     export LIONSQL_ADMIN_EMAIL="dba@company.com"
     export LIONSQL_ADMIN_PASS="StrongUniquePassphrase123!#"
     ```

2. **Disabling Unused Wire Protocols (Minimizing Attack Surface & Port Collisions)**:
   - LionSQL concurrently initializes three distinct wire protocol listeners by default: PGWire (`:5433`), TDS (`:1433`), and HTTP/Studio (`:8090`).
   - If your production architecture only utilizes one protocol, disable all unused listeners to prevent port conflicts, conserve file descriptors, and eliminate unnecessary network exposure:
     ```bash
     # Case A: Pure PostgreSQL / ORM Microservice (Disable TDS and Web Studio)
     lionsql serve -pg=0.0.0.0:5433 -tds="" -no-studio
     # (Or disable HTTP completely if no REST/health monitoring is needed: -http="")

     # Case B: Pure SQL Server / SSMS Workload (Disable PostgreSQL and Web Studio)
     lionsql serve -tds=0.0.0.0:1433 -pg="" -no-studio

     # Case C: Headless High-Security DB (Keep health check API, disable Web Studio UI)
     lionsql serve -pg=0.0.0.0:5433 -tds=0.0.0.0:1433 -http=127.0.0.1:8090 -no-studio
     ```

3. **Restricting Listener Interfaces (Localhost vs. Public Binding)**:
   - By default, all listeners bind strictly to `127.0.0.1`.
   - Never bind `-http` directly to `0.0.0.0` in public networks. Keep HTTP bound to `127.0.0.1:8090` behind a hardened reverse proxy (Nginx/Caddy) with HTTPS and rate-limiting.
   - For database ports (`-pg`, `-tds`), bind strictly to private VPC network interfaces (e.g. `-pg=10.0.1.20:5433`) rather than exposing them directly to the public internet.

4. **Enforcing SSL/TLS Encryption**:
   - Enforce encrypted transport across all wire connections:
     ```bash
     -tls -tls-cert=/etc/lionsql/certs/server.crt -tls-key=/etc/lionsql/certs/server.key -require-ssl
     ```

---

## 6. Health Monitoring & Observability

### 6.1. Kubernetes Probes

```yaml
livenessProbe:
  httpGet:
    path: /api/health
    port: 8090
  initialDelaySeconds: 5
  periodSeconds: 10

readinessProbe:
  httpGet:
    path: /api/pool/stats
    port: 8090
  initialDelaySeconds: 2
  periodSeconds: 5
```

### 6.2. Key Operational Metrics (`/api/pool/stats`)

| Metric | Target Threshold | Action if Exceeded |
|---|---|---|
| `queued_requests` | `0` to `5` | If persistently > 50, increase `-max-workers` or scale CPU |
| `active_workers` | `< max_workers * 0.8` | Normal working capacity |
| `idle_sessions` | `> 5` | If dropping to 0, increase `-max-idle-sessions` |

---

## 7. High-Availability & 1-Writer Multi-Reader Replication Runbook

LionSQL enforces a **1-Writer Multi-Reader High-Availability Architecture** (GEMINI.md Section 6). The primary node accepts all read/write mutations, while secondary replicas continuously stream and replay WAL records, providing linear horizontal read capacity and rapid failover.

> **Recommended Cluster Topology (3+ Nodes / 1W + 2R)**:
> For production high availability—especially when `-auto-failover` is enabled—deploy **at least 3 nodes (1 Primary + 2 Replicas, or an odd number such as 3 or 5)**. Automatic leader election uses majority quorum (`N/2 + 1`):
> - **3 nodes (1W + 2R)**: Quorum is `2`. If the primary fails, the 2 surviving replicas still hold quorum, elect the replica with the highest LSN, and prevent split-brain.
> - **2 nodes (1W + 1R)**: Quorum is `2`, so if either node fails, the remaining single node cannot reach quorum automatically (manual `/api/replication/promote` is required). Read-scaling-only setups can still use 1W + 1R without `-auto-failover`.
> - **Heartbeat Timeout (`-heartbeat-timeout-ms`)**: In production, keep `-heartbeat-timeout-ms` at the default **`3000` ms or higher** (e.g., `3000`–`5000` ms). Setting it too low (e.g., `1500` ms) can trigger unnecessary leader elections during disk checkpoints or brief network jitter.

### 7.1. Launching the Primary Node

Start the primary node with a unique node identifier and cluster authentication token:

```bash
/usr/local/bin/lionsql \
    -node-id=prod-primary-01 \
    -dir=/var/lib/lionsql/data \
    -engine=wiredtiger \
    -http=0.0.0.0:8090 \
    -pg=0.0.0.0:5433 \
    -tds=0.0.0.0:1433 \
    -cluster-token="prod-cluster-secret-token"
```

### 7.2. Launching Read Replicas (1W + 2R Multi-Replica Example)

Launch one or more secondary replicas pointing to the primary's HTTP address via `-replica-of`, supplying the identical `-cluster-token` and distinct `-node-id`, `-dir`, `-http`, `-pg`, and `-tds` values per node:

```bash
# Replica 1
/usr/local/bin/lionsql \
    -node-id=prod-replica-01 \
    -replica-of=http://127.0.0.1:8090 \
    -dir=/var/lib/lionsql/replica_data_01 \
    -engine=wiredtiger \
    -http=127.0.0.1:8091 \
    -pg=127.0.0.1:5434 \
    -tds=127.0.0.1:1434 \
    -cluster-token="prod-cluster-secret-token"

# Replica 2
/usr/local/bin/lionsql \
    -node-id=prod-replica-02 \
    -replica-of=http://127.0.0.1:8090 \
    -dir=/var/lib/lionsql/replica_data_02 \
    -engine=wiredtiger \
    -http=127.0.0.1:8092 \
    -pg=127.0.0.1:5435 \
    -tds=127.0.0.1:1435 \
    -cluster-token="prod-cluster-secret-token"
```

Upon boot, each replica:
1. Connects to `http://primary-host.internal:8090/api/replication/stream`.
2. Restores its persisted applied LSN from `lionsql.lsn` (updated atomically via `SetAppliedLSN`) and resumes streaming from that point to catch up on missed writes after restarts.
3. Spawns a background thread dispatching LSN acknowledgments to `/api/replication/ack`.
4. Enforces strict read-only execution across PGWire, TDS, and HTTP REST (`ErrReadOnlyReplica`).

### 7.3. Monitoring Replication Lag

Query `/api/replication/status` on either primary or replica:

```bash
# Check primary status & connected followers
curl -fsS http://primary-host.internal:8090/api/replication/status | jq .

# Check replica status & current replayed LSN
curl -fsS http://replica-host.internal:8090/api/replication/status | jq .
```

Alerting threshold: If `replication_lag` (Primary `current_lsn` - Replica `replayed_lsn`) exceeds 1,000 for longer than 30 seconds, investigate network throughput or replica disk I/O saturation.

### 7.4. Zero-Downtime Failover & Promotion Runbook

If the primary node fails or undergoes maintenance:

1. **Promote the Most Up-to-Date Replica**:
   Select the replica with the highest `replayed_lsn` and issue the promotion command:
   ```bash
   curl -fsS -X POST \
       -H "X-Cluster-Token: prod-cluster-secret-token" \
       http://replica-host.internal:8090/api/replication/promote
   ```
   The replica immediately lifts read-only constraints, transitions to `RolePrimary`, and begins accepting write traffic.

2. **Redirect Application Write Traffic**:
   Update DNS or your external layer-4 load balancer (AWS NLB, HAProxy) to point write traffic to `replica-host.internal`.

3. **Re-attaching the Old Primary as a Follower**:
   When the previous primary host is restored, demote it and attach it as a follower to the new primary:
   ```bash
   curl -fsS -X POST \
       -H "Content-Type: application/json" \
       -H "X-Cluster-Token: prod-cluster-secret-token" \
       -d '{"primary_url": "http://replica-host.internal:8090"}' \
       http://old-primary.internal:8090/api/replication/demote
   ```

### 7.5. Cluster Authentication & Hardening (`-cluster-token`)

In production environments, always configure a shared cluster token (`-cluster-token` or `LIONSQL_CLUSTER_TOKEN`):
1. **Pre-Shared Secret Generation**:
   Generate a cryptographically random secret string:
   ```bash
   openssl rand -hex 32
   ```
2. **Environment Variable Injection**:
   Provide the secret to systemd units or container definitions:
   ```bash
   export LIONSQL_CLUSTER_TOKEN="7f8b9a1c4e2d3f6b8a0c2e4d6f8a0b2c"
   ```
3. **Dual Authentication Support**:
   - Inter-node requests (`client.go`, `failover.go`) supply `X-Cluster-Token` headers automatically.
   - Operator CLI and health monitors can authenticate via either `X-Cluster-Token: <token>` or `Authorization: Bearer <token>` (or valid JWT superuser token).
   - Any unauthenticated request targeting `/api/replication/*` is rejected with `401 Unauthorized`.

---

## 8. Server Log Rotation & Disk Quota Management

To prevent unbounded disk growth while preserving long-term diagnostics, LionSQL's foreground server log (`data/lionsql.log`) rotates automatically at **100 MB** and retains up to **10 `gzip`-compressed backups** (`.1.gz` .. `.10.gz`) with strict `0600` permissions.

- **CLI Flags**: `-log-max-size-mb <MB>` (default `100`), `-log-max-backups <count>` (default `10`)
- **Config File**: `logging.max_size_mb`, `logging.max_backups`, `logging.no_compress`
- **Production Noise Isolation**: Client SQL failures (`[QUERY-ERROR]`) and verbose wire traces are gated behind `-dev` (`logging.dev_mode: true`) so production server logs remain clean and compact.

### 8.1. Compatibility Fallback Tracing (`-dev` / `OBS-COMPAT-TRACE-1`)

When diagnosing migrations between T-SQL and PostgreSQL, enable `-dev` (or call `sqlutil.SetCompatTraceEnabled(true)` in embedded mode) to record statements that took a translation, stub, or fallback execution path instead of the native fast path. When disabled (the default), tracing is a single `atomic.Bool` load no-op with zero allocations and zero log output.

**Log Format**:
```text
[COMPAT-TRACE] kind=<kind> dialect=<dialect> detail="<whitespace-normalized, truncated to 160 bytes>"
```

**Trace Kinds**:

| `kind` | `dialect` | `detail` | Trigger |
| :--- | :--- | :--- | :--- |
| `antlr_fallback` | `tsql` | Source procedure SQL (160B max) | Primary Pratt parser failed and ANTLR4 fallback parsed the procedure (`pkg/proc/cache.go`, `compiler.go`, `parser.go`) |
| `plpgsql_stub` | `postgres` | Function name | Dollar-quoted PL/pgSQL body could not compile to VDBE and was retained as an empty stub (`pkg/proc/parser_ddl.go`) |
| `pg_trigger_rewrite` | `postgres` | `<trigger>-><function>` | PostgreSQL `AFTER` trigger invoking `EXECUTE FUNCTION` was assembled into a T-SQL block over `inserted`/`deleted` (`pkg/engine/pg_trigger.go`) |
| `dml_slow_fallback` | `postgres` | Source `UPDATE` SQL (160B max) | Prepared single-table `UPDATE` bypassed fast plan caching for dynamic fallback (`pkg/engine/prepared_dml.go`) |

**Programmatic Counters**:
- `sqlutil.CompatTraceSnapshot()` returns a point-in-time `map[string]int64` of all four atomic counters.
- `sqlutil.ResetCompatTrace()` zeroes all counters.
- `sqlutil.SetCompatTraceLogger(fn)` overrides the default `log.Printf` sink.

---

## 9. Offline Migration Compatibility Check (`lionsql check`)

Before launching a server or importing a production dump, run `lionsql check` to evaluate `.sql` files or directories against an ephemeral in-memory instance (zero disk or port side effects):

```bash
lionsql check -dialect tsql dump.sql
lionsql check -dialect postgres -json -strict ./migrations/
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `-dialect` | `tsql` | SQL dialect mode (`tsql` or `postgres`) |
| `-json` | `false` | Emit structured JSON report (`files`, `total`, `native`, `fallback`, `stub`, `errors`, `items`) |
| `-strict` | `false` | Exit non-zero when `errors > 0` (for CI migration gates) |
| `-max-items` | `50` | Maximum findings printed in text summary |

Each statement is classified as `native`, `fallback`, `stub`, or `error` (with `file:line`). See [MSSQL_MIGRATION_CHECKLIST.md](MSSQL_MIGRATION_CHECKLIST.md) for the migration workflow and Section 8.1 above for runtime `-dev` `[COMPAT-TRACE]` logging.

