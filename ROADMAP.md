# LionSQL Engineering Roadmap & Strategic Release Horizons

This document defines the overarching architectural trajectory, versioned milestones, release criteria, and strategic horizons of **LionSQL**—a high-concurrency embedded OLTP database engine and multi-protocol stored procedure server.

> [!NOTE]
> For active daily engineering tasks, prioritized sprint backlogs, and detailed implementation histories, refer to the operational backlog in [TASKS.md](TASKS.md) (or [TODO.md](TODO.md)).

---

## 1. Release Evolution & Milestone Progression

LionSQL follows an evolutionary roadmap designed to scale single-node hardware to its physical limits while maintaining zero-dependency single-binary distribution:

```
[ Phase 1: Core Foundation ] ────────────► v0.1.0 - v0.8.0   [COMPLETED]
  Dual Wire Protocols (PGWire/TDS) + Dual Storage (WiredTiger/OCC) + VDBE Bytecode VM

[ Phase 2: SQL & Analytical Depth ] ─────► v0.9.0 - v0.10.0  [COMPLETED]
  Window Functions + T-Digest Quantiles + Log Operators + Savepoints + Views

[ Phase 3: Replication & Drivers ] ──────► v0.11.0 - v0.12.0 [COMPLETED]
  1-Writer Multi-Reader WAL Streaming + Official Drivers + CBO Stats Persistence

[ Phase 4: Ecosystem & VDBE Acceleration ] v0.13.0 - v0.15.0 [COMPLETED]
  pgx/v5 Pipelining + Multi-Tool Interop + VDBE Opcode Specialization (21k TPS)

[ Phase 5: Enterprise Governance ] ──────► v0.16.0 - v0.24.0 [COMPLETED]
  Engine Decoupling (pkg/engine) + Group Commit + RBAC + CBO DP Join Order + Prepared LRU Cache

[ Phase 6: Production Hardening & Feature Freeze ] ► v0.90.0 (Betas 0~3) [COMPLETED]
  Unified CLI (lionsql) + Web Studio Suite + Memory Governor + OCC Tuning + TDS Positional + 2-Tier Engine

[ Phase 7A: P0 Zero-Defect Reliability Baseline ] ─► v0.92.0 [COMPLETED]
  100-Scope Pre-Release Audit P0 (Must-Fix 31 Items) 100% Resolved + Zero OOM/Crash/Corruption/Security Bypass Baseline

[ Phase 7B: P1 Hardening & Pre-Release Polish ] ───► v0.93.0 - v0.95.0 [COMPLETED]
  P1 (53 Items) Enterprise Polish + Dedicated Semantic Binder + Unified TxManager + 6 Golden Release Gates Automation

[ Phase 7C: Scale Pooling, HTAP & Pre-1.0 Hardening ] ► v0.96.0 - v0.99.0 [COMPLETED / CURRENT]
  10k+ Pooling + Arrow CDC & DuckDB PGWire + Superset Dialect Config + Flat Hash Join + Full-Codebase Hardening

[ Phase 8: Official 1.0 LTS Production Release ] ────► v1.0.0 LTS [READY / TARGET Q4 2026]
  All 6 Release Gates Passed + External PG16/MSSQL Oracle Parity (99.96%/99.75%) + LTS Packaging (WiredTiger MVCC + In-Memory OCC)

[ Phase 9A: WT Binary Key Migration & Select Dedup ] ► v1.10.0 [TARGET Q1 2027]
  WT Int-PK/Index Binary Key + SELECT Values/Rows Dedupe + Exhaustive Type Switch + WAL S3 Archiver + Multicall CLI

[ Phase 9B: Pure-Go Preview, HTAP & Observability ] ─► v1.20.0 [TARGET Q1-Q2 2027]
  Native Pure-Go Storage Preview (--storage=purego) + DuckDB Arrow HTAP + VDBE Var Slots + MatView Alias + Observability

[ Phase 9C: AI Starter, S3 & Planner ColTypes ] ────► v1.30.0 [TARGET Q2 2027]
  AI App Starter Context (llms.txt) + S3 Pre-signed URLs + Static Expr ColumnTypes Propagation

[ Phase 9D: Query Optimizer Deep Tuning & Enterprise Apps ] ──► v1.40.0 [TARGET Q3 2027]
  Cost-Based Optimizer Histogram Refining + Partition Pruning + Enterprise Integrations (Mattermost, NocoDB)

[ Phase 10: Multi-Engine Expansion: Pure-Go LTS ] ────► v1.50.0 LTS [TARGET Q3-Q4 2027]
  Native Pure-Go Storage Production Graduation + Dual Persistent Engine Spectrum (WiredTiger CGo + Pure-Go CGo-Free)

[ Phase 10A: Vector Search, TVP/TVF & Zero-Copy Repl ] ► v1.60.0 [TARGET Q4 2027]
  Pure-Go pgvector HNSW + T-SQL TVP/TVF Extensions + Length-Prefixed Binary Replication Streaming

[ Phase 10B: Long-Term Horizons & Research Pool ] ────► v1.99.0 [ACTIVE POOL]
  VDBE 300ns Hotpath + Cryptographic Audit Log (SHA-256) + Wasm UDF + Timeseries LSM + DPhyp Research + MARS Streaming

[ Phase 11: Distributed Scale-Out & Next-Gen Cloud ] ─► v2.0.0+ [TARGET 2028+]
  Raft Consensus Multi-Node Replication + Distributed Sharding + Dynamic Partition Rebalancing (Major Breaking Architecture)
```

### High-Level Milestone Dashboard

| Milestone | Target Version | Focus & Core Deliverables | Completion Status |
| :---: | :---: | :--- | :---: |
| **Phase 1** | `v0.1.0` - `v0.8.0` | **Core Foundation & Virtual Machine Architecture**<br>Dual wire protocols (:5433, :1433), dual storage engines, SQLite-style VDBE VM, CBO histograms. | **100% Completed** |
| **Phase 2** | `v0.9.0` - `v0.10.0` | **SQL & Analytical Depth, Aggregations & Views**<br>Window functions, T-Digest quantiles, in-engine log operators (GREP/AWK), savepoints, views. | **100% Completed** |
| **Phase 3** | `v0.11.0` - `v0.12.0` | **Replication, Official Drivers & Zero-Allocation**<br>1-Writer multi-reader WAL streaming replication, official driver compatibility, buffer pooling. | **100% Completed** |
| **Phase 4** | `v0.13.0` - `v0.15.0` | **Modern Ecosystem, GUI Tool Interop & VDBE Acceleration**<br>pgx/v5 pipelining, DBeaver/SSMS interop, UUIDv7, VDBE opcode specialization (21k TPS peak). | **100% Completed** |
| **Phase 5** | `v0.16.0` - `v0.24.0` | **Enterprise Governance, Security & Engine Decoupling**<br>Layer separation (`pkg/engine`), WAL group commit, RBAC, CBO DP join ordering, migrations CLI, prepared LRU cache. | **100% Completed** |
| **Phase 6** | `v0.90.0`<br>(Betas 0~3) | **Production Hardening & Feature Freeze Baseline**<br>Single-binary CLI (`lionsql`), Web Studio suite, memory governor, OCC 5-point tuning, TDS positional mapping, 2-Tier query engine. | **100% Completed** |
| **Phase 7A** | `v0.92.0` | **P0 Zero-Defect Reliability Baseline**<br>Comprehensive 100-scope code audit with P0 (Must-Fix 31 items) 100% resolved. Zero OOM/crash/corruption/security injection guaranteed. Tagged as foundational reliability baseline. | **100% Completed** |
| **Phase 7B** | `v0.93.0` - `v0.95.0` | **P1 Hardening, Semantic Binder & 6 Golden Release Gates**<br>P1 (53 items) enterprise stabilization, Dedicated Semantic Binder, Unified TxManager, 10 production apps verified, `scripts/release.sh` 6 Release Gates automated. | **100% Completed** |
| **Phase 7C** | `v0.96.0` - `v0.99.0` | **10k+ Session Pooling, Arrow CDC HTAP & Pre-1.0 Hardening**<br>True 10k+ connection pooling, Apache Arrow IPC CDC + DuckDB PGWire scripts, Logical Namespace (`__db_*`) & Sonic JSON replication, Superset dialect config, PG COPY / TDS BCP, Flat Hash Join, Top-N/GROUP BY OLAP speedup, Full-Codebase & Validator/Lint/Spike Hardening, Gates 1-6 PASS. | **100% Completed (Current)** |
| **Phase 8** | `v1.0.0 LTS` | **Official 1.0 Production Release & Long-Term Support**<br>All 6 Release Gates verified (PG16 99.96%, MSSQL 99.75%, 0 val mismatches), 72h long-horizon verification complete (`TEST-OCC-FLAT-4`, `CHAOS-INVARIANT-AUDIT-1`, `FUZZ-LONG-HORIZON-PARITY-1`), Always On HA, lossless CDC, certified drivers, 1.0-GA sign-off (`GA-RELEASE-AUDIT-1`, `GA-VALID-3`). | **Ready / Target Q4 2026** |
| **Phase 9A** | `v1.10.0` | **WT Binary Key Migration, Select Dedup & Operations**<br>WiredTiger Int-PK (`key_format=u`) & Secondary Index raw binary key migrations, WiredTiger OCC workspace buffering (`PERF-WT-OCC-WORKSPACE-BUFFER-1`), `SELECT` Values/Rows deduplication (`PERF-OPT-SELECT-VALUES-ROWS-DEDUPE-1`), exhaustive DataType switch enforcement, S3/remote async WAL archiver, multicall profile dispatch (`lionsql-pg` / `lionsql-mssql`), offline docs bundle. | **Target Q1 2027** |
| **Phase 9B** | `v1.20.0` | **Pure-Go Engine Preview, VDBE Hotpath & All-in-One HTAP**<br>Native Pure-Go B+Tree storage preview (`--storage=purego`, `CGO_ENABLED=0`), DuckDB Arrow All-in-One HTAP (`FEAT-HTAP-ALL-IN-ONE-1`), VDBE variable slots (`VDBE-VAR-SLOTS-1`), `EvalRowExpr` elimination (`VDBE-EVALROWEXPR-ELIM-1`), expression bytecode flattening (`PERF-EXPR-BYTECODE-FLATTENING-1`), unified `storage.Value` codec & legacy agg cleanup, Materialized View Virtual Alias (`FEAT-MATVIEW-ALIAS-1`), and operational observability (`POST-1.0-OBSERVABILITY-1`). | **Target Q1-Q2 2027** |
| **Phase 9C** | `v1.30.0` | **AI Agent Starter, S3 Pre-signed URLs & Planner ColTypes**<br>AI Agent Context (`llms.txt`, `AGENTS.md`, `AI-STARTER-1~3`), client-side S3 pre-signed URL/SigV4 (`S3-1`), and static `ColumnTypes` propagation for expressions/`VALUES` (`PLANNER-EXPR-COLTYPES-1`). | **Target Q2 2027** |
| **Phase 9D** | `v1.40.0` | **Query Optimizer, Parallel OLAP & Heavy Enterprise Apps**<br>Scan-filter early byte elimination (`PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1`), zero-alloc scan-agg decode (`PERF-SCAN-AGG-ZEROALLOC-DECODE-1`), parallel hash agg/join (`PERF-PARALLEL-HASH-AGG-1`, `PERF-PARALLEL-HASH-JOIN-1`), CBO histogram refining, and enterprise app integrations (`INTEG-MATTERMOST-1`, `INTEG-NOCODB-1`). | **Target Q3 2027** |
| **Phase 10** | `v1.50.0 LTS` | **Multi-Engine Portfolio Expansion: Pure-Go Production LTS**<br>Native Pure-Go storage engine promoted to first-class production tier, coexisting permanently alongside WiredTiger. Full static binary distribution without external C toolchains for lightweight edge/container deployments. | **Target Q3-Q4 2027** |
| **Phase 10A** | `v1.60.0` | **Vector Search, Procedural TVP/TVF & Zero-Copy Replication**<br>Pure-Go `pgvector` HNSW vector search (`FEAT-VECTOR-1`), T-SQL Table-Valued Parameters (`TSQL-TVP-TYPE-1`), multi-statement TVF (`TSQL-MULTI-TVF-1`), binary frame zero-copy replication (`REPL-STREAM-BIN-1`). | **Target Q4 2027** |
| **Phase 10B** | `v1.99.0` | **Long-Term Horizons & Research Pool**<br>VDBE 300ns hotpath expansion (`PERF-VDBE-HOTPATH-EXPANSION-1`), cryptographic immutable audit log (`AUDIT-LOG-1`), declarative compatibility (`COMPAT-DECLARATIVE-1`), Wasm UDF sandbox (`FEAT-WASM-UDF-1`), Timeseries LSM chunk storage (`FEAT-TIMESERIES-LSM-1`), TDS MARS streaming (`TDS-COMPAT-6`), normalized plan cache (`ARCH-PLAN-CACHE-PARAMETERIZATION-1`), DPhyp join enumeration research (`CBO-DPHYP-RESEARCH-1`), collation (`LOC-1`), Go embedded feasibility (`AI-STARTER-4`), P2 audit pool (`P2-BACKLOG`). | **Active Research Pool** |
| **Phase 11** | `v2.0.0+` | **Distributed Scale-Out & Next-Gen Cloud Architecture**<br>Multi-node Raft consensus replication, distributed horizontal sharding, dynamic partition rebalancing, enterprise cross-datacenter active-active federation. | **Target 2028+** |

---

## 2. LionSQL 1.0 / v1.0.0 LTS Production Readiness & The 6 Golden Release Gates

To tag the official **LionSQL 1.0 / v1.0.0 LTS** release, every candidate build must strictly pass the **6 Golden Release Verification Gates** permanently automated in [`scripts/release.sh`](scripts/release.sh) (detailed in [`doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md`](doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md)), alongside enterprise ecosystem criteria:

```
                  [ The 6 Golden Release Verification Gates (scripts/release.sh) ]
                                                │
    ┌─────────────┬─────────────┬───────────────┴───────────────┬─────────────┬─────────────┐
    ▼             ▼             ▼                               ▼             ▼             ▼
[ Gate 1 ]    [ Gate 2 ]    [ Gate 3 ]                      [ Gate 4 ]    [ Gate 5 ]    [ Gate 6 ]
Core, E2E &   13-Domain     SLT (90/380k),                  Chaos (-race), TPC-C OLTP    External Oracle
Spec Defects  E2E Smoke     T-SQL slt_proc                  kill -9 Crash (>920k/1.0M    PG16 (99.96%) &
(0 Races)     (Dual Engine) & DualEngine Fuzz               & Soak Leak   tpmC)          MSSQL (99.75%)
```

### 2.1. The 6 Automated Release Verification Gates (`scripts/release.sh`)
1. **Gate 1: Core Unit, Binder, E2E & Spec-Defects Gate**:
   - Executes Semantic Binder invariants (`-race`), `go test -tags wiredtiger ./pkg/... ./test/e2e/... ./test/spec_defects/...`, and `-race` across `test/spec_defects/...`.
2. **Gate 2: 13-Domain E2E Integration Smoke Suite (Dual-Engine 100% PASS)**:
   - Automated via `scripts/verify_report.sh` across both In-Memory OCC and WiredTiger backends plus live `psql` 8-command interactive smoke.
   - 13 domains verified: DDL/DML, Transactions, CBO Optimizer, Multi-Wire Listeners, BaaS REST APIs, RBAC, RLS, Hot Backup/Restore, CDC Streams, Connection Pooling, Cron Scheduler, and Mailer.
3. **Gate 3: SQLLogicTest, T-SQL Procedural & Dual-Engine Fuzzing (100% PASS)**:
   - `bin/sqllogictest -dir test/slt -parallel 16`: 90 files and 380,184 queries pass in 29.261s with 0 mismatches.
   - `test/slt_proc/...`: T-SQL stored procedures, AWS Babelfish, `sqlglot`, `mssql-jdbc`, and driver/ORM corpora convergence.
   - `bin/spec_fuzz -oracle dualengine`: Differential fuzzing between In-Memory OCC and WiredTiger with 0 discrepancies.
4. **Gate 4: Concurrency Chaos, `SIGKILL` Crash Recovery & Leak-Free Soak Sentinel**:
   - `TestTxRigor_` (`-race`): 32-worker chaos stress & 6-stage ACID invariants.
   - `bin/crashtest`: 4-point consistency oracles (D1 Commit Durability, D2 Atomicity, D3 Checksum Consistency, D4 Recoverability) under unexpected `kill -9` termination across both `memory` and `wiredtiger`.
   - `bin/soaktest`: Verifies zero descriptor leaks (`open_fds`), zero memory/goroutine growth, and strict balance invariants.
5. **Gate 5: TPC-C OLTP Extreme Load Benchmark (>690k / >850k tpmC)**:
   - Executes `bin/tpcc-runtime` (`-warehouses 2 -workers 10 -duration 5s`) across both engines (`memory`: **1,000,222 tpmC / 36,984 TPS**; `wiredtiger`: **927,389 tpmC / 34,418 TPS**, 0.00% abort rate).
6. **Gate 6: External Oracle SpecKit Differential Gate (PG16 & MSSQL, >= 98.0%)**:
   - Live differential fuzzing via `bin/speckit-oracle` against PostgreSQL 16 (**99.96% pass**, 0 value mismatches) and SQL Server (**99.75% pass**, 0 value mismatches).

### 2.2. Enterprise Ecosystem & Governance Criteria (100% Validated)
- **Multi-Protocol & Driver Conformance**: Certified zero-regression compatibility across Go (`pgx/v5`, `lib/pq`, `go-mssqldb`), Python (`psycopg3`, `pymssql`), Java JDBC (`pgjdbc`, `mssql-jdbc`), C ODBC (`psqlODBC`), and enterprise GUIs (DBeaver, SSMS, Beekeeper Studio).
- **Production Ecosystem Conformance (10 Real-World Apps Zero Code Change)**:
  - 10 stock, unmodified open-source applications running flawlessly against LionSQL:
    - Gitea (Git & Code Hosting), Woodpecker CI (CI/CD Pipelines)
    - Vaultwarden (Secret & Password Management), Casdoor (SSO & IAM)
    - Apache Answer (Q&A Knowledge Base), AFFiNE (Notion/Doc Workspace), Vikunja (Kanban & Task Management)
    - Metabase (BI & Analytics, Dual-Protocol), Umami (Web Analytics), IOTA ERP (Enterprise Resource Planning)
  - Covering XORM, Diesel ORM, Prisma, Knex, and official JDBC drivers.
- **Enterprise Security & Object Governance**: TDE Transparent Data Encryption, SQL object-level RBAC (`GRANT`/`REVOKE`/`DENY`), HTTP JWT/API-Key RBAC, and general/slow query logging.
- **Autonomous Operational Tooling**: In-tree declarative schema migration CLI (`lionsql migrate`) and online non-blocking snapshot hot backup/restore (`POST /api/backup`).
- **100-Step Deep Code Review Sign-Off (`AUDIT-100-DUAL-REVIEW`)**: 199 Go source files across 100 micro-scopes audited via Gemini & Claude dual review for edge-case immunity prior to final LTS tagging.

---

## 3. Milestone Execution Status & Engineering History

### 3.1. Phase 1: Core Foundation & Virtual Machine Architecture (`v0.1.0` ~ `v0.8.0`, Completed)
* **Dual Wire Protocol Architecture (`pkg/wire`, `pkg/wire/tds`)**:
  Simultaneous listener architecture supporting PostgreSQL Wire Protocol v3 (`TCP :5433`) and Microsoft TDS 7.x/8.0 (`TCP :1433`) in a single executable.
* **Dual Storage Engines (`pkg/storage/memengine`, `pkg/storage/wiredtiger`)**:
  In-Memory OCC (Optimistic Concurrency Control with WAL/AOF durability) and WiredTiger (Lock-Free disk B+Tree with hazard pointers and transaction timestamps).
* **VDBE Bytecode Virtual Machine (`pkg/proc/runtime`)**:
  Register-based virtual machine executing Microsoft T-SQL stored procedures and triggers with sub-microsecond latency and `sync.Pool` register recycling.
* **Cost-Based Optimizer (CBO) & Histograms (`pkg/planner`)**:
  Equi-depth histograms, selectivity estimation, and Volcano iterator-style query execution.

### 3.2. Phase 2: SQL & Analytical Depth, Aggregations & Views (`v0.9.0` ~ `v0.10.0`, Completed)
* **Window Functions & Partitioning (`pkg/execution`)**:
  Standard SQL window functions (`ROW_NUMBER()`, `RANK()`, `DENSE_RANK()`, `LEAD()`, `LAG()`) over sliding windows and partitions.
* **Streaming Tail Quantiles (`PERCENTILE_CONT`, T-Digest)**:
  Centroid buffer approximation algorithm for tail percentile latency metrics without memory explosion.
* **In-Engine Log & Text Operators**:
  Embedded `GREP` and `AWK` operators for unstructured text analysis, nested transaction savepoints, and virtual relational views.

### 3.3. Phase 3: Replication, Official Drivers & Zero-Allocation (`v0.11.0` ~ `v0.12.0`, Completed)
* **1-Writer Multi-Reader WAL Streaming Replication (`pkg/replication`)**:
  Linear transaction stream replication via LSN tracking, enabling zero-contention read scale-out on replica nodes.
* **Official Client Driver Compatibility Certification**:
  Conducted driver certification across `go-mssqldb`, `lib/pq`, and `psqlODBC` with 100% parameter protocol compliance.
* **Buffer Pooling & CBO Stats Persistence**:
  Reusable scratch buffers for query execution and persistent CBO table statistics storage across restarts.

### 3.4. Phase 4: Modern Ecosystem, GUI Tool Interop & VDBE Acceleration (`v0.13.0` ~ `v0.15.0`, Completed)
* **PostgreSQL `pgx/v5` Extended Batch Pipelining (`pkg/wire`)**:
  Supported pipelined queries, binary parameter decoding, and high-throughput connection multiplexing.
* **Enterprise GUI Tool Conformance**:
  Achieved verified interoperability with SQL Server Management Studio (SSMS) and DBeaver.
* **IETF RFC 9562 Monotonic UUIDv7 (`NEWID7()`)**:
  Time-ordered UUID generation guaranteeing sequential B+Tree indexing without random insertion fragmentation.
* **VDBE Instruction Specialization (21k TPS Peak)**:
  Specialized opcode dispatch loops achieving 21,000+ single-node transaction ops per second.

### 3.5. Phase 5: Enterprise Governance, Security & Engine Decoupling (`v0.16.0` ~ `v0.24.0`, Completed)
* **Core Engine Decoupling (`pkg/engine`)**:
  Clean architectural boundary separating protocol listeners, catalog coordination, and transaction sessions (`Coordinator` and `ClientSession`).
* **WAL Group Commit ($100\times$ Fsync Speedup)**:
  Adaptive group commit batching concurrent transaction sync calls into single disk flushes.
* **Granular SQL Object-Level RBAC (`pkg/auth`, `pkg/catalog`)**:
  `GRANT`, `REVOKE`, `DENY` security controls across tables, schemas, and stored procedures.
* **Dynamic Programming Join Reordering (Selinger DP)**:
  Optimal join tree ordering for $N \le 4$ and $N > 4$ relations, and in-tree schema migration CLI (`lionsql migrate`).

### 3.6. Phase 6: Production Hardening & Feature Freeze Baseline (`v0.90.0`, Completed)
* **Single Standalone Binary & Unified CLI (`cmd/lionsql`, `UNIFY-CLI`)**:
  Consolidated database kernel and administration tools under `bin/lionsql` with 12 subcommands (`serve`, `start`, `stop`, `restart`, `status`, `doctor`, `init-config`, `migrate`, `sql`, `backup`, `restore`, `version`).
* **Web Studio Production Feature Suite (`pkg/storage`, `pkg/engine`, `pkg/api`, `pkg/ui`)**:
  Realtime Live Stream SSE viewer (`/api/realtime`), Request Activity Logs latency profiler (`/api/logs/requests`), Visual Column Addition DDL modal (`+ Add Column`), and foreign key interactive jump links (`↗`).
* **Global Memory Governor & Query Circuit Breaker (`pkg/config`, `pkg/execution`, `cmd/server`)**:
  Implemented dynamic RAM budgeting (`max_memory`, 65% upper bound with 1GB OS reserve) and `work_mem: 64MB` circuit breakers in hash joins and external merge sort pipelines to prevent OS OOM kills.
* **2-Tier Query Execution Architecture Consolidation (`KISS-5`, `ARCH-2TIER-1`)**:
  Consolidated execution paths into Tier 1 fast-pass (<1µs VDBE) and Tier 2 Volcano CBO iterator, establishing permanent architectural simplicity.
* **TDS RPC Positional Mapping & Tool Audit (`TDS-RPC-AUDIT-1`, `TOOL-AUDIT-1`)**:
  Eliminated parameter name dependencies in `sp_prepare` / `sp_prepexec`, achieving verified compatibility with Beekeeper Studio, SSMS, DbGate, and DBeaver under 300+ concurrent connection stress tests.

### 3.7. Phase 7: Real-World Ecosystem, Durability Hardening & v0.91.0 Release (`v0.91.0` ~ `v0.95.0`, Active Milestone)
* **Official Release `v0.91.0` & Multi-Platform Static Binaries**:
  Packaged and published official standalone static binaries for macOS (arm64), Linux (amd64), and Windows (amd64) with zero external dynamic dependencies.
* **The 6 Golden Release Verification Gates (`scripts/release.sh`)**:
  Permanently integrated 6 mandatory automated verification gates into `scripts/release.sh` (Core Unit & 100k TPS, 13-Domain Smoke, TPC-C >700k tpmC, SQLLogicTest 409k queries, T-SQL 30-Suite, and SIGKILL Crash/Leak Sentinels), accompanied by technical whitepaper ([`doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md`](doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md)).
* **WiredTiger Crash Durability Hotfix (`crashtest`)**:
  Real-time detection and resolution of `transaction_sync=(enabled=true,method=none)` in `pkg/storage/wiredtiger/wt_engine.go` during Gate 6 crash testing, achieving 100% data integrity and zero committed row loss across 3 rounds of 7,853 transactions under non-graceful `kill -9` termination.
* **Single-Binary Embedded SPA Web Server Hosting (`WEB-SPA-1`)**:
  Delivered ahead of schedule (pulled forward from Phase 10). Implemented `--app=<path>` smart flag and `LIONSQL_APP` env var supporting single-file HTML and flat directory hosting with HTML5 History API fallback and strict Flat Directory Invariant (path traversal immunity).
* **Pre-Release 100-Step Dual AI Code Review (`AUDIT-100-DUAL-REVIEW`)**:
  Initiated comprehensive source code audit across all 199 pure Go files divided into 100 micro-scopes via Gemini (deep semantic reasoning) and Claude (adversarial edge cases). Scopes 001~020 completed with 18 defects cataloged and scheduled in `notes/reports/PRE_RELEASE_AUDIT_FINDINGS.ko.md`.
* **10 Real-World Production App Integrations (Zero Code Change)**:
  Completed end-to-end integration and permanent hermetic regression test suites for 10 production applications:
  - **Gitea** (116 tables, XORM, dual TDS/PGWire)
  - **Vaultwarden** (47 Diesel ORM migrations, composite primary keys, cipher sync)
  - **Casdoor** (44 XORM tables, Casbin RBAC, OIDC/JWKS, dual TDS/PGWire)
  - **Ghost** (Node.js Bookshelf/Knex, dual-dialect, headless publishing)
  - **Apache Answer** (35 XORM tables, Q&A CRUD, user karma)
  - **AFFiNE** (Prisma ORM, recursive doc trees, block sync)
  - **Metabase** (Clojure/JDBC, MBQL visual query builder, multi-table derived joins, dual TDS/PGWire)
  - **Umami** (Next.js 16, Prisma ORM, 26 migrations, event tracking, stats aggregation)
  - **Woodpecker CI** (19 XORM tables, 32 migrations, CI/CD pipeline server)
  - **Vikunja** (80+ XORM migrations, recursive CTEs `WITH RECURSIVE`, JWT auth, Kanban task management)
* **Automated Crash Recovery Harness (`cmd/crashtest`, `DURA-KILL-1`)**:
  Implemented multi-worker crash test harness executing aggressive `kill -9` process kills, testing 4-point consistency oracles (D1 Commit Durability, D2 Atomicity, D3 Checksum Consistency, D4 Recoverability), double-kill idempotency, and torn WAL log-tail truncation recovery.
* **Long-Duration Soak Test Harness (`cmd/soaktest`, `DURA-SOAK-1`)**:
  Implemented 8-worker mixed PGWire workload generator collecting Prometheus metrics and tracking RSS/FD/disk/p99 trends, confirming strict handle hygiene and zero memory leak over sustained execution.
* **Structural Query Routing Refactoring (`ROUTING-AST-CATALOG-1`)**:
  Eliminated 45 regular expression and string matching heuristics in `pkg/wire`, replacing them with C typedef style AST query characteristics extraction (`proc.ExtractQueryCharacteristics`) and symbol table lookups (527ns dispatch).
* **Table-Driven Compatibility Architecture (`COMPAT-TABLE-DRIVEN-1`)**:
  Formalizing ad-hoc wire/catalog/engine branches into Go static struct dispatch tables (Parameter OID inference, Command tag normalization, Virtual view mapping, Dialect rewrite rules).
* **In-Memory OCC Hyper-Scaling**:
  Achieved 1,040,000 tpmC throughput under monotonic versioning, lockless catalog snapshots, and 0-alloc lazy serialization.
* **High-Density In-Memory Engine: `OCC-Dense` (`OCC-HYPER-2`)**:
  Implemented pointer-free flat record architecture (`pkg/storage/memengine`), flattening row data into CPU cacheline-friendly byte buffers with 8-byte aligned slots, NULL bitmasks, and Small String Optimization (SSO). Achieved $5.95\times$ single-row compression (1,017B ➔ 171B, 83.2% reduction) and 67.5% heap reduction on 100k rows (68.9MB ➔ 22.3MB) while reducing GC-tracked heap pointers to exactly 0 (complete elimination of GC pause jitter). Safely isolated behind an A/B dual-mode architecture keeping `OCCModeRaw` (original 1.04M tpmC engine) as the production default (`[RULE:SafeDefaults]`), while actively verifying `OCC-Dense` against 4 mandatory reliability gates (crash recovery, secondary indexes/DDL, full SLT/T-SQL suites, and 24h soak).
* **WiredTiger VDBE Lazy Tuple Decoding (`P-2`)**:
  Integrated `RawTupleCursor` with zero-allocation direct column extraction (`ExtractColumnFromTuple`) in VDBE scan/DML paths (`scanCursorRows`, `execUpdateWhere`, `execDeleteWhere`, `execSelectInto`), accelerating selective table scans by 6.59x, reducing heap allocations by 87.5%, and driving WiredTiger TPC-C throughput past 813,000 tpmC.

### 3.8. Phase 7C: Scale Pooling, Arrow CDC HTAP & Pre-1.0 Hardening (`v0.96.0` ~ `v0.99.0`, Completed)
* **True 10k+ Session Pooling (`ARCH-TRUE-SESSION-POOLING-10K-1`)**:
  Multiplexes 10,000+ client connections onto bounded WiredTiger sessions (`<= 256`) with zero session-limit errors.
* **Decoupled HTAP via Apache Arrow IPC & DuckDB PGWire (`scripts/duckdb_arrow_worker.py`, `scripts/duckdb_pg_server.py`)**:
  Replaced embedded DuckDB CGO coupling with zero-copy Arrow IPC CDC streaming and standalone DuckDB PGWire scripts for BI tools (DBeaver).
* **Logical Namespace, Dialect Superset & Wire Streaming (`v0.98.0` ~ `v0.99.0`)**:
  Delivered prefix-based logical database namespace (`ARCH-LOGICAL-NAMESPACE-1`), `AT TIME ZONE` (`TSQL-FUNC-AT-TIME-ZONE`), SIMD JSON replication (`PERF-REPL-SONIC-1`), global `dialect_preference` config, PG `COPY FROM/TO` & TDS `0x07 BCP` bulk load streaming, Open-Addressing Flat Hash Join (`PERF-COMPLEX-QUERY-2`), Top-N/GROUP BY OLAP speedup, and Wire-to-VDBE direct slot binding.
* **Full-Codebase Adversarial Audit & Pre-1.0 Hardening**:
  Resolved all Critical, High, Medium, and Low findings across storage WAL hooks, replication failover locking, cursor navigation/TOCTOU, writable CTE row-lock serialization, CSV/realtime RLS enforcement, `work_mem` operator bounds, Invariant 12 `sqlutil` parser compliance, silent error-swallowing lint guards (`HARDEN-LINT-SWALLOW-V099-1`), validator unification (`HARDEN-VALIDATOR-V099-1`), and SQL resource spike guards (`HARDEN-SQL-SPIKE-V099-1`).
* **Full 6-Gate Verification**:
  Passed all 6 release gates in `scripts/release.sh` ([`notes/reports/SLT_FULL_SUITE_100_PERCENT_REPORT.md`](notes/reports/SLT_FULL_SUITE_100_PERCENT_REPORT.md)).

### 3.9. Phase 8: Official 1.0 LTS Production Release Readiness
With Phase 1~7C deliverables, ecosystem integrations, full-codebase TDD audit remediation, and all 6 Production Readiness Quality Gates verified, LionSQL is staged for official `v1.0.0 LTS` tagging and long-term production distribution.

---

## 4. Architectural Invariants & Explicit Spec-Out Decisions

To protect sub-microsecond transaction performance, prevent kernel bloat, and maintain single-binary self-containment, LionSQL explicitly designates the following architectural models as **Spec-Out (Permanently Excluded / Non-Goals)**:

| Spec-Out Architecture | Rejection Rationale | Recommended Enterprise Alternative | Reference |
| :--- | :--- | :--- | :--- |
| **In-Kernel PL/pgSQL Interpreter** | Stored procedures are unified under the high-speed VDBE T-SQL virtual machine. Embedding a second procedural interpreter violates DRY and doubles attack surfaces. | Execute procedures via VDBE T-SQL VM (`CREATE PROCEDURE`) | GEMINI §3.1 |
| **In-Kernel OAuth2 Social Login** | Database kernels should never initiate outbound internet HTTP calls (Google/GitHub) or store web secrets. Binary wire protocols (TDS/PGWire) cannot perform browser redirects. | Client-side OIDC token exchange (`POST /api/auth/token-exchange`) | GEMINI §3.6 |
| **In-Kernel S3 Blob & Image Processing** | Multipart binary blob streaming and image resizing cause memory/CPU starvation, destroying OLTP p99 latencies. | External object storage (AWS S3, MinIO) via Pre-signed direct URLs | GEMINI §3.7 |
| **In-Memory Dead-Tuple Vacuum Threads** | The in-memory OCC engine isolates mutations in private workspaces and swaps versions on commit, never creating dead-tuple chains. PostgreSQL-style vacuum workers are YAGNI. | Lean OCC workspace swapping and SkipList index versioning | GEMINI §3.3 |
| **External Distributed Coordinators** | Avoid distributed consensus write penalties (2PC network round-trips) in core OLTP paths. | Single-node hardware saturation + linear WAL replication | GEMINI §3.5 |
| **MySQL-Specific DML & Tabular EXPLAIN** | PostgreSQL `ON CONFLICT DO UPDATE` and ANSI `MERGE` are fully implemented; MySQL `ON DUPLICATE KEY UPDATE` splits conflict handling into divergent paths. Flat 8-column tabular `EXPLAIN` flattens hierarchical CBO plan trees. | ANSI `MERGE`, PostgreSQL `ON CONFLICT`, and hierarchical indented/JSON plans | GEMINI §3.13 |

---

## 5. Future Horizons: Post-1.0 Roadmap (`v1.10.0+` - `v2.0.0+`)

The following capabilities represent strategic architectural expansions planned for post-1.0 releases:

```
                  [ Post-1.0 Architectural Evolution ]
                                   │
         ┌─────────────────────────┼─────────────────────────┬─────────────────────────┬─────────────────────────┬─────────────────────────┬─────────────────────────┐
         ▼                         ▼                         ▼                         ▼                         ▼                         ▼                         ▼
    [ v1.10.0 ]               [ v1.20.0 ]               [ v1.30.0 ]               [ v1.40.0 ]              [ v1.50.0 LTS ]            [ v1.60.0 ]               [ v1.99.0 ]
WT Binary Key Migration,  Pure-Go Engine Preview,   AI Starter, S3 &          Query Optimization &     Dual Multi-Engine         Vector Search, TVP/TVF    VDBE 300ns Hotpath,
Select Values/Rows Dedupe DuckDB Arrow HTAP, Var    Static Expr ColTypes      Memory Hardening         Production Graduation     & Zero-Copy Replication   Audit Log, Wasm UDF,
& WAL S3 Archiver         Slots & Observability     (llms.txt, S3, Planner)   (Mattermost, NocoDB)     (WiredTiger + Pure-Go)    (HNSW, TVP, Binary Repl)  Timeseries LSM & DPhyp
```

### 5.1. WiredTiger Binary Key Migration, Select Dedupe & Operations (`v1.10.0`)
- **Objective**: Eliminate string key formatting overhead in WiredTiger primary/secondary B+Trees, remove redundant `Values`/`Rows` dual allocations in `SELECT` paths, enforce compile-time exhaustive `DataType` switches, and deliver operational packaging & async WAL archiving.
- **Deliverables**:
  - **WiredTiger Binary Key Migration & OCC Workspace (`ARCH-WT-INT-PK-BINARY-KEY-1`, `ARCH-WT-INDEX-BINARY-KEY-1`, `PERF-WT-OCC-WORKSPACE-BUFFER-1`)**: Migrate base table integer PKs to order-preserving binary keys (`key_format=u`), migrate secondary index keys to raw 8-byte binary encoding with automatic open-time migration ([`notes/WT_INT_PK_BINARY_KEY_PLAN.ko.md`](notes/WT_INT_PK_BINARY_KEY_PLAN.ko.md)), and add In-Memory Private Workspace buffering for OCC-on-WiredTiger.
  - **SELECT Values/Rows Deduplication (`PERF-OPT-SELECT-VALUES-ROWS-DEDUPE-1`)**: Eliminate dual `Values`/`Rows` allocations in `sqlexec_select.go`, bypass `RowToRecord` in `execIndexSelect`, and wire results directly ([`notes/SELECT_VALUES_ROWS_DEDUPE_PLAN.ko.md`](notes/SELECT_VALUES_ROWS_DEDUPE_PLAN.ko.md)).
  - **Exhaustive Type Switch Enforcement (`TYPE-SWITCH-EXHAUSTIVE-1`)**: Remove `default` fallbacks in `DataType` switch statements and add static exhaustiveness checks ([`notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md`](notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md)).
  - **In-Process Async WAL Archiver (`FEAT-WAL-ARCHIVER-INPROCESS-1`)**: Asynchronously archive completed WAL segments to S3/remote object storage.
  - **Multicall Profile Dispatch & Offline Docs (`PACK-MULTICALL-PROFILE-DISPATCH-1`, `PKG-OFFLINE-DOCS`)**: Support `argv[0]` symlink profile dispatch (`lionsql-pg` / `lionsql-mssql`) and bundle offline `docs/index.html` in release packages.

### 5.2. Native Pure-Go B+Tree Engine Preview, All-in-One HTAP & Operational Observability (Experimental `v1.20.0` -> Production LTS `v1.50.0`)
- **Objective & Multi-Engine Architectural Spectrum**:
  - Implement a 100% pure-Go persistent storage backend satisfying the canonical `storage.Engine` interface, featuring a lock-free hazard-pointer B+Tree, MVCC timestamped transaction isolation, and autonomous block caching (`FEAT-PUREGO-WT-ENGINE`).
  - **All-in-One HTAP Solution (`FEAT-HTAP-ALL-IN-ONE-1`)**: Unify LionSQL OLTP with an external DuckDB Arrow worker (`os/exec` subprocess supervisor + UDS IPC + smart query router + automatic DDL propagation) without bloating the core `lionsql` binary ([`notes/UNIFIED_HTAP_ALL_IN_ONE_SOLUTION_PLAN.ko.md`](notes/UNIFIED_HTAP_ALL_IN_ONE_SOLUTION_PLAN.ko.md)).
  - **Runtime, VDBE & Type Codec Modernization (`VDBE-VAR-SLOTS-1`, `VDBE-EVALROWEXPR-ELIM-1`, `PERF-EXPR-BYTECODE-FLATTENING-1`, `TYPE-CODEC-CONSOLIDATE-1`, `LEGACY-AGG-TYPE-CLEANUP-1`)**: Replace string-keyed `f.vars` maps in `VMFrame` with compile-time integer variable slot arrays, eliminate remaining `EvalRowExpr` map fallbacks in VDBE DML/WHERE hotpaths, flatten expression evaluation into linear register bytecode, consolidate `storage.Value` conversion helpers with full round-trip tests, and remove legacy `GROUP BY SUM/AVG` string Decimal inference ([`notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md`](notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md)).
  - **Operational Observability (`POST-1.0-OBSERVABILITY-1`)**: Enhance 1.x diagnostics with `EXPLAIN ANALYZE` actuals, `RowLockQueue` contention hotspots (zero-alloc atomic counters on write hotpaths), replication `lag_ms`, and WiredTiger cache pressure metrics ([`notes/POST_1_0_CORE_AND_PERFORMANCE_PLAN.ko.md`](notes/POST_1_0_CORE_AND_PERFORMANCE_PLAN.ko.md)).
  - **Materialized View Virtual Alias & Tolerant Refresh (`FEAT-MATVIEW-ALIAS-1`)**:
    - Provide lightweight virtual alias rewrite and tolerant no-op refresh (`REFRESH MATERIALIZED VIEW`) to eliminate DDL syntax errors across enterprise ORMs and tools ([`notes/archive/MATERIALIZED_VIEW_VIRTUAL_ALIAS_PLAN.ko.md`](notes/archive/MATERIALIZED_VIEW_VIRTUAL_ALIAS_PLAN.ko.md)).
  - **Partial / Delta WAL Logging (`WAL-DELTA-1`, Permanently Spec-Out)**:
    - Permanently Spec-Out due to severe Read-Modify-Write replay penalty during crash recovery, secondary index corruption risks, and negligible physical I/O benefits under 4KB OS pages and WAL group commit. Full-Row WAL logging remains the single verified standard.
  - **Permanent Multi-Engine Coexistence (Zero Deprecation)**:
    - **WiredTiger MVCC Engine (CGo / Enterprise High-Performance Tier)**: Permanently retained as LionSQL's battle-tested, high-throughput storage flagship for hardware-saturating on-premises and enterprise production workloads.
    - **Native Pure-Go Storage Engine (CGo-Free / Cloud-Native Tier)**: Introduced as an autonomous, zero-dependency alternative enabling pure `CGO_ENABLED=0` compilation, simplified cross-platform deployment, and frictionless operation in lightweight distroless containers and Windows environments.
- **Phased Graduation Trajectory**:
  - **`v1.20.0` (Experimental Developer Preview)**:
    Shipped as a focused, standalone opt-in storage backend (`--storage=purego` or `LIONSQL_STORAGE=purego`) under `CGO_ENABLED=0` builds, enabling field testing, crash durability benchmarking, and community verification across edge platforms.
  - **`v1.50.0 LTS` (Production Tier Graduation)**:
    Upon satisfying the 6 Golden Release Verification Gates and crash-test oracles, the Native Pure-Go engine graduates to a full first-class production engine alongside WiredTiger, establishing a complete multi-tier storage portfolio.
- **SemVer Versioning Rationale (`v1.50.0` vs. `v2.0.0`)**:
  - Expanding storage engine choices while preserving 100% binary wire protocol (PGWire v3, TDS 7.x/8.0), SQL procedural syntax, and client driver compatibility introduces **zero breaking changes** to client applications.
  - Adhering to Semantic Versioning (SemVer), this milestone is designated as **`v1.50.0 LTS`**—a milestone symbolizing architectural maturity and multi-engine flexibility without imposing enterprise upgrade friction.

### 5.3. AI App Starter Suite, S3 Pre-signed URLs & Planner ColTypes (`v1.30.0`)
- **AI App Starter Positioning & Agent-Friendly Documentation (`AI-STARTER-1~3`)**: Position LionSQL as "a SQLite-light, PostgreSQL-compatible server database" for AI-generated services, leveraging the single binary, dual wire protocols, built-in BaaS (REST, webhooks, RLS, SSE), and SQLLogicTest 100% evidence ([`notes/archive/AI_APP_STARTER_PLAN.ko.md`](notes/archive/AI_APP_STARTER_PLAN.ko.md)). Deliverables include `llms.txt` / `AGENTS.md` agent context (`AI-STARTER-1`), landing page starter section with Go/Node/Python examples (`AI-STARTER-2`), and compatibility matrix (`AI-STARTER-3`).
- **Client-Side S3 Pre-signed URLs & SigV4 Signer (`S3-1`)**: Lightweight AWS SigV4 signer generating direct S3/MinIO upload/download URLs, offloading large binary blob handling without in-kernel bloat ([`notes/S3_PRESIGNED_STORAGE_PLAN.md`](notes/S3_PRESIGNED_STORAGE_PLAN.md)).
- **Static Expression `ColumnTypes` Propagation (`PLANNER-EXPR-COLTYPES-1`)**: Propagate `ColumnTypes` statically through computed expressions and `VALUES` to eliminate fallback type inference ([`notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md`](notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md)).

### 5.4. Query Optimizer Deep Tuning, Parallel OLAP & Heavy Enterprise App Integrations (`v1.40.0`)
- **Objective**: Accelerate analytical scans, aggregations, and joins alongside cost-based optimizer histogram refining, partition pruning, scratch buffer pool hardening, and heavy enterprise application validation in preparation for multi-engine production graduation.
- **OLAP Hotpath Deliverables**:
  - **Storage Scan-Filter Early Byte Elimination (`PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1`)**: Evaluate simple filters directly on raw tuple byte offsets before full row decoding.
  - **Zero-Alloc Scan-to-Aggregator Decode (`PERF-SCAN-AGG-ZEROALLOC-DECODE-1`)**: Combine `DecodeTupleSelectedInto` directly with worker-local accumulators to eliminate `storage.Value` boxing.
  - **Parallel Hash Aggregation & Join (`PERF-PARALLEL-HASH-AGG-1`, `PERF-PARALLEL-HASH-JOIN-1`)**: Multi-core partitioned scan-aggregation with coordinator merge, and 1-Build N-Probe parallel hash join probe execution.
- **Enterprise Application Integrations**:
  - **Mattermost (`INTEG-MATTERMOST-1`)**: High-concurrency team collaboration, large-scale channel/message indexing, and full-text search.
  - **NocoDB (`INTEG-NOCODB-1`)**: No-code database studio, dynamic complex metadata queries, nested filters, and spreadsheet view pagination.

### 5.5. Native Pure-Go B+Tree Engine Production LTS Graduation (`v1.50.0 LTS`)
- **Objective**: Full production graduation of the 100% pure-Go B+Tree storage engine alongside WiredTiger, establishing permanent dual-engine coexistence (`CGO_ENABLED=0` cloud-native tier and CGo enterprise flagship tier) with zero breaking changes to wire protocols or SQL procedures.

### 5.6. Vector Search, Procedural TVP/TVF & Zero-Copy Replication (`v1.60.0`)
- **Pure-Go Vector Search Engine (`FEAT-VECTOR-1`)**: Implement native in-engine vector embedding storage and similarity search satisfying `pgvector` operators (`<->` L2 distance, `<=>` cosine distance, `<#>` inner product) with pure-Go HNSW indexing, eliminating external vector database sidecars.
- **T-SQL Table-Valued Parameters (TVP, `TSQL-TVP-TYPE-1`) & Multi-Statement TVF (`TSQL-MULTI-TVF-1`)**: Support user-defined table types (`CREATE TYPE ... AS TABLE`), binary TVP token parameter deserialization (`0xF3 TVPTYPE`), and procedural multi-statement table-valued functions.
- **Length-Prefixed Binary Frame Zero-Copy Replication (`REPL-STREAM-BIN-1`)**: Direct socket streaming of raw binary WAL frames to eliminate reflection/JSON overhead under 100k+ TPS multi-replica topologies.

### 5.7. Long-Term Horizons: VDBE Hotpath, Immutable Audit Log, Timeseries LSM & Wasm Sandbox (`v1.99.0`)
- **VDBE Single-Row Hotpath Expansion (`PERF-VDBE-HOTPATH-EXPANSION-1`)**: Direct VDBE bytecode fast-path for single-table point lookups and single-row DML targeting 300ns & 0-alloc execution.
- **Immutable Audit Log (`pkg/audit`, `AUDIT-LOG-1`)**: Implement SHA-256 hash-chained tamper-evident audit logging ($H_n = \text{SHA256}(H_{n-1} \parallel R_n)$) with lock-free MPSC ring buffers and offline verification CLI (`lionsql audit verify`) for PCI-DSS v4.0 Req 10 and SOC 2 Type II compliance ([`notes/archive/IMMUTABLE_AUDIT_LOG_PLAN.md`](notes/archive/IMMUTABLE_AUDIT_LOG_PLAN.md)).
- **Normalized Plan Cache & Parameterization (`ARCH-PLAN-CACHE-PARAMETERIZATION-1`)**: Parameterize and normalize query ASTs for reusable cached execution plans.
- **DPhyp Join Enumeration Research (`CBO-DPHYP-RESEARCH-1`)**: Technical feasibility review of hypergraph DP join enumeration (`DPhyp`) for complex multi-way joins.
- **LSM Time-Series Chunk Storage & `time_bucket` (`FEAT-TIMESERIES-LSM-1`)**: Specialized time-series chunk compression and temporal grouping.
- **TDS 7.x/8.0 MARS (`TDS-COMPAT-6`)**: Multiple Active Result Sets multiplexing.
- **WebAssembly Runtime Sandbox UDF (`FEAT-WASM-UDF-1`)**: Embed the pure-Go `wazero` Wasm runtime to execute dynamically loaded WebAssembly scalar functions (`CREATE FUNCTION ... AS WASM`) in isolated memory sandboxes.
- **Declarative Compatibility Engine (`COMPAT-DECLARATIVE-1`)**: Declarative externalized rules for client tool dialect variations.
- **MSSQL Collation & Multi-Language Locale Sorting (`LOC-1`)**: ICU-based collation and unicode sorting rules.
- **Embedded Go Mode Feasibility (`AI-STARTER-4`)**: Research SQLite-like in-process library mode.
- **Post-1.0 Deferred Audit Pool (`P2-BACKLOG`)**: Remaining non-blocking P2 audit items tracked for incremental resolution.

### 5.8. Distributed Scale-Out & Next-Gen Cloud Architecture (`v2.0.0+`)
- **Objective**: Implement multi-node Raft consensus replication and distributed horizontal sharding for large-scale enterprise deployments.
- **Scope & Breaking Boundary**:
  - Cluster membership management, distributed 2PC/Saga coordination for cross-partition transactions, dynamic range rebalancing, and multi-datacenter active-active quorum.
  - Represents LionSQL's formal **`v2.0.0` Major Milestone**, introducing distributed cluster topology and multi-node operational semantics.

---

## 6. Master Strategic Deliverable Matrix

| Milestone | Deliverable / Task | Domain | Target Release | Status | Technical Documentation |
| :---: | :--- | :---: | :---: | :---: | :--- |
| **Phase 1** | Dual Wire Listeners (PGWire :5433, TDS :1433) | Wire Protocols | `v0.1.0` | **Completed** | [`doc/internal/WIRE_PROTOCOLS.md`](doc/internal/WIRE_PROTOCOLS.md) |
| **Phase 1** | Dual Storage Engines (WiredTiger + In-Memory OCC) | Storage Engine | `v0.2.0` | **Completed** | [`doc/internal/STORAGE.md`](doc/internal/STORAGE.md) |
| **Phase 1** | Register-Based VDBE Virtual Machine | Execution & VM | `v0.4.0` | **Completed** | [`doc/internal/VDBE.md`](doc/internal/VDBE.md) |
| **Phase 1** | Cost-Based Optimizer (CBO) & Histograms | Query Planner | `v0.6.0` | **Completed** | [`doc/internal/CBO_VOLCANO.md`](doc/internal/CBO_VOLCANO.md) |
| **Phase 2** | Window Functions (`ROW_NUMBER`, `RANK`, `LEAD`, `LAG`) | SQL Analytics | `v0.7.0` | **Completed** | [`doc/EXTENSIONS.md`](doc/EXTENSIONS.md) |
| **Phase 2** | Streaming Tail Quantiles (`PERCENTILE_CONT`, T-Digest) | SQL Analytics | `v0.8.0` | **Completed** | [`doc/PERCENTILE_ANALYTICS.md`](doc/PERCENTILE_ANALYTICS.md) |
| **Phase 3** | 1-Writer Multi-Reader WAL Replication & Promotion | High Availability | `v0.11.0` | **Completed** | [`doc/HIGH_AVAILABILITY.md`](doc/HIGH_AVAILABILITY.md) |
| **Phase 3** | Official Drivers Compatibility (`go-mssqldb`, `lib/pq`) | Client Ecosystem | `v0.12.0` | **Completed** | [`doc/CLIENT_TOOL_INTEGRATION.md`](doc/CLIENT_TOOL_INTEGRATION.md) |
| **Phase 4** | PostgreSQL `pgx/v5` & Extended Batch Pipelining | Wire Protocols | `v0.13.0` | **Completed** | [`doc/internal/WIRE_PROTOCOLS.md`](doc/internal/WIRE_PROTOCOLS.md) |
| **Phase 4** | IETF RFC 9562 Monotonic UUIDv7 (`NEWID7()`) | Data Types | `v0.14.0` | **Completed** | [`doc/REFERENCE_MANUAL.ko.md`](doc/REFERENCE_MANUAL.ko.md) |
| **Phase 4** | VDBE Instruction Optimization (21k TPS Peak) | Execution & VM | `v0.15.0` | **Completed** | [`doc/BENCHMARK.md`](doc/BENCHMARK.md) |
| **Phase 5** | Core Architecture Decoupling (`pkg/engine`) | Architecture | `v0.16.0` | **Completed** | [`doc/ARCHITECTURE.md`](doc/ARCHITECTURE.md) |
| **Phase 5** | Storage WAL Group Commit ($100\times$ Fsync Speedup) | Storage Engine | `v0.17.0` | **Completed** | [`doc/internal/STORAGE.md`](doc/internal/STORAGE.md) |
| **Phase 5** | Granular SQL Object-Level RBAC (`GRANT/REVOKE`) | Security & Auth | `v0.18.0` | **Completed** | [`doc/SECURITY.md`](doc/SECURITY.md) |
| **Phase 5** | Declarative Schema Migration CLI (`lionsql migrate`) | BaaS & Tooling | `v0.19.0` | **Completed** | [`doc/SCHEMA_MIGRATION_GUIDE.md`](doc/SCHEMA_MIGRATION_GUIDE.md) |
| **Phase 6** | Always On Style Automatic Failover & Leader Election | High Availability | `v0.90.0` | **Completed** | [`doc/HIGH_AVAILABILITY.md`](doc/HIGH_AVAILABILITY.md) |
| **Phase 6** | Decoupled Real-Time CDC & Transactional Outbox | Events & HTAP | `v0.90.0` | **Completed** | [`doc/CDC_DUCKDB_INTEGRATION.md`](doc/CDC_DUCKDB_INTEGRATION.md) |
| **Phase 6** | Selinger DP Large Join Reordering ($N > 4$) | Query Planner | `v0.90.0` | **Completed** | [`doc/internal/CBO_VOLCANO.md`](doc/internal/CBO_VOLCANO.md) |
| **Phase 6** | Zero-Allocation Memory & Buffer Pooling (P-1 ~ P-14) | Performance | `v0.90.0` | **Completed** | [`doc/internal/ZERO_ALLOCATION_ARCHITECTURE.md`](doc/internal/ZERO_ALLOCATION_ARCHITECTURE.md) |
| **Phase 6** | Enterprise Driver Certification (JDBC, ODBC, Python) | Client Ecosystem | `v0.90.0` | **Completed** | [`doc/CLIENT_TOOL_INTEGRATION.md`](doc/CLIENT_TOOL_INTEGRATION.md) |
| **Phase 6** | Enterprise Security & Object Governance (TDE, RBAC) | Security & Auth | `v0.90.0` | **Completed** | [`doc/SECURITY.md`](doc/SECURITY.md) |
| **Phase 6** | Single Standalone Binary CLI & Web Studio Suite | Tooling & UI | `v0.90.0` | **Completed** | [`notes/UNIFIED_CLI_PLAN.md`](notes/archive/UNIFIED_CLI_PLAN.md) |
| **Phase 6** | Global Memory Governor & Circuit Breakers | Resource Mgmt | `v0.90.0` | **Completed** | [`doc/internal/ZERO_ALLOCATION_ARCHITECTURE.md`](doc/internal/ZERO_ALLOCATION_ARCHITECTURE.md) |
| **Phase 6** | TDS RPC Positional Mapping & Tool Audit (`TOOL-AUDIT-1`) | Wire Protocols | `v0.90.0` | **Completed** | `notes/TOOL_AUDIT_PLAN.ko.md` |
| **Phase 6** | 2-Tier Query Execution Architecture (`KISS-5`, `ARCH-2TIER-1`) | Query Engine | `v0.90.0` | **Completed** | [`doc/internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md`](doc/internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md) |
| **Phase 6** | In-Memory OCC 5-Point Tuning (`VPERF-15` ~ `VPERF-18`) | Storage Engine | `v0.90.0` | **Completed** | [`doc/BENCHMARK.md`](doc/BENCHMARK.md) |
| **Phase 6** | 13-Domain Extended Integration Smoke Suite (`SMOKE-EXT-1`) | Quality & Testing | `v0.90.0` | **Completed** | [`scripts/README.md`](scripts/README.md) |
| **Phase 7** | 10대 실전 프로덕션 앱 생태계 연동 (Gitea ~ Vikunja) | Ecosystem | `v0.95.0` | **Completed** | [`notes/APP_INTEGRATION_EXPANSION_PLAN.ko.md`](notes/archive/APP_INTEGRATION_EXPANSION_PLAN.ko.md) |
| **Phase 7** | `kill -9` 크래시 복구 내구성 오라클 하네스 (`DURA-KILL-1`) | Storage & WAL | `v0.95.0` | **Completed** | [`notes/DURABILITY_VERIFICATION_PLAN.ko.md`](notes/archive/DURABILITY_VERIFICATION_PLAN.ko.md) |
| **Phase 7** | 24h 장기 소크 부하 안정성 및 자원 유계 검증 (`DURA-SOAK-1`, `TEST-OCC-FLAT-4`) | Quality & Soak | `v0.98.0` | **Completed** | [`doc/LONG_HORIZON_VERIFICATION_REPORT.ko.md`](doc/LONG_HORIZON_VERIFICATION_REPORT.ko.md) |
| **Phase 7** | AST 심볼 테이블 기반 쿼리 라우팅 리팩토링 (`ROUTING-AST-CATALOG-1`) | Query Routing | `v0.95.0` | **Completed** | [`notes/AST_CATALOG_ROUTING_REFACTORING_PLAN.ko.md`](notes/archive/AST_CATALOG_ROUTING_REFACTORING_PLAN.ko.md) |
| **Phase 7** | 호환성 규칙 Table-Driven 정식화 (`COMPAT-TABLE-DRIVEN-1`) | Compatibility | `v0.95.0` | **In Progress** | [`notes/TABLE_DRIVEN_COMPATIBILITY_PLAN.ko.md`](notes/archive/TABLE_DRIVEN_COMPATIBILITY_PLAN.ko.md) |
| **Phase 7** | In-Memory OCC 104만 tpmC 초격차 성능 달성 | Storage Engine | `v0.95.0` | **Completed** | [`notes/IN_MEMORY_OCC_OPTIMIZATION_PLAN.ko.md`](notes/archive/IN_MEMORY_OCC_OPTIMIZATION_PLAN.ko.md) |
| **Phase 7** | 고집적 포인터리스 인메모리 엔진 `OCC-Dense` (`MemoryCompact`) 기본값 승격 및 통합 | Storage Engine | `v0.95.0` | **Completed** | [`notes/plans/archive/STORAGE_OPTIONS_AND_MEMORY_COMPACT_PLAN.ko.md`](notes/archive/STORAGE_OPTIONS_AND_MEMORY_COMPACT_PLAN.ko.md) |
| **Phase 7** | `v0.91.0` 공식 릴리스 및 3대 플랫폼 정적 바이너리 배포 | Release | `v0.91.0` | **Completed** | [`CHANGELOG.md`](CHANGELOG.md) |
| **Phase 7** | 6대 골든 릴리즈 검증 게이트 자동화 (`scripts/release.sh`) | Quality & CI | `v0.91.0` | **Completed** | [`doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md`](doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md) |
| **Phase 7** | WiredTiger `SIGKILL` 크래시 내구성 핫픽스 (`wt_engine.go`) | Storage & WAL | `v0.91.0` | **Completed** | [`doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md`](doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md) |
| **Phase 7** | 단일 바이너리 내장 SPA 웹 서버 호스팅 (`WEB-SPA-1`) | Tooling & UI | `v0.91.0` | **Completed** | [`notes/SINGLE_PAGE_HTML_WEB_SERVER_PLAN.ko.md`](notes/archive/SINGLE_PAGE_HTML_WEB_SERVER_PLAN.ko.md) |
| **Phase 7A** | 100단계 듀얼 AI 전수 감사 P0(31선) 완치 및 신뢰성 베이스라인 태깅 | Quality & Audit | `v0.92.0` | **In Progress** | `notes/reports/PRE_RELEASE_AUDIT_TRIAGE.ko.md` |
| **Phase 7B** | P1(53선) 엔터프라이즈 완결성 및 6대 게이트 최종 검증 (`v1.0.0-rc1`) | Quality & Hardening | `v0.95.0` | **Scheduled** | `notes/reports/PRE_RELEASE_AUDIT_TRIAGE.ko.md` |
| **Phase 7C** | 프리픽스 기반 논리적 네임스페이스 및 USE 매핑 (`ARCH-LOGICAL-NAMESPACE-1`) | Query Engine | `v0.98.0` | **Completed** | [`notes/archive/LOGICAL_NAMESPACE_DATABASE_PREFIX_PLAN.ko.md`](notes/archive/LOGICAL_NAMESPACE_DATABASE_PREFIX_PLAN.ko.md) |
| **Phase 7C** | 고성능 SIMD JSON (ByteDance Sonic) 기반 복제 스트리밍 가속 (`PERF-REPL-SONIC-1`) | High Availability | `v0.98.0` | **Completed** | [`TASKS.md`](TASKS.md) |
| **Phase 7C** | `AT TIME ZONE` 시간대 변환 구문 및 Open-Addressing 플랫 해시 조인 (`PERF-COMPLEX-QUERY-2`) | Query Engine | `v0.99.0` | **Completed** | [`TASKS.md`](TASKS.md) |
| **Phase 8** | 12h `-race` 혼합 카오스 감사 (`CHAOS-INVARIANT-AUDIT-1`) & 12h Differential/프로토콜 퍼징 (`FUZZ-LONG-HORIZON-PARITY-1`) | Quality & Parity | `v1.0.0 LTS` | **Completed** | [`doc/LONG_HORIZON_VERIFICATION_REPORT.ko.md`](doc/LONG_HORIZON_VERIFICATION_REPORT.ko.md) |
| **Phase 8** | 공식 LionSQL v1.0.0 LTS 출시 및 6대 게이트 최종 사인오프 (`GA-RELEASE-AUDIT-1`) | Release | `v1.0.0 LTS` | **Target Q4 2026** | [`CHANGELOG.md`](CHANGELOG.md) |
| **Phase 8** | 집계 포함 상관 서브쿼리 결과 유계 메모이제이션 캐시 (`PERF-SUBQUERY-MEMO-1`) | Query Engine | `v1.0.0 LTS` | **Completed** | [`notes/archive/CORRELATED_SUBQUERY_MEMOIZATION_PLAN.ko.md`](notes/archive/CORRELATED_SUBQUERY_MEMOIZATION_PLAN.ko.md) |
| **Phase 9A** | WiredTiger 정수 PK / 보조 인덱스 바이너리 키 전환 (`ARCH-WT-INT-PK-BINARY-KEY-1`, `ARCH-WT-INDEX-BINARY-KEY-1`) | Storage Engine | `v1.10.0` | **Planned** | [`notes/WT_INT_PK_BINARY_KEY_PLAN.ko.md`](notes/WT_INT_PK_BINARY_KEY_PLAN.ko.md) |
| **Phase 9A** | SELECT / execIndexSelect Values·Rows 이중 할당 제거 (`PERF-OPT-SELECT-VALUES-ROWS-DEDUPE-1`) | Query Engine | `v1.10.0` | **Planned** | [`notes/SELECT_VALUES_ROWS_DEDUPE_PLAN.ko.md`](notes/SELECT_VALUES_ROWS_DEDUPE_PLAN.ko.md) |
| **Phase 9A** | DataType switch exhaustive 정적 검사 (`TYPE-SWITCH-EXHAUSTIVE-1`) | Engine Quality | `v1.10.0` | **Planned** | [`notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md`](notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md) |
| **Phase 9A** | WAL 세그먼트 비동기 S3 아카이빙 (`FEAT-WAL-ARCHIVER-INPROCESS-1`) & 멀티콜/오프라인 문서 (`PACK-MULTICALL-PROFILE-DISPATCH-1`, `PKG-OFFLINE-DOCS`) | Storage & Packaging | `v1.10.0` | **Planned** | [`TASKS.md`](TASKS.md) |
| **Phase 9B** | Native Pure-Go B+Tree 엔진 프리뷰 (`FEAT-PUREGO-WT-ENGINE`, `--storage=purego`, `CGO_ENABLED=0`) | Storage Engine | `v1.20.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#52-native-pure-go-btree-engine-preview-all-in-one-htap--operational-observability-experimental-v1200---production-lts-v1500) |
| **Phase 9B** | LionSQL + DuckDB Arrow 올인원 HTAP 솔루션 (`FEAT-HTAP-ALL-IN-ONE-1`) | Architecture & HTAP | `v1.20.0` | **Planned** | [`notes/UNIFIED_HTAP_ALL_IN_ONE_SOLUTION_PLAN.ko.md`](notes/UNIFIED_HTAP_ALL_IN_ONE_SOLUTION_PLAN.ko.md) |
| **Phase 9B** | VDBE 변수 슬롯 배열화 (`VDBE-VAR-SLOTS-1`), `storage.Value` 코덱 단일화 (`TYPE-CODEC-CONSOLIDATE-1`), 레거시 집계 정리 (`LEGACY-AGG-TYPE-CLEANUP-1`) | Runtime & Engine | `v1.20.0` | **Planned** | [`notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md`](notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md) |
| **Phase 9B** | Materialized View 가상 앨리어스 (`FEAT-MATVIEW-ALIAS-1`) & 1.x 운영 관측성 강화 (`POST-1.0-OBSERVABILITY-1`) | Engine & Observability | `v1.20.0` | **Planned** | [`notes/POST_1_0_CORE_AND_PERFORMANCE_PLAN.ko.md`](notes/POST_1_0_CORE_AND_PERFORMANCE_PLAN.ko.md) |
| **Phase 9C** | AI App Starter Positioning & Agent-Friendly Documentation (`AI-STARTER-1~3`) | Ecosystem | `v1.30.0` | **Planned** | [`notes/archive/AI_APP_STARTER_PLAN.ko.md`](notes/archive/AI_APP_STARTER_PLAN.ko.md) |
| **Phase 9C** | 클라이언트 사이드 S3 Pre-signed URL 및 SigV4 서명기 (`S3-1`) | Cloud & Storage | `v1.30.0` | **Planned** | [`notes/S3_PRESIGNED_STORAGE_PLAN.md`](notes/S3_PRESIGNED_STORAGE_PLAN.md) |
| **Phase 9C** | 계산식/VALUES `ColumnTypes` 정적 전파 (`PLANNER-EXPR-COLTYPES-1`) | Query Planner | `v1.30.0` | **Planned** | [`notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md`](notes/POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md) |
| **Phase 9D** | 스캔-필터 바이트 조기 판정 (`PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1`) & 제로-할당 스캔-집계 (`PERF-SCAN-AGG-ZEROALLOC-DECODE-1`) | Storage & Execution | `v1.40.0` | **Planned** | [`notes/POST_1_0_PARALLEL_SCAN_AGG_PLAN.ko.md`](notes/POST_1_0_PARALLEL_SCAN_AGG_PLAN.ko.md) |
| **Phase 9D** | Parallel Hash Agg (`PERF-PARALLEL-HASH-AGG-1`) & Parallel Hash Join (`PERF-PARALLEL-HASH-JOIN-1`) | Query Execution | `v1.40.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#54-query-optimizer-deep-tuning-parallel-olap--heavy-enterprise-app-integrations-v1400) |
| **Phase 9D** | Query Optimizer Deep Tuning & Heavy Enterprise Apps (`INTEG-MATTERMOST-1`, `INTEG-NOCODB-1`) | Query Planner & Ecosystem | `v1.40.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#54-query-optimizer-deep-tuning-parallel-olap--heavy-enterprise-app-integrations-v1400) |
| **Phase 10** | **Native Pure-Go 엔진 정식 프로덕션 승격 (WiredTiger 엔터프라이즈 티어와 영구 공존)** | Storage Engine | `v1.50.0 LTS` | **Target Q3-Q4 2027** | [`ROADMAP.md`](ROADMAP.md#55-native-pure-go-btree-engine-production-lts-graduation-v1500-lts) |
| **Phase 10A** | Pure-Go Vector Search Engine (`pgvector` 호환 벡터 검색 및 HNSW 인덱스) (`FEAT-VECTOR-1`) | Query & AI | `v1.60.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#56-vector-search-procedural-tvptvf--zero-copy-replication-v1600) |
| **Phase 10A** | T-SQL TVP 매개변수 (`TSQL-TVP-TYPE-1`) 및 멀티-스테이트먼트 TVF (`TSQL-MULTI-TVF-1`) | Query Engine | `v1.60.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#56-vector-search-procedural-tvptvf--zero-copy-replication-v1600) |
| **Phase 10A** | 복제 네트워크 Length-Prefixed Binary Frame Zero-Copy 스트리밍 (`REPL-STREAM-BIN-1`) | High Availability | `v1.60.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#56-vector-search-procedural-tvptvf--zero-copy-replication-v1600) |
| **Phase 10B** | 단일 행 포인트 룩업/DML VDBE 300ns 핫패스 (`PERF-VDBE-HOTPATH-EXPANSION-1`) | Execution & VM | `v1.99.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#57-long-term-horizons-vdbe-hotpath-immutable-audit-log-timeseries-lsm--wasm-sandbox-v1990) |
| **Phase 10B** | Enterprise Cryptographic Immutable Audit Log (`AUDIT-LOG-1`, `pkg/audit`) | Security & Audit | `v1.99.0` | **Planned** | [`notes/archive/IMMUTABLE_AUDIT_LOG_PLAN.md`](notes/archive/IMMUTABLE_AUDIT_LOG_PLAN.md) |
| **Phase 10B** | 정규화 플랜 캐시 (`ARCH-PLAN-CACHE-PARAMETERIZATION-1`) & DPhyp 조인 열거 검토 (`CBO-DPHYP-RESEARCH-1`) | Query Planner | `v1.99.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#57-long-term-horizons-vdbe-hotpath-immutable-audit-log-timeseries-lsm--wasm-sandbox-v1990) |
| **Phase 10B** | WebAssembly Runtime Sandbox UDF (`FEAT-WASM-UDF-1`, `wazero`) | Extensibility | `v1.99.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#57-long-term-horizons-vdbe-hotpath-immutable-audit-log-timeseries-lsm--wasm-sandbox-v1990) |
| **Phase 10B** | LSM Time-Series Chunk Storage & `time_bucket` (`FEAT-TIMESERIES-LSM-1`) | Storage Engine | `v1.99.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#57-long-term-horizons-vdbe-hotpath-immutable-audit-log-timeseries-lsm--wasm-sandbox-v1990) |
| **Phase 10B** | TDS 7.x/8.0 MARS (`TDS-COMPAT-6`), Collation (`LOC-1`), 선언적 호환성 (`COMPAT-DECLARATIVE-1`) | Wire & Engine | `v1.99.0` | **Planned** | [`ROADMAP.md`](ROADMAP.md#57-long-term-horizons-vdbe-hotpath-immutable-audit-log-timeseries-lsm--wasm-sandbox-v1990) |
| **Spec-Out** | In-Process Graceful Reboot Multi-DB Switching (`RESEARCH-INPROCESS-REBOOT-USE`) | Research & Engine | - | **Spec-Out** | [`GEMINI.md`](GEMINI.md#3-explicit-spec-out-decisions-engine-simplicity--kiss) |
| **Spec-Out** | Partial / Delta WAL Logging (UPDATE column delta masking) | Storage & WAL | - | **Spec-Out** | [`GEMINI.md`](GEMINI.md#3-explicit-spec-out-decisions-engine-simplicity--kiss) |
| **Spec-Out** | In-Kernel OAuth2 Social Web Login | Auth & BaaS | - | **Spec-Out** | [`doc/ENTERPRISE_AUTHENTICATION_SPI.md`](doc/ENTERPRISE_AUTHENTICATION_SPI.md) |
| **Spec-Out** | In-Kernel S3 Blob File Storage & Image Resizing | BaaS Storage | - | **Spec-Out** | [`notes/S3_PRESIGNED_STORAGE_PLAN.md`](notes/S3_PRESIGNED_STORAGE_PLAN.md) |
| **Spec-Out** | MySQL-Specific DML & 8-Column Tabular EXPLAIN | Query Engine | - | **Spec-Out** | [`notes/ENGINEERING_CONTEXT.ko.md`](notes/ENGINEERING_CONTEXT.ko.md) |
