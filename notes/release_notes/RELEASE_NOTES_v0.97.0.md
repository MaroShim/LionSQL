# LionSQL v0.97.0 Release Notes (`notes/release_notes/RELEASE_NOTES_v0.97.0.md`)

(한국어 릴리즈 노트: [RELEASE_NOTES_v0.97.0.ko.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.97.0.ko.md))

> - **Initial Date**: 2026-12-13
> - **Target Release Date**: 2026-12-14
> - **Release Version**: `v0.97.0` (Logical Multi-DB Isolation, Enterprise App Parity, Durability & Parallel Partial Aggregation)
> - **Milestone Theme**: **Model B Logical 3-Tier Namespace (`db.schema.table` & `USE <dbname>`), 10,000-Row `DROP COLUMN` & Per-Table Durability/TTL, Redmine/Metabase/n8n/Docmost Compatibility, Step 1-A Parallel Partial Aggregation, and Invariant 12 AST Guards**

---

## 1. Release Highlights

LionSQL `v0.97.0` consolidates 144+ commits since `v0.96.0`, focusing on **logical multi-database isolation (Model B), storage evolution & durability controls, real-world OSS application compatibility, and deterministic parser/heuristic hardening**:

- **Model B Logical 3-Tier Namespace (`Database.Schema.Table`) & Cross-DB Guardrails**:
  - Implemented Stage 1 (`3833cc12`) and Stage 2 (`33d5ae68`) logical database isolation with `__db_<dbname>_<schema>_<table>` mapping and tolerant `USE <dbname>` session context resolution across VDBE VM, PGWire Extended Query, `EXISTS`, and DML validation (`ef855d13`).
  - Verified multi-service single-instance isolation E2E across PGWire & TDS (`3ec1f3d1`), and enforced explicit `Msg 1763` guardrails for cross-database foreign key attempts (`35e8f17f`).

- **Storage Evolution, Per-Table Durability, Row TTL & Partitioning**:
  - Enforced the 10,000-row threshold `DROP COLUMN` policy across WiredTiger and MemEngine (`1a9b9c3a`) and fixed WiredTiger `-31800` write conflicts during in-transaction `DROP COLUMN` re-encoding after `UPDATE` (`3e84af51`).
  - Added 3-tier per-table durability (`SYNC_ALWAYS` / `SYNC_EVERY_SEC` / `MEMORY_ONLY`, `23f9b055`), `TTL_COLUMN` auto-expiring rows with background sweeper (`bc87bad5`), `ALTER TABLE SET (DURABILITY, TTL_COLUMN)` (`bd33b189`), and `ALTER TABLE ... PARTITION BY` with `MaxPartitionsPerTable = 1024` (`74adeb99`, `86f6d045`).

- **Enterprise Application & Dialect Parity (Redmine, Metabase, n8n, Docmost, Outline, Plane)**:
  - Added PostgreSQL `tsvector` / `tsquery` / `ts_rank` full-text search, `BEFORE` triggers (`83c10054`), multi-array `UNNEST`, `#>`/`#>>` JSON path operators, `TIMESTAMPTZ` OID `1184` & `RawType` preservation (`08379d42`), and UTC parsing for timezone-less date literals under non-UTC local timezones such as KST (`a1d5b293`).
  - Re-harvested 32 Babelfish SLT suites with `DROP DATABASE` & DB isolation (`eda79baf`) and calibrated external Babelfish conformance threshold to `845` (`0746bb34`).

- **Parallel Partial Aggregation (Step 1-A), Replication & Heuristic Hardening**:
  - Implemented Step 1-A worker-local global partial aggregation in `GatherIterator` + `AggregateIterator` with VDBE-to-Volcano large-aggregate routing (`f3306324`) and resolved the `AggregateIterator.Open` worker initialization data race (`76645d52`).
  - Fixed `-auto-failover` self-counting quorum & split-vote livelock (`105c4e95`) and persisted WiredTiger replica applied LSN across restarts (`091df71b`).
  - Eliminated ad-hoc SQL `strings.*` heuristics via `proc.ParseQualifiedIdent` & `pkg/sqlutil`, consolidated regex compilation onto bounded `sqlutil.CompileCachedRegex`, introduced `storage.ClassErrorf` / `NewClassSentinel` (`errors.Is`, reducing `TestArchGuard_NoNewErrorStringMatching` ceiling to 0 via `HEUR-ERR-SENTINEL-2`, `3c08b269`), added `go/ast` `[ARCH-GUARD]` tests (`7e495efc`, `ae0df415`), and aligned `speckit-oracle` `rowsMatch` with SQL Server `PAD SPACE` `GROUP BY` semantics (`3d94af9d`).

---

## 2. Verification Summary (Gates 0–6 & 10-Minute Fuzzing)

- **Gate 0 / 0.2**: [`AUDIT_v0.97.0_CONSOLIDATED.ko.md`](https://github.com/MaroShim/LionSQL/blob/main/notes/reports/AUDIT_v0.97.0_CONSOLIDATED.ko.md) (0 unresolved P0 items) & zero `.slt`/corpora mutation verified.
- **Gate 1 / 1.1**: All Go packages, E2E suites, `[ARCH-GUARD]` AST checks, and `-race` `TestMetaValidatorAndBinder` / `spec_defects` PASS.
- **Gate 2**: 13-Domain Extended Smoke Test PASS on both `memory` and `wiredtiger` + live `psql` 8 meta-commands PASS.
- **Gate 3**: SQLLogicTest (400k+ queries) PASS, `test/slt_proc` (1,289 suites) PASS, DualEngine `spec_fuzz` PASS.
- **Gate 4**: 32-Worker Chaos `-race` (`10,240 ops`), `kill -9` crash recovery (memory & wiredtiger), and soak test PASS.
- **Gate 5**: TPC-C OLTP benchmark (`596,055.91 tpmC`, `22,145.30 TPS`, 0.00% abort) PASS.
- **Gate 6 (1m Differential Oracle)**:
  - **PG16** (`17,275 ops`): `99.97%` pass rate (`val_mismatch=0`, `err_mismatch=0.03%`) — **PASS**
  - **SQL Server** (`10,624 ops`): `99.97%` pass rate (`val_mismatch=0`, `err_mismatch=0.03%`) — **PASS**
- **Extended 10-Minute `-seed 0` Differential Fuzzing**:
  - **PG16** (`10m0.853s`, `164,296 ops`): `99.96%` pass rate (`val_mismatch=0`, `err_mismatch=0.04%`) — **PASS**
  - **SQL Server** (`10m1.084s`, `107,949 ops`): `99.77%` pass rate (`err_mismatch=0.02%`) — **PASS**
