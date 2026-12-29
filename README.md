# LionSQL

LionSQL is a **unified SQL superset (`PostgreSQL ∪ T-SQL`)** OLTP database engine—delivering native Microsoft SQL Server T-SQL (including stored procedures), PostgreSQL compatibility, dual storage engines, and sub-microsecond query execution in a single static binary with zero sidecars.

[![Version](https://img.shields.io/badge/version-v0.99.0-blue.svg)](CHANGELOG.md)
[![Go Version](https://img.shields.io/badge/Go-1.26%2B-00ADD8.svg?logo=go&logoColor=white)](go.mod)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-green.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey.svg)](README.md)
[![Architecture](https://img.shields.io/badge/Architecture-PGWire%20%7C%20T--SQL%20%7C%20VDBE-blueviolet)](doc/ARCHITECTURE.md)
[![Website](https://img.shields.io/badge/Website-lionsql.com-1b5e20)](https://lionsql.com)
[![Compatibility: MSSQL 2019 & PG 15](https://img.shields.io/badge/compatibility-MSSQL%202019%20%7C%20PG%20Wire-orange.svg)](COMPATIBILITY.md)

(한국어 문서는 [README.ko.md](README.ko.md), 호환성 사양은 [COMPATIBILITY.ko.md](COMPATIBILITY.ko.md)를 참조하세요.)

---

## Overview

LionSQL is a high-performance, embedded OLTP database engine built around a **unified superset of PostgreSQL and Microsoft SQL Server T-SQL (`PostgreSQL ∪ T-SQL`)**. It natively compiles and executes T-SQL stored procedures and complex business logic on a sub-microsecond VDBE bytecode virtual machine while speaking both standard **PGWire v3 (`:5433`)** and **MSSQL TDS 7.x/8.0 (`:1433`)**—so PostgreSQL and T-SQL syntax work together seamlessly across either protocol. It comes fully equipped with a built-in web management studio for real-time telemetry and schema administration, an embedded static SPA web server (`--app`) to host frontend web applications with zero CORS without Nginx, and an integrated goroutine connection pooler capable of handling tens of thousands of concurrent connections—eliminating the need for additional software to achieve a complete full-stack database and web hosting environment. Packaging this complete enterprise feature set into a single, ultra-compact static binary under 100MB (currently ~50MB) with zero external dependencies, LionSQL delivers blazing-fast transaction throughput of tens of thousands of transactions per second with predictable sub-millisecond latency and non-blocking snapshot isolation.

> [!NOTE]
> **Supported Operating Systems**: LionSQL officially supports **macOS**, **Linux**, and **Windows** (`x86_64` and `arm64`). Standalone single-binary builds (`bin/lionsql` / `bin/lionsql.exe`) support both WiredTiger MVCC disk B+Tree storage (with automatic runtime dynamic loading of `wiredtiger.dll` on Windows) and high-throughput In-Memory OCC engine across all platforms.


```
                    +------------------------------------------+
                    |                 LionSQL                  |
                    |  (Single Standalone Static Go Executable)|
                    +------------------------------------------+
                                         │
        ┌────────────────────────────────┼────────────────────────────────┐
        │                                │                                │
        ▼                                ▼                                ▼
[Postgres Wire v3]             [MSSQL TDS 7.x/8.0]             [Web Studio & SPA Web Server]
  Port :5433                      Port :1433                      Port :8090 (/_/, /)
 (psql, DBeaver,                  (sqlcmd, VS Code mssql,        (Admin UI, SPA Web Hosting,
  GORM, Prisma)                    Beekeeper Studio)               REST API, Realtime SSE,
        │                                │                         Webhooks, RLS, Cron, JS SDK)
        └────────────────────────────────┼────────────────────────────────┘
                                         │
                                         ▼
                    +------------------------------------------+
                    |      Goroutine Connection Pooler         |
                    |    (Replaces PgBouncer; 10,000+ conns)   |
                    +------------------------------------------+
                                         │
                                         ▼
                    +------------------------------------------+
                    |    Dual-Parser & Cost-Based Optimizer    |
                    | (Native Pratt + ANTLR4 Fallback + CBO)   |
                    +------------------------------------------+
                                         │
                                         ▼
                    +------------------------------------------+
                    |     Unified Native VDBE Bytecode VM      |
                    |  - Interactive DQL & DML (SELECT, DML)   |
                    |  - T-SQL Procedures, Triggers, UDFs, TVFs|
                    |  - sync.Pool Registers & Ambient Tx      |
                    +--------------------+---------------------+
                                         │
                    ┌────────────────────┴────────────────────┐
                    ▼                                         ▼
     [Volcano Relational Pipeline]             [Index & Direct Storage Ops]
     (Hash Join, work_mem External Sort,        (OpIndexScan SkipList/B+Tree,
      Aggregates, OpRelQuery Iteration)          OpInsert, OpUpdate, OpDelete)
                    │                                         │
                    └────────────────────┬────────────────────┘
                                         │
                                         ▼
                    +------------------------------------------+
                    |         Unified Storage Engine           |
                    |  (WiredTiger MVCC & Pure-Go Memory OCC)  |
                    +------------------------------------------+
```

---

## Key Features

LionSQL's core capabilities are organized across five foundational architectural pillars:

### 1. Dual Wire Protocols & Connection Pooling
- **Concurrent Dual Wire Protocols**:
  - **PostgreSQL v3 Protocol (Port 5433)**: Fully compatible with `psql`, DBeaver, GORM, Prisma, and pgx, supporting SSL/TLS encryption and binary parameter binding.
  - **Microsoft SQL Server TDS Protocol (Port 1433)**: Instantly compatible with the VS Code SQL Server (`mssql`) extension, `sqlcmd`, DBeaver, SSMS, and MSSQL drivers, supporting RPC prepared execution.
- **Built-in Goroutine Connection Pooler**:
  Handles 10,000+ simultaneous connections over lightweight Go goroutines, eliminating connection bottlenecks without external poolers.
- **Superset SQL Dialect Model (PG ∪ T-SQL)**:
  LionSQL's SQL engine implements a **unified superset of PostgreSQL and Microsoft SQL Server T-SQL**. Features, functions, and syntax valid in only one dialect (e.g., `LIMIT`/`OFFSET`, `ILIKE`, `||`, `TOP`, `ISNULL()`, `EXEC`, `TRY...CATCH`) work seamlessly regardless of which wire protocol (`:5433` or `:1433`) is used. Execution behavior branches by wire protocol **only when both dialects define mutually incompatible valid semantics for the exact same syntax**, such as:
  - `^` operator: exponentiation in PGWire (`:5433`) vs. bitwise XOR in TDS (`:1433`)
  - String collation & padding: case-sensitive (`CS` / `NO PAD`) in PGWire vs. case-insensitive (`CI` / `PAD SPACE`) in TDS
  - Default `NULL` sort ordering in `ORDER BY`: `NULLS LAST` (`ASC`) in PGWire vs. `NULLS FIRST` (`ASC`) in TDS
  - Integer overflow & transaction error abort policy (`25P02` aborted transaction block in PGWire vs. statement-level / `XACT_ABORT` semantics in TDS)

> [!TIP]
> **Choosing a Protocol: pick by the SQL semantics your application needs**
> Both protocols run on the same engine and the same VDBE bytecode runtime, and both can execute T-SQL stored procedures (`EXEC sp_name @p1=$1;`). Because the semantics listed above differ per protocol, choose the one that matches your application's SQL dialect rather than raw speed:
> - **PGWire (`:5433`)**: PostgreSQL semantics. Mature drivers across Go (`pgx`, `lib/pq`), Node.js, Python, Java, and Rust, plus `psql`, DBeaver, and DbGate.
> - **TDS (`:1433`)**: T-SQL / SQL Server semantics. VS Code SQL Server (`mssql`) extension, DBeaver, Beekeeper Studio, DbGate, .NET `SqlClient`, and SSMS.
>
> **For new integrations where you can freely choose either protocol, `PGWire (:5433)` is recommended.** Thanks to direct VDBE prepared-slot binding and its binary wire format, PGWire delivers ~40% higher network TPC-C throughput (`360k+ tpmC` vs `255k+ tpmC` on WiredTiger) while still supporting T-SQL stored procedures (`EXEC ...`). Use `TDS (:1433)` when integrating existing SQL Server applications, VS Code `mssql`, SSMS, or `.NET SqlClient` (see [doc/BENCHMARK.md](doc/BENCHMARK.md)).

### 2. Enterprise T-SQL Procedural Runtime
- **Stored Procedures, Functions & Triggers**:
  Full support for `CREATE PROCEDURE`, scalar and Table-Valued Functions (TVF), and `AFTER` / `INSTEAD OF` triggers.
- **Control Flow & Variables**:
  Supports conditional branching (`IF...ELSE`), loops (`WHILE`), exception handling (`TRY...CATCH`), local variables (`@var`), table variables, session variables, and cursors.
- **Rich SQL Extensions**:
  Window functions (`ROW_NUMBER`, `RANK`), JSON extraction functions, foreign keys with cascading actions, `TRUNCATE TABLE`, and `SELECT ... INTO`.

### 3. Core Engine & Virtual Machine Architecture
- **Unified VDBE Virtual Machine**:
  Both interactive queries (`SELECT`, `INSERT`, `UPDATE`, `DELETE`) and stored procedures execute on the exact same register-based VDBE virtual machine, complete with bytecode disassembly support (`EXPLAIN BYTECODE`).
- **Prepared Statement Bytecode Caching**:
  Parameterized queries are compiled directly into bytecode during preparation and cached, completely eliminating query re-parsing overhead on subsequent executions.
- **Dual-Parser Architecture with Automatic Fallback**:
  - **Ultra Fast-Path**: In-house zero-allocation Pratt parser delivering sub-microsecond parsing for high-frequency queries.
  - **Full-Spec Fallback**: Official Microsoft T-SQL parser invoked automatically on advanced syntax (bracket escapes, vendor options) to ensure 100% grammar compatibility.
- **Volcano Relational Pipeline & Memory Governor**:
  Composable iterator execution (Hash Join, Index Scan, GroupBy) with streaming batches, featuring an automatic disk spill to external merge sort when query memory limits are exceeded.
- **Cost-Based Optimizer (CBO)**:
  Leverages table statistics (cardinality, distinct counts, histograms) and multi-column extended statistics to optimize join orders and generate efficient execution plans.

### 4. High-Performance Storage & ACID Concurrency
- **Dual Storage Backends**:
  - **In-Memory OCC Engine**: Delivers **285,000+ TPS** (TransferFunds SP) and up to **2,048k tpmC** in kernel TPC-C, **905k–981k tpmC** in T-SQL VDBE runtime, and **185k–203k tpmC** over network wire (`PGWire`/`TDS`) with an ultra-low 0.00%–0.16% abort rate based on concurrent SkipList indexes and Optimistic Concurrency Control.
  - **WiredTiger MVCC Disk Engine**: Delivers **98,700+ TPS** (TransferFunds SP) and up to **1,850k tpmC** in kernel TPC-C, **869k–925k tpmC** in T-SQL VDBE runtime, and **255k–360k+ tpmC** over network wire (`TDS`/`PGWire`) with full ACID durability backed by lock-free B+Trees.
- **Bloat-Free MVCC without Vacuum**:
  Multi-version update chains are maintained in memory and only latest committed versions are written to disk, completely eliminating table bloat and Autovacuum I/O storms.
- **Non-Blocking Snapshot Isolation**:
  Readers never block writers and writers never block readers, ensuring long-running analytical queries or backups never stall online transaction processing.
- **Non-Blocking Online Snapshot Hot Backup**:
  Captures live, compressed `.tar.gz` database backups without interrupting active transaction traffic. Supported seamlessly via CLI, REST API, and Web Studio.
- **High-Availability Replication**:
  Supports real-time WAL stream replication from Primary to Replicas with zero-downtime failover.

### 5. Web Management Studio & Developer Experience
- **Single Standalone Executable**:
  Database kernel, wire protocol listeners, REST API, and web studio packaged into a single static executable with zero external runtime dependencies (officially supported on macOS and Linux).
- **Embedded Web Management Studio (Port 8090)**:
  Zero-install browser dashboard (`/_/`) featuring visual schema explorer, inline data grid editor, SQL query console, real-time event stream viewer, and request activity logs.
- **Single-Binary Static Web App Hosting (`--app`)**:
  Host single HTML files or flat static frontend SPA builds directly on `:8090` without Nginx or Caddy, eliminating CORS while accessing database APIs under the same origin ([Guide](doc/WEB_APP_HOSTING_GUIDE.md)).
- **Auto-Generated RESTful CRUD API**:
  Instant REST endpoints generated automatically for all tables upon creation, with boolean filtering, sorting, and pagination.
- **JavaScript & TypeScript Client SDK**:
  Lightweight client SDK served directly by the standalone executable, supporting Browsers, Node.js, Bun, and Deno.
- **Row-Level Security (RLS) & Automation**:
  Authentication-based data access control (RLS), asynchronous webhooks, 5-field cron automation scheduler, and built-in SMTP mailer.

### 2.7. Self-Checking 6-Scenario Duality-Driven Cross-Verification (`ARCH-DUALITY-CROSS-VERIFICATION-1`)
LionSQL overcomes the traditional database test oracle problem by coupling independent implementation tracks into an autonomous, self-checking living oracle ([Specification](doc/internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.md)):
- **Scenario A (Dual-Wire Symmetry)**: Concurrently runs 10,706 core SQLLogicTest queries across PGWire (`:5433`) and TDS (`:1433`), asserting 100% byte-for-byte result symmetry (`pkg/slt/wire_duality_test.go`).
- **Scenario B (Dual-Storage Twin-Engine)**: Cross-executes 21,412 queries between In-Memory OCC and WiredTiger MVCC disk B+Tree, verifying zero relational divergence (`pkg/slt/storage_duality_test.go`).
- **Scenario C (Dual-Parser 2-Tier Parity)**: Proves 100% AST node equivalence between the sub-microsecond Native Pratt parser and official Microsoft T-SQL ANTLR4 grammar across 64 suites (`pkg/proc/parser_duality_test.go`).
- **Scenario D (T-SQL Procedure Wire Duality)**: Asserts 100% RPC packet framing and state symmetry between TDS network wire and in-process execution across 30 core suites (`test/slt_proc/proc_wire_duality_test.go`).
- **Scenario E (Protocol Dual-Path Symmetry)**: Verifies parameter binding symmetry between PGWire Simple ('Q') vs Extended ('PBE') paths and TDS SQL Batch vs RPC `sp_executesql` paths (`pkg/slt/dualpath_duality_test.go`).
- **Scenario F (PlanCache Mutation Safety)**: Asserts zero cache mutation and 100% result parity between cold compilation and hot PlanCache hits with 0 data races (`pkg/slt/plancache_duality_test.go`).

---

## Quick Start Guide

### 0. Installing Pre-built Packages (Debian/Ubuntu `.deb` & macOS Homebrew)

- **Debian / Ubuntu (`.deb` from GitHub Releases)**:
  ```bash
  curl -LO https://github.com/MaroShim/LionSQL/releases/download/v0.98.0/lionsql_0.98.0_amd64.deb
  sudo dpkg -i lionsql_0.98.0_amd64.deb
  sudo systemctl enable --now lionsql
  ```
- **macOS / Linux (Homebrew Tap)**:
  ```bash
  brew install MaroShim/tap/lionsql
  brew services start lionsql
  ```
  *(Or install directly from this repository's [`Formula/lionsql.rb`](Formula/lionsql.rb): `brew install --formula ./Formula/lionsql.rb`.)*

### 1. Building from Source

#### Prerequisites
- **Supported Operating Systems**: **macOS**, **Linux** (officially supported), **Windows** (standalone binary available)
- Go 1.26 or higher (Go 1.26+)
- (Optional, for WiredTiger backend) `wiredtiger` development headers and libraries:
  - macOS: `brew install wiredtiger`
  - Linux (Ubuntu/Debian): `sudo apt-get install libwiredtiger-dev`

#### Build Command

```bash
# Build production single binary with WiredTiger support (macOS / Linux)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Build pure-Go single binary (Zero Cgo dependency, runs everywhere)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Build Windows standalone binary with WiredTiger support (requires MinGW / Windows Cgo + wiredtiger.dll)
CGO_ENABLED=1 GOOS=windows GOARCH=amd64 go build -tags wiredtiger -buildvcs=false -o bin/lionsql.exe ./cmd/lionsql
```

### 2. Starting the Server

```bash
# Start LionSQL in foreground (default, creates 'data' directory)
./bin/lionsql

# Or start with pure-Go in-memory engine (zero Cgo required)
./bin/lionsql -engine=memory

# Or start as a background daemon with live-logging
./bin/lionsql start -dev

# Inspect status, restart, or stop daemon
./bin/lionsql status
./bin/lionsql restart -dev
./bin/lionsql stop
```

### 3. Running with Docker

Run the official lightweight multi-architecture container (`linux/amd64`, `linux/arm64`) from GitHub Container Registry:

```bash
docker run -d \
  --name lionsql \
  -p 5433:5433 \
  -p 1433:1433 \
  -p 8090:8090 \
  -e LIONSQL_ADMIN_PASS="YourSecurePassword123!" \
  -v lionsql_data:/data \
  ghcr.io/maroshim/lionsql:latest
```

Upon startup, the console displays the connection endpoints:

```text
--------------------------------------------------------------------------------
 LionSQL - Single binary High-Concurrency OLTP Database Server with T-SQL & Stored Procedure (v0.98.0)
 (built: 2026-11-30 07:30:00 KST, commit: cce29b5, go1.26 darwin/arm64) [tags: wiredtiger]
--------------------------------------------------------------------------------
 [Configuration]  Zero-Config (Built-in Defaults)
 [Web Dashboard]  http://127.0.0.1:8090/_/
 [HTTP API]       http://127.0.0.1:8090/api/health
 [CDC Stream]     http://127.0.0.1:8090/api/cdc/stream (NDJSON / SSE)
 [Superuser Auth] admin@lionsql.local (JWT Auth: false)
 [Supported GUI]  DBeaver / Beekeeper Studio / DbGate / VS Code (mssql) / SSMS
 [Postgres Wire]  psql -h 127.0.0.1 -p 5433 (PostgreSQL v3 protocol, psql / pgx)
 [TDS / MSSQL]    sqlcmd -S 127.0.0.1,1433 (TDS 7.x/8.0 protocol, sqlcmd / SSMS)
 [Data Directory] data
 [Storage Engine] Disk: wiredtiger | Memory: compact
 [Session Pooler] Max Workers: 32, Max Idle Sessions: 64 (No PgBouncer required)
 [Memory Governor] max_memory: 2867MB (Go runtime GC soft limit)
                   work_mem:   64MB (External Merge Sort & HashJoin guard)
 [Replication]    Role: PRIMARY, Node: node-1 (HistoryCap: 10000)
--------------------------------------------------------------------------------
Press Ctrl+C to stop server
```

### 3. Accessing the Web Studio

Open your browser and navigate to:
```
http://127.0.0.1:8090/_/
```
The Web Studio provides immediate visual table inspection, real-time query execution, stored procedure inspection, and one-click database backup/restore. See the [Web Studio User Guide](doc/WEB_STUDIO_GUIDE.md) for full operational instructions.

---

## Client Connectivity

### Connecting via `psql` (PostgreSQL Client)

LionSQL natively serves the PostgreSQL Wire Protocol v3 on port `5433`. On macOS and Linux, you can connect immediately using your existing `psql` CLI without installing Microsoft SQL Server tools:

```bash
# Connect using standard connection parameters
psql -h 127.0.0.1 -p 5433 -U admin -d postgres

# Or connect via PostgreSQL connection URI
psql "postgres://admin@127.0.0.1:5433/postgres?sslmode=disable"
```

> [!TIP]
> **Unified SQL Superset**: LionSQL executes queries within a single unified dialect superset. Inside your `psql` session, you can freely mix PostgreSQL syntax (`LIMIT`, `ILIKE`, `::type`, `->>`) and SQL Server syntax (`TOP`, `ISNULL()`, `@variables`, stored procedures). See the [Unified SQL Superset Guide](doc/UNIFIED_SQL_SUPERSET_GUIDE.md) for full details.

```sql
-- 1. Inspect tables and schema with native psql meta-commands
\dt
\d accounts

-- 2. Enable sub-millisecond execution timing
\timing

-- 3. Query data using PostgreSQL LIMIT or SQL Server TOP interchangeably
SELECT * FROM accounts LIMIT 5;
SELECT TOP 5 id, balance FROM accounts ORDER BY balance DESC;

-- 4. Case-insensitive search (ILIKE) and JSON arrow extraction (->>)
SELECT id, username FROM users WHERE email ILIKE '%@gmail.com';
SELECT id, profile->>'role' AS role FROM users WHERE profile->>'role' = 'admin';

-- 5. Execution plans and session memory budget
EXPLAIN ANALYZE SELECT * FROM accounts WHERE balance > 600 ORDER BY balance DESC;
SET work_mem = '128MB';
SHOW work_mem;
```

### Connecting via `sqlcmd` (MSSQL Client)

```bash
sqlcmd -S 127.0.0.1,1433 -U admin -d master
```

```sql
-- Execute stored procedure
EXEC TransferFunds @from = 1, @to = 2, @amount = 100;
GO
```

### Bulk Copy Streaming with `psql \copy`

```bash
-- High-speed data export to CSV
psql -h 127.0.0.1 -p 5433 -d postgres -c "\copy accounts to 'accounts.csv' with (format csv, header)"

-- High-speed data import from CSV
psql -h 127.0.0.1 -p 5433 -d postgres -c "\copy accounts from 'accounts.csv' with (format csv, header)"
```

---

## Application Integration & ORMs

### Go (`pgx` / `database/sql`)

```go
package main

import (
	"database/sql"
	"fmt"
	"log"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func main() {
	dsn := "postgres://admin:1234567890@127.0.0.1:5433/postgres?sslmode=disable"
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	rows, err := db.Query("SELECT id, holder, balance FROM accounts")
	if err != nil {
		log.Fatal(err)
	}
	defer rows.Close()

	for rows.Next() {
		var id int
		var holder string
		var balance int
		if err := rows.Scan(&id, &holder, &balance); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Account: %d | %s | %d\n", id, holder, balance)
	}
}
```

### JavaScript / TypeScript (Official Client SDK)

```javascript
import LionSQL from './sdk/lionsql.js';

const client = new LionSQL('http://127.0.0.1:8090', { auth: 'YOUR_API_KEY' });

// 1. Query records with declarative filtering & sorting
const res = await client.collection('accounts').getList(1, 20, {
  filter: 'balance > 500',
  sort: '-balance'
});
console.log(res.items);

// 2. Real-time Live SSE change stream
const unsubscribe = client.collection('accounts').subscribe((event) => {
  console.log('Account mutated:', event.action, event.record);
});

// 3. Execute T-SQL Stored Procedure
await client.exec('TransferFunds', { from: 1, to: 2, amount: 50 });
```

### Python (`psycopg2` / `SQLAlchemy`)

```python
import psycopg2

conn = psycopg2.connect(
    host="127.0.0.1",
    port=5433,
    user="admin",
    password="",
    dbname="lionsql"
)

with conn.cursor() as cur:
    cur.execute("SELECT holder, balance FROM accounts WHERE balance > %s", (500,))
    for row in cur.fetchall():
        print(f"Holder: {row[0]}, Balance: {row[1]}")

conn.close()
```

### Node.js (`pg` / `Prisma`)

```javascript
const { Client } = require('pg');

const client = new Client({
  host: '127.0.0.1',
  port: 5433,
  user: 'admin',
  database: 'lionsql',
});

async function run() {
  await client.connect();
  const res = await client.query('SELECT * FROM accounts');
  console.log(res.rows);
  await client.end();
}

run();
```

---

## Command-Line Interface (CLI) Reference

### Configuration Flags

| Flag | Default | Description |
|---|---|---|
| `-http` | `127.0.0.1:8090` | HTTP service and embedded Web Studio address |
| `-pg` | `127.0.0.1:5433` | PostgreSQL wire protocol listen address |
| `-tds` | `127.0.0.1:1433` | Microsoft SQL Server TDS protocol listen address |
| `-dir` | `data` | Database storage directory |
| `-engine` | `wiredtiger` | Storage engine backend (`wiredtiger` or `memory`) |
| `-ephemeral` | `false` | Disable WAL/AOF persistence for in-memory engine (pure RAM) |
| `-replica-of` | `""` | Primary server URL to stream WAL from (runs as read-only replica) |
| `-node-id` | `"node-1"` | Unique cluster node identifier for replication tracking |
| `-work-mem` | `64MB` | Default memory limit per query operator before spill-to-disk |
| `-max-workers` | `NumCPU * 4` | Maximum concurrent query execution workers |
| `-max-idle-sessions` | `64` | Maximum idle storage sessions to retain in pool |
| `-auth` | `true` | Enforce JWT authentication on protected REST endpoints |
| `-seed` | `false` | Seed sample accounts and `TransferFunds` procedure on startup |

### Unified CLI & Daemon Controls

LionSQL provides a modern, unified CLI with first-class lifecycle commands:

```bash
# Foreground execution (default - no arguments)
./bin/lionsql                   # Start immediately using ./data
./bin/lionsql serve -dir=./data # Explicit serve subcommand

# Offline single-shot / batch SQL execution (when daemon is stopped)
./bin/lionsql sql "SELECT 1;"      # Headless one-off SQL execution
./bin/lionsql sql -f script.sql    # Headless batch script execution

# Background daemon management
./bin/lionsql start -dev        # Start daemon in background (creates lionsql.pid & lionsql.log)
./bin/lionsql status            # Inspect daemon status and PID
./bin/lionsql restart -dev      # Graceful restart daemon
./bin/lionsql stop              # Graceful stop daemon

# Operational subcommands
./bin/lionsql version           # Display engine version and build tags
./bin/lionsql doctor            # Verify environment, ports, and permissions
./bin/lionsql init-config       # Generate default lionsql.json configuration file
./bin/lionsql sql "SELECT 1"    # Offline one-off query execution (daemon stopped)
./bin/lionsql get [key]         # Query runtime configuration parameter(s) from running instance
./bin/lionsql set <key> <val>   # Dynamically update configuration (sudo-style password verification)
```

### Offline SQL Runner (`lionsql sql`)

Execute inline SQL statements or batch script files (`-f`) directly against a local data directory when the daemon is stopped. If a running daemon (`lionsql.pid`) is detected, access is blocked to prevent data corruption; connect to a running server via `psql -h 127.0.0.1 -p 5433 -U admin -d lionsql`, `sqlcmd`, or Web Studio (`http://127.0.0.1:8090/_/`).

| Option / Flag | Aliases | Default | Description |
| :--- | :--- | :--- | :--- |
| `"<sql>"` | - | `""` | Execute inline SQL/T-SQL statement headlessly and format tabular output |
| `-f <path>` | `--file` | `""` | Read and execute a `.sql` batch script file |
| `-dir <path>` | `-data`, `-data-dir` | `data` | Target database data directory path |
| `-engine <type>` | `--engine` | `wiredtiger` | Storage engine backend (`wiredtiger` or `memory`) |
| `-disk <type>` | `--disk` | Platform default | Low-level disk persistence backend (`wiredtiger` or `compact`) |
| `-memory <mode>` | `--memory` | `compact` | In-memory tuple layout mode (`compact` recommended) |

```bash
# 1. Offline Inline Query Execution
./bin/lionsql sql "SELECT 1 + 1 AS result, @@VERSION AS version;"
./bin/lionsql sql -dir=./data "CREATE TABLE items (id INT PRIMARY KEY, name VARCHAR(50)); INSERT INTO items VALUES (1, 'LionSQL'); SELECT * FROM items;"

# 2. Batch SQL Script File Execution
./bin/lionsql sql -dir=./data -f ./migrations/init_schema.sql
```

### Declarative Schema Migrations CLI (`lionsql migrate`)

```bash
# Create a new timestamped migration pair (.up.sql / .down.sql)
./bin/lionsql migrate new create_users_table

# Apply all pending migrations atomically
./bin/lionsql migrate up -data=./data

# Roll back the most recent migration step
./bin/lionsql migrate down -steps=1 -data=./data

# View migration deployment status
./bin/lionsql migrate status -data=./data
```

### Backup & Restore Operations

```bash
# Offline or CLI-driven snapshot hot backup to target archive
./bin/lionsql backup -dir=data -target=/backups/lionsql-snapshot.tar.gz

# Restore database from archive
./bin/lionsql restore -dir=data -source=/backups/lionsql-snapshot.tar.gz

# Online live backup download via curl while server is running
curl -OJ http://127.0.0.1:8090/api/backup

# Export full database schema as SQL DDL (offline CLI / online HTTP API)
./bin/lionsql schema schema.sql -dir=data
curl -s http://127.0.0.1:8090/api/schema -o schema.sql

# Online restore via HTTP POST multipart upload
curl -X POST -F "backup=@/backups/lionsql-snapshot.tar.gz" http://127.0.0.1:8090/api/restore
```

---

## HTTP REST API Reference

LionSQL exposes a complete PocketBase-style REST API on `:8090`:

| Method | Endpoint | Description |
|---|---|---|
| `GET` | `/api/health` | Service health and version check |
| `GET` | `/api/pool/stats` | Realtime worker pool and connection pooler metrics |
| `GET` | `/api/realtime` | Server-Sent Events (SSE) live data mutation stream |
| `POST` | `/api/sql` | Execute SQL/T-SQL statement directly (`{"sql": "..."}`) |
| `GET` | `/api/tables` | List all tables and schemas |
| `POST` | `/api/tables` | Create a new table |
| `GET` | `/api/tables/{name}/records` | Get records with pagination, sorting, and search |
| `POST` | `/api/tables/{name}/records` | Insert a new record |
| `PATCH` | `/api/tables/{name}/records/{pk}` | Update a record by primary key |
| `DELETE` | `/api/tables/{name}/records/{pk}` | Delete a record by primary key |
| `GET` | `/api/procs` | List all registered stored procedures |
| `POST` | `/api/procs` | Register a stored procedure script |
| `POST` | `/api/procs/{name}/exec` | Execute stored procedure via JSON parameters |
| `GET` | `/api/backup` | Stream live `.tar.gz` snapshot hot backup |
| `POST` | `/api/backup` | Create backup file on server (`{"target": "path"}`) |
| `POST` | `/api/restore` | Restore database from archive file or multipart upload |
| `GET` | `/api/replication/status` | Get node replication role, LSN, lag, and replica list |
| `GET` | `/api/replication/stream` | Stream chunked WAL frames to connected replicas |
| `POST` | `/api/replication/ack` | Report follower heartbeat and replayed LSN |
| `POST` | `/api/replication/promote` | Promote replica to active primary node |
| `POST` | `/api/replication/demote` | Demote primary node to follower under a new primary |

---

## Documentation Suite

LionSQL provides comprehensive documentation covering system architecture, operational runbooks, internal engine specifications, and API guides:

### [Master Technical Documentation Directory (doc/README.md)](doc/README.md)
Start here for a complete subject-based directory of all architectural blueprints, internals, and guides.

### [Official Application Integration Guides (guide/README.md)](guide/README.md)
Step-by-step zero-modification deployment and integration guides for 10 production applications (`Gitea`, `Grafana`, `Metabase`, `Vaultwarden`, `Casdoor`, `Umami`, `Apache Answer`, `Woodpecker CI`, `Vikunja`, and `IOTA-SDK ERP`).

### Backend-as-a-Service (BaaS) & Developer APIs
- **[Official Web SDK & HTML Embedding Guide](doc/WEB_SDK.md)**: Universal zero-dependency client library and HTML embedding patterns for Web, Node.js, Bun, and Deno.
- **[Auto-Generated RESTful CRUD API](doc/REST_API_RECORDS_GUIDE.md)**: Zero-code `/api/tables/:table/records` endpoints with rich boolean filter expressions.
- **[Webhooks & Row-Level Security (RLS)](doc/WEBHOOKS_AND_RLS.md)**: Non-blocking mutation webhooks with HMAC signatures and declarative `@auth` access rules.
- **[Cron Jobs Scheduler & SMTP Mailer](doc/CRON_AND_MAILER.md)**: Embedded 5-field cron automation and transactional HTML email dispatching.
- **[HTTP REST API & Realtime SSE Specification](doc/REST_API_REFERENCE.md)**: OpenAPI-style endpoint documentation and JavaScript EventSource examples.

### Core Architecture & Internals Specifications
- **[System Architecture Specification](doc/ARCHITECTURE.md)**: Exhaustive technical specification covering Volcano iterators, dual-parser decoupling, and storage backends.
- **[Architecture Decision Records (ADRs)](doc/ADR.md)**: Historical log of 18 foundational architectural decisions (ADR-001 through ADR-018).
- **[VDBE Bytecode Virtual Machine Internals](doc/internal/VDBE.md)**: Register allocation, opcode instruction set architecture (ISA), and procedural execution.
- **[Storage Engine Mechanics (WiredTiger & Memory OCC)](doc/internal/STORAGE.md)**: Lock-free B+Trees, hazard pointers, OCC validation, and AOF log compaction.
- **[Cost-Based Optimizer & Volcano Pipeline Internals](doc/internal/CBO_VOLCANO.md)**: Equi-depth histograms, physical cost formulas, and external merge sort.
- **[Multi-Wire Protocol Internals](doc/internal/WIRE_PROTOCOLS.md)**: Binary framing for PostgreSQL v3, TDS 7.x/8.0, and goroutine connection pooler.
- **[4-Layer Architectural Duality as an Autonomous Ground Truth Specification](doc/internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.md)** ([Korean](doc/internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.ko.md)): Complete specification for 6-scenario cross-verification across Wire, Storage, Parser, Stored Procedures, Dual-Path, and PlanCache.
- **[Virtual System Catalog & Data Dictionary](doc/DATA_DICTIONARY.md)**: System views (`sys.*`, `information_schema.*`), data types, and tool compatibility.
- **[High Availability & Disaster Recovery](doc/HIGH_AVAILABILITY.md)**: Multi-node replication topology, 1-writer multi-reader WAL streaming, failover, and recovery SLAs.
- **[Extension & Driver Development Guide](doc/EXTENSIONS.md)**: Dual-track UDFs (Go native SPI + Wasm sandbox), pluggable storage engines, and fallback parsers.

### User Guides & Operations
- **[T-SQL & SQL Syntax Reference Guide](doc/TSQL_REFERENCE.md)**: Complete language reference for procedures, triggers, UDFs, TVFs, and queries.
- **[Percentile & Quantile Analytics](doc/PERCENTILE_ANALYTICS.md)**: Continuous/discrete quantiles (`PERCENTILE_CONT`, `PERCENTILE_DISC`), `MEDIAN`, and streaming `APPROX_PERCENTILE` (T-Digest).
- **[In-Engine Text & Log Analytics](doc/LOG_PROCESSING_GUIDE.md)**: Zero-copy `GREP`, `REGEXP_LIKE`, and `AWK` / `SPLIT_PART` filter and extraction operators.
- **[Observability, Metrics & Telemetry Guide](doc/METRICS.md)**: Prometheus time-series metrics, health probes, alerting rules, and Grafana integration.
- **[Production Deployment & Operations Runbook](doc/OPERATIONS.md)**: Systemd services, Docker deployment, 1-writer replication failover, and security hardening.
- **[Performance Tuning & Benchmark Guide](doc/BENCHMARK.md)**: High-concurrency banking benchmark harness, TPS measurement, and memory tuning.
- **[Long-Horizon Verification Report (24h Soak · 12h Chaos · 12h Fuzzing)](doc/LONG_HORIZON_VERIFICATION_REPORT.md)**: Consolidated 72-hour verification across In-Memory OCC & WiredTiger (`58.5M` chaos ops, `11.3M` fuzz queries, 0 races, 0 discrepancies). ([Korean](doc/LONG_HORIZON_VERIFICATION_REPORT.ko.md))
- **[Local Testing & Regression Guide](doc/TESTING.md)**: Build and test pipeline, running single tests, build tags, regression test map, and TPC-C performance regression procedure.
- **[Data Import & Migration Guide](doc/DATA_IMPORT_AND_MIGRATION.md)**: Procedures for migrating from PostgreSQL, MSSQL, SQLite, and MySQL.
- **[Security Policy & Threat Model](doc/SECURITY.md)**: RBAC access control, SQL injection immunity, and vulnerability disclosure.
- **[Engineering Roadmap & Milestones](ROADMAP.md)**: Versioned engineering milestones from single-node OLTP to Always On HA and decoupled HTAP.
- **[Actionable Engineering Backlog (TASKS.md)](TASKS.md)**: Active task register synchronized with the `./bin/sprint` SQLite backlog.
- **[Developer & AI Handover Context Notes](notes/README.md)**: Shared brain, engineering invariants, why alternatives were spec'd out, fragile landmines, and upcoming refactoring context.
- **[Troubleshooting, Error Diagnostics & FAQ](doc/TROUBLESHOOTING.md)**: Port conflicts, serialization conflicts, slow query tuning, and client driver setup.
- **[Contributing & Development Guide](CONTRIBUTING.md)**: Engineering standards, 3-stage verification pipeline, and pull request checklist.
- **[Contributor Covenant Code of Conduct](CODE_OF_CONDUCT.md)**: Standards, pledge, enforcement responsibilities, and guidelines.
- **[Changelog & Release Notes](CHANGELOG.md)**: Semantic versioning history and release notes.

---

## Engineering Quality & Verification Pipeline

LionSQL strictly adheres to a **3-Stage Verification Pipeline** for every change:

1. **Compilation (Build)**:
   ```bash
   go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql && \
   go build -tags wiredtiger -buildvcs=false -o bin/bench ./cmd/bench && \
   go build -tags wiredtiger -buildvcs=false -o bin/tpcc-runtime ./cmd/tpcc_runtime
   ```
2. **Deterministic Race-Free Verification (Test)**:
   ```bash
   go test -tags wiredtiger -count=1 -v -race ./...
   ```
   Requires 100% PASS across all packages with **0 data races**.

   - **Extended Integration Smoke Test**:
     Verifies all 13 core architecture domains from [`notes/TEST_VERIFICATION_REPORT.ko.md`](notes/reports/TEST_VERIFICATION_REPORT.ko.md) in ~3 seconds (see [`scripts/README.md`](scripts/README.md)):
     ```bash
     # Default run (In-Memory OCC)
     ./scripts/verify_report.sh

     # WiredTiger persistent B+Tree engine run
     ./scripts/verify_report.sh --engine=wiredtiger
     ```

   - **SQLLogicTest (SLT) 107-Suite Full Corpus (551,217 Queries) Oracle Verification (100% PASS)**:
     Runs full black-box regression across official SQLite test suites (`select1~5.test`), specification clauses (`evidence/*`), B-Tree index paths (`index/*`), synthetic fuzzing expressions (`random/*`), and curated edge suites (see [Verification Report](notes/reports/SLT_FULL_SUITE_100_PERCENT_REPORT.md), [Guide](doc/SQLLOGICTEST_GUIDE.md), and [Babelfish T-SQL Integration Report](notes/reports/BABELFISH_INTEGRATION_REPORT.ko.md)):
     ```bash
     # 1. Fetch 1.0 GA full suite (on-demand caching)
     ./scripts/fetch_slt.sh

     # 2. 8-core concurrent verification (107 files, 551,217 queries in 47.2s)
     ./bin/sqllogictest -dir test/slt -parallel 8

     # 3. Procedural (T-SQL/Babelfish) verification (1,289 suites, 100% PASS)
     go test -tags wiredtiger -v -race ./test/slt_proc/...
     ```
3. **Commit Integrity**:
   - Conventional Commits format (`feat`, `fix`, `docs`, `refactor`, `test`).
   - Zero decorative emojis in code, logs, comments, and commit messages.

---

## Compatibility Boundaries & Intentional Differences (v1.0)

- **Spec-Out (permanently excluded by architecture)**:
  - Physical multi-database storage partitioning within one process (Model B logical 3-tier composite keys `__db_<db>_<schema>_<table>` on a single unified kernel is supported instead).
  - 2PC distributed transactions and multi-master sharding (1-writer multi-reader WAL replication only).
  - `READ UNCOMMITTED` dirty reads and 2PL shared read locks (non-blocking Read Committed / Snapshot Isolation only).
  - Bidirectional scrollable cursors (`FETCH PRIOR`/`FIRST`/`LAST`/`ABSOLUTE`/`RELATIVE`; `FORWARD_ONLY` only).
- **Post-1.0 Roadmap (`v1.1+`)**:
  - **SQL & Schema**: Extended locale/collation packs (`notes/COLLATION_AND_LOCALE_PLAN.md`), cross-database `FOREIGN KEY` constraints, TVPs (`CREATE TYPE ... AS TABLE`), multi-statement TVFs, `AT TIME ZONE`, and `PARSE`/`TRY_PARSE`.
  - **Security & Auth**: PGWire `SCRAM-SHA-256` authentication (v1.0 uses PBKDF2-HMAC-SHA-256 with 4,096 iterations and automatic legacy `salt:sha256` upgrade; enable TLS on exposed listeners), Webhook outbound SSRF blocking with `AllowPrivateNetworks` opt-in (`pkg/api/webhook.go`), admin file-path base-directory confinement (`validateAdminFilePath`, `pkg/api/handlers_admin.go`), URL query-string token scoping, and stricter handling of unauthenticated TDS `default:` packets.
  - **Catalog & Isolation**: Migrating `pkg/catalog` global prefix keys to DB/schema-scoped maps (`pkg/catalog/catalog.go`, `synonym.go`), and blocking direct SQL access to internal `__db_*` physical table names.
  - **Defensive Edge Cases**: `EncodeIndexKeyPart` normalization for embedded `\x00` / empty strings / `TypeDate` / `TypeUUID`, `proc.PlanCache` `PutByName` capacity cap, and minor `parseCTEs` / ANTLR `GetText()` / `sqlutil` edge cases.
- **Intentional SQL Server Builtin Differences (`146/158`, `92.41%` exact string match; 0 calculation bugs)**:
  - `ROUND(...)`: values match identically; trailing zeros are trimmed (PG-style `123.46`, `3`) rather than preserving SQL Server input `NUMERIC` scale (`123.4600`, `3.0`). Use `CAST(ROUND(...) AS DECIMAL(p, s))` when fixed display scale is required.
  - `DATALENGTH(N'...')`: returns UTF-8 byte length (`6` for `N'한글'`) rather than UTF-16LE (`4`).
  - `SQRT(-1)`, `ASIN(2)`, `ACOS(-2)`: raises canonical Windows SQL Server `Msg 3623` rather than returning `NaN`.
  - `GREATEST` / `LEAST`: supported (SQL Server 2022+ & PG16 standard). `COALESCE(NULL, NULL)` returns `NULL` for PG/standard SQL compatibility.
- Full matrix: [doc/TSQL_COMPATIBILITY_MATRIX.ko.md](doc/TSQL_COMPATIBILITY_MATRIX.ko.md)

---

## License

### Open Source License
LionSQL is free open-source software licensed under the **GNU General Public License v3 (GPL-3.0-or-later)**. See [LICENSE](LICENSE) for the full canonical license text.

### Third-Party Software & Copyright Attribution
LionSQL incorporates or dynamically links with third-party software components under compatible open-source licenses:
- **WiredTiger Storage Engine**:
  - Copyright (c) MongoDB, Inc.
  - Copyright (c) Keith Bostic and Michael Cahill.
  - Licensed under the **GNU General Public License (GPLv2 or GPLv3)**.
  - When LionSQL is built with `-tags wiredtiger`, it links with `libwiredtiger` governed by its respective GPL terms.

