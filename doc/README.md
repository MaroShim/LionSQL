# LionSQL Technical Documentation Directory (`doc/`)

> - **Created**: 2026-09-29
> - **Last Updated**: 2026-12-31
> [한국어 문서](README.ko.md)

Welcome to the official technical documentation directory for **LionSQL** — delivering native Microsoft SQL Server T-SQL (including stored procedures), PostgreSQL compatibility, dual storage engines, and sub-microsecond query execution in a single static binary with zero sidecars.

---

## 1. Core Manuals (Essential Reading)

Primary authoritative references covering fundamentals, SQL/T-SQL specifications, engine architecture, and verified benchmarks.

* **[`USER_MANUAL.md`](USER_MANUAL.md)** ([Korean](USER_MANUAL.ko.md))
  * Comprehensive guide covering installation, startup, client tool connections, database development, and operations.
* **[`REFERENCE_MANUAL.md`](REFERENCE_MANUAL.md)** ([Korean](REFERENCE_MANUAL.ko.md))
  * Exhaustive reference for CLI flags, configurations, SQL grammar, data types, built-in functions, virtual catalog views, REST APIs, and wire protocol specifications.
* **[`FAQ.md`](FAQ.md)** ([Korean](FAQ.ko.md))
  * Authoritative engineering FAQ answering the top 16 questions across architecture, performance, concurrency, durability, and operations.
* **[`ARCHITECTURE.md`](ARCHITECTURE.md)** ([Korean](ARCHITECTURE.ko.md))
  * End-to-end architectural blueprint (dual storage engines, 2-Tier CBO/VDBE query runtime, goroutine connection pooler).
* **[`BENCHMARK.md`](BENCHMARK.md)** ([Korean](BENCHMARK.ko.md))
  * Official verified benchmarks: TPC-C (up to 1.18M tpmC), Banking SP (218k TPS), SQLLogicTest 107 full suite, and WiredTiger vs OCC comparisons with Mermaid XYCharts.
* **[`LONG_HORIZON_VERIFICATION_REPORT.md`](LONG_HORIZON_VERIFICATION_REPORT.md)** ([Korean](LONG_HORIZON_VERIFICATION_REPORT.ko.md))
  * Consolidated 72-hour v1.0 GA verification report covering 24h soaks (`memengine`, `wiredtiger`), 12h `-race` mixed chaos audit (`58.5M` ops), and 12h Differential/Metamorphic & Wire Protocol parity fuzzing (`11.3M` queries).
* **[`TSQL_CHEATSHEET.md`](TSQL_CHEATSHEET.md)** ([Korean](TSQL_CHEATSHEET.ko.md))
  * Single-page 3-second cheatsheet for T-SQL functions, system variables, and procedural syntax sorted alphabetically A-Z.
* **[`TSQL_COMPATIBILITY_MATRIX.md`](TSQL_COMPATIBILITY_MATRIX.md)** ([Korean](TSQL_COMPATIBILITY_MATRIX.ko.md))
  * Full T-SQL compatibility matrix covering operators, control flow, cursors, built-in functions (`146/158` live SQL Server parity), boundaries, and deferred `v1.1+` items.
* **[`TROUBLESHOOTING.md`](TROUBLESHOOTING.md)** ([Korean](TROUBLESHOOTING.ko.md))
  * Troubleshooting guide and error dictionary for SQLSTATE `40001`, `23505`, `42P01` and TDS error codes.
* **[`LIMITATIONS.md`](LIMITATIONS.md)** ([Korean](LIMITATIONS.ko.md))
  * Official limits and quotas specification covering table/row/column/index capacities, connection limits, memory budgets, unsupported SQL, concurrency constraints, and roadmap items.
* **[`MSSQL_MIGRATION_CHECKLIST.md`](MSSQL_MIGRATION_CHECKLIST.md)** ([Korean](MSSQL_MIGRATION_CHECKLIST.ko.md))
  * Practical checklist and migration guide for moving schemas, procedures, and data from Microsoft SQL Server to LionSQL.
* **[`POSTGRES_PROJECT_MIGRATION_GUIDE.md`](POSTGRES_PROJECT_MIGRATION_GUIDE.md)** ([Korean](POSTGRES_PROJECT_MIGRATION_GUIDE.ko.md))
  * Step-by-step migration guide for moving PostgreSQL 12-17 applications, schemas, and data to LionSQL (`:5433`).
* **[`MSSQL_PROJECT_MIGRATION_GUIDE.md`](MSSQL_PROJECT_MIGRATION_GUIDE.md)** ([Korean](MSSQL_PROJECT_MIGRATION_GUIDE.ko.md))
  * Project-level migration guide for moving SQL Server 2016-2022 applications, T-SQL procedures, and data to LionSQL (`:1433`).
* **[`MYSQL_PROJECT_MIGRATION_GUIDE.md`](MYSQL_PROJECT_MIGRATION_GUIDE.md)** ([Korean](MYSQL_PROJECT_MIGRATION_GUIDE.ko.md))
  * Project-level migration guide for moving MySQL/MariaDB workloads onto LionSQL PGWire (`:5433`).

---

## 2. Developer & Tooling Guides

Guides for client tools, query development, SQL ergonomics, and verification suites.

* **[`CLIENT_TOOL_INTEGRATION.md`](CLIENT_TOOL_INTEGRATION.md)** ([Korean](CLIENT_TOOL_INTEGRATION.ko.md))
  * Setup guide for SSMS, DBeaver, psql, Beekeeper Studio, DbGate, and Grafana client tools.
* **[`SQL_COMPATIBILITY_GUIDE.md`](SQL_COMPATIBILITY_GUIDE.md)** ([Korean](SQL_COMPATIBILITY_GUIDE.ko.md))
  * Multi-dialect SQL compatibility guide (MySQL backticks, `DESC`, `SHOW TABLES`, high-ROI functions).
* **[`SQLLOGICTEST_GUIDE.md`](SQLLOGICTEST_GUIDE.md)** ([Korean](SQLLOGICTEST_GUIDE.ko.md))
  * Execution and verification guide for SQLite official SQLLogicTest (550k+ queries) and Babelfish T-SQL procedural suite.
* **[`SQLLOGICTEST_INDUSTRY_PRACTICES_AND_SCOPE.md`](SQLLOGICTEST_INDUSTRY_PRACTICES_AND_SCOPE.md)** ([Korean](SQLLOGICTEST_INDUSTRY_PRACTICES_AND_SCOPE.ko.md))
  * Industry tiering practices for SQLLogicTest across DuckDB, CockroachDB, TiDB, DataFusion, and LionSQL (`90/90` files, `380,184` queries).
* **[`PG16_BENCHMARK_COMPARISON.md`](PG16_BENCHMARK_COMPARISON.md)** ([Korean](PG16_BENCHMARK_COMPARISON.ko.md))
  * Empirical comparison table between PostgreSQL 16.16 and LionSQL (WiredTiger & Compact) from Point Lookup to 3-Way Star Join and `pgbench -s 10`.
* **[`COMPLEX_QUERY_BENCHMARK_GUIDE.md`](COMPLEX_QUERY_BENCHMARK_GUIDE.md)** ([Korean](COMPLEX_QUERY_BENCHMARK_GUIDE.ko.md))
  * Star Schema Benchmark (SSB) and Mini TPC-H complex query benchmark and tuning guide (updated `2026-12-09`).
* **[`WEB_STUDIO_GUIDE.md`](WEB_STUDIO_GUIDE.md)** ([Korean](WEB_STUDIO_GUIDE.ko.md))
  * Embedded Web Studio (`TCP :8090 /_/`) dashboard and Excel-style inline row creation guide.
* **[`WEB_APP_HOSTING_GUIDE.md`](WEB_APP_HOSTING_GUIDE.md)** ([Korean](WEB_APP_HOSTING_GUIDE.ko.md))
  * Embedded single-binary static SPA web app hosting guide (single HTML file or static SPA directory with zero CORS).
* **Production Application Integration Guides (`guide/`)**:
  * Real-world guides for 10 open-source apps (Answer, Vaultwarden, Metabase, Umami, Woodpecker, Vikunja, Gitea, Grafana, Casdoor, IOTA ERP) are located in **[`guide/README.md`](../guide/README.md)**.

---

## 3. Operations, Security & Subsystems

Operational procedures, high availability, security hardening, APIs, and background services.

* **Operations & Monitoring**:
  * **[`OPERATIONS.md`](OPERATIONS.md)** ([Korean](OPERATIONS.ko.md)): Production deployment, kernel tuning, and backup/restore workflows.
  * **[`HIGH_AVAILABILITY.md`](HIGH_AVAILABILITY.md)**: 1-Writer Multi-Reader live replication streaming and failover.
  * **[`METRICS.md`](METRICS.md)**: Prometheus (`/metrics`) telemetry metrics and internal diagnostics.
  * **[`TRANSACTION_PERFORMANCE_GUIDE.md`](TRANSACTION_PERFORMANCE_GUIDE.md)** ([Korean](TRANSACTION_PERFORMANCE_GUIDE.ko.md)): Concurrency tuning guide.
  * **[`RELEASE_AUTOMATION_GUIDE.md`](RELEASE_AUTOMATION_GUIDE.md)** ([Korean](RELEASE_AUTOMATION_GUIDE.ko.md)): 3-stage verification pipeline and release scripts.
  * **[`RELEASE_AUDIT_PROTOCOL.md`](RELEASE_AUDIT_PROTOCOL.md)** ([Korean](RELEASE_AUDIT_PROTOCOL.ko.md)): Dual-AI adversarial pre-release audit protocol and 4-axis checklist.
* **Security & Governance**:
  * **[`SECURITY.md`](SECURITY.md)**: SQL RBAC Default Deny, TLS dynamic certificates, and isolation model.
  * **[`STORAGE_ENCRYPTION_GUIDE.md`](STORAGE_ENCRYPTION_GUIDE.md)**: Transparent Data Encryption (AES-256-CBC TDE).
  * **[`ENTERPRISE_AUTHENTICATION_SPI.md`](ENTERPRISE_AUTHENTICATION_SPI.md)**: Enterprise authentication SPI specification.
* **BaaS & Embedded Web Engine**:
  * **[`REST_API_REFERENCE.md`](REST_API_REFERENCE.md)** / **[`REST_API_RECORDS_GUIDE.md`](REST_API_RECORDS_GUIDE.md)**: REST JSON BaaS APIs.
  * **[`WEBHOOKS_AND_RLS.md`](WEBHOOKS_AND_RLS.md)**: Real-time webhooks and Row-Level Security (RLS).
  * **[`CRON_AND_MAILER.md`](CRON_AND_MAILER.md)**: Embedded cron scheduler and SMTP mailer.
  * **[`CDC_DUCKDB_INTEGRATION.md`](CDC_DUCKDB_INTEGRATION.md)**: Real-time CDC streaming.
  * **[`TRANSACTIONAL_OUTBOX_GUIDE.md`](TRANSACTIONAL_OUTBOX_GUIDE.md)**: Native Transactional Outbox broker relay (Kafka, RabbitMQ, Webhooks).
* **Storage & Features**:
  * **[`RANGE_PARTITIONING.md`](RANGE_PARTITIONING.md)**: Automated rolling time-series range partitioning.
  * **[`JSON_INDEXING_GUIDE.md`](JSON_INDEXING_GUIDE.md)**: Semi-structured JSON B-Tree indexing.
  * **[`SCHEMA_MIGRATION_GUIDE.md`](SCHEMA_MIGRATION_GUIDE.md)** / **[`DATA_IMPORT_AND_MIGRATION.md`](DATA_IMPORT_AND_MIGRATION.md)**: Schema migrations.
  * **[`ONLINE_SCHEMA_REORGANIZATION_GUIDE.md`](ONLINE_SCHEMA_REORGANIZATION_GUIDE.md)** ([Korean](ONLINE_SCHEMA_REORGANIZATION_GUIDE.ko.md)): Operational guide for online table schema evolution (Instant ADD COLUMN, Tail DROP, Copy-and-Switch).
  * **[`WIREDTIGER_WINDOWS_MSVC_DLL_CGO_GUIDE.md`](WIREDTIGER_WINDOWS_MSVC_DLL_CGO_GUIDE.md)** ([Korean](WIREDTIGER_WINDOWS_MSVC_DLL_CGO_GUIDE.ko.md)): Windows MSVC dynamic DLL build, MinGW `dlltool` bridge, and self-extracting Go Cgo loader guide.
  * **[`DATA_DICTIONARY.md`](DATA_DICTIONARY.md)**: System catalogs and virtual views.

---

## 4. Core Engine Internals (`doc/internal/`)

In-depth technical specifications covering LionSQL's lower-level engine mechanisms, bytecode virtual machine, memory architectures, and query optimization pipelines.

* **[`internal/README.md`](internal/README.md)** ([Korean](internal/README.ko.md))
  * **Core Engine Internals Hub**: Master index of 7 core technical specifications.
* **Storage & Concurrency**:
  * **[`internal/STORAGE.md`](internal/STORAGE.md)**: Storage engine abstraction contracts, In-Memory OCC vs WiredTiger physical directory layouts.
  * **[`internal/RECORD_BINARY_FORMAT.md`](internal/RECORD_BINARY_FORMAT.md)**: Compact binary tuple serialization and high-density ZigZag Varint encoding.
  * **[`internal/TRANSACTION_CONCURRENCY.md`](internal/TRANSACTION_CONCURRENCY.md)**: Non-blocking snapshot reads, private workspaces, and MVCC/OCC concurrency models.
* **Execution & Performance**:
  * **[`internal/ZERO_ALLOCATION_ARCHITECTURE.md`](internal/ZERO_ALLOCATION_ARCHITECTURE.md)**: Zero-allocation memory pooling driving 20k~218k+ TPS throughput.
  * **[`internal/VDBE.md`](internal/VDBE.md)** ([Korean](internal/VDBE.ko.md)): SQLite-inspired T-SQL bytecode virtual machine ISA and register recycling specifications.
  * **[`internal/CBO_VOLCANO.md`](internal/CBO_VOLCANO.md)**: Volcano iterator pipeline and cost-based optimizer with equi-depth histograms.
* **Networking & Wire Protocols**:
  * **[`internal/WIRE_PROTOCOLS.md`](internal/WIRE_PROTOCOLS.md)**: PostgreSQL v3 and TDS 7.x/8.0 binary framing and goroutine connection pooler.
* **Architectural Duality & Cross-Verification**:
  * **[`internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.md`](internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.md)** ([Korean](internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.ko.md)): 4-Layer Architectural Duality as an Autonomous Ground Truth Specification (`ARCH-DUALITY-CROSS-VERIFICATION-1`).

---

## 5. Architectural History & Design Records (ADR & Knowledge Base)

* **[`ADR.md`](ADR.md)**: Architecture Decision Records (ADR-001 ~ ADR-022).
* **[`SPEC_OUT_DECISIONS.md`](SPEC_OUT_DECISIONS.md)** ([Korean](SPEC_OUT_DECISIONS.ko.md)): Catalog of 26 permanently Spec-Out decisions (Negative Knowledge).
* **[`DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.md`](DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.md)** ([Korean](DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.ko.md)): ADR explaining DuckDB friendly-SQL rejection and MySQL Phase 1 boundary.
* **[`LIONSQL_POSITIONING_WHITEPAPER.md`](LIONSQL_POSITIONING_WHITEPAPER.md)** ([Korean](LIONSQL_POSITIONING_WHITEPAPER.ko.md)): Positioning whitepaper combining PostgreSQL drivers with a native T-SQL VDBE VM.
* **[`FOUNDATIONAL_DESIGN_DECISIONS.md`](FOUNDATIONAL_DESIGN_DECISIONS.md)** / **[`WHY_TSQL_GO_WIREDTIGER.md`](WHY_TSQL_GO_WIREDTIGER.md)**: Core technology selection rationales.
* **Developer Handover & Knowledge Base**:
  * Deep postmortems, negative knowledge, release notes, and architecture candidates are located in **[`notes/README.md`](../notes/README.md)**.
