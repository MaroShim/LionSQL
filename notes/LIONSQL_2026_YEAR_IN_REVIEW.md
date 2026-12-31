# LionSQL 2026 Year in Review: 107 Days of Evolution (`notes/LIONSQL_2026_YEAR_IN_REVIEW.md`)

> - **Initial Date**: 2026-12-31
> - **Last Updated**: 2026-12-31
> - **Korean Version**: [`LIONSQL_2026_YEAR_IN_REVIEW.ko.md`](LIONSQL_2026_YEAR_IN_REVIEW.ko.md)
> - **Period**: `2026-09-15` (first commit `07da6152`) through `2026-12-31` (`a7df029b`, 107 days)
> - **Releases**: `v0.1` through **`v0.99.2`** (**43 tags**, **2,484 commits**)

---

## 1. 2026 by the Numbers

| Metric | Value |
| :--- | :--- |
| **Duration** | 107 days (`2026-09-15` - `2026-12-31`) |
| **Total Commits** | **2,484** (~`23.2` commits/day) |
| **Releases / Tags** | **43** (latest release: `v0.99.2`) |
| **Go Production Code** | **334 files / 210,849 lines** (excl. generated ANTLR4) |
| **Go Test Code** | **990 files / 197,998 lines** (`0.94 : 1` vs production) |
| **ANTLR4 Generated Code** | 9 files / 267,508 lines (`pkg/proc/parser/antlr/`) |
| **UI / Scripts** | `pkg/ui/` 6,907 lines / `scripts/` 5,933 lines |
| **Direct `go.mod` Dependencies** | **5** (`antlr4-go/antlr/v4`, `pgx/v5`, `lib/pq`, `go-mssqldb`, `msgpack/v5`) |
| **Documentation** | `guide/` 21 pairs (100%), `doc/` root 100% bilingual |

### Monthly Commit Velocity

```mermaid
xychart-beta
    title "LionSQL Monthly Commits (2026-09 to 2026-12)"
    x-axis ["2026-09", "2026-10", "2026-11", "2026-12"]
    y-axis "Commits" 0 --> 1200
    bar [146, 644, 1049, 645]
```

| Month | Commits | Core Theme |
| :--- | ---: | :--- |
| **2026-09** | 146 | Birth (`SqlTiger`), T-SQL executor, stored procedures, VDBE TPC-C, composite indexes & savepoints |
| **2026-10** | 644 | **`LionSQL` rebrand**, single binary unification, dual PGWire/TDS protocols, Web Studio, `v0.90.0-beta` |
| **2026-11** | 1,049 | `v0.90.0` - `v0.95.0`, WiredTiger 4-layer lockdown, SQLLogicTest completion, chaos & fuzzing gates |
| **2026-12** | 645 | `v0.96.0` - `v0.99.2`, 3-tier logical DB, PBKDF2 switch, 17-app Gate 7, 4-domain adversarial audit |

---

## 2. Monthly Timeline

### September 2026: Genesis & Core Prototype (`146` commits)
- **`2026-09-15`**: First commit `07da6152` (`feat: initial high-concurrency OLTP server with stored procedures`). Initially named `SqlTiger` (`8c49880e`), and even included a day-one T-SQL-to-JavaScript transpiler experiment (`6448fc4f`).
- **`2026-09-30`**: Composite index multi-column prefix scan (`0ccde8c2`), `SELECT DISTINCT` (`66045137`), `RELEASE SAVEPOINT` and multi-tx savepoint rollback (`d53a54e4`), and standalone T-SQL VDBE bytecode TPC-C benchmark (`e7fc8797`).

### October 2026: Becoming `LionSQL` & Dual Wire Protocols (`644` commits)
- **`2026-10-15`**: Rebranded from `SQLion` to **`LionSQL`** (`71aa6e9a`) and added the declarative schema migration engine and `lionsql` CLI (`c8eb3ca9`).
- **`2026-10-19`**: Unified server and CLI into a single `lionsql` binary (`1ac70b5c`) and hardened HTTP/Web Studio (`48777573`).
- **`2026-10-25` - `2026-10-30`**: `v0.90.0-beta0` - `beta4`. Live Gitea/XORM integration exposed the gap between hand-written SQL and ORM-generated SQL ([`ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.md`](reports/ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.md)).
- **`2026-10-31`**: Bound PGWire prepared statements directly to VDBE transactions (`8511c52a`, `PERF-PGWIRE-PREP-TX`) and benchmarked 32/100/200 workers.

### November 2026: Rapid Hardening & Automated Gates (`1,049` commits)
- Weekly releases: `v0.90.0` (`11-03`) -> `v0.90.1` (`11-04`) -> `v0.91.0` (`11-06`) -> `v0.92.0` (`11-09`) -> `v0.93.0` (`11-16`) -> `v0.94.0` (`11-23`) -> `v0.95.0` (`11-30`).
- **WiredTiger `transaction_sync` 4-layer lockdown**: Root-caused the 96% TPS collapse (146k -> 4.8k TPS) even with `method=none` and locked it down permanently ([`WIREDTIGER_TRANSACTION_SYNC_POSTMORTEM.md`](reports/WIREDTIGER_TRANSACTION_SYNC_POSTMORTEM.md)).
- **26 Spec-Out decisions (Negative Knowledge)**: Explicitly documented excluded layers (`PL/pgSQL`, XML DML, 2PC, embedded DuckDB, `USING GIN`, etc.) in [`SPEC_OUT_DECISIONS.md`](../doc/SPEC_OUT_DECISIONS.md).
- **Automated verification pillars**: `select1`-`select5` SQLLogicTest, `release.sh` gates, 1,152-scenario chaos matrix (`eb867e91`), and spec fuzzing (`b1c0d195`).

### December 2026: `v0.99.2`, 17 Real Apps, and Approaching `v1.0.0-rc0` (`645` commits)
- Releases: `v0.96.0` (`12-07`) -> `v0.97.0` (`12-14`) -> `v0.98.0` (`12-21`) -> `v0.99.0` (`12-27`) -> `v0.99.1` (`12-27`) -> **`v0.99.2` (`12-30`)**.
- **PostgreSQL 16 empirical benchmarks (`pgbench -s 10`)**: All three 1M-row analytical/aggregate patterns plus single-row PK `UPDATE` outperformed PG 16.16 ([`PG16_BENCHMARK_COMPARISON.md`](../doc/PG16_BENCHMARK_COMPARISON.md)).
- **Security & correctness**: 3-tier logical DB consistency, WiredTiger FK write-skew shard locks, `ALTER TABLE` metadata-only rollback (`v0.99.1`), stdlib `PBKDF2-HMAC-SHA-256` migration (`1bf66ab5`, `c879eb5b`), and adversarial review Wave 1-4 fixes (`83d2ef69`).
- **Gate 7 parallel 17-app verifier (`4460afee`)**: Grafana, Metabase, Redmine, Gitea, Plane, Directus, GoCD, Woodpecker, Vaultwarden, Casdoor, n8n, Outline, Wiki.js, Umami, Vikunja, Docmost, and DuckDB — **17/17 PASS** in ~2.5 min.
- **`2026-12-31` wrap-up**: Acted on `r/golang` feedback to expand `cmd/speckit_oracle` with `RENAME COLUMN`, caught and fixed PGWire `BIGINT` -> `INT4` binary wraparound (`245d05f2`, `6aec219b`), ran a 4-domain parallel adversarial audit and shipped 5 TDD `-race` commits (`320b4d5b` - `4358dca4`), and completed English translations & `doc/README.md` indexing (`39cadb0b`, `a7df029b`).

---

## 3. Invisible Overhauls: Same Goal Outside, Rebuilt Inside

LionSQL's goal stayed clear from day one (single binary, T-SQL procedures + dual PG/TDS wire protocols, high-concurrency OLTP), so from the outside it looked similar from September to December. Inside, the core was rebuilt multiple times:

### 3.1 Eradicating Regex & Context-Blind `strings.*` SQL Parsing
- Replaced legacy regexes and flat `strings.Index`/`Split`/`Trim` heuristics with deterministic tokenizers (`pkg/sqlutil`, `proc.Lexer`) and a 2-tier AST parser (Pratt + ANTLR4 fallback).
- Milestones: `a781853b` (`2026-10-21`, `reDml` -> token DML parser), `ba92c3b5` (`2026-10-24`, delete legacy regex scan & consolidate 2-tier execution), `8fa5764e` (`2026-10-24`, unify scanning into `pkg/sqlutil`).
- Eliminated literal/comment contamination (`'('`, `'--'`, `'$5'`) and premature paren truncation (`Invariant 7`, `Invariant 12`).

### 3.2 Unified Transaction Manager (`pkg/tx`) & Transactional DDL / Savepoints
- Consolidated ad-hoc per-executor transaction handling into `pkg/tx` + Shadow Catalog + DDL rollback action stacks.
- On WiredTiger, added raw pre-alter row snapshots (`undoLog`), metadata-only schema restoration (`RestoreTableSchemaInTx`), per-savepoint `WTTx.spWrittenTables` snapshots (`5aa5a0f0`), and 1024-shard FK reference locks.

### 3.3 Semantic Validator / Gatekeeper
- Introduced `ValidateDMLStatementAST` and `type_validator` (`2854b037`, `1bdffc78`) to fail closed before execution on missing columns, malformed `DELETE JOIN`, numeric/precision overflows (Msg 8115 / Error 220), and bad tuples.

### 3.4 Canonical Physical Format & Index Multiplexing
- **Single V2 binary tuple codec (`Invariant 13`)**: 4-byte aligned header (`0x02`), zero legacy V1 fallbacks, limits of `1,024` columns / `8,060B` inline / `16MB` logical row, row-threshold `DROP COLUMN` (`< 10,000` rows allowed / `>= 10,000` rejected -> Copy-and-Switch).
- **Multiplexed secondary index B-Tree (`Invariant 15`)**: One `_idx_<Table>.wt` file per table with `<lower(IndexName)>\x00` prefixes, removing per-index file sprawl and `EBUSY` errors.

### 3.5 Static Gates, Oracle Immutability & 2-Tier Execution
- **Repo-wide `nilerr` / `errcheck` CI gates (`50f427e7`)**: Prevented silently swallowed errors from landing.
- **Zero-Tampering Oracle pre-commit hook**: Protects `test/slt/`, `test/slt_proc/`, and `test/corpora/` as read-only ground truth.
- **2-Tier execution split**: Cleanly separated the `sync.Pool`-recycled VDBE bytecode VM from the Volcano CBO pipeline, backed by bit-for-bit parity checks on zero-alloc wire encoders.

### 3.6 Evolution of `USE <dbname>`: From Single DB to Logical 3-Tier (`Model B`)
- Evolved from single-DB errors/no-ops -> tolerant virtual `USE` (syncing TDS `0xE3 ENVCHANGE` and `DB_NAME()` for SSMS/DBeaver) -> **`Model B` logical 3-tier composite keys (`db.schema.table` -> `__db_<db>_<schema>_<table>`)**.
- Identical table names now coexist across logical databases inside one storage kernel, views and system catalogs isolate cleanly, and cross-DB joins execute locally with zero 2PC (`Invariant 2`, `ARCH-LOGICAL-NAMESPACE-1`).

---

## 4. Year-End Verification Snapshot (`v0.99.2` + `4358dca4`)

| Gate | Scope | Result |
| :--- | :--- | :--- |
| **Gate 1** | Auth / Spec Defects / E2E (`-race`) | **PASS** |
| **Gate 2** | 13-domain smoke (`verify_report.sh`, `memory` & `wiredtiger`) | **13/13 PASS** (both engines) |
| **Gate 3** | `sqllogictest` / `slt_proc` / `spec_fuzz` | SLT **90/90** (`380,184` queries, 0 mismatches), `slt_proc` **837/1,304**, `spec_fuzz` `137,054` queries / 0 mismatches |
| **Gate 4** | `TestTxRigor_` / `crashtest` (`kill -9`) / `soaktest` | **PASS** (`memory` 3/3, `wiredtiger` 3/3, `soaktest` 0 errs) |
| **Gate 5** | `tpcc_runtime` (`2W / 10w / 5s / 0.00% abort`) / `ssb` | `memory` **~978k - 1.04M tpmC**, `wiredtiger` **~920k tpmC**, `ssb` `30.24ms` / `22.92ms` |
| **Gate 6** | Live differential fuzzing (PG16 / SQL Server) | PG16 **99.98%** (`val_mismatch=0`), SQL Server **100.00%** (`val_mismatch=0`) |
| **Gate 7** | 17 unmodified open-source apps (parallel) | **17/17 PASS** (`150.3s`) |

---

## 5. Three Lessons from 2026

1. **Real apps and ORMs hit places synthetic tests never touch.** Even after 380k SLT queries and fuzzing, Gitea, Grafana, Redmine, and Metabase kept uncovering subtle issues (`RENAME COLUMN`, `UPDATE ... FROM`, `repository.*`, `::BIGINT` width loss, `$5` literal substitution).
2. **In the AI era, gate density beats generation speed.** The `transaction_sync` regressions, float format parity drift, `nilerr` lint failures, and 4-domain adversarial audit findings were caught by automated gates — not intuition or confidence.
3. **Knowing what NOT to build keeps a single binary alive.** The 26 Spec-Out decisions and 5 direct `go.mod` dependencies preserved a single-binary, sub-millisecond OLTP identity through 210k lines of growth.

---

## 6. Next Chapter: 2027 & `v1.0.0-rc0`

- **Near term**: Freeze disk, auth, and protocol contracts in **`v1.0.0-rc0`**, then release `v1.0.0`.
- **`v1.1+` roadmap**: PGWire `SCRAM-SHA-256`, webhook SSRF hardening, `validateAdminFilePath`, DB/schema-scoped catalog maps, gradual splitting of the largest pure-Go files (keeping CGo `wt_engine.go` conservative), extended T-SQL functions (`AT TIME ZONE`, `PARSE`), and cross-DB foreign keys (Stage 3).

From commit `07da6152` on September 15 to `a7df029b` on December 31, LionSQL grew in 107 days from an experimental prototype into a single-binary OLTP database engine running 17 unmodified open-source applications.
