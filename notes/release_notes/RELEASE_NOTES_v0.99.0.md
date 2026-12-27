# LionSQL v0.99.0 Release Notes (`notes/release_notes/RELEASE_NOTES_v0.99.0.md`)

(한국어 릴리즈 노트: [RELEASE_NOTES_v0.99.0.ko.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.99.0.ko.md))

> - **Preparation Date**: 2026-12-26
> - **Release Version**: `v0.99.0` (Pre-1.0 Release Candidate: 72h Verification, 1M tpmC, Global Lint Gates & Tooling Parity)
> - **Milestone Theme**: **72-Hour Continuous Verification (Soak / `-race` Chaos / Fuzz), 1,000,222 tpmC Throughput Milestone, Zero `nilerr`/`errcheck` CI Enforcement, `txPool` Double-Rollback Safety, and VS Code `mssql` / SSMS SMO Compatibility**

---

## 1. Release Highlights

LionSQL `v0.99.0` consolidates **68+ commits** since `v0.98.0` as the final pre-1.0 hardening and verification release:

- **1,000,000+ tpmC & 927k tpmC TPC-C Performance (Gate 5, 2W / 10 workers / 5s)**:
  - **In-Memory OCC (`memory`)**: **`1,000,222.75 tpmC`** (`36,984.93 TPS`, `185,058` committed Tx, `0.00%` abort rate)
  - **WiredTiger MVCC (`wiredtiger`)**: **`927,389.62 tpmC`** (`34,418.01 TPS`, `172,570` committed Tx, `0.00%` abort rate)
  - Driven by direct VDBE parameter slot binding for PGWire/TDS, `SkipRowMaps` / `res.Values` TDS response fast path, deferred `EstimateTupleSize` in Top-N, and single-float sort keys.

- **72-Hour Continuous Long-Horizon Verification (0 Races, 0 Discrepancies)**:
  - Consolidated report: [`doc/LONG_HORIZON_VERIFICATION_REPORT.md`](../../doc/LONG_HORIZON_VERIFICATION_REPORT.md) ([Korean](../../doc/LONG_HORIZON_VERIFICATION_REPORT.ko.md))
  - **24h `memengine` soak** (`TestCompact_VarLenUpdateFragmentationAndSoak`): `86,400.11s`, `0` errors.
  - **24h `wiredtiger` soak** (`cmd/soaktest`): `17,276,547` ops, `9,429,987` commits, `SUM(balance)=1000000`, `1.00x` flat RSS/goroutine/FD/p99 ratios, `0` errors.
  - **12h `-race` Chaos Audit** (`CHAOS-INVARIANT-AUDIT-1`): `mem` `47,499,244` ops / `720` audits (`6h0m0.097s`) and `wiredtiger` `11,047,299` ops / `720` audits (`6h0m0.837s`), `0` data races, `0` invariant violations.
  - **12h Differential & Wire Protocol Fuzzing** (`FUZZ-LONG-HORIZON-PARITY-1`): `468,831` tables fuzzed, `11,376,837` queries (`263.4 QPS`, `12h0m0.378s`), `0` discrepancies.

- **Transaction Safety & Concurrency Hardening**:
  - Eliminated `memengine` `txPool` double-rollback reuse risk by pooling `*txScratch` internals instead of `*memengine.Transaction` pointers and guarding `sessionTxWrapper.Rollback()` with `rolledBack atomic.Bool` (`22000d67`).
  - Extended bounded `RowLockQueue` cold-start burst retry ceiling from `+12`/`+16` to `+48` so 24-worker contention bursts drain cleanly without spurious `SQLSTATE 40001`.
  - Fixed `WTTx` write C-cursor serialization under `sess.mu` while preserving strict `Engine.mu` → `WTSession.mu` lock hierarchy.

- **Security Audit Remediation — 14 Confirmed Findings (`3643ec8b`, `5a232991`)**:
  - **Engine & Proc Privilege Isolation (`#1`, `#14`)**: Propagated caller identity via `runtime.WithCallerUser` into VM query callbacks (removing hardcoded `sa`), added `checkObjectDDLPermission` for `CREATE`/`DROP PROCEDURE|FUNCTION|TRIGGER` when auth is enabled (preserving `sa`/`dbo`/`postgres`/`admin` superusers), enforced `auth.PrivExecute` in `execProcedureCall`, and coerced `returnVar` via `CoerceAndSetVarLocked`.
  - **API, RLS & Shared Stream Isolation (`#2`–`#4`, `#6`–`#10`, `#12`)**: Enforced both `ListRule` and `ViewRule` on `/api/realtime` (blocking nil-record DDL and empty-table events for non-superusers), added live credential re-validation (`streamAuthRechecker`) on long-lived SSE/CDC streams, rejected duplicate case-variant JSON keys and evaluated `CanUpdate` on merged typed records, unified credential precedence (`extractRequestCredentials` / `resolveRequestPrincipal`), namespaced CDC `consumer_id` by caller/tenant, evaluated CSV export RLS on typed `recordToJSONMap` values, removed double-unescaping in `unquote()`, handled `\'` and double quotes in `SubstituteAuthTokens`, and preserved 3-tier DB/schema qualifiers in RLS/API-key normalization (`dbo.users == users` kept).
  - **Storage, WAL & CGo Bounds (`#5`, `#11`, `#13`)**: Added saturating `int64` arithmetic and `MaxColumnsPerTable` checks in `FixedRowSize`/`ValidateRowSize`/`IndexSchema.Validate`, incremental `MaxRowSize` checks in `EncodeRowToBuffer`, overflow/truncation/cap guards in WiredTiger CGo batch helpers (`sz > cap - written`, `__int128`, `outNeedCap <= MaxRowSize`), and 64MB/`uint32` frame cap checks in `appendWALRecordBinary`/`writeFrame`.

- **Repo-Wide Zero-Swallow Error Enforcement (`HARDEN-LINT-SWALLOW-V099-1`)**:
  - Resolved all remaining `nilerr`, production `errcheck`, and `staticcheck S1005` findings across the codebase and enforced repo-wide CI gates (`ci-lint.yml`).
  - Expanded unit/regression coverage across `pkg/engine` (`70.0%`), `pkg/backup` (`72.6%`), `pkg/planner` (`66.3%`), `pkg/storage` (`58.3%`), `pkg/proc/runtime`, and `pkg/wire/tds`.

- **Client Tooling, SQL Dialect & Release Automation**:
  - **VS Code `mssql` & SSMS SMO**: Aligned `handleSsmsServerPropertiesBatch` column projection, exposed `generated_always_type` and `graph_type` in `sys.columns`/`sys.all_columns`, filtered template DBs from `sys.tables`, and returned native booleans for `sys.columns.is_nullable`.
  - **Binder / Validator & VDBE**: Propagated `f.getStorageVarsMap()` and `@@ROWCOUNT` in `execRawDMLViaQueryExecutor`, isolated standard derived table scope (`ScopeLocalOnly`) while preserving `ScopeAllowOuter` for `APPLY`, and unified T-SQL numeric coercion on SQL Server `Msg 245` with 256-byte preview.
  - **Packaging & Release Hygiene**: Required `CGO_ENABLED=1` + `-tags wiredtiger` for Linux/Windows builds (`31e5987d`), added `.deb` packaging to `release.yml` (`353a2b86`), and added `--skip-build` / build-free `--dry-run` to `scripts/release.sh` (`e0a3c799`).

---

## 2. Detailed Changes

### 2.1. Performance
- Direct VDBE parameter slot binding for PGWire and TDS (`d70f4f6b`).
- `SkipRowMaps` and `res.Values` fast path in TDS response encoding (`a73dc0ab`).
- Deferred `EstimateTupleSize` in Top-N and `singleFloatKey` fast path (`3ca3aa17`).

### 2.2. Storage, Transactions & Correctness
- Pooled `*txScratch` containers in `memengine` and added `rolledBack atomic.Bool` in `sessionTxWrapper.Rollback()` with regression tests (`22000d67`).
- Extended `RowLockQueue` cold-start burst retry budget to `+48` (`22000d67`).
- Serialized `WTTx` write C-cursor ops under `sess.mu` (`893675bb`) while preserving lock hierarchy (`569056fe`).
- Capped auto eviction `threads_max` at `20` (`08d526a8`).
- Completed `HARDEN-REVIEW-V099-1` Batches 1–5 (tx/WAL/schema limits, session lock hierarchy, DDL rollbacks, numeric overflow, parser precedence, ANTLR UTF-8, `JSON_OBJECTAGG`, `WindowIterator` PG/RANGE, virtual catalog OID/types, auth isolation, TDS/PGWire bounds, `GOTO` into `TRY/CATCH` block, `10M` VM step guard).
- Unified T-SQL `COALESCE`/numeric coercion errors on SQL Server `Msg 245` (`e2f6d7c4`, `b862cdb9`, `a794e991`).
- Matched SQL Server string builtin edge cases (`d29c2dd7`): `CHARINDEX('', ...)` → `0`, `STUFF(..., NULL)` deletes slice, `SPACE(-1)` → `NULL`, and `TRANSLATE` length mismatch → `Msg 9828`; added 158-case live SQL Server parity matrix (`TestE2E_MSSQL_BuiltinFunctionParityMatrix`, `146/158`, `92.41%`, `6f44a850` documenting intentional `Msg 3623` on `SQRT(-1)`/`ASIN(2)`/`ACOS(-2)`).

### 2.3. Wire Protocols, Docs & Release Engineering
- Added SSMS/DBeaver/Beekeeper/DbGate wire metadata E2E and Gate 5 SSB OLAP check (`9f7289fe`).
- Fixed SMO Server Properties column alignment and `sys.all_columns` flags (`5288102d`).
- Recommended PGWire for new integrations and VS Code SQL Server (`mssql`) extension ahead of SSMS across docs and guides (`02215138`, `4785c215`, `e985a189`, `9562c7b5`).
- Added 72-hour verification report and refreshed Gates 1–6 / SLT reports (`ad195f8e`, `3894ebbb`).
- Added promo motion-graphics assets in `doc/assets/` and `scripts/promo/` (`c21072f4`).
- Added `--skip-build`, skipped builds on `--dry-run`, and synchronized `--help` in `scripts/release.sh` (`e0a3c799`).

---

## 3. Verification & Release Gates (v0.99.0 Baseline)

- **Gate 0 (Dual-AI Pre-Release Audit)**: PASS (`notes/reports/AUDIT_v0.99.0_CONSOLIDATED.ko.md`, `0` unresolved P0/P1 items).
- **Gate 0.2 (Zero-Tampering Oracle)**: PASS (`0` `.slt` or corpora mutations).
- **Gate 1 (Unit, Binder, Security, E2E & Spec Defects `-race`)**: PASS (`Gate 1.1` Binder `-race`, `Gate 1.2` `TestSecurity_*` & core concurrency packages `-race`, `test/e2e`, `test/spec_defects`, `0` races).
- **Gate 2 (Dual-Engine Full Suite & Live Smoke)**: `memory` `13/13` PASS (`22,544` TPC-C Tx); `wiredtiger` `13/13` PASS (`16,813` TPC-C Tx); `psql` 8-command live smoke OK; `-auth=true` `/api/health` 200 & unauthenticated `/api/tables` 401 OK.
- **Gate 3 (SLT & Protocol Fuzz)**: SLT `90/90` suites, `2,629` stmts, `380,184` queries (`0` mismatches); `test/slt_proc` PASS; `spec_fuzz -protocol=true` (`5s`, 4w) PASS (`0` discrepancies).
- **Gate 4 (Tx Rigor, Crash & Soak)**: `TestTxRigor_` `-race` PASS; `crashtest` `memory` `3/3`, `wiredtiger` `3/3`; `soaktest` (`5s`) PASS (`0` errors).
- **Gate 5 (`tpcc-runtime`, 2W / 10w / 5s & `ssb`)**: `memory` `1,047,044.45 tpmC` (`38,549.52 TPS`, `192,925` Tx, `0.00%` abort); `wiredtiger` `938,032.20 tpmC` (`34,823.92 TPS`, `174,199` Tx, `0.00%` abort); SSB `sf 0.001` `31.51 ms` (`memory`) / `22.23 ms` (`wiredtiger`).
- **Gate 6 (`/api/health` & `speckit-oracle`, 1m)**: PG16 `10,924` ops (`99.97%` pass, `0` value mismatches, `0.03%` err mismatch); MSSQL `8,757` ops (`99.81%` pass, `0` value mismatches, `0.19%` err mismatch).
