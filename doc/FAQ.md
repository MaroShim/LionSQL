# LionSQL Frequently Asked Questions (FAQ) (`doc/FAQ.md`)

> **Document Version**: v0.95.0  
> **한국어 문서**: [`doc/FAQ.ko.md`](FAQ.ko.md)  
> **Core Architecture & Knowledge Base**: [`notes/ENGINEERING_CONTEXT.ko.md`](../notes/ENGINEERING_CONTEXT.ko.md), [`doc/ARCHITECTURE.md`](ARCHITECTURE.md)

Frequently asked questions regarding LionSQL's design philosophy, internal architecture, performance optimizations, and protocol compatibility.

---

## I. Engine & Runtime Architecture

### Q1. In a nutshell, what is LionSQL?
> **A.** LionSQL is an autonomous, high-concurrency OLTP database engine implemented in Go and packaged into a **single standalone static binary**. It strictly excludes external sidecars (such as PgBouncer, Redis, or Nginx), consolidating connection pooling, core storage, wire listeners, embedded Web Studio, and zero-dependency SPA web hosting (`--app`) into a single executable (`lionsql`).

### Q2. How does LionSQL execute T-SQL stored procedures in sub-microseconds?
> **A.** It utilizes an SQLite-style **VDBE (Virtual Database Engine) bytecode VM**. SQL/T-SQL statements are compiled into sequential low-level bytecode instructions. Through `sync.Pool` register recycling and direct array slot indexing (0.2ns), AST traversal overhead and heap allocations are virtually eliminated.

### Q3. Why does LionSQL adopt a 2-Tier parser architecture (Native Pratt + ANTLR4)?
> **A.** Over 95% of high-frequency DDL/DML and transaction statements are parsed instantaneously by the zero-allocation **Tier 1 Native Pratt Parser**. For vendor-specific syntax and complex clauses (such as `WITH RECOMPILE` or deep query hints), execution automatically falls back to the official Microsoft T-SQL **Tier 2 ANTLR4 Parser**. This architecture satisfies both sub-microsecond latency and 100% dialect compatibility.

### Q4. Why is the query execution engine split into 2 Tiers (VDBE vs. Volcano CBO)?
> **A.** Because we abandoned the unrealistic ambition of solving all queries with a single execution model. Simple OLTP point lookups and mutations route directly to the VDBE bytecode VM (Tier 1) for nano-to-microsecond latency. Complex analytical queries involving multi-table joins, CTEs, and window functions are routed to the Volcano iterator model guided by a Cost-Based Optimizer (CBO, Tier 2).

### Q5. What is the difference between In-Memory OCC and WiredTiger?
> **A.** 
> - **In-Memory OCC**: A pure in-memory engine utilizing monotonic version counters for Optimistic Concurrency Control (OCC) and background WAL/AOF persistence for extreme in-memory throughput.
> - **WiredTiger**: A disk-backed B+Tree engine protected by hazard pointers and MVCC timestamps, providing battle-tested durability and configurable page cache management for large datasets.

---

## II. Concurrency & ACID Durability

### Q6. How is "Reads never block writes, and writes never block reads" achieved?
> **A.** Traditional 2-Phase Locking (2PL) shared read locks (S-Locks) are strictly eliminated. Read transactions non-blockingly access committed snapshot versions. Write transactions buffer mutations within transaction-private workspaces until commit time, when conflicts are verified (OCC) or applied to MVCC chains.

### Q7. How was zero data loss proven under sudden power loss or `kill -9` crashes?
> **A.** Proven through an automated black-box oracle harness (`cmd/crashtest`). Across **100 consecutive rounds of sudden SIGKILL, in-recovery DOUBLE_KILL, and torn WAL tail corruptions**, LionSQL verified 100% lossless recovery of all 344,000+ committed transactions and zero balance invariant violations (`SUM(balance)=C`).

### Q8. How are deadlocks prevented across concurrent client connections?
> **A.** Cross-lock wait loops are eliminated. Under In-Memory OCC, write-write conflicts trigger immediate fast-fail (`ErrWriteConflict`) or transparent backoff retries rather than blocking. Both engines enforce a canonical lock acquisition hierarchy (`[RULE:LockHierarchy]`), eliminating circular wait conditions.

---

## III. Protocols & Ecosystem Compatibility

### Q9. Can psql and SSMS connect to the same LionSQL instance simultaneously?
> **A.** Yes. LionSQL natively listens on TCP port `:5433` for PostgreSQL v3 (PGWire) and TCP port `:1433` for Microsoft SQL Server (TDS 7.x/8.0) as equal first-class citizens. You can query a table using `psql` while concurrently updating rows via `sqlcmd`, SSMS, or DBeaver.

### Q10. Does LionSQL support `CREATE DATABASE` and `USE <dbname>`?
> **A.** Yes. LionSQL supports logical multi-database isolation within its single storage kernel via **Model B logical 3-tier composite keys (`__db_<db>_<schema>_<table>`)**. After `CREATE DATABASE <db>`, switching with `USE <db>` (or connecting with PGWire `database` / TDS `Login7.Database`) isolates tables, prepared plans, and metadata views (`SHOW TABLES`, `information_schema.*`, `sys.*`, `sp_tables`) per database. Built-in default databases (`master`, `lionsql`, `postgres`, `default`) remain unprefixed for 100% backward compatibility, and `USE` targeting an unregistered database name continues to synchronize session context (`ENVCHANGE`) without error for SSMS, DBeaver, and legacy script compatibility.

### Q11. Which production open-source applications are validated with LionSQL?
> **A.** 10 major applications run on LionSQL with zero container source modifications: **Gitea, Grafana, Metabase, Vaultwarden, Casdoor, Umami, Apache Answer, Woodpecker CI, Vikunja, and IOTA-SDK ERP**. In particular, **Grafana** serves as a core observability partner, visualizing LionSQL's embedded Prometheus time-series metrics (`:8090/metrics`) while concurrently running live analytical SQL dashboards.

### Q12. Can I mix PostgreSQL and T-SQL syntax in the same session or query?
> **A.** Yes. LionSQL implements a **Superset SQL Dialect Model (`PG ∪ T-SQL`)**. You can freely combine PostgreSQL features (`LIMIT`, `ILIKE`, `::type`, `->>`, `STRING_AGG`) and T-SQL features (`TOP`, `ISNULL()`, `EXEC`, `TRY...CATCH`, `@variables`) on either `:5433` (PGWire) or `:1433` (TDS). Execution diverges by wire protocol only on the 4 mutually incompatible semantic rules (`^` operator, string collation/padding, `ORDER BY` `NULL` sort order, and `25P02` transaction abort policy). See [UNIFIED_SQL_SUPERSET_GUIDE.md](UNIFIED_SQL_SUPERSET_GUIDE.md) for details.

---

## IV. Performance & Engineering Invariants

### Q13. What throughput (TPS / tpmC) does LionSQL achieve on a single node?
> **A.** 
> - **In-Memory OCC**: **285,000+ TPS** (TransferFunds SP), and on TPC-C sustains **2,048,000+ tpmC** / 72,800+ TPS (Storage Kernel), **905,000 ~ 981,000+ tpmC** / 33,300 ~ 36,500+ TPS (VDBE Runtime), and **185,000 ~ 203,000+ tpmC** / 6,910 ~ 7,480+ TPS over network wire (PGWire / TDS).
> - **WiredTiger**: **98,700+ TPS** (TransferFunds SP), and on TPC-C sustains **1,850,000+ tpmC** / 56,300+ TPS (Storage Kernel), **869,000 ~ 925,000+ tpmC** / 32,000 ~ 34,200+ TPS (VDBE Runtime), and **253,000 ~ 296,000+ tpmC** / 9,440 ~ 10,940+ TPS over network wire (TDS / PGWire).  
> It maximizes multi-core hardware saturation without distributed network overhead.

### Q14. Why were regular expressions completely eliminated from query execution?
> **A.** Regular expressions (Chomsky Type 3 regular languages) lack stack memory and cannot reliably parse context-free SQL grammars with balanced parentheses (Dyck languages). Regexes cause greedy truncation and literal/comment contamination. In LionSQL v0.91.0, regular expressions have been 100% eliminated across all production query paths and replaced with deterministic zero-allocation state machine tokenizers (`proc.Lexer`, `sqlutil`) (`Invariant 7`).

---

## V. Operations & Product Philosophy

### Q15. Why are distributed 2PC (XA) and multi-master sharding excluded?
> **A.** Under the **Scale-Up First & 1-Writer Multi-Reader philosophy**, 99% of business workloads benefit far more from vertical hardware saturation and operational simplicity than from distributed 2PC network latency and distributed deadlocks. Read scaling is handled via asynchronous/semi-synchronous WAL replication replicas.

### Q16. Why embed a static web server and JavaScript SDK inside the database process?
> **A.** To eliminate the infrastructure complexity, network hop latency, and CORS preflight overhead inherent to traditional 3-tier stacks (Nginx ➔ API ➔ DB). Serving frontend assets and BaaS REST/SQL APIs from a single port (`:8090`) enables zero-hop in-memory dispatch, while OS zero-copy file transmission guarantees zero interference with core high-concurrency OLTP transactions.

### Q17. What is LionSQL's ultimate goal for version 1.0 and beyond?
> **A.** To be **"the leanest yet most uncompromising OLTP database engine."** Simple and self-contained to deploy like SQLite, while delivering the enterprise capabilities (T-SQL stored procedures, ACID durability, multi-wire protocols) and raw throughput of tier-one enterprise databases.
