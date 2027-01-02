# Changelog

All notable changes to LionSQL are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [Unreleased]

### Added
- add offline SQL dump compatibility diagnostic CLI `lionsql check` (`OBS-COMPAT-CHECK-1`, `pkg/compatcheck`, `cmd/lionsql/cli_check.go`) classifying statements as `native`, `fallback`, `stub`, or `error` with `-dialect`, `-json`, `-strict`, and `-max-items` (35adee38)

### Changed
- delegate `planner.ParseCTEs` and `planner.SplitProjections` to the canonical `sqlutil` tokenizer, deleting 110 lines of ad-hoc scanning loops (Phase 2) (56b500e9)
- add canonical `sqlutil.ScanOutsideQuotes` / `RewriteOutsideQuotes` (`pkg/sqlutil/scanner.go`) and replace hand-rolled quote/comment loops across 12 files (-843 LOC) (29a69a80, 0c2cd3f9)
- assemble PostgreSQL `AFTER` trigger `*proc.BlockStmt` AST directly in `resolvePGAfterTriggerBody` / `buildPGAfterTriggerBlock` without `synth` DDL re-parsing (Phase 4) (9726811b)
- promote `FsyncPolicy`, `WALOpType` (`WALOp*`), `WALOp`, and `WALRecord` to `pkg/storage/wal_types.go` with `memengine` type aliases and migrate `wiredtiger`, `cdc`, and `replication` contract references to `pkg/storage` (e92e6106)

### Fixed
- harden `rewriteViewsAsCTEForSession` with quote-safe word-boundary matching, deduplication, `maxExpandedViews=16`, and existing `WITH` clause merging (Phase 3) (aa148999)

## [0.99.3] - 2027-01-02

### Added
- expand speckit_oracle coverage and fix PG fn/trigger and T-SQL cursor batches (5c2737d3)
- encode DECIMAL as TypeNumericN and fix ParseCTEs UTF-8 offset (522cd17e)
- add opt-in compat fallback trace counters and -dev logging (OBS-COMPAT-TRACE-1) (8394e9d1)

### Fixed
- widen INT4 OID to INT8 for int64 results and expand DDL/cast fuzzing (245d05f2)
- use metadata-only DDL rollback and snapshot writtenTables per savepoint (5aa5a0f0)
- apply INT8 OID widening on all result paths and add savepoint DDL reopen test (6aec219b)
- satisfy nilerr in DDL rollback table lookups (8113fc6a)
- fix RBAC norm/DENY ALL, binary int/numeric bounds, DONEINPROC count, and BCP UTF-16LE (320b4d5b)
- fix RollbackTo early return, DDL evictAllCursors lock order, and wtTx.closed race (c1827606)
- revert index cols on rename rollback, check DROP/CREATE sentinels, and propagate rollback row errors (c14a0760)
- skip col-to-col/placeholder seeks, fix subFrame.logs race, window intSum, and MAX cast (759cbc12)
- reset cursor state, propagate child ctx/flags, clean DB drop, unique migrate session, cloneWebhook, ScanPgParams (4358dca4)
- fix PK-update key move, default-DB 3-tier names, OLD trigger rewrite (521148ac)
- move PK key on WiredTiger UPDATE and fix PGWire SMALLINT/window rank OIDs (6f7a34dd)
- unify PK-move via skipFK delete to preserve UNIQUE indexes and FK cascade (154c778c)
- hydrate persisted UDFs on coordinator startup and add batch 4 subsystem tests (469b2a16)
- hydrate persisted triggers on coordinator startup and add batch 5 tests (847daf64)
- resolve logical DB tables inside triggers and add batch 6 restore tests (c5cd34c5)
- support underscore logical DB names in triggers and resolve tables in execRelQuery (522134d6)
- rebind triggers on RENAME TABLE and resolve 3-tier trigger tables (2921e9b8)
- rebind triggers on RENAME TABLE rollback and persist catalog in reopen test (192874e5)
- prevent AB-BA deadlock between AlterTableInTx and UpdateRow PK move (99d62de5)
- guard int64 bounds in anyToLiteralExpr to stop clamping large floats to MaxInt64 (b319caf9)
- preserve literal storage.DataType across constant folding via anyToLiteralExprWithType (60412317)
- add Invariant 20 and guard float64-to-int64 narrowing casts (8f35fe56)
- resolve 5 failing engine tests (DROP INDEX, cursor batch, BCP prefix, schema INSERT) (71d3912b)
- prevent ParseFilter infinite loop on lone !/&/| and add 3 native fuzz targets (681a05f4)
- fall back to empty stub for uncompilable PL/pgSQL dollar-quoted bodies (docmost Gate 7) (44cb8835)
- preserve schema-qualified names when targetDB is empty and explicitDB is unset (slt_proc Gate 3) (d84f7733)
- refine PGWire OIDs for CAST SMALLINT/BIGINT, SUM/COALESCE, and int arithmetic (1d32bf83)
- unwrap WITH CTEs, derived subqueries, and views for exact PGWire strict-types OIDs (b12f0e69)
- guard ParseCTEs against trailing AS without body and keep fuzz repro (251fe126)
- resolve DECIMAL schema metadata for subqueries, ABS/NULLIF/COALESCE, and OUTPUT (cf92a0fc)
- preserve DECIMAL in ABS() and format bool/time consistently in TDS text columns (5555f876)
- resolve all 18 v0.99.2..HEAD adversarial audit findings across wt, engine, proc, planner, wire, and tds (df49b8e9)
- return Msg 8152 for >8000-byte implicit string-to-int coercion (80cdd963)
- avoid UTF-8 byte-offset panic in ParseCTEs (7f86f1de)

### Documentation
- update 14 core Korean docs to v0.99.2 and add English translations (39cadb0b)
- index 11 bilingual docs in doc/README.md and doc/README.ko.md (a7df029b)
- add bilingual 2026 year-in-review chronicle (Sep 15 to Dec 31) (8d022795)
- link bilingual 2026 year-in-review in notes README (d9a34353)
- register OBS-COMPAT-TRACE-1 pre-1.0 opt-in dialect/fallback trace task (1ad0a239)
- document OBS-COMPAT-TRACE-1 in operations, compatibility guide, and changelog (353fef3b)
- add chronological ADR-033 to ADR-052 and add pre-tag ADR sync checklist (01088a21)
- mark OBS-COMPAT-TRACE-1 DONE via sprint CLI (93e7d144)

### Changed
- update lionsql to v0.99.2 (575e70e3)
- add nested savepoint DDL rollback regression test (12f0a89f)
- add batch 3 fuzz regression tests for multi-row PK, FK chains, logical DBs, and TRUNCATE (f61fb664)
- add batch 8 logical DB proc/savepoint/reopen and multi-row PG trigger tests (08a30c83)
- add batch 10 float 1e20 round-trip and WT AlterTable/PK-update deadlock tests (85acbe43)
- add batch 11 regression suite and 4 native Go fuzz targets (157ad783)
- add native Go fuzz targets for proc, json/decimal, like/clauses, and eval (6f8b54bf)
- add native Go fuzz targets for TDS, PGWire numeric/copy, index codec, and planner (48532f8e)
- add native Go fuzz targets for RLS EvaluateRule and ReplayWAL (f2111639)
- add native Go fuzz targets for auth, cdc arrow coerce, and TDS rpc_output (5f754d9b)
- add scripts/run_native_fuzz.sh for all 20 native Go fuzz targets (b6b3a632)
- add regression tests for remaining v0.99.3 adversarial findings (6072f39b)

### Added
- add opt-in compatibility/translation fallback tracing (`OBS-COMPAT-TRACE-1`) with atomic counters (`antlr_fallback`, `plpgsql_stub`, `pg_trigger_rewrite`, `dml_slow_fallback`) and bounded `-dev` `[COMPAT-TRACE]` logs (`pkg/sqlutil/compat_trace.go`, `Coordinator.SetDevMode`) (8394e9d1)

### Fixed
- return SQL Server `Msg 8152` (truncation) instead of `Msg 245` for >8,000-byte implicit string-to-int coercion in `CheckTsqlNumericCoercion` to match SQL Server 2022 parity (80cdd963)
- eliminate UTF-8 byte-offset slice-bounds panic in `planner.ParseCTEs` / `findTopLevelCTEAs` by removing `strings.ToUpper` allocation and validating `asIdx` before slicing (7f86f1de)

## [0.99.2] - 2026-12-30

### Security
- replace legacy `salt:sha256` password hashing with Go stdlib `crypto/pbkdf2` (`PBKDF2-HMAC-SHA-256`, 4,096 iterations, `$pbkdf2-sha256$i=4096$<salt>$<key>`) with transparent auto-upgrade on login for both SQL users and built-in admin accounts (`sa`/`postgres`/`admin`) (1bf66ab5, c879eb5b)
- verify login passwords outside `AuthService.mu.RLock()` to prevent lock contention during authentication (c879eb5b)

### Fixed
- resolve 9 critical adversarial review findings and Wave 2-4 high/medium defects across storage, transactions, SQL pipeline, engine, auth, webhook masking, TLS, API, and backup (83d2ef69, 6be70c35, 720638f4, 0d0223ee, b87e21ed, c7f2a541)
- guard `Database`/`SkipRowMaps` under `stateMu`, validate point-lookup qualifiers, and strip table/alias qualifiers in point-lookup projections for TypeORM (21eac484, e00f68ce)
- return PostgreSQL version string for `pg_catalog.version()` and infer `_text` OID for Prisma catalog `ANY($1)` parameters (d570675e, e958d9b8)
- resolve logical database table names in `CREATE TRIGGER` and forward transient tables (`inserted`/`deleted`) from `execRelQuery` to `QueryExecutor` in triggers (ae9321cf, e74a5b4d)
- fix pure `RENAME COLUMN` silently wiping values to `NULL` on WiredTiger by skipping re-encoding on name-only changes and copying `oldName -> newName` by ordinal when equal-length re-encoding runs (3417cb57)
- fix composite index fallback seeking non-leading column (`Columns[1]`) instead of `Columns[0]` (3417cb57)
- preserve `TypeInt` precision (`BIGINT`/`SMALLINT`/`TINYINT`) in `CastExpr.String()` to prevent silent int32 overflow to `NULL` (3417cb57)
- preserve quoted reserved keyword column names (e.g., `"group"`) in `DeriveProjectionOutputAlias` (3417cb57)
- register `pg_get_serial_sequence` as a `pkg/proc` system builtin for Metabase v64 migrations (26b48076)
- display dynamic LionSQL version label (`#studio-version`) from `/api/health` in Web Studio header (4f9b5db8, dcec97c4)

### Tests
- add parallel 17-app Gate 7 integration verifier (`scripts/verify_apps_gate7.py`) covering Grafana, Metabase, Redmine, Gitea, Plane, Directus, GoCD, Woodpecker, Vaultwarden, Casdoor, n8n, Outline, Wiki.js, Umami, Vikunja, Docmost, and DuckDB (17/17 PASS in 153.4s) (4460afee)
- add regression tests for Grafana/Redmine fixes, `pg_get_serial_sequence`, PBKDF2 legacy hash upgrade, trigger transient tables, replication reconnect LSN catch-up, and coverage across `proc`, `execution`, `runtime`, `storage`, and `planner` (edadd4d7, 63489110, 771df92a, 84543840, 6b1db67d)

### Docs
- document deferred `v1.1+` security, catalog isolation, and edge-case items in `README.md`, `README.ko.md`, and `doc/TSQL_COMPATIBILITY_MATRIX.ko.md` (ad30d964)
- register `AUTH-PGWIRE-SCRAM-SHA256-1` and `PERF-TPCC-RETRY-BACKOFF-1` in `.sprint.db` and `TASKS.md` (f59f04de)

## [0.99.1] - 2026-12-27

### Fixed
- enforce 3-tier composite key mapping (`db.schema.table` -> `__db_<db>_<schema>_<table>`) across DDL, DML, views (`rewriteViewsAsCTEForSession`, `execCreateView`, `execDropView`), and system catalog views (`sys.views`, `sys.objects`, `sp_tables`), while rejecting omitted-segment identifiers (`..t`, `master..t`) via `sqlutil` (52a7499a)
- prevent WiredTiger foreign key write skew with sharded parent shared reference locks (`wtLockShard.activeReaders`, `acquiredRefLocks`, `spRefLocks`), lock-free `tablesMapSnap.Load()` parent-update checks, and zero-reentry `cursorCurrentPK` (1bfecab1)
- preserve pre-alter row byte snapshots in `activeWTTx.undoLog` during `AlterTableInTx` re-encoding and restore schema metadata without re-encoding on `ROLLBACK` / `ROLLBACK TO` via `RestoreTableSchema` / `RestoreTableSchemaInTx` (e61cd139)

### Tests
- add `-race` regression tests for `AuthService` value-copy safety, concurrent WiredTiger FK write skew stress (0 orphan rows), nested `ALTER TABLE DROP COLUMN` savepoint rollback, and WiredTiger 3-tier persistence/reopen and cross-DB rollback isolation (a6bd02da)

### Docs
- mark `CODEBASE_REVIEW_V099_HARDENING_PLAN.ko.md` completed after finishing all `HARDEN-REVIEW-POST10-1` items (1634f75c)
- document v1.0 Spec-Out boundaries, Post-1.0 roadmap items, and intentional SQL Server builtin function parity differences (`146/158`, `92.41%`, 0 calculation bugs) in `README.md`, `README.ko.md`, and `doc/TSQL_COMPATIBILITY_MATRIX.ko.md` (e6afd206)

## [0.99.0] - 2026-12-27

### Fixed
- validate DELETE JOIN AST and eliminate silent ParseSQL nilerr bypass in ValidateDMLStatementAST (37cf3926)
- eliminate all remaining nilerr issues and enforce repo-wide nilerr gate in CI (dea9f175)
- support Babelfish UDT/hint/0x DML dialects in validateDialectDMLFallback while blocking malformed tuples (1bdffc78)
- resolve all production errcheck issues and enforce repo-wide CI gate (50f427e7)
- resolve staticcheck S1005 on error channel receives (deab7381)
- check f.Close in linux memory governor (c674b073)
- complete Batch C hardening for type_validator and planner (2854b037)
- enable WiredTiger Cgo build on debian bookworm runtime (4aed7f38)
- add safe Batch 3-4 SQL resource spike guards and multi-pass sort merge (2c119193)
- match T-SQL UNIQUEIDENTIFIER truncation and re-harvest 1393 suite (061dd899)
- propagate SET/WHERE ParseExpr errors in validateUpdateFromAST (4ac33c94)
- harden memengine and wiredtiger tx, WAL, and schema limits (HARDEN-REVIEW-V099-1 Batch 1) (ef82208d)
- harden session lock hierarchy, DDL rollbacks, PlanCache, and PG aborted-tx state (HARDEN-REVIEW-V099-1 Batch 2) (ba6708a5)
- harden numeric overflow, parser precedence, ANTLR UTF-8, and nested JOIN scope (Batch 3) (614f8522)
- implement JSON_OBJECTAGG, sort/decorrelate guards, WindowIterator PG/RANGE, and VDBE catch/exec/lookup hardening (Batch 4) (aec5a9fc)
- harden virtual catalog OID/types, auth isolation, TDS bounds/decode, and PGWire OID/SQLSTATE (Batch 5) (7626c12b)
- block GOTO into TRY/CATCH, enforce 1M VM step guard, and sync HARDEN-REVIEW-V099-1 (cb1e7bdb)
- map Msg 245 conversion errors to TDS error number 245 (e2f6d7c4)
- deduplicate T-SQL COALESCE numeric coercion with Msg 8152/245 parity (b862cdb9)
- raise maxVMInstructions to 10M so 30ms remote cancel tests fire before step limit (23d25cc9)
- serialize WTTx write C-cursor ops under sess.mu via acquireCursorLocked (893675bb)
- preserve lock hierarchy between Engine.mu and WTSession.mu in WTTx writes (569056fe)
- cap auto eviction threads_max at 20 and expand tx/engine test coverage (08d526a8)
- unify CheckTsqlNumericCoercion on SQL Server Msg 245 with 256-byte preview (a794e991)
- filter template DBs from sys.tables and infer TypeBitN for bool metadata (2b85cbec)
- return bool for sys.columns.is_nullable instead of YES/NO string (2031af91)
- isolate derived table scope and add nested join / differential tests (e602c565)
- require CGO_ENABLED=1 and wiredtiger tag for linux/windows builds (31e5987d)
- propagate vars and rowcount in VDBE raw DML and finalize v0.99.0 Gate 0 audit (76a3debf)
- align SMO Server Properties columns and expose sys.all_columns graph/generated flags (5288102d)
- prevent memengine double-rollback reuse and extend RowLockQueue burst retries (22000d67)
- remediate 14 audit findings across engine, API, RLS, and storage (3643ec8b)
- scope object DDL guard, fix staticcheck, upgrade Gates 1-6 (5a232991)
- match SQL Server CHARINDEX, STUFF, SPACE, and TRANSLATE edge cases (d29c2dd7)

### Performance
- defer EstimateTupleSize in Top-N and add singleFloatKey fast-path (3ca3aa17)
- add direct VDBE parameter slot binding for PGWire and TDS (d70f4f6b)
- enable SkipRowMaps and use res.Values in TDS response path (a73dc0ab)

### Documentation
- add detailed batch and TDD plan for HARDEN-REVIEW-V099-1 (73f2ed03)
- recommend PGWire for new integrations and update WiredTiger wire TPC-C (02215138)
- recommend PGWire for new integrations in client integration guides (4785c215)
- update BENCHMARK.md and BENCHMARK.ko.md with v0.98.0+ verified results (bf1a6911)
- archive v0.96.0 benchmark baseline into doc/history (386b9296)
- fix relative links in archived v0.96.0 benchmark docs (7e553b6c)
- add v1.10.0 plan for raw 8-byte binary index keys (6bb4b02c)
- schedule SELECT_VALUES_ROWS_DEDUPE for v1.10.0 and detail Wire ValuesOnly path (cf37d796)
- split SELECT_VALUES_ROWS_DEDUPE into 3 safe stages with fail-safe Volcano fallback (19cff9c1)
- add v1.10.0 plan for WiredTiger binary integer PK key_format=u (208da4bf)
- specify external analytics worker os/exec spawn without embedding DuckDB in lionsql (3195ee43)
- recommend VS Code SQL Server (mssql) extension ahead of SSMS across guides (e985a189)
- align README, doc guides, and notes with superset intro, VS Code mssql, and TASKS.md (9562c7b5)
- add 72h verification report and sync roadmap, tasks, and changelog (ad195f8e)
- refresh Gates 1-6 and SLT reports to v0.99.0 measurements (3894ebbb)
- add security audit fixes and latest Gates 1-6 to v0.99.0 notes (daec0b2b)
- restore plan from archive and add x/text/collate & go generate guidance (fb06ae6b)
- update collation plan links after restoring from archive (b07ba8ff)
- schedule WT FK Write Skew fix for v1.0.0-rc0 after v0.99.0 (e4e8baa3)
- add SQL Server builtin function parity fixes to v0.99.0 notes (4705e6ec)

### Changed
- ci(release): build, verify, and upload Debian (.deb) package in release workflow (353a2b86)
- enable errcheck and expand arch guard swallowed-error coverage (529af3e8)
- expand unit and regression coverage across storage, catalog, sqlutil, planner, execution, proc, backup, and engine (b1a84753)
- reach 70.0% on pkg/engine and 72.6% on pkg/backup (a5235d49)
- raise pkg/planner to 66.3% and pkg/storage to 58.3% (875433c0)
- re-harvest 1569 and 1592 collation suites from SQL Server (3a41eec0)
- add hot-path tests for proc/runtime, execution, and storage (1cdc282e)
- expand fkengine and execution iterator hot-path coverage (d094d8a1)
- expand virtual catalog, proc eval, and execution window coverage (4926822f)
- sync VERSION and config.Version to 0.98.0 (f3245726)
- add table-driven SQL, VDBE, execution, storage, planner, and TDS sweeps (bb331256)
- mark PERF-MEMENGINE-ADAPTIVE-RADIX-TREE-1 as SPEC_OUT (8c6d5b0b)
- assign milestones to 7 post-1.0 cleanup and runtime tasks (8eed1fb3)
- add SSMS/DBeaver/Beekeeper/DbGate wire metadata E2E and Gate 5 SSB OLAP check (9f7289fe)
- add promo video, GIF, and HTML scene assets (c21072f4)
- add --skip-build, skip build on --dry-run, and sync help (e0a3c799)
- automate Homebrew update and add v0.99.0 notes/audit (8e760d6e)
- silence staticcheck ST1005 on canonical SQL Server Msg errors (498d67f8)
- document intentional Msg 3623 behavior for SQRT/ASIN/ACOS (6f44a850)

### Verified
- consolidated report: [`doc/LONG_HORIZON_VERIFICATION_REPORT.md`](doc/LONG_HORIZON_VERIFICATION_REPORT.md) ([Korean](doc/LONG_HORIZON_VERIFICATION_REPORT.ko.md))
- complete 12-hour Differential / Metamorphic & Wire Protocol parity fuzzing (`FUZZ-LONG-HORIZON-PARITY-1`, `cmd/spec_fuzz -duration=12h -oracle=all -protocol=true -max-discrepancies=10 -report-interval=5m -v=false`, 2026-12-26):
  - `468,831` tables fuzzed, `11,376,837` queries evaluated (`263.4 QPS`), `elapsed=12h0m0.378s` (`seed=1798170705086923000`), **`0` discrepancies detected** (`0` TDD test files generated)
- complete 12-hour `-race` mixed DML+DDL+Index+Savepoint+Compact chaos & invariant audit (`CHAOS-INVARIANT-AUDIT-1`, `cmd/chaosaudit -engine=both -duration=12h -workers=4 -audit-interval=30s`, 2026-12-25):
  - **In-Memory (`mem`)**: `47,499,244` ops, `720` audit passes, `elapsed=6h0m0.097s` (`seed=1798127459990883000`), `0` data races, `0` invariant violations
  - **WiredTiger (`wiredtiger`)**: `11,047,299` ops, `720` audit passes, `elapsed=6h0m0.837s` (`seed=1798127459991883003`), `0` data races, `0` invariant violations

### Fixed
- **In-Memory `txPool` Double-Rollback Reuse Safety (`[RULE:DoubleCloseSafety]`)**: pool internal containers (`*txScratch`) instead of recycling `*memengine.Transaction` pointers (`pkg/storage/memengine/tx.go`), and guard `sessionTxWrapper.Rollback()` with `rolledBack atomic.Bool` (`pkg/engine/session.go`) so stale `defer tx.Rollback()` calls can never close a recycled live transaction (regression test: `pkg/engine/session_tx_wrapper_test.go`)
- **RowLockQueue Cold-Start Retry Budget**: extend bounded `RowLockQueue` retry ceiling from `+12`/`+16` to `+48` when `heldLock` is acquired so 24-worker cold-start bursts drain cleanly without spurious `SQLSTATE 40001` (`pkg/proc/runtime/vm.go`, `pkg/engine/sqlexec_explain.go`, `pkg/engine/prepared_dml.go`)
- **SSMS / VS Code `mssql` SMO Scripting & `Int16` Overflow**: conditionally omit unrequested `Collation` column in `handleSsmsServerPropertiesBatch` (`pkg/wire/tds/server.go`) so positional readers do not shift `ComparisonStyle` onto `SqlCharSet` (`Int16`), and expose `generated_always_type` and `graph_type` in `sys.columns` / `sys.all_columns` (`pkg/catalog/virtual/mssql.go`)
- **Gate 0 Pre-Release P1 Fix (VDBE DML Vars & `@@ROWCOUNT`)**: pass `f.getStorageVarsMap()` plus `WithDMLRowsAffectedOut` in `execRawDMLViaQueryExecutor` so `UPDATE ... FROM` / `DELETE ... FROM` inside VDBE procedures bind variables and update `@@ROWCOUNT` (`pkg/proc/runtime/vm.go`, `pkg/engine/coordinator_impl.go`)
- **Binder & Semantic Validator Scope Isolation**: enforce `ScopeLocalOnly` on standard `FROM`/`JOIN` derived tables while preserving `ScopeAllowOuter` for `CROSS APPLY`/`OUTER APPLY` (`LATERAL`), and ensure catalog-backed schema-less subqueries (`SELECT t.id` without `FROM`) still validate column references (`pkg/planner/binder.go`, `pkg/planner/validator.go`)

### Added
- **Binder/Validator Regression & Differential Tests**: add Nested JOIN `TableID`/`SlotOffsets` contract and Derived Table vs `APPLY` scope tests (`pkg/planner/binder_scope_regression_test.go`), plus `ValidateSelectScope` vs `Binder.BindSelect` differential tests (`pkg/engine/validator_binder_diff_test.go`)

## [0.98.0] - 2026-12-21

### Verified
- complete 24-hour continuous stability soak tests across both storage engines (2026-12-18):
  - **In-Memory (`memengine`)**: `TestCompact_VarLenUpdateFragmentationAndSoak` passed (`86400.11s`, 0 errors)
  - **WiredTiger (`cmd/soaktest`)**: `24h` run (`8` workers, `200.0 ops/s`, `17,276,547` ops, `0` errors, `9,429,987` acknowledged commits, `73,119` retryable `SQLSTATE 40001` conflicts, `SUM(balance)=1000000`) passed with zero resource leaks (`rss_kb` ratio `1.00` at `266,656 KB`, `goroutines` ratio `1.00` at `28`, `open_fds` ratio `1.00` at `32`, `p99_latency_us` ratio `1.00` at `4,232 us`, `p50=1.10ms`)

### Fixed
- resolve full-system completeness audit P0/P1 defects via Red-Green TDD across Tx, Validation, Storage, Execution, Planner, VDBE, Wire, Auth, Catalog, Backup, API, Replication, CDC, Mailer, and CLI:
  - **Tx, Validation & Storage**: release `cs.Mu` before `RollbackTo` on `#temp` DDL, snapshot/restore `ShadowCatalog` across savepoints (`pkg/tx`), enforce `proc.ValidateRecordChecks` in `MERGE` (`pkg/engine/sqlexec_merge.go`), fix `execDelete` `BEFORE DELETE` trigger lookup, preserve `localUnique` on `memengine` cascade rollback, guard `EvalCast` float-to-int overflow/`NaN` and `ConvertValue` invalid numeric strings, trigger WiredTiger `AlterTable` re-encoding on column type/name diffs, and replace `strings.Split(..., ".")` with `sqlutil.SplitTopLevel` (`pkg/ast`, `pkg/proc/parser/antlr`)
  - **Execution, Planner, VDBE & Builtins**: materialize `LazyTuple` before `SortIterator` spill, chain `AggregateIterator` slot hash collisions, reset `HashJoinIterator` ZoneMap and free `ownedArena` on probe error, reset `WindowIterator.evalErr`, exclude `ANTI_NULL_AWARE` from `IndexNestedLoopJoin`, prevent `interpolateRange` `int64` overflow, intersect `PrunePartitions` filters and distinguish 0-match (`[]string{}`), normalize `SetOpIterator` numeric keys, propagate `GatherIterator` `cursor.Row()` errors and return `scanJob` on cancel, bound VDBE conditional jump targets and `ensureReg`, support `microsecond`/`nanosecond` in `evalDateAdd`, guard `evalDateBucket`/`ABS(MinInt64)`/`COT`/`ASIN`/`ACOS`/`DATEDIFF` 292y saturation, and use `toIntNum` in `LEFT`/`RIGHT`/`SUBSTRING`
  - **SessionPool, PGWire & TDS**: prevent `SessionPool` double-release semaphore deadlock and `Close()` `idleCh` race, clear stale PGWire `ColumnOIDs` on schema recompile, fix tx-control portal re-execution and `SHOW`/multi-resultset session IDs, reject truncated PGWire binary params (`decodeBinaryParamValueChecked`), encode PG binary `DATE`/`TIMESTAMP`, fail closed on truncated TDS `Login7`/`parseRPCRequest`/`readRPCValue`/`bcp` `TypeDateTime`, update `skipColMetaDataToken` date/GUID types, and cap non-PLP `TypeBigVarBin` at `0xFFFE`
  - **Auth, Catalog, Backup, API, Replication, CDC & Mailer**: prevent overwriting corrupt `auth.json`, rollback `RevokeTable`/`RenameTable`/`RegisterProcedure`/`RegisterFunction`/`RegisterTrigger` on persistence errors, deep-copy catalog slices, enforce `IsDisabled` on built-in admin logins and single-lock `ValidateToken`, clear stale catalog objects on `DropExisting` restore and reject `..` archive paths, support `?token=`/`?api_key=` in `extractAuthContext`, protect `/api/pool/stats` and `/metrics*` with superuser auth, validate `CronScheduler.UpdateJob` and lock-safe `handleCreateCron`, guard `WebhookDispatcher.Close`, enforce `authValidator` when `clusterToken == ""`, send `/api/replication/ack` from `ReplicationClient`, align CDC all-tables checkpoint keys and reject invalid `from_lsn`, fail fast on empty `SMTPHost`, and guard `eng.Close()` with `sync.Once` on shutdown
- resolve 6-phase codebase-wide P0/P1 audit defects (`notes/CODEBASE_CRITICAL_BUGFIX_TDD_PLAN.ko.md`):
  - **Deadlocks, CGo & Tx**: fix `memengine.Transaction.ScanPartitions` self-deadlock (`scanLocked`), `cs.Mu` self-deadlock on `#temp` DDL rollback, WiredTiger CGo dangling Go pointers on raw index cursors (`go_wt_cursor_insert_raw_kv`/`search_raw`/`search_near_raw` + `runtime.KeepAlive`), `WTTx.RollbackTo` `sync.Pool` UAF and `pendingPartitions` rollback pollution, and `tx.Manager.SetReadOnly` storage tx propagation
  - **`memengine` WAL/AOF/Commit**: enforce `e.mu.RLock` DDL barrier in `RewriteAOF`/`SaveSnapshot` and skip `td.dropped` tables; remap rows to current schema and validate flat encoding / `MaxPartitionsPerTable` / unique index serialization (`td.uniqueMu`) before WAL fsync; use current `td.Schema.Name` in WALOp across concurrent `RenameTable`; restore `td.dropped = false` on `DropTable` WAL error; isolate `tx.localUnique` across savepoints/failures/updates and preserve `changeUpdate` on `InsertRow` after delete
  - **Security, RBAC, TLS & DoS**: enforce `DENY` precedence over `db_datareader`/`db_datawriter` and `GRANT` (`pkg/auth/rbac.go`), fix `Authenticate` `PasswordHash` data race and fail-closed API key role validation; bound TDS BCP PLP `chunkLen` against 4GB OOM, enforce `requireSSL` in `handleLogin7`, reject in-loop `PacketPrelogin`, use 64-bit `connSeq` for TDS `SessionID`; enforce RBAC on PGWire `COPY` and TDS `BulkLoad` and use `crypto/rand` for PGWire `CancelRequest` secret; restrict `/api/sql`, `/api/seed`, `/api/procs/{name}/exec` to unrestricted admin keys, isolate REST session IDs (`api-`), block non-superuser RLS `X-User-Role` header spoofing, enforce RLS on table export/import, and reject `..` path traversal in backup/restore/logfile endpoints
  - **Data Corruption & VDBE Races**: fix parallel `LEFT JOIN` `probeJoinMatches` dropping filter-rejected rows, preserve literal `"null"` text bind parameters in PGWire, decode `DATETIME2` time-of-day and demote mixed `VARCHAR` columns in TDS `inferColumnInfosWithQuery`, bind `NULL` vars as SQL `NULL` in VDBE `bindWhereVariables`, copy `VMFrame.logs` on return, avoid mutating shared `DMLData.WhereExpr`, preserve `IntoVar` in `OpRelQuery`, and resolve table names in `OpInsert`/`OpIndexScan`
  - **SQL Resource Spike, Validator & T-SQL Overflow Hardening**: bound `FORMAT`/`TO_CHAR`/`CAST` fixed-width padding, string/FTS/array expansions (`REPLACE`, `CONCAT`, `CONCAT_WS`, `QUOTENAME`, `STRING_ESCAPE`, `ENCODE`, `HEX`, `STUFF`, `ArrayToString`, `TSHeadline`, `SPLIT_PART`), `JSON_MODIFY` depth (`128`)/size, and `FOR JSON` output (`16MB`); prevent signed `int64` overflow panics in `generate_series` and `TOP ... PERCENT`; propagate `callDepth` across dynamic SQL, delete entries on `sp_unprepare`, cap `sp_prepare` (`8192`) and `subqueryHashSetRegistry` (`1024`), clamp `ParseMemSize` (`1GB`), honor `SET LOCAL work_mem`; fix `ValidateInsertValueExpr` quote bypass, cyclic alias recursion in `HAVING`/`GROUP BY`, `MERGE INTO dbo.target` lookup, and propagate `ColumnRawType` across `GatherIterator`/`SortIterator`/`ProjectionIterator`/`HashJoinIterator` for T-SQL `INT32` `SUM` overflow (`Msg 8115`)
  - **Transactional DDL**: honor SP `COMMIT` in `ExecuteProgram` instead of rolling back committed DDL, preserve column ordinals and values on `ALTER TABLE DROP COLUMN` rollback, pass resolved physical table name to `CREATE INDEX` rollback, and restore exact `phys` name on `#temp` drop rollback
  - **PITR, Replication & Logging**: apply `OpAlterTable` in WiredTiger PITR/replication, fail-closed on corrupt archived WAL segments in `ListSegments`, reduce primary heartbeat interval to 1s (< 3s timeout), stop previous `ReplicationClient` before starting replacement, guard `clusterToken` with mutex, close stream on marshal error, enable `RotatingLogWriter` in daemon mode (`-is-child-worker`), and run gzip compression asynchronously outside `w.mu`
  - **Pass-2 Fast-Path, Streaming & Codec Hardening**: enforce RBAC `PrivSelect` in `executePointLookupResolved` (`pkg/engine/sqlexec_pointlookup.go`), block `ExecutePreparedDMLPlan` on read-only replicas/txs (`pkg/engine/prepared_dml.go`), check `ShadowCatalog.IsTableDropped` in `tryPKLookupBypass` (`pkg/engine/pk_bypass.go`), block table-restricted API keys from global `/api/realtime` and `/api/cdc/stream` (`pkg/api/server.go`), prevent `gzipMiddleware` from writing body trailers on `204`/`304` responses (`pkg/api/middleware.go`), cap `RestoreBackup` tar extraction against decompression bombs (`pkg/backup/restore.go`), and guard `td.Partitions` swap under `td.partMu.Lock()` in `applySchemaMigrationLocked` (`pkg/storage/memengine/ddl_alter.go`)
  - **Pass-3 Mailer, Pool & Parser Hardening**: reject CR/LF header injection in `Mailer.Send` (`pkg/api/mailer.go`), cap `PutTupleBuffer` pool retention at 64 KiB to prevent 16 MiB LOB buffer pinning (`pkg/storage/tuple.go`), and guard `parseBracketArrayLiteral` against short token slice panics (`pkg/proc/parser_expr.go`)
  - **Pass-4 Builtin DoS, WAL Deser, Backup & Replication Hardening**: cap total output bytes in `REPLICATE`/`REPEAT`, `LPAD`/`RPAD`, and `DECOMPRESS` at `storage.MaxRowSize` (`pkg/proc/builtins_string.go`), validate `opCount` against remaining buffer length before allocating in `UnmarshalWALRecordBinary` (`pkg/storage/memengine/wal.go`), enforce cumulative tar extraction limit, 1 MiB manifest cap, and table-name path containment in `pkg/backup`, and bound replication error response reads (`pkg/replication/client.go`)
  - **Pass-5 Filter Depth, SPA Symlink, RLS & JSON Cache Hardening**: enforce `maxFilterDepth = 128` in REST `ParseFilter` (`pkg/api/records_filter.go`), block symlink escapes in `SandboxSPAHandler` (`pkg/api/spa.go`), validate `clientFilter` syntax in `RLSManager.ApplyListRule` against parenthesis breakout (`pkg/api/rls.go`), and cap `globalDOMCache` entry size at 64 KiB with slice compaction/zeroing (`pkg/storage/json.go`)
  - **Security, RLS, Wire Framing & Catalog Parity**: reject empty `Authorization: Bearer ` headers on cluster replication endpoints (`pkg/replication/handlers.go`), bound `decodeBinaryArray` allocation against remaining packet length (`pkg/wire/server.go`), enforce fail-closed RBAC on PGWire `COPY` and TDS `INSERT BULK` (exempting only `#`-prefixed temp tables), close desynchronized `COPY` connections on invalid framing (`pkg/wire/copy.go`), consume the 4-byte PLP terminator on empty `VARCHAR(MAX)` bulk loads (`pkg/wire/tds/bcp.go`), resolve `CREATE USER ... FOR LOGIN ...` principals across PGWire/TDS (`pkg/auth/rbac.go`), normalize schema/bracketed table names in `RLSManager` and `APIKey.CheckTableAccess`, enforce RLS on `/api/cdc/stream` and `/export` `ListRule`, prevent `CanUpdate` case-collision bypasses and backslash/quote filter escapes, check parent directory symlinks in `validateAdminFilePath`, restore `slt_proc` virtual catalog parity while keeping `pg_class` `dbo` deduplication (`pkg/catalog/virtual/pg.go`), and fix `ReplicationClient.sendAck` JSON field names (`node_id`/`acked_lsn`)
  - **Storage, Execution, VDBE & UI/SDK Hardening**: restore `IVal`/`TVal` via `TimeValueFromString` when decoding `TypeTime` tuples/Msgpack (`pkg/storage/tuple.go`, `value_codec.go`), normalize `TxReadCache` table keys and overwrite stale `Row`/`Record` pairs in `WTTx`, cancel feeder context on `GatherIterator` worker abort to prevent deadlocks (`pkg/execution/gather.go`), release `HashJoinIterator` `ownedArena` on build `Open` failure and fix `buildSide == "LEFT"` Bloom pushdown (`pkg/execution/join.go`), preserve `Decimal`/`DateTime`/`Binary` types in `SortIterator` spill (`pkg/execution/sort.go`), block `ANTI_NULL_AWARE` `MergeJoin` and premature `RIGHT`/`FULL` filter pushdown (`pkg/planner/planner.go`), stop descending WiredTiger index scans at `\x00NULL` upper bounds, guard VDBE `SAVEPOINT`/`EXEC(@sql)`/`sp_prepare DEFAULT` and `CHARINDEX` UTF-8 expansion panics, harden `cmd/speckit_oracle` (12-sig-fig float normalization, `sqlNullSentinel`, error-class parity, intermediate DDL recording), and fix Web Studio Perf Wizard (`authFetch`), FK modal jump (`loadCurrentTable`), `ForeignKeyDTO` column badges, authenticated backup/SSE, and `lionsql.js` `exec()`/`record_change` (`pkg/ui/dashboard.html`, `pkg/api/sdk/lionsql.js`)
  - **Pass-6 SMTP TLS, VDBE & Math Overflow Hardening**: fail closed when `STARTTLS` is absent under `UseTLS` in `pkg/dbmail/worker.go`, enforce `TLS 1.2+` and 15s dial timeouts in `pkg/dbmail/worker.go` and `pkg/api/mailer.go`, fall back on `int64` overflow in VDBE fast arithmetic (`pkg/proc/runtime/vm.go`), and guard `DIV(math.MinInt64, -1)` against negative wraparound (`pkg/proc/builtins_math.go`)

### Added
- implement 4 low-effort single-node scale-up items (`notes/POST_1_0_SQLSERVER_SCALEUP_PLAN.ko.md`): automatic WiredTiger `WTCacheSize` (~35% RAM) and `eviction` thread scaling (`ResolveAutoWTCacheSize`, `ResolveAutoEvictionThreads`), `SessionPool` 60% parallel OLAP worker cap (`SetMaxParallelOLAPWorkers`, `AcquireParallelOLAPWorkers`), non-WAL `AutoAnalyzer` mutation hook (`RecordNonWALMutation`), and online `WT_SESSION.compact` integration (`storage.TableCompactor`, `CompactTable`, `VACUUM`, `TTL` sweep compaction)
- add PostgreSQL array overlap operator (`&&`) and general `ANY()` / `ALL()` array comparison support (`FEAT-PG-ARRAY-OPERATORS-AND-UNNEST-1` practical subset; postfix `arr[1]` indexing excluded): introduce `TokenOverlap` (`pkg/ast`, `pkg/proc`), `EvalArrayOverlapOp` and `isArrayValue` with non-array boolean `&&` fallback, JSON `[...]` array extraction in `extractArrayElements`, and typed `coerceQuantifiedPair` comparison in `evalRowQuantifiedComparison` (`pkg/proc/eval.go`, `pkg/execution/eval.go`), verified by `TestPGArrayOverlapAndQuantified_TDD`
- add Directus 12.6.0 MSSQL TDS (`DB_CLIENT=mssql`, `:1433`) full CRUD E2E compatibility: `sys.columns`/`sys.types` alias disambiguation, `pk.column_id`, `is_nullable`/`is_identity`/`is_computed`, and preserved SQL projection casing in `pkg/catalog/virtual`; `OBJECT_ID('tempdb..##...')` and `SELECT ... INTO ##...` ordering in `pkg/proc` and `pkg/engine`; uniform `TypeGuid` TDS encoding for all `TypeUUID` columns (`pkg/wire/tds/server.go`); canonical lowercase UUID normalization/comparison in `pkg/planner/bounds.go`, `pkg/execution/iterator.go`, `pkg/engine/sqlexec_pointlookup.go`, and `pkg/proc/runtime` (`normalizePKVal`, `storageEqCS`); and generation-isolated in-transaction `#temp` table drop/recreate (`pkg/engine/sqlexec_ddl.go`, `pkg/engine/session.go`)
- add Directus 12.6.0 full E2E compatibility (`INTEG-DIRECTUS-1`) and official guides (`guide/DIRECTUS_INTEGRATION_GUIDE.md`, `guide/DIRECTUS_INTEGRATION_GUIDE.ko.md`): `information_schema.columns` LEFT JOIN `information_schema.tables` (`column_default`, `is_identity`), `pg_constraint` column introspection with `has_auto_increment`, `PG_Indexes` lateral join guard (`!info.HasIdent("ATTTYPID")`), bidirectional `::regnamespace` and `::regtype` casts across row and VDBE evaluators (`EvalRegNamespaceCast`, `EvalRegTypeCast`), `pg_get_expr`, `pg_database_size`/`pg_table_size`/`pg_relation_size`/`pg_total_relation_size`, quoted reserved-keyword derived table aliases (`AS "inner"`), and `directus_*` regression tests in `pkg/engine/orm_compat_matrix_test.go`; close `INTEG-GHOST-1` as Spec-Out (MySQL-only)
- add `pg_table_is_visible` and `pg_get_userbyid` system builtins (`pkg/proc/builtins_sys.go`) so `psql \dt` lists user tables, and support single-table `pg_attribute` `attrelid = '<table>'::regclass` filtering (`pkg/catalog/virtual`)
- add `test/e2e/pg_tooling_validation_test.go` covering GORM (`MemEngine` & `WiredTiger` AutoMigrate, HasTable, `WHERE bool`, `OnConflict`, Tx rollback/commit, Delete), `psql` (`\dt`, `\d`, CRUD, Tx), DBeaver catalog introspection, and conditional `prisma db push` E2E (`FEAT-PG-E2E-TOOLING-VALIDATION-1`)

### Performance
- use lock-free immutable `TableSchema` map snapshot (`tablesMapSnap`) in `WTTx.getTableLocked` (`pkg/storage/wiredtiger/wt_engine.go`), eliminating per-transaction `TableSchema.Clone()` allocations and lifting 10W/100C WiredTiger `tpcc-runtime` throughput by +10.0% (`925,930.75 tpmC`)
- add `storage.RawBatchCursor` + `WTCursor.NextRawBatch` (`go_wt_cursor_next_raw_batch` C-Go batch fetch) and `GatherIterator` `scanJob` reusable slab packing (`slab []byte` + `offsets []uint32`), eliminating per-row `make([]byte)` heap allocations and reducing WT lock/CGO round-trips by 256x
- extend `GatherIterator` worker-local partial aggregation to simple `GROUP BY` queries with `MaxWorkerLocalGroupByKeys = 8192` high-cardinality spill fallback, CS/CI collation parity, and VDBE-to-Volcano large-`GROUP BY` routing (`PERF-GATHER-LOCAL-PARTIAL-AGG-1`, Phase 3 Step 1-B)

### Changed
- consolidate expression evaluation from 3 paths to 2 by removing the unused legacy AST interpreter (`pkg/proc/evaluator.go`), unifying `CastExpr`/`OpCast` semantics behind a single `proc.EvalCastData` entry point (`pkg/proc/eval.go`, `pkg/proc/runtime/vm_dispatcher.go`), and adding 39-case Row-Eval vs VDBE parity and migrated procedure regression tests (`pkg/proc/runtime/eval_vdbe_parity_test.go`)
- add atomic `Context.ClearError()` (`pkg/tx/context.go`) and use it in `Manager.ClearInError` / `Manager.RollbackTo` (`pkg/tx/manager.go`) so `c.Err` and `c.State` transition under `c.mu.Lock()` without data races
- enforce fail-closed error handling on `archive_manifest.json` read/unmarshal in `WALArchiver.updateManifestLocked` (`pkg/backup/wal_archive.go`) to prevent overwriting existing segment history on corruption or read errors
- enforce explicit `binary.Read`, `io.ReadFull`, and `ReadByte` error checks on TDS RPC and BCP packet parsers (`pkg/wire/tds/server.go`, `pkg/wire/tds/bcp.go`) with truncated-frame unit tests (`TestTDS_TruncatedRPCAndBCPFrames`)
- enforce explicit `binary.Read`, `io.ReadFull`, and `readCString` error checks in PGWire `handleParse`, `handleBind`, `handleExecute`, and `decodeBinaryArray` (`pkg/wire/server.go`), emitting SQLSTATE `08P01` on truncated frames (`TestWire_TruncatedPackets_ProtocolViolation`)
- deduplicate TDS parameter substitution (`substituteParamsSinglePass`, `substituteParamOutsideQuotes`) and `cleanIdentifier` in `pkg/wire/copy.go` and `pkg/wire/tds/bcp.go` by delegating to `pkg/sqlutil` (`SubstituteParamsSinglePass`, `SubstituteParamOutsideQuotes`, `CleanIdentifier`)
- add `wire.WriteErrorFromErr` with `errors.Is` sentinel SQLSTATE priority across `pkg/wire/server.go` and `pkg/wire/copy.go` (`%w` wrapped COPY errors), and unify `proc.EvalJSONBinaryOp`, `proc.EvalPOSIXRegexOp`, and `proc.IsNullVal` between `pkg/proc` and `pkg/execution` (`STRUCTURAL_REFACTORING_NO_SPLIT_PLAN` Track 1-A/1-B)
- eliminate all 23 SQL `strings.LastIndex(..., ".")` calls and 9 SQL `strings.Split(..., ",")` calls across `pkg/engine`, `pkg/planner`, `pkg/execution`, and `pkg/wire/tds` using `proc.ParseQualifiedIdent` and `sqlutil.SplitTopLevel` (`HEUR-DOT-COMMA-SPLIT-1`), ratcheting `TestArchGuard_Invariant12_NoNewContainsAnyOrLastIndexDot` down to 8 `ContainsAny` sites (0 `LastIndex(".")`) and adding `TestArchGuard_NoNewSplitComma`

## [0.97.0] - 2026-12-14

### Added
- enforce 10,000-row threshold DROP COLUMN policy across WiredTiger and memengine (1a9b9c3a)
- implement and document 3-tier per-table durability (23f9b055)
- implement TTL_COLUMN auto-expiring tables and background sweeper (bc87bad5)
- add RETURNING/ON CONFLICT/OUTPUT/MERGE DML and parameterized query diffing (2fa186d9)
- add lightweight PostgreSQL tsvector/tsquery/ts_rank and BEFORE trigger support (83c10054)
- add n8n TypeORM & Docmost compatibility, FTS optimization, and guides (2b05c493)
- add ORM compatibility matrix TDD suite and fix catalog/interval/arrow gaps (8fbe681b)
- support ALTER TABLE SET (DURABILITY, TTL_COLUMN) and dynamic default eval (bd33b189)
- support ALTER TABLE ... PARTITION BY for non-partitioned tables across MemEngine and WiredTiger (74adeb99)
- support multi-array UNNEST, fix RETURNING expressions, and add 0-row tests (54443a8f)
- enforce MaxPartitionsPerTable = 1024 guardrail across MemEngine and WiredTiger (86f6d045)
- add PG RANGE/LIST/PARTITION OF compat and restore single-layer retry budget (db457ddf)
- implement stage 1 logical 3-tier database namespace isolation (3833cc12)
- implement stage 2 logical database metadata isolation (33d5ae68)
- guard cross-db foreign keys with Msg 1763 and add Stage 3 tests (35e8f17f)

### Fixed
- resolve 5 v0.97.0 parity and oracle bugs via TDD (5b06b7b9)
- reset PGWire hasError after SimpleQuery and fix acquireCursor lock hierarchy (4ee10bcb)
- separate generational PhysicalName and defer EBUSY physical drop (29f4ad88)
- parse storage.Value and Go time strings in toTime via storage.ParseDateTime (d657302d)
- guard activeTx across post-commit sync and skip VDBE rerun on executed PointLookup (31dd3ac6)
- preserve int64 precision in TokenPercent and TokenDiv for values > 2^53 (26c87f58)
- align T-SQL numeric comparison Msg 245 with NULLIF and qualify ORDER BY in window duality pair (28df7143)
- resolve Redmine Rails 8 ActiveRecord compatibility issues (b34d7bc1)
- align T-SQL DATETIME=0 parity in CASE/equality and qualify window QueryA ORDER BY (54b27e5b)
- resolve running_total overflow parity and Outline/Plane PostgreSQL compatibility (b6e1ca97)
- support nested JOINs, JSON path (#>/#>>), TypeJSON OIDs, and wildcard OID alignment (4329aa61)
- support dotted derived column refs and FOR NO KEY UPDATE (4f5bb7b8)
- quote keyword/dotted aliases and scalar subqueries in round-trip String() (27798ade)
- preserve multi-dot column and table aliases instead of stripping schema prefixes (90bd544e)
- bypass prepared VDBE fast-path for BEFORE triggers and add numnode() (d7732fff)
- unwrap ::uuid casts in index bounds and keep exact Decimal precision after int64 SUM overflow (f4908ff2)
- evaluate INSERT VALUES scalar subqueries/casts, aliased DISTINCT ORDER BY, and add Plane/Outline regression tests & guides (594df0e2)
- guard composite index IN multi-seek and fix Decimal/string key conversion (0967a749)
- clear stale session tx on batch/panic rollback and reset orphan TranCount (5240cc74)
- deduplicate multi-seek index rows by PK and cap Gate 1 parallelism (0b7d41bb)
- preserve remaining equality predicates when IN-list index scan is chosen (aec6916d)
- infer BOOL/TEXT/JSONB OIDs from top-level operators before ::cast suffix (fdd6b124)
- enforce partial index predicates in WiredTiger and verify 5 services (30d93c4c)
- harden BETWEEN bounds, PK range overflow, INLJ filter errors, and NOT OID (dc0cd2a5)
- reset MEMORY_ONLY tables on restart and log periodic sync errors (a9cb6d83)
- use sqlutil for ORDER BY aliases and comma-safe scalar/TVF args (f48e5ebd)
- propagate VM commit errors, reject tar symlinks, and validate stream LSN (a02cabb6)
- do not bypass ORDER BY or Merge Join sort for __pk__ and IN multi-seek scans (8192d423)
- drop only exact indexed equality predicate from composite index residual filter (ee563d67)
- remove JSON panics, bound recursion, fsync catalog writes, and retry bg save (bc2d2a8d)
- sanitize reset Host header against SQLi, bound webhook drain, and fsync metadata saves (0b00f899)
- handle TypeDate in appendStorageValueText, prune unused cli.Config fields, and reject mixed sql -f/query args (2f8c3635)
- close coordinators on worker exit and WT reopen and add nightly 48387541130 regressions (201b6e1c)
- register coord2.Close after engine Close for LIFO teardown order (7158bc97)
- prevent double-rollback ABA via per-engine txPool and ExecuteProgram tx replacement sync (a2ff2779)
- extend held-lock conflict retry budget and backoff cap for cold burst contention (6ce5d83e)
- enforce UNNEST validation and scalar subquery multi-row checks (bbe3ae23)
- preserve whitespace strings in MERGE evalMergeExpr (c48d8061)
- skip data-domain overflow error parity in CheckAlgebraic (91f35d4a)
- persist replica LSN across restarts and document 1W+2R setup (091df71b)
- fix auto-failover quorum self-counting and split-vote livelock (105c4e95)
- resolve semicolon-less batches, date formats, and tedious oracle truncation (fa4edc5f)
- resolve logical DBs across VDBE VM, Extended Query, EXISTS, and DML validation (ef855d13)
- re-encode DROP COLUMN rows in active transaction WT_SESSION (3e84af51)
- resolve Redmine/Metabase E2E and KST TZ issues (a1d5b293)
- preserve TIMESTAMPTZ/TIMETZ RawType in parseTypeSpecWithRaw (08379d42)
- init aggregate needs before Gather workers start; repair broken doc links (76645d52)
- exclude storage.ErrTableNotFound from isRuntimeDMLError so VDBE falls back on views (f3ad827b)
- propagate filter and join-probe eval errors in GatherIterator; add ARCH-GUARD (c7e05b7c)

### Performance
- add 32KB bufio buffering and batched flush to PGWire (2685f83b)
- scan all DML ops for contended hotspot key in ambient SP lock (63845b35)
- implement stripe-ordered zero-alloc multi-key hotspot locking (557fd997)
- add zero-map GetRow/UpdateRow fast-path and skip redundant map copies in execUpdateWhere (ee32b976)
- eliminate duplicate per-tx fsync in FsyncAlways so syncUpTo group commit batches flushes (eb5d4175)
- add IN-list index multi-seek and virtual GetTable fast-path (5a32f683)
- add integer PK BETWEEN range seek fast-path and PG16 benchmark docs (7c5df564)
- pre-parse INLJ filter and memoize query schema lookup (c54c0ae1)
- reuse resolved table schema in point lookup and remove ToUpper alloc in fast-select filter (eac08c7d)
- enable proactive RowLockQueue for literal writable CTEs and add held-lock retry backoff (4cdd8b3e)
- mark hot stripes and enable proactive RowLockQueue for non-retryable SPs (b78d8772)
- cache compiled LinearWritableCTE programs in PreparedPlan to bypass per-execute SQL substitution and re-parsing (cdfbca25)
- precompute prepared param keys, skip unused EvalContextMap, and record Wire optimization plan (eb3e2568)
- add batch GetRows PK lookup for IndexScanIterator (6146a34f)
- implement Step 1-A parallel worker-local global partial aggregation (f3306324)

### Documentation
- document Superset SQL Dialect Model (PG U T-SQL) (87c9909a)
- fix sequential Q12..Q17 numbering (b2159ee7)
- update PGWire TPC-C metrics after bufio optimization (1f356836)
- fix duplicate section insertion in CHANGELOG.md (d0ad06c0)
- add LionSQL Internals (EN/KO) and update ARCHITECTURE.md (858d21b3)
- mark rolled-back perf plans and move to archive (cb7d174f)
- record rollback status in archived perf plans (959e0043)
- update Post-1.0 plans and add codebase refactoring roadmap (c2765f5c)
- add Redmine integration guides and update guide index (7a51149b)
- mark section 6.1 native ZSET as Spec-Out (14ec49db)
- document TTL_COLUMN auto-expiring tables across manuals, specs, and Lioness plan (1810a1fe)
- refine 6.3/7/9 specs with preserved drafts and register Post-1.0 tasks (c06892ed)
- add Outline integration guide (ko/en) (ce10d554)
- update guide matrix, restore notes architecture doc, and add FTS roadmap (4b2732ab)
- cross-reference post-1.0 GIN decisions between JSON and FTS docs (0b37366f)
- mark USING GIN W-key inverted index as Spec-Out in decisions catalog (18b5a23b)
- record completed v0.97.0 table durability and row TTL tasks (725fb5a0)
- add ALTER TABLE durability/ttl plan and backlog task (278217dc)
- document ALTER TABLE SET (DURABILITY, TTL_COLUMN) post-hoc tuning (706f1d43)
- sync WiredTiger engine support and add TTL/backup tuning sections (0d443372)
- update SSB/PG16/OLTP metrics and mark historical snapshots (2b8de7fe)
- add zero-map wire encoding, int64 PK fast-path, and batch execution to Post-1.0 scale-up plan (32ce13e0)
- mark items 5, 7, and 8 as Spec-Out in Post-1.0 scale-up plan (a96d4b88)
- mark Wire pipelining item 4 as already implemented and keep item 5 for later (e3f41fc5)
- document completed GetRows batch PK lookup in wire optimization plan (e6debc69)
- add Korean RANGE_PARTITIONING.ko.md and cross-links (44356f65)
- add simplified logical 3-tier namespace plan (67c33295)
- update logical multi-database namespace docs for stage 1-2 completion (b00f769f)
- mark cross-db foreign key as spec-out per SQL Server and PG (60bd9fb8)
- schedule Phase 3 and Phase 2 partial aggregation for v0.98.0 (75b1cccc)
- include VDBE-to-Volcano large-agg routing in Step 1-A spec (b3e000ca)
- update heuristic cleanup plan (1~5) and schedule remaining tasks for v0.98.0 (8edbcfae)
- add v0.97.0 pre-release consolidated audit report (Gate 0 PASS) (4a467c30)
- add v0.97.0 release notes (en/ko) (93f510c0)
- note HEUR-ERR-SENTINEL-2 and MSSQL PAD SPACE in v0.97.0 release notes (16a27d96)
- update COMPATIBILITY.md and COMPATIBILITY.ko.md to v0.97.0 baseline (fc9603fd)

### Changed
- unify ValueComparator injection and ColumnTypes propagation (4150f274)
- expand speckit_oracle Phase 2 differential coverage (1be09522)
- unify RowLockQueue hotspot checks and document SET DIALECT (d71e5bee)
- accept 0.96.x in version test and sync INTERNALS docs (ec51ca30)
- sync TASKS.md backup from sprint DB (a2b93374)
- prune unused UpdateFastPlan and multi-key row lock complexity (85ae0977)
- ci,test(e2e): add Gate 6 PG16/MSSQL oracle to nightly-gates and add ORM/TTL wire E2E tests (dd0ea197)
- add regression assertion for array_agg(a.attname) OID 1003 (ea30e15c)
- add live PGWire, partial unique index, and ordered json_agg regressions (abe03520)
- calibrate external babelfish suite threshold to 845 (0746bb34)
- perf,fix(execution,storage): add per-worker SubArena, INLJ Arena, and HashJoin/HAVING sessionVars (d7dd437f)
- perf,fix(wire,tds): reuse PGWire payload scratch buffer and harden TDS datetime decoding (8b267739)
- prune 23 obsolete archived audit plans and intermediate reports (53a7edc1)
- ci(fuzz): ensure generated defect test artifacts upload on fuzz failure (896aaac3)
- remove interactive -i/cli REPL and unify offline runner on lionsql sql (3efc6916)
- delegate formatColumnValue fast cases to appendColumnValueFast (0b29a197)
- extract ParseQualifiedIdent whitelist helper and replace ad-hoc heuristics (d446cee7)
- replace context-blind string heuristics with lexer/sqlutil helpers (3f8291b5)
- replace string identifier heuristics with proc.ParseQualifiedIdent (0a355ee8)
- docs,scripts: strengthen Invariant 12 ContainsAny guard in GEMINI.md and audit_diff.sh (4dffbdcd)
- replace context-blind split/blacklist heuristics with lexer and sqlutil (69060315)
- complete Invariant 12 cleanup in parser_ddl, binder, validator, and wire (a08c7209)
- replace remaining SQL string heuristics with ParseQualifiedIdent and ContainsKeyword (548c3989)
- replace remaining dot/equal/var heuristics with lexer and ParseQualifiedIdent (693c1ce7)
- replace ON CONFLICT paren and dot/comma split heuristics (4c3fbfa1)
- replace final SQL ContainsAny heuristics with lexer and sqlutil (cae4bc7f)
- add go/ast ARCH-GUARD for Invariant 12 ContainsAny and LastIndex (7e495efc)
- add multi-service single-instance DB isolation E2E and fix TDS/PGWire session resolution (3ec1f3d1)
- register ORACLE-BABELFISH-REHARVEST-1 in TASKS.md (cc828bb4)
- re-harvest 32 Babelfish SLT suites with DROP DATABASE and DB isolation (eda79baf)
- register VDBE-EVALROWEXPR-ELIM-1 and VDBE-VAR-SLOTS-1 for v0.97/v0.98 (07a7105f)
- register 4 Post-1.0 1.x roadmap tasks in TASKS.md (9420ef78)
- consolidate regex cache, sentinel error classes, and HasPrefixKeyword guards (ae0df415)
- move VDBE-EVALROWEXPR-ELIM-1 and VDBE-VAR-SLOTS-1 to v0.98.0 (4f568a95)
- raise greedy 10-table CBO planning limit from 50ms to 100ms under -race (c0f325b4)
- defer VDBE-VAR-SLOTS-1, VDBE-EVALROWEXPR-ELIM-1, HEUR-CATALOG-LEXER-1, and HEUR-HASPREFIX-SLICE-2 to Post-1.0 (2b5e92e1)
- handle MSSQL PAD SPACE GROUP BY in rowsMatch and split -race perf gate floor (3d94af9d)
- eliminate remaining err.Error() string matching (HEUR-ERR-SENTINEL-2) (3c08b269)
- ci(nightly): use random seed (-seed 0) for nightly Gate 6 PG16/MSSQL oracle fuzzing (407b4626)
- defer PERF-SCAN-AGG-ZEROALLOC-DECODE-1 (Phase 2) to Post-1.0 (45d34c70)

### Added
- add Step 1-A of `PERF-GATHER-LOCAL-PARTIAL-AGG-1`: worker-local global partial aggregation (`SetParallelAgg` in `pkg/execution/gather.go`) and Gather merge (`canPushDownGlobalPartialAgg`, `mergeGroupAccumulator` in `pkg/execution/aggregate.go`) for `COUNT(*)`/`COUNT(col)`/`SUM`/`AVG`/`MIN`/`MAX`, plus large-table (`RowCount >= 1000`) VDBE-to-Volcano aggregate routing in `pkg/engine/sqlexec_select.go` (`TestGather_ParallelPartialAgg_Global`, `TestEngine_LargeTableGlobalAgg_ParallelGather`)
- add `CREATE TABLE ... (LIKE source_table [INCLUDING ALL|DEFAULTS|CONSTRAINTS|INDEXES|IDENTITY])`, `ALTER TABLE ... ALTER COLUMN ... DROP IDENTITY [IF EXISTS]`, `ALTER TABLE ... ATTACH/DETACH PARTITION`, ANSI `INTERVAL 'n' <unit>` literals, and `pg_get_serial_sequence` (with `IDENTITY` auto-registration and nested `setval`/`nextval` expression evaluation)
- add Stage 3 Cross-DB `SELECT`/`JOIN` regression test and Cross-DB `FOREIGN KEY` (`Msg 1763`) guard (`TestLogicalNamespace_Stage3_CrossDBSelectJoinAndFKGuard`) across `CREATE TABLE` and `ALTER TABLE`
- support logical DB resolution in VDBE VM (`WithTableResolver`, `VMFrame.resolveTable`), `execInsertSelect`, `EXISTS` decorrelation rewrites, PGWire/TDS `Extended Query` (`PrepareQueryPlanForSession`, `ValidatePreparedStatementSchemaForSession`), `ShadowCatalog.ListCreatedTables`, and `DisplayName` scope resolution (`validator.go`, `dml_validator.go`), verified with 7 simultaneous apps (Gitea, Casdoor, Vikunja, Vaultwarden, Woodpecker, Wiki.js, GoCD) on a single WiredTiger instance
- re-harvest 15 truncated `tedious_oracle` `.slt` suites (`test/slt_proc/tedious_oracle/`) from `datatypes-in-results-test.ts` using quote-aware parsing, raising `slt_proc_test` passing baseline to `860+` (`861` passing)
- extend `SplitStatements` (`pkg/engine/query_utils.go`) to split semicolon-less newline-separated `SELECT`/`UPDATE`/`DELETE` batches while preserving SQL continuation clauses and procedural `DECLARE`/`SET` control-flow batches
- fix `TypeDate` / `time.Time` formatting in `pkg/proc/runtime/vm.go` (`anyToVal`), `pkg/proc/eval.go` (`CONVERT(NVARCHAR, DATE)` style 0/100 -> `YYYY-MM-DD`), `pkg/engine/query_utils.go` (`convertValue`), and `pkg/slt/runner.go` (`FormatCell`) to prevent Go `time.Time.String()` (`+0000 UTC`) leaks
- add TDD regression tests (`TestTSQL_Bug1_DatepartAndDateFormats`, `TestTSQL_Bug2_TriggerQualifiedUpdateSet`, `TestTSQL_Bug3_SemicolonlessInsertBatch`, `TestTSQL_Bug4_VarbinaryTrailingZeroEquality`, `TestTSQL_Bug5_SemicolonlessSelectAndDateFormat`) in `pkg/engine/tsql_compat_fixes_test.go`
- re-harvest 32 Babelfish oracle `.slt` suites (`test/slt_proc/babelfish_oracle/`) from raw SQL (`test/babelfish/raw/`) with `DROP DATABASE` and logical DB isolation preserved, updating `CHECKSUMS.sha256` and restoring `slt_proc_test` passing suite baseline (`840+`)
- add `TestWT_MultiService_SingleInstance_DBIsolation` (`pkg/wire/logical_namespace_wt_wire_test.go`) verifying single-instance WiredTiger PGWire/TDS multi-service isolation (`gitea_db`, `grafana_db`, `metabase_db`, `casdoor_db`) with colliding table names, isolated metadata, and restart persistence (`hydrateLogicalDatabases`)
- implement Stage 2 of Logical 3-Tier Namespace (`db.schema.table`): isolate `SHOW TABLES`, `SHOW DATABASES`, virtual system catalog views (`information_schema.*`, `sys.*`, `pg_catalog.*` via `sessionSource` and `filterTablesForSession`), and system stored procedures (`sp_tables`, `sp_columns`, `sp_pkeys`, `sp_fkeys`) by active logical database while projecting `DisplayName` and preventing `__db_` prefixing on virtual catalog tables (`TestLogicalNamespace_Stage2_CatalogMetadataIsolation`)
- implement Stage 1 of Logical 3-Tier Namespace (`db.schema.table`): add `CREATE DATABASE [IF NOT EXISTS]` / `DROP DATABASE [IF EXISTS]`, logical database isolation via `__db_<db>_<schema>_<table>` prefixing for `USE <db>`, PGWire startup `database`, and TDS `Login7.Database` (preserving unprefixed default databases for 100% backward compatibility), `TableSchema` metadata (`Database`, `Schema`, `DisplayName`), `TableRef.RawName` / `QueryInfo.RawTableName` 3-tier preservation, `PrepareQueryPlanForSession`, and `TestLogicalNamespace_Stage1_DatabaseIsolation`
- add `go/ast`-based `TestArchGuard_Invariant12_NoNewContainsAnyOrLastIndexDot` in `pkg/engine/invariant12_arch_guard_test.go` to fail Gate 1 if any unallowlisted `strings.ContainsAny` or `strings.LastIndex(..., ".")` is introduced in `pkg/engine`, `pkg/planner`, `pkg/execution`, or `pkg/wire`
- add PostgreSQL declarative partitioning compatibility: map `PARTITION BY LIST (col)` and `PARTITION BY RANGE (col)` (`DATE`/`TIMESTAMP` -> `TOYYYYMM`) to auto-rolling partitions, and accept `CREATE TABLE ... PARTITION OF ...` as a tolerant virtual no-op
- enforce `storage.MaxPartitionsPerTable = 1024` guardrail across MemEngine and WiredTiger (`INSERT`, `UPDATE`, and `ALTER TABLE ... PARTITION BY`) to prevent high-cardinality partition explosion
- add multi-array `FROM UNNEST(arr1, arr2, ...)` table-valued function support (including `WITH ORDINALITY`, `AS t(col1, ...)`, `INSERT ... SELECT * FROM UNNEST(...)`, and binary PG array parameter decoding for `_int2/_int4/_int8/_bool/_float4/_float8/_numeric/_uuid`)
- expand speckit_oracle Phase 2 differential coverage: Prepared Statement params, DDL schema evolution with FK/indexes, and PG16/MSSQL dialect buckets

### Changed
- eliminate all remaining 19 `err.Error()` substring checks (`HEUR-ERR-SENTINEL-2`) via `storage.ClassErrorf` / `NewClassSentinel` (`ErrObjectNotFound`, `ErrDateTimeOutOfRange`, `ErrNoActiveTx`, `ErrTriggerError`, `ErrQueryCanceled`, `ErrSemanticError`, `ErrIdentityInsert`) + `errors.Is`, reducing `errorStringMatchCeiling` in `TestArchGuard_NoNewErrorStringMatching` to 0
- consolidate regex evaluation (`~`, `~*`, `!~`, `!~*`, `REGEXP_LIKE`, `PATINDEX`, `OpLike` regex) onto bounded shared `sqlutil.CompileCachedRegex` / `sqlutil.MatchPOSIXRegex` (`HEUR-REGEX-CACHE-1`), classify division-by-zero, overflow, and already-exists errors via `storage.ClassErrorf` / `storage.NewClassSentinel` + `errors.Is` (`HEUR-ERR-SENTINEL-1`), replace SQL keyword `strings.HasPrefix` routing checks with `sqlutil.HasPrefixKeyword` / `HasAnyPrefixKeyword` (`HEUR-HASPREFIX-KEYWORD-1`), and add AST-based `[ARCH-GUARD]` ratchet tests in `pkg/engine/heuristic_arch_guard_test.go`
- replace final `strings.ContainsAny` SQL heuristics in `execution/aggregate.go`, `engine/sqlexec.go`, `engine/sqlexec_eval.go`, `engine/sqlexec_explain.go`, and `engine/sqlexec_select.go` with `proc.NewLexer`, `proc.ParseQualifiedIdent`, and `sqlutil.FindTopLevelChar`/`FindMatchingParen`
- replace `parseOnConflict` `strings.Index(")")`/prefix heuristics and remaining dot/comma-splitting heuristics across `engine/sqlexec_dml.go`, `engine/sqlexec_sequence.go` (`normalizeSequenceName`), `engine/session.go` (`normalizeSessionSeqKey`), `execution/builder.go`, `execution/iterator.go`, and `execution/join.go` with `sqlutil.FindMatchingParen`, `sqlutil.TrimPrefixKeyword`, `sqlutil.SplitTopLevel`, and `proc.ParseQualifiedIdent`
- replace remaining `strings.ContainsAny`/dot/`=`-splitting heuristics across `engine/sqlexec_select.go`, `engine/sqlexec_dml.go`, `engine/sqlexec_derived.go`, and `engine/pk_bypass.go` (`matchBypassTablePrefix`) with `proc.NewLexer`, `proc.ParseQualifiedIdent`, and `sqlutil.FindTopLevelChar`
- replace remaining `strings.Contains`/dot-splitting heuristics in `wire/server.go` (`inferExprPgOID` DATE check and qualified column OID lookup) and `wire/tds/server.go` (`cleanProcedureName`) with `proc.ParseQualifiedIdent` and `sqlutil.ContainsKeyword`
- complete Invariant 12 cleanup across `proc/parser_ddl.go` (`parseIdentityArgs` helper), `wire/param_rules.go`, `wire/server.go`, `planner/binder.go`, and `planner/validator.go` (shared `isScopeTableColumn` and `resolveDMLQualifiedCol` helpers using `proc.ParseQualifiedIdent` and `sqlutil.SplitTopLevel`)
- replace remaining `strings.ContainsAny`/dot/`=`/`comma`-splitting heuristics in `proc/parser.go` (`CleanSchemaPrefix`), `proc/eval.go` (PG array literals), `planner/decorrelate.go`, `planner/projection_alias.go`, `engine/sqlexec_merge.go`, `engine/sqlexec_pivot.go`, `wire/copy.go`, and `wire/tds/bcp.go` with `proc.ParseQualifiedIdent` and `sqlutil.SplitTopLevel`/`FindTopLevelChar`
- replace remaining `strings.ContainsAny`/dot-splitting identifier heuristics across `pkg/planner` (`bounds.go`, `stats.go`, `validator.go`, `planner.go`) and `pkg/execution` (`aggregate.go`, `filter.go`, `sort.go`, `window.go`) with `proc.ParseQualifiedIdent`
- replace ad-hoc SQL string heuristics (`strings.ContainsAny`, `strings.Contains`, `strings.Split`, error substring checks) with `proc.ParseQualifiedIdent`, `sqlutil.FindTopLevelKeyword`/`FindTopLevelChar`, `proc.NewLexer` operator scan, and `errors.Is(err, storage.ErrTableNotFound)` across `sqlexec_dbcc.go`, `sqlexec_derived.go`, `cte_lowering.go`, `auto_analyze.go`, and `pkg/wire/server.go`
- extract deterministic `proc.ParseQualifiedIdent` lexer-whitelist helper and replace ad-hoc `strings.ContainsAny`/dot-splitting heuristics across `parseOutputClause`, `sqlexec_eval.go`, `sqlexec_unnest.go`, and `sqlexec_prepare.go` (preserving `INSERTED.*`/`DELETED.*` wildcards)
- unify execution collation comparison via injected ValueComparator across WindowIterator and SortIterator
- propagate ColumnTypes from engine QueryResult and PreparedPlan to PGWire resolveColumnOIDsWithTypes

### Fixed
- propagate filter and join-probe evaluation errors (`EvalTupleBoolExprWithContextErr`) in `GatherIterator` workers (`pkg/execution/gather.go`) instead of discarding them, and guard against `_`-discarded `*WithContextErr` errors in `TestArchGuard_NoBlankIgnoredEvalErrors`
- fix data race in `AggregateIterator.Open`: accumulator needs and `argColIdx` are now initialized before `GatherIterator` workers start, and not rewritten afterwards on the parallel partial-aggregate path
- repair 43 broken markdown links left by the notes prune (unlinked deleted audit documents, corrected relative paths)
- fix PGWire/TDS/engine compatibility issues uncovered during Redmine & Metabase E2E and KST local-TZ testing:
  - preserve `TableScope.schemas[DisplayName]` without duplicating `TableInstance` in `validator.go` (fixing ambiguous column references in correlated `NOT EXISTS` subqueries)
  - preserve PGWire `cs.Database` across `DISCARD ALL`, resolve logical DB in `AlterRenameTable` (`NewName` & `DisplayName`) and `ANALYZE`/`VACUUM`, and strip leading SQL comments in `CleanIdentifier`/`cleanIdentifier`
  - support in-batch self-referencing foreign keys in WiredTiger `batchInsertRowsLocked` (`TestWT_BatchInsertSelfReferencingFK`)
  - fix `EvalUpdateExprWithSubquery` returning SQL `NULL` instead of falling back to `parseLiteralValue` on `CASE ... ELSE NULL END`
  - resolve logical DB in `describeDMLReturningColumns` / `describeWithQueryColumns` for `UPDATE ... RETURNING *`, normalize Go `time.Time` strings in `row_encode.go`, preserve `TIMESTAMPTZ`/`TIMETZ` `RawType` in `parseTypeSpecWithRaw`, map `TIMESTAMPTZ` to OID `1184`, format `CAST(ts AS TEXT)` in PG space-separated ISO format, and normalize qualified columns in `execIndexSelect`
  - parse timezone-less date literals in `time.UTC` (`pkg/proc/builtins_date.go`) so `TestOfficialGoMSSQLDB_SelectTypesAndCollations` passes under non-UTC local timezones (e.g., KST `+09:00`)
- fix WiredTiger `-31800` concurrent update conflict and schema generation mismatch when `ALTER TABLE ... DROP COLUMN` re-encodes rows inside an active transaction after `UPDATE` (`AlterTableInTx` on `wt_engine.go`, `AlterDropColumn` in `sqlexec_ddl.go`, and `TestWT_DropColumn_InActiveTx_AfterUpdate`)
- fix `-auto-failover` quorum calculation (exclude `SelfURL` and duplicates via `filterRemotePeers` so 3-node `-peers` including self computes quorum 2/3) and break split-vote term-race livelock with randomized pre-election jitter and backoff in `runFailoverLoop`
- persist and restore WiredTiger applied LSN (`lionsql.lsn`) via `SetAppliedLSN` / `loadLSN` / `saveLSN` so restarted replicas resume WAL replication from their last applied LSN instead of LSN 0
- preserve leading/trailing whitespace strings (e.g. `N' '`) in `MERGE` `evalMergeExpr` by converting evaluated values via `storage.ValueFromAny` instead of `parseValueToType`
- enforce strict SQL validation in `FROM UNNEST(...)` (unknown columns even on empty arrays, alias count mismatch, negative `LIMIT`/`OFFSET`, empty `WHERE`, and projection eval errors)
- enforce scalar subquery multi-row error (`Msg 512`) in `HAVING` (`AggregateIterator`), `INSERT ... VALUES ((SELECT ...))` (`evalDMLValueExpr`), and VDBE `OpSelectInto` (`EnforceScalar`)
- preserve qualified column and decimal scalar expressions (e.g. `COALESCE(t.warehouse_id, 'wh_default')`) in `RETURNING`/`OUTPUT` projections by guarding `parseOutputClause` against splitting function/expression dots
- fix TDS toTime() fallback returning time.Now() on storage.Value and Go time.Time.String() formats by delegating to storage.ParseDateTime
- eliminate WiredTiger DropTable EBUSY stalls via generational PhysicalName separation, lock-free deferred physical drop worker, and startup orphan .wt GC
- reset PGWire hasError after SimpleQuery and fix WiredTiger acquireCursor lock hierarchy (s.mu vs e.mu)
- preserve CASE WHEN and MIN/MAX/SUM nested expression OIDs in PGWire inferExprPgOID (BUG-PG-WINDOW-AGG-DECIMAL-PRECISION-1)
- enforce T-SQL Msg 245 numeric coercion parity in CASE WHEN branches matching COALESCE (BUG-CASE-WHEN-TSQL-MSG245-PARITY-1)
- fix MSSQL composite ORDER BY collation tie-breaking skipping subsequent sort keys (BUG-MSSQL-COMPOSITE-SORT-ORDER-1)
- qualify sliding window PK ORDER BY with t1 alias and skip non-associative float8 SUM in SpecKit generator (TEST-SPECKIT-SLIDING-WINDOW-PK-ORDER-1, BUG-PG-WINDOW-SUM-PARTITION-1)

### Performance
- add `Transaction.GetRows` batch primary-key lookup across MemEngine, WiredTiger, and sessionTxWrapper and wire `IndexScanIterator` (`pkRangeMode` / `multiSeek`) to batch up to 1024 keys per storage call
- add 32KB bufio.Reader/Writer buffering and batched flush to PGWire connection loop

## [0.96.0] - 2026-12-07

### Added
- add stripe contention heatmap (200ms hot TTL) to RowLockQueue for proactive hotspot serialization
- synthesize session options projection view and reinforce wal archive durability (7efbb0b0)
- implement nextval, currval, setval, lastval sequence functions and SERIAL desugaring (2e9d21c7)
- support postgres jsonb operators, functions, and tvf for full enterprise migrations (e8057bad)
- support AT TIME ZONE, to_char HH24, and multi-part join column preservation for Umami (6498a3f5)
- support table wildcards and PK functional dependency in GROUP BY for Vikunja (949548b8)
- implement to_regclass function and enhance Metabase DDL compatibility (3d02f9a6)
- implement single-layer zero-sleep spin/yield conflict retry and remove legacy sleep loops (TX-SPIN-YIELD-RETRY-1) (6f01a1f5)
- implement true bounded session pooling for 10k+ client multiplexing (ARCH-TRUE-SESSION-POOLING-10K-1) (91517e2f)
- implement FROM current_schema/to_regclass, IS DISTINCT FROM, typed literals, EXTRACT FROM, and pg_typeof (4976242e)
- support INTERVAL arithmetic, pg_class schema builtins, STRING_AGG ORDER BY, and DISTINCT ON (0cf73fd0)
- add pg_get_viewdef and project pg_index join results (780e9cac)
- add Gate 6 external PG16/MSSQL SpecKit oracle differential gate (>=98%) (48da328f)
- allow pure string + string concatenation in PG dialect (superset) (d4412f8b)
- wire 7 grammar generators and DML/tx snapshot diffing (dcf5132e)

### Fixed
- propagate evaluation errors in ValidateRecordChecks fail-closed (ad7bce90)
- reset lifecycle streaming state and closeOnce on MergeJoinIterator reopen (d5b35e2f)
- propagate index and catalog errors during RestoreBackup fail-closed (5538f4a4)
- bind global temp table ownership to session instance ID preventing close races (831b0821)
- enforce AOF commit barrier, FK lock conflict, WT schema generation, and savepoint ordering (1b720ecc)
- complete post-review stabilization and DBMS integrity overhaul (68e22b8a)
- decorrelate parenthesized correlated exists subqueries and multi-part identifiers (072b7e7f)
- extract embedded window functions from compound expressions and preserve NULL window results (db871285)
- check cursor.Err() across all scan loops to eliminate silent update/row drops (FIX-CURSOR-ERR-SILENT-DROP-1) (499cd323)
- enforce explicit isolation=snapshot on open_session and begin_transaction for WT 3.x/11.x parity (FIX-WT-SNAPSHOT-ISOLATION-PARITY-1) (0e631cef)
- replace session->truncate with O(1) drop+create and EBUSY cursor fallback to prevent WT 11.3.1 txn->mod_count assertion crash (7b93f430)
- unify UPDATE ... FROM under canonical DML validator with top-level agg/window rejection (FIX-UPDATE-FROM-VALIDATOR-1) (3ed92674)
- verify PK column name before executing autocommit PointLookup fast-path (ad3cd77c)
- eliminate swallowed identScanErr via shared scanMaxIdentity helper (ff165949)
- fix PointLookup metrics/binary parity, LIMIT/OFFSET fail-closed validation, and variable predicates in index bounds (f8d0d489)
- track paren depth in findNextDerivedTable so scalar subqueries in SELECT list do not leak inFrom (f8ebea6b)
- fix computed column CheckExpr/INSERT omission, money literals, EXECUTE privilege, cursor batches, DELETE hints, and procedural statement boundaries (76bcc570)
- align PGWire Describe column names with AST execution schema (65c08e27)
- return public for current_schema() on PostgreSQL sessions (5a546fbe)
- resolve 5 compatibility bugs found in 9-service UI E2E (e3a29bb6)
- fix TDS TLS 1.2 Prelogin, DateTimeOffsetN, and subquery LHS, plus E2E regression tests (c41d2bbe)
- guard ReapIdleClientSessions active check and ActiveStorageTx nil dereference (838451ad)
- resolve GORM, Vikunja, and Gitea ORM compatibility issues (e9eacdcd)
- separate composite index upper bound sentinel with NUL byte (1693099c)
- ignore NoREC unoptimized CASE data-domain errors on skipped rows (fd847986)
- parse non-paren projection expressions like CASE in virtual catalog (06be75e3)
- report accurate INT2/INT8 and SUM/AVG PG OIDs in Describe (ac785569)
- inject session current_database into execClassSelect rows (89e643d9)
- improve PostgreSQL, Liquibase, and Metabase SQL compatibility (6e932d5d)
- support OR-separated trigger events and add pgx RETURNING tx tests (eb621c1b)
- strip leading SQL comments in ParseDMLCommand for sqlc RETURNING Describe (f83ff4f8)
- avoid double SP execution on fast-path errors and extract compound PK in ambient DML queue (845acb38)
- route Writable CTEs via Coordinator and share Coordinator Executor in TDS (8c7015a7)
- extend retry budget only when RowLockQueue has active contention (02853b33)
- resolve Gate 3 slt_proc and VMFrame pooling regressions (be9469fe)
- support OUTPUT FROM in UPDATE JOIN/CTE and add RowLockQueue retry to execCTE (8b4f494f)
- qualify DatePart-named columns in decorrelation, preserve EXISTS parens, and raise PreparedStatementCache to 1024 (ecbbb62b)
- preserve parenthesized residual conjuncts in EXISTS decorrelation (480c32ea)
- extend RowLockQueue retry budget when concurrent commits advance (21588533)
- fix scalar subquery paren trim, NULL NOT IN empty set, and COUNT(DISTINCT) key collision (58ecd557)
- infer COALESCE/aggregate PG OIDs and unify autocommit DML conflict retry (8971cd9d)
- pass through precomputed aggregate expressions in ProjectionIterator (76285acf)
- guard RIGHT/FULL outer join nullable-side predicate pushdown (ac0201a7)
- support parenthesized set-op Describe and infer boolean OIDs for JSONB predicates (9c44edc6)
- fix DISTINCT+LIMIT, Join-Agg fusion, BOOL_AND/OR, tuple IN, and add regression tests (0f60dca4)
- fix 8 PG diff bugs, add GROUPING SETS/STRING_AGG DISTINCT/NTH_VALUE, and guard tempTx lifecycle (ed7b1040)
- fix correlated HAVING, IS UNKNOWN, JSONB_TYPEOF, GROUP BY+window, and PG caret exponentiation (593eb552)
- resolve PG differential fuzzing regressions (LATERAL ON, DELETE USING RETURNING, sequence Describe, SkipRowMaps subquery) (411e8ba9)
- resolve 9 T-SQL differential fuzzing regressions (DEFAULT VALUES, OUTPUT DELETED, SCOPE_IDENTITY, `@@ROWCOUNT`, COUNT_BIG/STDEV/VAR, TOP WITH TIES, ERROR_NUMBER 8134, UUID/TIME CAST) (416f5cbf)
- support MinInt64 literal (-9223372036854775808), SUBSTRING(VARBINARY), and string-function TDS metadata (f5639b9f)
- pad fixed-length CHAR(N)/BINARY(N) casts, uppercase CONVERT hex styles, preserve CONVERT style in CastExpr rendering (1297c47f)
- resolve PG105 diff bugs and add DIV, ENCODE, and # XOR (53d4ea90)
- complete Rollback on cancelled ctx and isolate post-commit deferred cleanup (3bd01bd1)
- fix missing-col VDBE bypass, OUTPUT DEFAULT VALUES, CHECKSUM_AGG, and DATE OID (07da7e60)
- reject mixed non-numeric/numeric COALESCE and make POSITION case-sensitive (3bcf01a5)
- resolve 5 SpecKit differential bugs and VMFrame pool dialect leak (64f4533a)
- resolve Tier 1 and Tier 2 SpecKit compatibility defects (66bec993)
- resolve JOIN alias OID lookup and SUM bigint NUMERIC promotion (c2e7f7ce)
- propagate PG dialect to PreparedPlan and prevent TDS TypeIntN decimal truncation (35891997)
- validate PG COALESCE/NULLIF in VDBE Prepare and enforce PG case-sensitive GROUP BY (8620ff70)
- enforce PG INT32 arithmetic overflow and T-SQL GROUP BY trailing space parity (f40a22bb)
- enforce T-SQL COALESCE/NULLIF varchar Msg 245 and boolean IS NULL Msg 156 (a0650e51)
- enforce T-SQL SUM(INT) overflow, PG LIKE sessionVars, and prepared dialect validation (72c35952)
- enforce PG case-sensitive comparisons and preserve ABS float type/OID (87e4e892)
- preserve trailing spaces (NO PAD) in case-sensitive/PG string comparisons (daa81c7c)
- preserve BIT and DATETIME type precedence in mixed COALESCE columns (8e52e689)
- promote TypeBitN/TypeIntN across all rows without heuristic datetime override (4059871d)
- support T-SQL NULLIF(datetime, int) implicit 1900-01-01 conversion (2cf454e1)
- reject column-to-column predicates in ExtractSimpleEq fast-path (1987b531)
- return ok=false from CastExpr when inner expression fails to evaluate (44341d5c)
- align recursive CTE oracle and fix TVF/DCL/UNION-ORDER-BY/SLT date parity (84d265cd)
- defer cursor close in evictCursors during active tx (cb3f5bf2)
- honor dialect collation/NULLS LAST in SortIterator and fold always-UNKNOWN predicates (5190e61f)
- guard PG CS VARCHAR index scans and >= fallback in bounds (a6a37fe9)
- honor PG CS collation in WindowIterator and infer window value OIDs (59255449)

### Performance
- accelerate pgbench point lookup with lock-free bypass, session reuse, and single packet flush (f1a6cfc5)
- pool TxReadCache and reuse VDBE frame scratch maps (656d1196)
- rewrite ParsePointLookupCandidate as single-pass 0-alloc scanner (PERF-POINTLOOKUP-SINGLEPASS-1) (18f4c78c)
- use CoW atomic.Pointer catalog snapshot in ReadOnly BeginTx (PERF-WT-BEGINTX-SNAPTABLES-1) (53b1e8fe)
- eliminate top 4 hot-path bottlenecks for 40k+ TPS (PERF-40K-TPS-4-TARGETS-1) (5db4a7c9)
- add O(1) __pk__ GetRow seek pushdown for Primary Key equality filters in scans and joins (2e1b9e9b)
- enable Index Nested Loop __pk__ GetRow lookup for Primary Key joins (c9f6acc7)
- zero-alloc keyword lookup and lexer/parser pooling [PERF-SINGLE-PASS-LEXER-POOL-1] (594e6803)
- pool Lexer/Parser across ParseSQL and planner/engine hot paths [PERF-SINGLE-PASS-LEXER-POOL-1] (95e4e667)
- single-pass TokenizeWithCharacteristics and execSelect trait gating [PERF-SINGLE-PASS-LEXER-POOL-1] (6d0e645d)
- skip per-row map[string]any allocation on PGWire Values-only path (4331f8c9)
- coalesce writeQueryResult into single pooled buffer with chunk streaming (a6e76dba)
- implement Scan-Aggregate RawTuple fusion fast-path (1447d9d3)
- fast-path autocommit SELECTs, reuse AST projections, and fuse INLJ+Projection (1f1c369c)
- reuse prepared SELECT AST/PlanNode and add TDS PointLookupPlan (9767892e)
- add 16K passive FIFO RowLockQueue for hotspot DML conflicts (dd83a66e)
- apply passive RowLockQueue to pure ambient SPs and add ORM/BI edge plan (5c8423d5)
- allow index scan selection for parameterized predicates (3d1d1d5b)
- add PK and index seek fast-path for UPDATE/DELETE (8e3593f0)
- add PreparedDMLPlan fast-path and coalesce PGWire DataRow flushes (61a27a97)
- add PreparedPlanCache, wire sp_executesql, and lower SELECT-CTE UPDATE FROM (8b02225f)

### Documentation
- append Detailed Changelog Delta to v0.95.0 release notes (e69c48eb)
- escape `@variable` mention to prevent github release contributors false trigger (a5c9241b)
- synchronize latest version references to v0.95.0 across README and core docs (c1e87335)
- promote REFAC-CODEBASE-MODULAR-ARCHITECTURE-1 Phase 1 to v0.96.0 (036fed03)
- establish deep core DBMS technical audit plan and register sprint task (cb414902)
- update Vaultwarden guide with HTTPS TLS and persistent volume requirements (83a3f614)
- clarify port 8443 mapping and HTTPS access URL in Section 3.2 (c1fbc5b0)
- add creation dates and metadata headers to architecture plans (48b3d3e4)
- refine VDBE acceleration plan to focus on safe 3-phase pooling (d74f2da5)
- add v0.96.0 true session pooling plan and register ARCH-TRUE-SESSION-POOLING-10K-1 (8f6cf382)
- add initial project migration guides for Postgres, SQL Server, and MySQL (8b731f99)
- clarify native backtick identifier support in MySQL migration guide (01ae01c1)
- add 1.0-GA spec plan for same-row striped FIFO lock queue (ARCH-SAME-ROW-LOCK-QUEUE-1) (9b976c00)
- refine ARCH-SAME-ROW-LOCK-QUEUE-1 to MVCC/OCC-first passive fallback mode (ac53d4eb)
- add v0.96.0 single-pass NewLexer and token pool plan (PERF-SINGLE-PASS-LEXER-POOL-1) (e4167247)
- defer 4 legacy overlap cleanups to Post-1.0 [REFAC-LEGACY-OVERLAP-PRUNING-1] (2d538a52)
- add source-level analysis for Case 1 and Case 2 [REFAC-LEGACY-OVERLAP-PRUNING-1] (dd90614d)
- add source-level analysis for Case 3 [REFAC-LEGACY-OVERLAP-PRUNING-1] (c6b6c1e5)
- fix broken relative markdown links across doc and notes (a11a3ef3)
- add Scan-Aggregate RawTuple fusion plan (33bbcdb5)
- add 55k-70k+ TPS agg and join acceleration plan (f414e311)
- clarify PostgreSQL/SQL Server positioning and Spec-Out boundaries (8d79b387)
- mark ARCH-SAME-ROW-LOCK-QUEUE-1 done and defer VDBE hotpath plan to v1.99.0 (de745063)
- sync tools/sprint/core/TASKS.md timestamp (303a946b)
- consolidate post-1.0 parallel scan and partial aggregate plan (b51c0a0c)
- specify pure-Go kittyengine scope for parallel range scan (b7cadde3)
- document snapshot isolation and logical key-range invariants (7441f5fb)
- archive completed plans and consolidate active plans in notes/ (8fb93279)
- merge notes/plans/archive into notes/archive and remove notes/plans (05857773)
- update 845 markdown links after plan archival (71103b02)
- fix 81 relative outward links verified by TestMarkdownDocLinks (a4781c3b)
- add TDD Red-Green plan for 6 E2E ORM and service defects (5552ec03)
- add DML index seek and latency/contention plan (f7ebaebb)
- include passive row lock queue extension in Phase 3 plan (c5566304)
- record Phase 2 completion and defer Phase 3 to Post-1.0 (ede19758)
- document GroveERP and LionSQL positioning and SQL scope boundary (d6a9c6c2)
- add creation date to GroveERP and LionSQL strategy doc (4cecf9b3)
- clarify already-implemented JSONB operators vs GIN/JSONPath scope (73617019)
- sync GEMINI.md and PROTOCOL_EMULATION_BOUNDARIES.md with PGWire binding, CLI flags, and ^ operator (840fb17f)
- document INT32 overflow and transaction abort dialect rules (a9b0f4c0)
- document UTF-8 DATALENGTH and DATETIMEOFFSET UTC storage boundaries (d8688cd3)
- add 12-hour WiredTiger soak test verification report (a9f06a8d)
- prepare CHANGELOG, TASKS sync, and v0.96.0 audit report (3850aa1c)
- add v0.96.0 release notes (en/ko) (e2f65fc3)
- document superset SQL dialect model and wire divergence rules (8cdf9f4b)
- register 5 v0.97.0 PG/MSSQL window and sort parity tasks (2c931375)
- add v0.97.0 work plan with remaining tasks and refactorings (89ae2a5b)
- add v0.97.0 algebraic parity tasks and finalize v0.96.0 release date (c3b7c524)
- sync root TASKS.md before v0.96.0 release (2c481644)

### Changed
- establish Tier 1 100-scenario fault injection matrix and promote ExplicitError AST guard (eb92dd2f)
- extract zero-dependency pkg/ast and establish transparent aliases in pkg/proc (ab4193f1)
- implement Tier 2 1,152-scenario fault injection matrix (TEST-CHAOS-TIER2-MATRIX-1) (eb867e91)
- implement Elle DSG transaction anomaly detector and concurrent verification (TEST-TX-ELLE-ANOMALY-DETECTOR-1) (843a2c66)
- scale Elle transaction anomaly verification to 1,000+ concurrent transactions (8073e283)
- build(wiredtiger): vendor static WiredTiger 11.3.1 libraries for Linux amd64/arm64 (StaticBinary) (a5b97b50)
- mark PERF-VDBE-ZERO-ALLOC-ACCELERATION-1 DONE in TASKS.md (7db3cf9a)
- allow optimal PK Index Nested Loop Join in TestCBO_DynamicStatsJoinOrderAndCompoundSelectivity (a8389ca9)
- ci: add nightly 6-gate release verification workflow (1699b9c7)
- align full_test.go session arithabort/ansi_warnings with cmd/sqllogictest (70b4c2ff)
- ci(fuzz): run dual-engine differential fuzzing hourly (783f45a4)
- ci(fuzz): combine push/PR 3m smoke with 6h DualEngine+NoREC fuzzing (6810ea70)
- unify info_schema defaultCatalog and boolean parsing helpers (182a077a)
- add pgx UPDATE ... RETURNING regression tests inside BEGIN tx (7907df91)
- unify VDBE routing guard and Executor sharing across PGWire and TDS (73cd5c56)
- unify PreparedPlan fast-path and enforce protocol parity (f0dc8a00)
- add PG 25P02 and T-SQL error recovery parity matrix (2781d31e)
- align PG LIKE case-sensitivity and PG dialect for boolean IS NULL TLP (e41afe02)
- use COLLATE C for PG16 oracle and CI group-key match for MSSQL (52416236)
- run CheckTLP under DialectPostgres and skip PG 42883 domain errors (0790fa4b)
- skip T-SQL/PG dialect-divergent cases in PGWire and DualWire runners (b29dcf3c)

### Added
- implement Elle temporal interval version resolution and immutable history defensive copy (ELLE-WRITER-TEMPORAL-INTERVAL-1)
- enforce WiredTiger schemaEpoch RWMutex commit latch preventing DDL TOCTOU races (WT-COMMIT-SCHEMA-TOCTOU-LATCH-1)
- establish 3-tier chaos testing hierarchy (Integration/Component/Simulation) across 1,152 scenarios (CHAOS-TIERED-INTEGRATION-EXPANSION-1)
- implement deterministic 5-step barrier test for session recycling and global temp table isolation (SESSION-BARRIER-RACE-DETERMINISTIC-1)
- verify multi-action DDL undo fail-closed error propagation and LIFO cleanup on savepoint rollback (TX-SAVEPOINT-MULTI-UNDO-FAULT-1)
- pre-resolve integer slot indices in ProjectIterator and WindowIterator for O(1) zero-alloc lookups (PERF-PROJ-WINDOW-SLOT-RESOLVE-1)
- support POSIX regex operators (~, !~, ~*, !~*) and ILIKE evaluation with modular sqlutil caching (FEAT-PG-ILIKE-AND-REGEX-OPS-1)
- add sequence catalog metadata reflection in information_schema and pg_catalog (FEAT-PG-SEQUENCE-OBJECTS-1)
- implement bounded session pooling for 10k+ client multiplexing and single-layer spin/yield conflict retry (`91517e2f`, `6f01a1f5`)
- add O(1) `__pk__` GetRow seek pushdown and CoW `atomic.Pointer` catalog snapshot in ReadOnly BeginTx (`2e1b9e9b`, `53b1e8fe`)
- vendor static WiredTiger 11.3.1 libraries for Linux amd64/arm64 (`a5b97b50`)
- add Gate 6 external PG16/MSSQL SpecKit oracle differential gate and `COLLATE "C"` / CI group-key alignment (`48da328f`, `52416236`)

### Fixed
- defer WiredTiger cursor close in `evictCursors` during active transactions (`cb3f5bf2`)
- honor dialect collation and `NULLS LAST` in `SortIterator` and fold always-UNKNOWN predicates in 3VL (`5190e61f`)
- guard PostgreSQL case-sensitive `VARCHAR` index scans in planner and `>=`/`<=`/`!=` fallback in `ParseIndexCondWithVars` (`a6a37fe9`)
- align T-SQL recursive CTE delta, TVF, DCL, `UNION`/`ORDER BY`, and SLT date parity (`84d265cd`)
- enforce PostgreSQL case-sensitive string comparisons, `NO PAD` trailing space semantics, `INT32` overflow, and `25P02`/T-SQL error recovery parity
- enforce explicit `isolation=snapshot` on WiredTiger sessions and replace `session->truncate` with drop+create and `EBUSY` cursor fallback (`0e631cef`, `7b93f430`)
- check `cursor.Err()` across all scan loops to eliminate silent update/row drops (`499cd323`)

## [0.95.0] - 2026-11-30

### Added
- complete 10x negative syntax fuzzer and enforce fail-closed parser overhaul (408daff4)
- complete connection pooler reset and online column expansion for v0.95.0 (287da0aa)
- verify LEAD and LAG window compatibility in stored procedures and cursor runtime (3083bd86)
- add dialect preference CLI flag, env var, and coordinator binding (abf953ab)
- handle external TCP CancelRequest (code 80877102) with 57014 SQLSTATE cancellation (64e3af5f)
- support high-throughput PGWire COPY streaming with chunked BatchInsert (d66bce92)
- support TDS 0x07 BCP bulk load streaming and INSERT BULK protocol (88b8b70e)
- enforce strict semantic validation for group by, ordinals, and subquery columns (52fab8a8)
- comprehensive DML integrity constraints and 2-tier boundary validation (db05b3ac)
- introduce dedicated semantic binder and gatekeeper architecture with fail-closed error propagation (149fe5c4)
- consolidate shape/arity, distinct orderby and window bounds into semantic gatekeeper (2adb6a97)
- incorporate dedicated semantic binder gatekeeper into 6 golden release gates (ad32e433)
- complete Phase 1 WalkAST coverage and aggregate boundary tracking (3ce8c9d5)
- complete Phase 2 TableScope and qualified column validation (5253449d)
- complete Phase 3 JOIN ON scope and ambiguity validation (be81d9f1)
- complete Phase 4 DML contract hookup and schema validation (17bc7b19)
- complete Stage 1 transaction rigor verification with semicolon batch atomicity (6a73042d)
- complete Stage 2 transactional DDL and differential temp table vs table var rollback verification (a5153d5f)
- verify Stage 3 cursor lifecycle and T-SQL multi-variable FETCH (78113a0b)
- complete Stage 4 error isolation, XACT_STATE, and reset verification (79493a6e)
- complete Stage 5 multi-session isolation and Stage 6 32-worker chaos stress verification (7928d8a8)
- implement Intra-Query multi-core parallel scan and gather merge (0eadf76f)
- introduce BoundAST and O(1) integer slot column binding (BINDER-EVOL-PHASE-5) (3073a6d0)
- pre-bind sort key column slots and direct integer probe in hash join (73bf6641)
- implement parallel hash join probe in gather scan worker pool (8b67fef9)
- implement hierarchical scope binding for correlated subqueries and codify complex plan cache spec-out (68ea0585)
- implement hybrid binding model and phase 7 semantic gatekeeper invariants (ab912274)
- harden validator gatekeeper with 5 core standard SQL invariants (fb0d8454)
- consolidate clause-level validation contracts and harden gatekeeper test suite (4a4a71c9)
- consolidate dml validation contracts and integrate gatekeeper (7d56bf80)
- implement 200-step adaptive histogram and VDBE frame slim allocation (b57d8cda)
- implement runtime bloom filter for hash join and TOAST chunk architecture (ARCH-TOAST-OUT-OF-ROW-CHUNKS-1, PERF-RUNTIME-BLOOM-FILTER-1) (1e9ec853)
- implement pragmatic superset with SET DIALECT, fix CTE deadlock and case/arithmetic fail-closed (d86a380d)
- implement PG ergonomics, session settings parity, and WiredTiger catalog self-healing (FEAT-PG-DOUBLE-COLON-CAST-ALL-1, FEAT-PG-SESSION-SETTINGS-PARITY-1) (91130302)
- harden validator gatekeeper with Round 2 semantic invariants (HAVING, div-by-zero, subquery wildcard arity, LIKE ESCAPE) (d2656a3f)
- resolve round 3 deep audit findings across validator, binder, and external sort decimal codec (f21cc3d6)
- enforce full upfront merge target-source validation and harden multi-join derived table binding (2fa3b17d)
- harden merge derived source schema derivation and fail-closed expression parsing (3739399a)
- propagate merge derived source open schema and enforce strict projection syntax (341551d5)
- expand multi-join subquery wildcards and unify spill integer codec (07c07cf0)
- harden differential fuzzing oracles and enforce 3VL error propagation (e85fe1cd)
- harden transaction manager lifecycle, prevent ephemeral orphan leaks, and enforce fail-closed savepoint rollback (ed16818c)
- expand extreme hardcore fuzzing and harden dual-engine parity (da13764b)
- resolve dual-engine secondary index parity and 64-bit precision defects (548d6e9e)
- add composite index and live pivot selection for full-spectrum fuzzing (491c4ade)
- implement 5-way duality fuzzing and resolve floating-point index precision defects (0953a37e)
- implement 8th session 5-dimension fuzzing and harden online DDL, collation, and subquery typing (dbb7c170)
- implement 9th session 5 frontier extreme dimensions fuzzing and resolve algebraic window/aggregate/derived defects (9e2cd985)
- implement 10th session 5 deep core extreme dimensions fuzzing and resolve CTE alias and transaction rollback defects (b1c0d195)
- implement 11th session 5 apex extreme dimensions fuzzing and resolve skiplist collation parity and concurrency sync defects (03c83ade)
- implement 12th session 5 zenith ultimate dimensions fuzzing and resolve conditional rollback and transaction manager sync defects (54d88287)
- implement 13th session 5 transcendental abyss dimensions fuzzing and resolve anti-join null duality defects (bf2c75f4)
- implement 14th session 5 uncharted precision dimensions fuzzing and resolve subquery grouping and stale tx defects (7b0709eb)
- execute 15th session grand finale 120s soak test and harden runner test isolation (73f291c1)
- implement cost-based min-card greedy join ordering for 10+ table queries (ec9e6725)
- implement T-SQL native ARITHABORT session options and achieve 100% SLT conformance (32b019c1)
- enforce savepoint stack limit (128) and session disconnect rollback timeout (1.5s) (3d4662f4)

### Fixed
- sanitize unescaped `@variable` names in changelog and release workflow (427ddac7)
- resolve live audit round 15 defects across where silent drop, savepoint ddl, and recursive cte (41c9fd31)
- resolve live audit round 16 defects and update consolidated audit whitepaper (9e6f8ce0)
- abort with port conflict warning instead of killing external processes (04dc376a)
- unify savepoint lifecycle in tx.Manager with LIFO storage and shadow catalog rollback (c6d62627)
- synchronize session close with active transactions and cursors to prevent C use-after-free (b1c2e618)
- propagate index errors and enforce statement-level atomic rollback across insert, update, and delete (8177ead5)
- expand GROUP BY mask to uint64 and prevent delimiter collisions via length-prefixed keys (2b49c0f8)
- remediate 8 post-release audit defects across engine, wire, and storage (dbbd797e)
- resolve 5 latent defects from live adversarial audit (3VL, null arithmetic, float-to-int cast, sequence overflow) (dfb02718)
- enforce statement-level savepoint rollback and trigger execution parity for MERGE (dda1d8a7)
- enforce fail-closed validation on empty or malformed WHERE in SELECT, UPDATE, DELETE (919a2db1)
- enforce fail-closed validation on empty or malformed SQL clauses (ORDER BY, GROUP BY, LIMIT, OFFSET, SET, VALUES, HAVING) (ad618ed1)
- delay index deletions until durable WAL commit to prevent concurrent unique key theft (a411487a)
- enforce parent row reference lock on non-PK foreign key validation with O(log N) index scan (09c7472e)
- release write locks and reference locks acquired after savepoint on RollbackTo (e95c5dcb)
- enforce durable commit before WAL hook and fail closed on replication gaps (b539d183)
- atomic WAL replay undo rollback and lock table during CreateIndex build (d43a85b0)
- release savepoint write locks, optimize non-pk fk lookup, and evict subscribers on demote (423de2b1)
- prevent copy double rollback pool corruption, resolve temp table in copy, and fix query context leak (e2ec2119)
- maintain table lock across DropIndex and verify truncate index clearance (0e1663c2)
- optimize cursor query routing and synchronize memengine walhook lsn (1a7c0703)
- guarantee mandatory flush on all query completion paths (b514fb5e)
- implement incremental packet flush and defer close on query streams (40bf6807)
- separate window and aggregate states, unify dml subquery validation, and support projection aliases (30c7a5fc)
- enforce values scope rules, validate subquery schemas, and check order/group by subquery arity (6a73df66)
- implement tri-state column resolution and closed vs open derived table schemas (4f69078d)
- enforce open schema uniqueness guard and parent scope shadowing prevention (7c02c921)
- support escaped bracket identifiers and dollar-quoted strings across lexer and tokenizer (e73ba5df)
- allow binary and numeric compatibility in CASE branches, restore default db per session prefix (6ca18291)
- enforce fail-closed integrity check on data file loss and prohibit silent empty table recreation (dd1fdfeb)
- support 2-arg set_config and transaction-local variables via is_local and SET LOCAL (84950075)
- resolve dual-audit findings for dotted settings, current_setting missing_ok, and legacy index migration (2a7d9c9d)
- support keyword-mapped types like TIME in CAST, CONVERT, and double-colon casting (58c9bf12)
- correct secondary index descending seek upper bound for unique nulls and non-unique keys (9c19b6f5)
- enforce EarlyAbortable on sort and join iterators, guarantee double-close safety, and join close errors (0bfa99d7)
- terminate TDS connection handler on query disconnect and fast-exit PG row writes on client EOF (29801539)
- resolve DDL rollback atomicity, sequence persistence, and concurrent DDL/DML data race (137b37e4)
- sanitize session cancellation state and ensure TxMgr rollback on connection reset (fc597e3f)
- synchronize bytecode caches on DDL and invalidate prepared statements (a66051f6)
- enforce short-circuit evaluation for CASE, COALESCE, and logical operators (f24ed2cd)
- suppress error packets on attention cancellation during in-tx prepared execution (d3f2ce68)
- guard CTE MAXRECURSION against literal contamination and enforce cooperative cancellation (5fe2713d)
- defend JSON DOM cache eviction slice bounds and enable array path mutation (e3eef7ab)
- track dropped events on subscriber buffer saturation, prevent outbox timer leak, and drain response bodies (5822c15e)
- implement decimal modulo arithmetic and grace unclosed LIKE bracket patterns (27fe94a2)
- guard future and negative LSN drift and prevent reconnect timer leaks (99b26fff)
- guard window frame negative offsets and partition null string collisions (75e0d0a9)
- reject corrupt hex literals and enforce MaxRowSize limit on binary values (79ece175)
- ensure trigger failure rolls back inserted rows and isolate pseudo-tables from child procedures (4d21960e)
- harden tokenizer with utf-8 rune decoding and identifier slicing bounds (3ee7a3d6)
- implement pgwire extended query error state machine and sync reset (527bf3a9)
- enforce atomic rollback and pre-restore snapshot on pitr failure (a37840c6)
- bound vdbe vm register allocation and add execution panic recovery (2fef18eb)
- resolve external review issues for merge, subquery arity, and open schemas (624ad08b)
- align floating point text formatting precision with storage value representation (fe6950c0)
- support psql table detail foreign key introspection in virtual catalog (e7548e27)
- isolate table detail foreign key introspection to dedicated virtual route (5293bd67)
- prevent simple CaseExpr matched NULL branches from falling through to ELSE (630eab14)
- align SQLite dialect division by zero and arithmetic bounds with SLT conformance (c252a896)
- purge isSQLite bypasses, enforce strict zero-division error, and preserve core query and storage optimizations (b57e9c2e)
- synchronize arithabort and xact_abort in Coordinator.SetSessionVar (d433d960)

### Performance
- expand active writers to 1024 shards with batch unlock and spin-yield (14725a7e)
- bypass intermediate Record maps in InsertRow via direct EncodeRowToBuffer (d81f5bc8)
- unify transaction-local zero-copy read cache across memengine and wiredtiger (758dbb3f)
- eliminate C.GoBytes heap allocations via sync.Pool tuple buffer pooling (214b4357)
- add integer key fast-path and column index pre-binding to HashJoinIterator (ce0e3745)
- add single integer key fast-path and string bypass to AggregateIterator (b8613354)
- add BatchInsertRows pipeline with pre-sorted secondary index maintenance (d8c6b6a9)
- accelerate GROUP BY and JOIN with uint64 slot hashing and zero-alloc (42e00811)
- push down column projections and transitive predicates to storage scans (8c5aacd3)
- implement vectorized primitive accumulator avoiding dynamic interface unboxing in aggregate loops (b3ea02b2)
- enforce small-table build side and chunk buffer pool in hash join (90edfd8b)
- implement cursor zero-copy buffer reuse and eliminate scan allocations (f3f51b59)
- implement flat array direct probe hash join for build tables <= 1000 rows (5bb09b94)
- implement Top-N heapsort fusion for bounded sort queries (b28422ff)
- implement storage-level scan-filter fusion for zero-allocation tuple rejection (2d8d3628)
- implement O(1) single-leaf B-Tree index seek for MIN and MAX aggregates (26483a86)
- implement join-aggregate operator fusion for flat array probe (eeb31dad)
- zero-allocation chunk merge pool in HashJoinIterator probe (e4c196f5)
- multi-slot prebound sort and index scan order bypass (75a83551)
- implement pgwire zero-copy row serialization and streaming chunk flush (1cfe23ac)
- implement binary spill codec and early-exit limit short-circuit (2df5f05a)
- replace MessagePack WAL frame codec with pure binary stream and isolate FK delete locks to achieve 900k+ tpmC (0167fdb1)
- tune default retry backoff to achieve 950k+ tpmC with 0.08% abort rate (7a34f1b9)
- bypass intermediate Record conversion in UpdateRow fast path and eliminate lock spin sleep (509564d9)
- implement level-0 backward pointer in memengine skiplist for zero-alloc IndexScanDesc (9ef5973a)
- add runtime min/max zone map pruning and verify zero-alloc scalar aggregation (a32f6c9b)
- optimize transaction-scoped cursor caching and eviction tuning (eefca82e)

### Documentation
- record windows standalone dynamic load and default engine unification (8e5e6086)
- reorder release highlights and detailed sections for v0.94.0 and v0.93.0 (19584bd5)
- register v0.95.0 core milestone tasks and architecture plan (a998631f)
- register all 4-module recommended actions under v0.95.0 milestone (ff6bce1f)
- document session-tx-cursor lifecycle and auto-close open cursors on tx termination (50619893)
- record post-release dual-ai adversarial cross-audit report (0c594ff4)
- establish OLAP engine acceleration and multi-core parallelism architecture plan (178d82ca)
- rename plan to complex query performance acceleration (dacc9e14)
- finalize lean complex query performance acceleration plan and register 1.0 sprint tasks (3ea91275)
- integrate Simplified Spill Hash Join into 1.0 complex query acceleration plan (2f648063)
- clarify SnapshotLSN contract as replication and metadata boundary without time-travel reads (c614545f)
- update changelog and tasks registry for round 18 concurrency and durability audit (5c13ed82)
- document dialect preference, window procs, int fast-paths, and remote cancel (1aeefbb6)
- document bulk insert pipeline, PGWire COPY streaming, and TDS BCP bulk loader (de93a6b9)
- update benchmark and migration guides with bulk ingestion pipeline (33d3b452)
- codify post-binder downstream ad-hoc if pruning policy (fc66965f)
- specify parallel scan worker formula as half of CPU count with min 1 and max 8 (7e1443fa)
- codify maxdop override hierarchy and complete binder milestone (a7939c29)
- sync cooperative instruction cancellation task as done (b653f00a)
- reorganize milestone v0.95.0 to include top 5 pre-1.0 priorities (f03b96bb)
- promote top 3 architecture priorities to milestone v0.96.0 (e43c5be5)
- establish milestone v0.97.0 for unified tuple protocol and pratt dml (20423c92)
- register Top-N Sort Fusion and Scan-Filter Fusion under v0.95.0 (decb2918)
- streamline v0.95.0 to 4 core performance fusion tasks and defer remaining to v0.97.0 (d393881f)
- pull milestone v0.99.0 forward to v0.98.0 (a2cfdc97)
- establish Bound AST and Dedicated Binder evolution plan and sprint tasks (38a5fc0c)
- advance SkipList backward pointer to v0.97.0 and register ART in v1.20.0 (ae600d0d)
- reorder Phase 5 and 6 to introduce BoundAST before subquery scopes (5ca3e06b)
- register performance fusion and min-max index seek tasks in v0.96.0 (1f4d897b)
- register Early-Exit LIMIT pushdown task in v0.96.0 (91cc8885)
- restore original v0.95.0 performance fusion tasks back to v0.95.0 (059fcd6b)
- establish rigorous testing plan and TDD protocol for tx module (e8d23781)
- integrate 7 enterprise tx verification areas and unify into Stages 1-6 (96a46573)
- promote 5 core architecture specifications to doc/internal and update indexes (db76640f)
- promote remaining Group A and B specifications to doc/internal and update indexes (7be47325)
- register TX-DDL-DEFERRED-TAIL-DROP-1 task to v0.95.0 milestone (cc4e57f2)
- remove speculative TX-DDL-DEFERRED-TAIL-DROP-1 task and adhere to Copy-and-Switch invariant (6d0ad904)
- formalize ADR for tail-only drop column transaction semantics in notes (b4659b27)
- add LionSQL to DuckDB Arrow CDC streaming HTAP architecture plan (c2b91b16)
- add Post-1.0 all-in-one HTAP solution architecture plan (7cb6968a)
- add Post-1.0 v1.1.0 VDBE hotpath golden sweet spot expansion plan (ac33be22)
- defer ad-hoc plan cache auto-parameterization to v1.99.0 (43307f93)
- add Sort and Hash Join micro performance acceleration plan and register sprint tasks (ded1610f)
- add Parallel Hash Join and Operator Fusion acceleration plan and register sprint tasks (edf8070a)
- document official docker release pipeline and wire tds mandatory flush guarantee (68ab2c92)
- sync completed tasks and register 4 micro performance enhancements (c5853271)
- sync FEAT-TRI-STATE-COLUMN-RESOLUTION-1 task to TASKS.md (6815ad9a)
- record OCC and WiredTiger performance root causes, remediation details, and final benchmark results (f037a909)
- document row lock wait dual-engine limitations and postpone to Post-1.0 (afd55336)
- codify pragmatic superset dialect architecture and semantic decisions (cc59f5ec)
- mark all SQL semantic and integrity validation tasks completed in v0.95.0 (6cd3249e)
- sync completed status for order by acceleration plan and bound ast deferral (5edb62b0)
- establish hot-path trio slot acceleration plan and complete task in sprint db (85a66c7d)
- mark ARCH-AST-ROUTING-REFACTORING-1 as DONE (e43bba46)
- mark FEAT-TRANSACTIONAL-OUTBOX-INPROCESS-1 as DONE (5b2c8682)
- mark FEAT-PRATT-DML-SUBQUERY-EXPANSION-1 as DONE (3ce65895)
- mark OLAP-CBO-HISTOGRAM-MCV-1 as DONE (f9aa2898)
- clarify architectural boundary between DPP and operator bloom filter (05e3f981)
- record WiredTiger 1-hour durability soak test completion and metrics (6d846c14)
- establish core 5 areas deep audit architecture plan and register sprint tasks (da173a14)
- integrate Dual-AI adversarial protocol and mandatory TDD Red-Green invariants into audit plan (8184c2e3)
- clarify in-session concurrent Antigravity and Claude dual audit execution (5a19a35e)
- register round 2 deep systems audit plan and sprint tasks (86e4ad44)
- finalize Round 2 4 core areas deep audit report with completion log (930b5605)
- register Round 3 4 core high-risk areas deep audit plan and tasks (a28e7cf2)
- finalize Round 3 4 core high-risk areas deep audit report with completion log (9a1b4585)
- establish Round 4 4 core high-risk systems deep audit plan (accf36cf)
- finalize Round 4 4 core high-risk systems deep audit report (89037894)
- register Round 5 4 core high-risk systems deep audit plan (d7a96cd8)
- finalize Round 5 4 core high-risk systems deep audit report (d91dbf4b)
- persist extreme hardcore fuzzing architecture and overhaul plan (45725a2d)
- document execution outcomes and achievements in hardcore fuzzing plan (7cefb3fa)
- add canonical date and verification environment metadata to hardcore fuzzing plan (584cd6dc)
- document extended 30s differential fuzzing process and cumulative 48k metrics (4dbd0a24)
- clarify initial detected defects vs final convergence in fuzzing metrics matrix (96059774)
- register Post-1.0 extreme query performance acceleration plan and sprint tasks (c1e62fc7)
- streamline Post-1.0 query performance plan and mark vectorized columnar spec-out (db4bf29b)
- re-sequence Post-1.0 query acceleration roadmap prioritizing spill join before parallel join (bd1a3ada)
- establish 10+ tables join CBO greedy architecture plan and sprint task (61dc6491)
- establish official v0.95.0 release notes in Korean and English (14932dee)
- establish v0.95.0 pre-release consolidated audit report (b187f5f2)
- establish essay on mechanical gates and trust in the AI engineering era (8b9576e8)
- relocate trust-the-gates article to notes/articles and prune obsolete 5.3M plan (99dd9f73)
- persist post-1.0 core modules refinement plan (bb0a6e45)
- consolidate post-1.0 core refinement and performance plans into unified master plan (cf48637d)
- fast-track TX-SAVEPOINT-BOUND-1 and TX-SESSION-TIMEOUT-1 to v0.96.0 (607f7b3f)
- mark over-engineered tasks as spec-out in post-1.0 master plan (e1f7ac5d)
- align bullet indentation and preserve original content for spec-out items in post-1.0 master plan (073adec1)
- spec-out full volcano bound ast direct connection and substitute lightweight operator slot pre-resolve task (065fb65d)
- register filter iterator in-place ast slot resolution candidate for post-1.0 (c5a365dc)
- revive simplified spill hash join as post-1.0 oom safety net candidate (2b9b24dc)
- unify xact_abort and session state refactoring into comprehensive plan (5334e31e)
- add full codebase modular refactoring master plan (ee47295e)
- reflect spec-out decision on phase 4 bound ast direct connection (8e8d9fcd)
- correct exaggerated TPS claim in phase 5 with accurate engineering facts (d8378f4b)
- spec-out phase 5 positional tuplestream based on low ROI and breaking risk (11399555)
- freeze modular refactoring to post-1.0 and add performance analysis (39b83af1)
- add detailed performance precautions and designate phase 1 as sole viable post-1.0 candidate (4442ce33)
- move completed code review and refactoring ledgers to notes/archive and clean root (55a33434)
- update v0.95.0 consolidated audit report with latest commit delta and 39 resolved items (7e765778)
- register REFAC-SESSION-SYNTHESIZED-OPTIONS-1 to v0.96.0 milestone (a51db4e5)
- update v0.95.0 audit report commit delta to 276 commits (43d2d999)

### Changed
- record v0.94.0 official benchmark suite run and fix server flag (82f72ff5)
- reschedule non-critical architecture tasks from v0.95.0 to v0.99.0 (63a22b2e)
- pull 3 connection and DDL tasks into v0.95.0 (90e672ee)
- register refactoring tasks for v0.95.0 and v0.96.0 (cd5d585a)
- cancel REFAC-STORAGE-ROW-LOCK-MANAGER-1 and document SPEC_OUT rationale (25f790b7)
- pull PERF-WT-ARENA-SLAB-DECODE-1 into v0.95.0 milestone (29ebbe28)
- cancel REFAC-STORAGE-INDEX-CODEC-1 and document SPEC_OUT rationale (83c94130)
- unify session reset into coordinator ResetSessionWithOptions single entrypoint (cc03c5cd)
- centralize select scope validation and fix join/conflict binder edge cases (dc7e5d64)
- modularize DML validator and enforce system catalog view write protection (982c9ddd)
- ci(release): incorporate 32-worker chaos stress and tx rigor into release gate 1.2 (bdd8a378)
- ci(release): streamline release gates into fail-fast correctness durability performance order (3818892a)
- register and relocate micro-performance and protocol ergonomics tasks to v0.95.0 sprint (aa30781b)
- record completion of 50-round crash test and MIN/MAX index seek (be7a399a)
- realign milestones (move completed tasks to v0.95 and PG parity tasks to v0.96) (b422cb9a)
- postpone PERF-EXEC-VECTORIZED-BATCH-1 to Post-1.0 per architectural decision (7155a78b)
- postpone standalone CDC socket outbox and storage byte fusion scan to Post-1.0 (14b48157)
- extract common ForeignKeyEngine and unify FK validation and cascade across engines (49281160)
- unify Swiss-Table task into Post-1.0 Flat Hash Join (74ee5526)
- defer EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1 to Post-1.0 (d811ea51)
- add proactive regression suites for decimal spill, merge upfront validation, and derived subqueries (0715763d)
- add in-memory quicksort benchmarks for 10k and 100k tuples (87053ea9)
- register Post-1.0 DPhyp join enumeration research task (a6923306)
- calibrate gate 5 passing suites assertion threshold to 850 following fail-closed audit tightening (e887c5ce)
- revert(eval,validator): remove SQLite dialect bypasses and restore Fail-Closed arithmetic bounds (3058819c)
- promote XACT_ABORT to first-class citizen in pkg/tx and client session (d541652e)
- promote system registers, transaction options and arithabort to first-class fields (8c5d9216)
- align parser test directives with DefaultParseOptions target dialects (99a497e2)
- ci(fuzz): incorporate 5s dual-engine fuzzing into release gate 3 and establish 15m nightly fuzz workflow (e2733fa8)

### Refactored
- promote session system registers, transaction options, and arithabort to first-class citizens (`REFAC-SESSION-SYSTEM-REGISTERS-AND-TX-OPTIONS-1`):
  - promote T-SQL system registers (`@@ROWCOUNT`, `@@IDENTITY`, `SCOPE_IDENTITY()`, `@@ERROR`, `@@FETCH_STATUS`) from generic string map `cs.Vars` into strongly-typed `cs.sysRegs` (`SystemRegisters` struct) with dedicated thread-safe accessors (`SetIdentity`, `SetRowsAffected`, `SetLastError`, `SetFetchStatus`), while maintaining seamless synchronization with `cs.Vars` for 100% backward compatibility
  - unify `transaction_read_only` and `transaction_isolation` inside `pkg/tx` (`tx.Manager.readOnly`, `tx.Manager.isolation`, `tx.Context.Opts`), making `tx.Manager` the single source of truth (SSOT) for transaction options across explicit and autocommit transactions
  - convert `SET ARITHABORT` into a strongly-typed boolean field `cs.arithAbort` (default `true`) with thread-safe accessors (`IsArithAbortOff`, `IsArithAbort`, `SetArithAbort`), eliminating hash-table parsing overhead on division and arithmetic hot paths
  - add dedicated unit test suites `TestFirstClassSessionRegisters_*` in `pkg/engine` and `TestTxManager_ReadOnlyAndIsolation_FirstClassPolicy` in `pkg/tx`, passing 100% under Go race detector with 0 data races

### Added
- implement native T-SQL `SET ARITHABORT` & `SET ANSI_WARNINGS` session semantics and achieve 100% SQLLogicTest conformance (`TEST-TSQL-ARITHABORT-SLT-1`):
  - support standard Microsoft SQL Server `SET ARITHABORT OFF` and `SET ANSI_WARNINGS OFF` session options across Coordinator sessions, query planner, Volcano execution engine, and VDBE runtime virtual machine
  - enforce strict fail-fast division by zero error (SQLSTATE 22012) and Msg 8115 arithmetic overflow error on default sessions (`ARITHABORT ON`), while returning `NULL` under tolerant session mode (`ARITHABORT OFF`) without ad-hoc dialect bypasses or SQLite-specific branches
  - wire `Coordinator.SetSessionVar` to auto-instantiate sessions if uninitialized, guaranteeing session configuration persistence across client invocations
  - configure SQLLogicTest runner (`cmd/sqllogictest`) with `SET ARITHABORT OFF; SET ANSI_WARNINGS OFF;` and default target tags `postgresql,mssql,lionsql`, achieving 100% PASS across all 90 canonical SLT test files (380,184 queries executed, 0 failures)
  - add comprehensive unit tests in `pkg/engine/arithabort_test.go` covering default fail-fast abortion, NULL return under tolerant mode, and dynamic state restoration
- implement Cost-Based Min-Card Greedy join ordering for 10+ table queries in `pkg/planner/planner.go` (`CBO-GREEDY-JOIN-MIN-CARD-1`):
  - optimize join order search for queries exceeding `MaxJoinDPThreshold` (6 joins / 7+ tables) by evaluating candidate join `TotalCost` and intermediate row cardinality in `optimizeJoinOrderGreedy`
  - eliminate arbitrary slice-order selection and Cartesian explosion on large relational queries, ensuring small and selective tables are prioritized ahead of massive fact tables
  - maintain deterministic $O(N^2)$ planning latency (<20µs for 15+ tables) and add comprehensive 10-table CBO test in `pkg/planner/cbo_join_test.go`
- execute 15th session Grand Finale 120s full-spectrum soak test, harden runner session isolation, and achieve 1.0-GA engine conformance sign-off (`SPEC-FUZZ-EXTREME-HARDCORE-15`):
  - execute 120-second 8-worker full-spectrum soak test evaluating 39,228 queries across 1,701 tables at 325.7 QPS with 0 discrepancies and 0 data races, achieving 100% convergence across all 15 hardcore dimensions
  - harden speckit runner test isolation and cross-engine synchronization in `pkg/speckit/runner/runner.go`:
    - sanitize worker session state between table lifecycles by explicitly resetting transaction isolation levels to `READ COMMITTED` and rolling back any active storage transactions via `TxMgr.Rollback()` and `ActiveStorageTx(nil)`
    - safely roll back concurrency conflict chaos transactions (OCC race, snapshot isolation uncommitted reads, 3-way circular deadlocks, retry loops) to prevent untracked state mutations or non-deterministic commit divergences between MemEngine and WiredTiger
    - record bulk split inserts into tracked DML history (`allDMLs`) for faithful test reproducibility
  - conclude cumulative 15-session hardcore specification fuzzing milestone: 336,651 queries evaluated across 14,810 table topologies at 406.5 QPS average, with all 32 deep engine edge defects remediated and verified under Go race detector, formally signing off on 1.0-GA algebraic integrity and multi-engine parity
- implement 14th session 5 Uncharted Precision Dimensions fuzzing and resolve subquery grouping, scalar projection, and stale transaction defects (`SPEC-FUZZ-EXTREME-HARDCORE-14`):
  - Dimension 1 (Quantified Comparison ALL/ANY vs Aggregation Duality): synthesize and evaluate quantified comparison predicates (`col < ANY (SELECT ...)` / `col > ALL (SELECT ...)`) against aggregate subquery equivalents under empty-set and 3VL NULL semantics
  - Dimension 2 (Window FIRST_VALUE Frame Sliding Duality): evaluate `FIRST_VALUE(val) OVER (ORDER BY id ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)` against correlated scalar `TOP 1` subqueries and scalar subqueries nested inside projection expressions (`COALESCE`)
  - Dimension 3 (Multi-CTE Dependent Chain vs Nested Derived Tables Duality): evaluate chained multi-CTE pipelines (`WITH cte1 AS (...), cte2 AS (...)`) against equivalent nested derived tables (`FROM (SELECT ... FROM (...))`)
  - Dimension 4 (Dynamic Isolation Level Transition Chaos): dynamically transition session isolation levels across `SNAPSHOT` and `READ COMMITTED` during concurrent worker transactions, asserting clean session context restoration
  - Dimension 5 (Model B Logical 3-Tier Composite Identifiers Duality): evaluate 3-tier qualified identifiers (`[SalesDB].[dbo].[table]`) against bare table identifiers across single unified catalog routing
  - resolve subquery grouping and scalar subquery false-positive matching defects in `pkg/sqlutil/tokenizer.go` (`FindAllQueryLevelKeywords`, `HasSuffixKeyword`, `HasAnySuffixKeyword`) and `pkg/engine/sqlexec_explain.go` (`findSubqueryFromKind`): traverse grouping parentheses (`(EXISTS ...)` / `(col < ANY ...)`) at query level while preventing `subqueryKindScalar` from incorrectly executing subqueries preceded by `EXISTS`, `IN`, `ALL`, `ANY`, `SOME`, `FROM`, or `JOIN` as scalar subqueries (preventing `Msg 512, Subquery returned more than 1 value`)
  - resolve projection scalar subquery boundary defect in `pkg/engine/sqlexec_explain.go` and `pkg/sqlutil/tokenizer.go`: ensure enclosing function argument parentheses (`COALESCE((SELECT ...), 0)`) are not mistakenly classified as subqueries, properly isolating inner scalar subqueries
  - resolve stale transaction leakage in `pkg/storage/memengine/tx.go`, `pkg/storage/wiredtiger/wt_engine.go`, `pkg/engine/session.go` (`ClientSession.Tx`), and `pkg/tx/manager.go` (`Manager.ActiveStorageTx`): implement `IsClosed() bool` across storage transaction wrappers and auto-prune closed storage transactions, preventing subsequent queries from encountering `ErrTxClosed` ("transaction is already closed")
  - add permanent regression test suite `TestSpecDefect_Session14_*` in `test/spec_defects/spec_defect_session14_uncharted_test.go`
  - achieve 100% full-spectrum convergence across 19,474 queries in 60s 8-worker session with 0 discrepancies (cumulative 297,423 hardcore queries and 13,109 table topologies verified across 14 sessions)
- implement 13th session 5 Transcendental Abyss Dimensions fuzzing and resolve anti-join null duality and window offset defects (`SPEC-FUZZ-EXTREME-HARDCORE-13`):
  - Dimension 1 (Anti-Semi-Join Elimination vs Left Outer Join Duality): synthesize and evaluate Left Outer Join with `WHERE t2.id IS NULL` against correlated `WHERE NOT EXISTS (SELECT 1 FROM t2 WHERE t2.t1_id = t1.id)`
  - Dimension 2 (3VL COALESCE / NULLIF vs CASE WHEN Expression Duality): evaluate 3-valued logic equivalence between `COALESCE(c1, -999)` / `NULLIF(c2, 0)` and explicit `CASE WHEN` branching
  - Dimension 3 (Window LAG / LEAD vs Correlated Reverse Offset Subquery Duality): synthesize window `LAG(c1)` / `LEAD(c1)` against scalar correlated `TOP 1` subqueries with reverse ordering under NULL value and boundary conditions
  - Dimension 4 (FULL OUTER JOIN vs Set UNION of LEFT and RIGHT OUTER JOIN Duality): evaluate `t1 FULL OUTER JOIN t2` against equivalent `(SELECT ... LEFT JOIN ...) UNION (SELECT ... RIGHT JOIN ...)`
  - Dimension 5 (Cascading Multi-Level Savepoints Partial Rollback Chaos): synthesize 2-level cascading savepoints (`sp_lvl1`, `sp_lvl2`) with nested rollbacks and partial commits across transactions
  - resolve relational ANTI join defect in `pkg/execution/join.go`, `pkg/planner/decorrelate.go`, `pkg/planner/planner.go`, `pkg/planner/pushdown.go`, `pkg/engine/sqlexec_select.go`, and `pkg/engine/sqlexec_eval.go`: decouple standard relational `ANTI` join (`NOT EXISTS`) from 3VL null-aware `ANTI_NULL_AWARE` (`NOT IN`), ensuring standard ANTI joins do not suppress rows when the right table contains NULL join keys
  - resolve window LAG/LEAD duality asymmetry in `pkg/speckit/grammar/query.go` by removing default fallback values, ensuring consistent NULL return on boundary offsets and existing NULL rows
  - add permanent regression test suite `TestSpecDefect_Session13_*` in `test/spec_defects/spec_defect_session13_transcendental_test.go`
  - achieve 100% full-spectrum convergence across 19,475 queries in 60s 8-worker session with 0 discrepancies (cumulative 277,949 hardcore queries and 12,230 table topologies verified across 13 sessions)
- implement 12th session 5 Zenith Ultimate Dimensions fuzzing and resolve conditional rollback and transaction manager sync defects (`SPEC-FUZZ-EXTREME-HARDCORE-6`):
  - Dimension 1 (Window Ranking vs Correlated Subquery Duality): synthesize and evaluate window ranking functions (`RANK()`, `DENSE_RANK()`) against equivalent correlated count subqueries (`COUNT(DISTINCT ...)`, `1 + COUNT(*)`), verifying tie ranking semantics
  - Dimension 2 (Nested Multi-Way Join vs Multi-Level Correlated Semi-Join Duality): evaluate 3-table nested foreign-key hierarchy semi-joins (`WHERE EXISTS (SELECT ... EXISTS (SELECT ...)))`) against 3-way inner joins with duplicate elimination
  - Dimension 3 (Conditional Aggregation Matrix Transposition Duality): synthesize single-scan `GROUP BY` with conditional `CASE WHEN` aggregation against multiple correlated scalar subqueries over distinct partitions
  - Dimension 4 (Snapshot Range Non-Interference Duality): assert zero phantom rows under Snapshot Isolation when concurrent sessions insert within range $[X, Y]$ while a snapshot transaction repeats range predicates
  - Dimension 5 (Composite Order-By Spill & Reverse Iteration Duality): evaluate multi-column sorting (`ORDER BY c1 ASC, c2 DESC, id ASC`) against nested derived table re-ordering across asymmetric secondary index topologies
  - resolve Msg 3930 false abort of `IF @@TRANCOUNT > 0 ROLLBACK` in `pkg/engine/query_utils.go` (`IsRollbackOrResetQuery`) and `pkg/proc/bytecode.go` (`Program.HasOp`), allowing error handlers and cleanup routines to heal uncommittable transactions (`XACT_STATE = -1` / `IsTxFailed() = true`)
  - synchronize VDBE VM `OpTxRollback` execution with session transaction manager in `pkg/proc/runtime/vm.go` (`ExecutionResult.TranCount`) and `pkg/engine/session.go` (`ExecuteProgram`), ensuring `cs.TxMgr.Rollback()`, `cs.ClearTxFailed()`, and `cs.ResetTranCount()` are deterministically called when transactions complete inside anonymous blocks or procedures
  - guard derived table projections in `GenerateCompositeSortDualityPair` (`pkg/speckit/grammar/query.go`) against duplicate column names on schemas with $< 3$ columns
  - add hermetic unit regression test `TestConditionalRollback_ClearsFailedTransactionState` in `pkg/engine/conditional_rollback_test.go`
  - achieve 100% full-spectrum convergence across 20,227 queries in 60s 8-worker session with 0 discrepancies (cumulative 258,474 hardcore queries and 11,364 table topologies verified across 12 sessions)
- implement 11th session 5 Apex Extreme Dimensions fuzzing and resolve SkipList collation parity and concurrency sync defects (`SPEC-FUZZ-EXTREME-HARDCORE-5`):
  - Dimension 1 (Set Operations Duality): synthesize and evaluate relational set operations (`EXCEPT`, `INTERSECT`, `UNION`) against equivalent relational algebra subquery formulations (`NOT IN`, `IN`, `UNION ALL + DISTINCT`)
  - Dimension 2 (De Morgan's Laws in 3VL Kleene Logic Duality): verify De Morgan's duality $\neg (A \land B) \equiv (\neg A \lor \neg B)$ and $\neg (A \lor B) \equiv (\neg A \land \neg B)$ under 3VL `UNKNOWN`/`NULL` truth conditions
  - Dimension 3 (Nested Derived Bidirectional TOP Duality): evaluate 3-level nested bidirectional TOP ordering buffers (`TOP K ... ORDER BY id DESC` over inner `TOP M ... ORDER BY id ASC`) against direct TOP bounds
  - Dimension 4 (Optimistic Concurrency Retry Resilience Duality): synthesize concurrent multi-worker transaction conflicts with exponential backoff retry loops, verifying eventual commit atomicity and recording finalized DMLs to `allDMLs`
  - Dimension 5 (Equi-Join vs Correlated Semi-Join Duality): evaluate correlated semi-joins (`WHERE EXISTS (SELECT 1 FROM t2 ...)`) against equivalent equi-joins with duplicate elimination (`SELECT DISTINCT t1.* FROM t1 JOIN t2 ...`)
  - resolve SkipList collation parity defect in `pkg/storage/memengine/skiplist.go` and `pkg/storage/engine.go` by unifying string equality (`Equal`) to case-insensitive folding (`strings.EqualFold`) and aligning SkipList node matching strictly with `Compare == 0`, preventing orphan secondary index keys when updating case-variant strings (`'A'` vs `'a'`)
  - add hermetic unit regression test `TestSkipList_CaseInsensitiveCollationDeduplicationAndDelete` in `pkg/storage/memengine/skiplist_test.go`
  - achieve 100% full-spectrum convergence across 19,243 queries in 60s 8-worker session with 0 discrepancies (cumulative 238,247 hardcore queries and 10,499 table topologies verified)
- implement 10th session 5 Deep Core Extreme Dimensions fuzzing and resolve CTE alias replacement/deadlock rollback defects (`SPEC-FUZZ-EXTREME-HARDCORE-4`):
  - Dimension 1 (Multi-Session Deadlock & Concurrency Conflict): induce 3-way transaction lock cycles ($T_1 \to R_1 \to R_2$, $T_2 \to R_2 \to R_3$, $T_3 \to R_3 \to R_1$) across concurrent worker sessions, validating victim abort recovery and surviving transaction atomicity
  - Dimension 2 (Multi-Column Recursive Fibonacci CTE Duality): evaluate multi-column recursive CTE state tracking (`b, a + b`) against closed-form Fibonacci constants
  - Dimension 3 (Massive Bulk Splits & Tower Elevation Stress): inject high-density bulk random/reverse datasets inducing WiredTiger 32KB leaf page splits and In-Memory OCC SkipList tower elevations while maintaining bit-level secondary index parity
  - Dimension 4 (Sliding Window Running Total Duality): synthesize and evaluate sliding window running totals (`SUM(...) OVER (ORDER BY id ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)`) against equivalent correlated subqueries
  - Dimension 5 (DDL Rollback & Savepoint State Recovery): verify schema evolution and savepoint rollback lifecycle under concurrent mutation chaos
  - guard projection column alias definitions from false CTE name replacement in `replaceIdentOutsideQuotes` (`pkg/engine/sqlexec_explain.go`) via `isPrecededByAs`, preventing column name corruption (e.g. `AS fib` corrupted to `AS #__cte_Fib_1`)
  - enforce proactive session transaction rollback (`IF @@TRANCOUNT > 0 ROLLBACK;`) and sub-session closure across worker loops, eliminating uncommitted transaction leakage and `Msg 3930` cascade aborts
  - achieve 100% full-spectrum convergence across 19,426 queries in 60s 8-worker session with 0 discrepancies (cumulative 219,004 hardcore queries and 9,651 table topologies verified)
- implement 9th session 5 Frontier Extreme Dimensions fuzzing and resolve window/aggregate/derived/trailing-space defects (`SPEC-FUZZ-EXTREME-HARDCORE-3`):
  - Frontier Dimension 1 (TOAST & LOB 8,060B Boundary Duality): synthesize and inject up to 8.2KB `VARCHAR(MAX)` payloads crossing Invariant 13 8,060B inline storage limits, verifying off-page reference integrity and logical row limits
  - Frontier Dimension 2 (Window Function vs Relational Algebra Group-By Join Duality): synthesize and evaluate window aggregates (`SUM(...) OVER (PARTITION BY ...)`) against equivalent relational join with aggregation $R \bowtie (\gamma_{P, f(A)}(R))$
  - Frontier Dimension 3 (Recursive CTE vs Constant Series Duality): synthesize and verify recursive CTE series generation (`WITH cte AS (...) SELECT SUM(n)`) against closed-form arithmetic sum $K(K+1)/2$
  - Frontier Dimension 4 (Snapshot Isolation & Non-Blocking Read Duality): evaluate cross-session uncommitted mutation isolation under Snapshot Isolation / Read Committed (Invariant 3) with zero dirty reads and zero phantoms
  - Frontier Dimension 5 (Complex Collation & Trailing Space Predicate Duality): evaluate multilingual UTF-8 and trailing space predicates under SQL Server CI_AS semantics
  - implement `sumAccumulator` in `pkg/execution/window.go` preserving exact `int64` and `storage.Decimal` types, preventing float conversion and precision loss on integers $> 2^{53}$
  - add defensive boundary check `s >= float64(math.MinInt64) && s <= float64(math.MaxInt64)` in `pkg/execution/aggregate.go` prior to `math.Trunc(s)` casting, preventing catastrophic float overflow and clamping to `math.MaxInt64`
  - promote derived table column types across all rows based on SQL type precedence (`Float > Decimal > Int`) in `pkg/engine/sqlexec_derived.go`, eliminating premature first-row break and preventing float truncation to integer
  - enforce trailing-space trimming (`strings.TrimRight(strings.ToLower(s), " ")`) in `DeduplicateRows` and `DeduplicateRowsAndValues` (`pkg/sqlutil/dedup.go`), establishing 100% algebraic parity with SQL Server PADSPACE semantics and `COUNT(DISTINCT)`
  - achieve 100% full-spectrum convergence across 10,815 queries in 60s 8-worker session with 0 discrepancies (cumulative 199,578 hardcore queries and 8,776 table topologies verified)
- implement 8th session Next-Gen 5 Extreme Dimensions fuzzing and resolve storage/transaction/algebraic defects (`SPEC-FUZZ-EXTREME-HARDCORE-2`):
  - Dimension 1 (Online Schema Evolution Duality): implement `reencodeTableRowsLocked` in WiredTiger `AlterTable` (`pkg/storage/wiredtiger/wt_engine.go`), immediately re-encoding existing on-disk records upon tail column DROP to truncate dead column bytes and eliminate slot recycling collisions with subsequent `ADD COLUMN`
  - Dimension 2 (Nested Savepoint Partial Rollback Duality): synthesize and verify nested savepoint DML sequences (`SAVE TRANSACTION` / `ROLLBACK TRANSACTION`) across both storage engines with zero orphan index entries
  - Dimension 3 (Algebraic Aggregation Duality): enforce case-insensitive string folding in `DeduplicateRows` and `DeduplicateRowsAndValues` (`pkg/sqlutil/dedup.go`) matching SQL Server CI collation and eliminating `SELECT DISTINCT` vs `GROUP BY` row count divergences
  - preserve `TypeDecimal` fidelity in derived table schema generation (`pkg/engine/sqlexec_derived.go`), preventing numeric strings from degrading to `VARCHAR` and ensuring correct numerical ordering in outer query `ORDER BY`
  - add `TypeDateTime` parsing support in `ParseLiteralDefault` (`pkg/storage/literal.go`), ensuring quoted string defaults return `DateTimeValue` with full `time.Time` fidelity across all storage engines
  - normalize `bool` values in `oracle.normalizeVal` (`pkg/speckit/oracle/dualengine.go`), eliminating representation divergence between boolean types and `BIT` 0/1 integers
  - Dimension 4 (Concurrent OCC Conflict Duality): interleave concurrent write-write transaction conflicts on identical row keys, validating deterministic serialization failures and rollback recovery
  - Dimension 5 (Crash & Reopen Duality): verify WiredTiger runtime close and reopen parity against in-memory OCC state
  - achieve 100% full-spectrum convergence across 10,918 queries in 60s 8-worker session with 0 discrepancies (cumulative 188,763 hardcore queries and 8,299 table topologies verified)
- expand extreme hardcore differential fuzzing and harden cross-engine parity across In-Memory OCC and WiredTiger (`SPEC-FUZZ-EXTREME-HARDCORE-1`):
  - resolve 64-bit BIGINT comparison precision loss in `CompareValuesCS` via `toExactInt64` exact integer comparison layer, preventing `float64` 53-bit mantissa rounding errors on integers $> 2^{53}$ (e.g. `9223372036854775806 >= 9223372036854775807`)
  - protect SQL Server maximum boundary year 9999 DATETIME fidelity across `tuple.go`, `memengine/flat_record.go`, and `sort.go` by transitioning physical storage serialization and external sort spill encoding from `UnixNano()` to `UnixMicro()`, eliminating int64 overflow past year 2262
  - implement symmetrical DATETIME vs ISO/SQL string parsing comparison in `CompareValuesCS` using `storage.ParseDateTime`, eliminating table scan vs index scan format divergences
  - replace context-blind `strings.Trim(..., "'\"")` in `pkg/planner/bounds.go` with `sqlutil.UnquoteSQLString`, preventing escaped quote truncation (`''''` -> `""`, `'''--'` -> `"--"`) and protecting `'null'` string literals from false SQL NULL coercion
  - add asymmetric secondary index tracking to `oracle.Discrepancy` and automatic TDD replay generation in `minimizer.go`
  - eliminate data race on `res.OracleExecuted` in `speckit/runner` by initializing oracle execution mode prior to worker dispatch
  - eliminate float truncation in `SortIterator.toInt64Fast` single-integer path, ensuring floats between -1.0 and 1.0 sort with full precision
  - fix `singleIntKey` ASC/DESC NULL ordering in `SortIterator`, ensuring NULLS FIRST on ASC and NULLS LAST on DESC matching SQL Server standards
  - implement deterministic raw-byte tie-breaking for collation-equal trailing space strings in `SortIterator`, eliminating ordering divergences between sequential table scans and B-Tree index scans
  - enforce `TypeBool` normalization via `BoolValueFromAny` in `ValidateAndNormalizeValue`, preventing secondary index key format mismatches (`false` vs `8000000000000000`) and duplicate key errors in WiredTiger
  - resolve WiredTiger negative float UPDATE truncation to 0 via AST unary minus constant folding, fast-path evaluation, and tuple codec coercion
  - enforce commutative 3VL Kleene logic in `TokenAnd` and `TokenOr` within Volcano execution evaluation, ensuring `(true OR err)` and `(err OR true)` evaluate consistently to true
  - eliminate data race between concurrent `CreateIndex` and DML in `memengine` by utilizing RLock-protected `SnapshotSchema()`
  - support composite asymmetric secondary index (`c1, c2`) creation and live pivot selection in `speckit/runner`
  - evaluate 40,497 hardcore differential queries in 60s session across 8 concurrent workers, AST depth 6, and all 4 oracles (NoREC, TLP, PQS, DualEngine) with 0 discrepancies (cumulative 89,133 hardcore queries verified)
  - architect and implement 5-Way Duality Variations in speckit fuzzing engine (`pkg/speckit/runner`, `pkg/speckit/grammar`, `pkg/speckit/oracle`):
    - Duality 1 (Target Inversion): dynamically invert secondary indexing between MemEngine (35%), WiredTiger (35%), and dual asymmetric indexing (30%)
    - Duality 2 (Timing Duality): cross-evaluate Pre-DML incremental index maintenance against Post-DML bulk index construction
    - Duality 3 (Direction Duality): pit ASC (`cursor.Next()`) forward traversal against DESC (`cursor.Prev()`) reverse traversal
    - Duality 4 (Density & Covering Duality): alternate between single-column, composite (`c1, c2`), and covering (`c1 INCLUDE (c2)`) indexing
    - Duality 5 (Algebraic Query Duality): synthesize and evaluate mathematically equivalent `IN` vs `EXISTS` subqueries via dedicated `Algebraic` oracle (`pkg/speckit/oracle/algebraic.go`)
  - enforce strict IEEE-754 semantics in `CompareFloatEpsilon` (`pkg/storage/coerce.go`) and `Value.Equal` (`pkg/storage/engine.go`), eliminating arbitrary `1e-9` epsilon heuristics and restoring SkipList strict weak ordering and identity between `Equal` and `Compare == 0`
  - preserve full floating-point scientific notation and sub-micro precision in `TypeFloat.String()` via `strconv.FormatFloat(v.FVal, 'g', -1, 64)`, eliminating truncation to `0.000000`
  - achieve 100% full-spectrum convergence across 43,913 queries in 60s 8-worker session with 0 discrepancies (cumulative 177,845 hardcore queries and 7,823 table topologies verified)
- harden differential fuzzing engine (`cmd/spec_fuzz`, `pkg/speckit`) and achieve 0 discrepancies across 440,000+ queries (NoREC, TLP, PQS, DualEngine) at 14,700 QPS (`FEAT-SPECKIT-FUZZING-HARDENING-1`):
  - propagate runtime evaluation errors (e.g. `Msg 8115` arithmetic overflow) through `AggregateIterator.accumulateTuple`, achieving 100% error parity between `WHERE` filters and aggregate projections
  - implement fully commutative Three-Valued Logic (3VL) error propagation across `AND` and `OR` binary operators in both Volcano tuple evaluation (`pkg/execution/eval.go`) and AST row evaluation (`pkg/proc/eval.go`)
  - propagate condition evaluation errors in `proc.CaseExpr` and `proc.IIF` without silent swallowing
  - ensure deterministic table cleanup across both coordinators in DualEngine fuzzing worker loops preventing cross-iteration catalog leakage
  - implement dedicated DualEngine TDD test generator in `pkg/speckit/minimizer`
  - add `//go:build cgo && wiredtiger` build tags to WiredTiger foreign key adapters and lock regression tests for hermetic pure Go compilation parity
- expand multi-table `JOIN` wildcards (`SELECT *`) in `DeriveSubquerySchema` when all joined relations exist in catalog, maintaining closed schema integrity and rejecting ghost columns upfront across `SELECT` and `MERGE` (`AUDIT-STABILIZATION-ROUND3-3`)
- unify external sort spill codec across all signed and unsigned integer types (`int8`, `int16`, `int32`, `int64`, `int`, `uint8`, `uint16`, `uint32`, `uint64`, `uint`) and `storage.Value`, eliminating sorting discrepancies between in-memory sort and disk spill runs
- record exact physical file bytes (`stat.Size()`) into `SortIterator.SpillBytes()` reflecting true temporary disk run I/O
- propagate `isOpen` dynamic schema state from `DeriveSubquerySchema` into `TableScope.RegisterWithOpen` in `MERGE USING (SELECT ...) AS s` preventing false column rejections on open wildcard subqueries (`AUDIT-STABILIZATION-ROUND3-2`)
- enforce fail-closed syntax error rejection on trailing commas in SELECT projection lists preventing silent truncation across subqueries and DML statements
- verify deterministic external sort multi-run spill and k-way heap merge exact scale preservation across varying scales and high-precision Decimals
- resolve Round 3 deep audit findings across Validator gatekeeper, Binder, and Execution engine (`AUDIT-STABILIZATION-ROUND3-1`):
  - enforce literal zero division/modulo checks uniformly across `WHERE`, `HAVING`, `JOIN ON`, and `GROUP BY` expressions (`SQLSTATE 22012`)
  - calculate true subquery output arity across `JOIN` additions and derived table expansions during wildcard checking (`SQLSTATE 42601`)
  - support multi-byte Unicode characters in `LIKE ... ESCAPE` via `utf8.RuneCountInString` (`SQLSTATE 22019 / 2200C`)
  - enforce strict Table Column Primacy in `HAVING` and `GROUP BY` preventing unaggregated table columns from incorrectly resolving to projection aliases (`SQLSTATE 42803`)
  - support qualified column identifiers (`users.age`) and correlated subquery scopes referencing target table in DML `UPDATE` and `DELETE`
  - add upfront validation of `MERGE` clauses against target and source schemas to fail-closed on non-existent columns (in `ON`, `WHEN [NOT] MATCHED AND`, `UPDATE SET`, and `INSERT VALUES`) even when 0 rows match
  - derive dynamic source schema for derived subqueries in `MERGE USING (SELECT ...) AS s` via `DeriveSubquerySchema`, ensuring upfront scope validation across subquery projections
  - harden `MERGE` expression parsing with strict fail-closed rejection on parser errors, empty expressions, and unexpected trailing tokens
  - enforce fail-closed error handling on `TableScope.Register` in `MERGE` statement setup preventing silent alias collision
  - verify physical tuple generation and projection alignment across 3-table multi-join topologies with multiple derived tables in execution engine
  - verify Decimal scale preservation and multi-run spill stability across varying scales and high-precision values
  - bind inner derived tables in `FROM` and `JOIN` within Dedicated Binder to synthesize physical `TableSchema` and accurate slot allocations (verified across 3-table multi-join topologies)
  - reset root `ScopeContext` on every `BindSelect` call preventing scope state leakage across independent queries
  - implement dedicated Tag `0x07` `Decimal` spill codec in external sort preserving mathematical ordering and scale across multi-run disk spills and k-way heap merges
  - account for entry overhead (map bucket and slice headers) in Hash Join memory accounting against `work_mem`
- harden Semantic Validator Gatekeeper defense lines with Round 2 standard SQL invariants (`FEAT-VALIDATOR-GATEKEEPER-ROUND2-1`):
  - enforce unaggregated column rejection in HAVING clauses with full support for aggregate projection aliases (`SQLSTATE 42803`)
  - enforce compile-time literal zero division and modulo rejection across expressions (`SQLSTATE 22012`)
  - enforce single-column arity on subquery wildcard expansions (`SELECT *`) against multi-column tables (`SQLSTATE 42601`)
  - enforce single-character constraint on `LIKE ... ESCAPE` literals (`SQLSTATE 22019 / 2200C`)
- implement tri-state column resolution (`ResolveDefinite`, `ResolveNotFound`, `ResolveIndeterminate`) and closed vs open dynamic schema derivation for derived tables (`FEAT-TRI-STATE-COLUMN-RESOLUTION-1`):
  - classify column references into 3 deterministic outcomes: Definite Existence (`ResolveDefinite`), Definite Absence (`ResolveNotFound` -> Fail-Closed), and Indeterminate (`ResolveIndeterminate` -> Defer to Binder)
  - support single-table wildcard expansions (`*`, `u.*`) from catalog schemas while maintaining closed schema isolation
  - safely defer complex multi-table join wildcards and dynamic subqueries to Binder stage with zero false rejections
  - prevent implicit alias false matches on `NEXT VALUE FOR` and `@`/`@@` variables in projection tokenizer
  - synchronize coordinator-wide table identity allocation for cross-session identity preservation in CLI and anonymous block execution
- harden Semantic Validator Gatekeeper defense lines with standard SQL invariants (`FEAT-VALIDATOR-GATEKEEPER-HARDENING-1`):
  - reject unaggregated non-grouped column references in ORDER BY when GROUP BY is present (`SQLSTATE 42803`)
  - enforce SELECT DISTINCT ORDER BY projection list inclusion requirement (`SQLSTATE 42P10`)
  - reject subqueries in FROM and JOIN clauses missing mandatory table alias (`SQLSTATE 42601`)
  - reject negative integer literal bounds in LIMIT and OFFSET expressions (`SQLSTATE 2201W / 2201X`)
  - reject nested window function calls and window functions inside aggregate functions (`SQLSTATE 42P20`)
- implement hybrid binding model and Phase 7 semantic gatekeeper invariants in Dedicated Binder (`BINDER-EVOL-PHASE-7`):
  - implement compile-time Scope Shadowing preventing access to original table names when aliased (`SQLSTATE 42P01`)
  - enforce compile-time ambiguity detection on self-joins and unqualified column collisions (`SQLSTATE 42702`)
  - enforce single-column return on scalar subqueries and IN predicates (`SQLSTATE 42601`)
  - reject nested aggregate function calls such as `SUM(COUNT(*))` (`SQLSTATE 42803`)
  - enforce Table Column Primacy over projection aliases in GROUP BY clause binding
  - support projection alias references in HAVING clause with aggregate validation
  - enforce type compatibility on arithmetic operators rejecting non-numeric operands (`SQLSTATE 42883`)
  - enforce fail-closed rejection on unregistered and unknown function calls (`SQLSTATE 42883`)
  - adopt hybrid binding model: direct TupleSlot indexing on hot paths and `BoundGenericExpr` wrapping for complex/compound expressions, delegating execution to mature interpreter evaluation in `eval.go`
- document official Docker container image specifications and GHCR release automation in `notes/OFFICIAL_DOCKER_RELEASE_PIPELINE.ko.md` (`DOC-OFFICIAL-DOCKER-RELEASE-PIPELINE-1`)
- document PGWire and TDS mandatory buffer flush guarantees and deterministic stream lifecycle in `notes/WIRE_TDS_MANDATORY_FLUSH_GUARANTEE.ko.md` (`DOC-WIRE-TDS-MANDATORY-FLUSH-GUARANTEE-1`)
- implement hierarchical scope binding and outer level resolution for correlated subqueries in dedicated Semantic Binder (`BINDER-EVOL-PHASE-6`)
- codify Invariant 18 and ADR-032 permanently Spec-Outing complex relational physical plan caching to eliminate Parameter Sniffing and plan regression (`SPEC-OUT-COMPLEX-PLAN-CACHE-1`)
- establish dedicated architecture plan for PGWire single PK point lookup fast-path (`PERF-PGWIRE-POINT-LOOKUP-FASTPATH-1`)
- add official multi-stage Alpine Dockerfile and automated multi-arch (`linux/amd64`, `linux/arm64`) image publishing to GitHub Container Registry (`ghcr.io`) on version release (`DOCKER-RELEASE-PIPELINE-1`)
- extend environment variable overrides (`ApplyEnvOverrides`) for `LIONSQL_DATA_DIR`, `LIONSQL_HTTP`, `LIONSQL_PG`, and `LIONSQL_TDS` (`[RULE:ConfigHierarchy]`)
- introduce dedicated Semantic Binder and Gatekeeper architecture pass (`ARCH-DEDICATED-BINDER-CATALOG-RESOLVER-1`, `ARCH-SEMANTIC-VALIDATOR-GATEKEEPER-1`) in `pkg/planner/validator.go` enforcing compile-time scope isolation, identifier resolution, and DML write contracts
- document dedicated binder architecture in `notes/plans/DEDICATED_BINDER_AND_SEMANTIC_GATEKEEPER_ARCHITECTURE_PLAN.ko.md` comparing against global DBMS standards (PostgreSQL `parse_analyze`, DuckDB `Binder`, Calcite `SqlValidator`)
- add template-based random generative fuzz test suites for DML constraints and 2-tier parser boundary fail-closed validation (`fuzz_dml_constraint_negative_test.go`, `fuzz_two_tier_boundary_test.go`)
- update `BENCHMARK.md` and `DATA_IMPORT_AND_MIGRATION.md` (and their Korean counterparts) with comprehensive bulk data ingestion benchmarks (244k rows/sec) and migration guides for PGWire `COPY`, TDS `BCP`, and multi-row `INSERT`
- support high-throughput PGWire `COPY FROM STDIN` and `COPY TO STDOUT` streaming with chunked `BatchInsert` pipeline (`FEAT-WIRE-PG-COPY-STREAM-1`)
- support TDS 0x07 BCP (Bulk Load Protocol) binary row stream ingestion and `INSERT BULK` protocol negotiation (`FEAT-WIRE-TDS-BCP-BULK-LOAD-1`)
- support server-wide dialect preference configuration via `--dialect`, `--dialect-preference`, and `LIONSQL_DIALECT_PREFERENCE` (`FEAT-SUPERSET-DIALECT-PREFERENCE-CONFIG-1`)
- verify `LEAD` and `LAG` analytic window functions inside stored procedure bodies and cursor loops (`FEAT-WIN-FUNC-PROC-COMPAT-1`)
- handle external TCP `CancelRequest` (code 80877102) with cooperative `context.CancelFunc` and SQLSTATE `57014` (`FEAT-WIRE-PG-REMOTE-CANCEL-1`)
- support PostgreSQL connection pooler reset commands `DISCARD ALL`, `DISCARD PLANS`, `DISCARD SEQUENCES`, `DISCARD TEMP/TEMPORARY` (`FEAT-PG-DISCARD-COMMANDS-1`)
- support TDS `StatusResetConnection` (0x08) and `sp_reset_connection` RPC atomic session state isolation (`FEAT-WIRE-TDS-RESET-CONNECTION-1`)
- support online O(1) variable-length column expansion for `ALTER TABLE ... ALTER COLUMN` with truncation protection (`FEAT-ALTER-COLUMN-ONLINE-EXPANSION-1`)
- add 10x Negative Syntax Fuzzer suite covering 14,467 malformed SQL permutations with 100% fail-closed rejection (`FIX-NEGATIVE-SYNTAX-FUZZER-1`)
- support multi-column tuple comparisons `(a, b) = (c, d)` and `(a, b) IN ((...))` across parser and evaluator (`ENG-034`, Round 15)
- support `ORDER BY ... NULLS FIRST` and `NULLS LAST` across tokenizer, AST parser, planner, and sort/window iterators (`ENG-038`, Round 16)

### Performance
- implement WiredTiger Cursor Zero-Copy Buffer Reuse and Scan Heap Allocation Elimination (`PERF-CURSOR-ZERO-COPY-SCAN-1`):
  - introduce `RawTupleBuffer(dest *[]byte) bool` to `RawTupleCursor` interface and implement in `WTCursor` and `wtIndexBTreeCursor`, copying raw tuple bytes directly into caller-provided scratch buffers without per-row `make([]byte)` heap allocations
  - integrate pooled scratch buffer reuse and Arena allocation in `fillScanChunk`, achieving a 56% latency drop (1.03ms) and 55.6% memory allocation reduction on table scans
- implement Hash Join Small-Table Build-Side Swap and Zero-Copy Tuple Buffer Pool (`PERF-HASH-JOIN-SMALL-BUILD-1`):
  - enforce small-table build side in query planner for INNER/CROSS joins, dynamically selecting the smaller cardinality relation as the build table to maximize L1/L2 CPU cache residency and minimize hash table construction overhead
  - implement inverted build/probe execution in `HashJoinIterator` preserving 100% downstream column indexing, schema ordering, and join filter correctness
  - eliminate Go runtime heap allocations on joined tuple materialization via query-scoped `storage.Arena` slab recycling and flat integer key direct scans for small build tables (<= 256 rows), achieving 0.72ms latency on 10k x 5 rows joins
- implement Vectorized Primitive Accumulator for aggregation hot-paths (`PERF-VECTOR-PRIMITIVE-ACCUM-1`):
  - add 64-bit integer direct accumulation slots (`intSums`, `hasIntSum`) and primitive type fast-path dispatches in `AggregateIterator`, eliminating dynamic `interface{}` unboxing, `tryDecimal`, and `toFloat64` conversions
  - optimize `aggMin` and `aggMax` with single-instruction primitive comparisons, bypassing reflective `CompareValues` on int64/float64 hot loops
- implement Storage Projection Pushdown and Transitive Predicate Inference (`PERF-STORAGE-PROJECTION-PUSHDOWN-1`):
  - push down required column sets to `SeqScanIterator` and `IndexScanIterator`, skipping unreferenced columns without decoding or allocating heap strings/LOBs via `storage.DecodeTupleSelectedWithArena` and `SkipTupleColumn`, achieving a 73.7% allocation drop and 38% latency reduction on wide tables
  - implement transitive predicate inference across equi-joined tables (`InferTransitivePredicates`), automatically propagating single-column filters (`= const`, `> const`, `IN`, `BETWEEN`) to joined relations for early index seeks and storage filtering prior to join execution
- accelerate GROUP BY and JOIN memory paths via uint64 FNV-1a integer slot hashing, sync.Pool buffer recycling, pre-resolved column indices, and direct tuple materialization, achieving 97.3% memory reduction and 99.6% allocation drop per tuple (`PERF-GROUPBY-SLOT-HASH-1`)
- integrate Dedicated Semantic Binder & Gatekeeper Invariant verification into Gate 1 of the automated release pipeline (`scripts/release.sh`) and technical whitepaper (`doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md`)

### Refactored
- modularize DML semantic binder into `pkg/engine/dml_validator.go` (`ValidateDMLTableTarget`, `ValidateInsertArity`, `ValidateOutputClause`, `ValidateInsertValueExpr`)
- enforce read-only virtual system catalog protection in DML INSERT, UPDATE, DELETE statements (`ValidateDMLTableTarget`)
- consolidate INSERT arity validation (`ValidateInsertArity`) into semantic binder pass before transaction initiation (`BINDER-CONSOLIDATION-PHASE-1`)
- consolidate SELECT DISTINCT unprojected ORDER BY check (`ERROR 42P10`) into `ValidateSelectScope` and prune 28 redundant lines from `sqlexec_select.go` (`BINDER-CONSOLIDATION-PHASE-2`)
- enforce compile-time window function constant domain bounds for NTILE (`Msg 7812`) and PERCENTILE_CONT (`Msg 8704`) in `ValidateConstantDomainBounds`
- prune redundant ad-hoc validation loops across `sqlexec_select.go` into centralized `ValidateSelectScope` and `ValidateAmbiguousProjections` (`REFAC-POST-BINDER-AD-HOC-IF-PRUNING-1`), eliminating 90+ lines of duplicate branch checks across `execVolcanoSelect` and `execSelect`

### Fixed
- guarantee mandatory buffer flush on all PGWire query completion paths preventing client socket read hangs (`b514fb5e`)
- implement incremental 4KB packet flush and bind deterministic defer close on TDS tabular row streams (`40bf6807`)
- strip ON CONFLICT and ON DUPLICATE clauses before tuple extraction in INSERT VALUES validation, preventing target columns from being falsely rejected as ghost columns
- exclude subquery SEMI and ANTI join relations from outer query ambiguity checks in SELECT scope validation
- include target join table schema when validating join filter expressions
- disallow aggregate functions (COUNT, SUM, AVG, MIN, MAX) in WHERE clause with SQLSTATE 42803 (`BUG-WHERE-AGGREGATE-FUNCTION-NOT-ALLOWED-1`)
- disallow aggregate functions in JOIN ON clauses with SQLSTATE 42803 (`BUG-JOIN-ON-AGGREGATE-FUNCTION-NOT-ALLOWED-1`)
- propagate subquery errors (missing table, relation does not exist) fail-closed in WHERE IN expressions with SQLSTATE 42P01 (`BUG-IN-SUBQUERY-ERROR-PROPAGATION-FAIL-CLOSED-1`)
- propagate subquery errors fail-closed in scalar projections and EXISTS clauses with SQLSTATE 42P01 (`BUG-SCALAR-EXISTS-SUBQUERY-ERROR-PROPAGATION-1`)
- propagate subquery errors fail-closed in UPDATE and DELETE WHERE conditions (`BUG-SCALAR-EXISTS-SUBQUERY-ERROR-PROPAGATION-1`)
- reject non-aggregate column projections in HAVING clause when GROUP BY is omitted with SQLSTATE 42803 (`BUG-HAVING-WITHOUT-GROUP-BY-NON-AGG-COLUMN-1`)
- reject non-existent ghost column references in DML RETURNING / OUTPUT clauses with SQLSTATE 42703 (`BUG-DML-RETURNING-NON-EXISTENT-COLUMN-1`)
- reject non-existent ghost column references in INSERT VALUES tuples with SQLSTATE 42703 preventing silent NULL corruption (`BUG-DML-INSERT-VALUES-NON-EXISTENT-COLUMN-1`)
- reject ambiguous column references in ORDER BY and GROUP BY across JOINed schemas with SQLSTATE 42702 (`BUG-JOIN-ORDER-GROUP-BY-AMBIGUOUS-COLUMN-1`)
- raise division by zero error for integer/float division and modulo by zero in Volcano query engine with SQLSTATE 22012 (`BUG-VOLCANO-INT-DIV-ZERO-RETURNS-NULL-1`)
- reject non-positive and negative integer positions (e.g. GROUP BY -1, -5) in GROUP BY clause with SQLSTATE 42803 (`BUG-GROUP-BY-NEGATIVE-ORDINAL-ACCEPTANCE-1`)
- enforce fail-closed error propagation on arithmetic overflow in Volcano WHERE filter evaluation with SQLSTATE 22003 preventing silent row omission (`BUG-WHERE-ARITHMETIC-OVERFLOW-FAIL-CLOSED-1`)
- reject INSERT with column count mismatch against target columns or schema with SQLSTATE 42601 (`BUG-DML-INSERT-COLUMN-COUNT-MISMATCH-1`)
- reject unqualified ambiguous column references in JOIN projections and WHERE clauses with SQLSTATE 42702 (`BUG-JOIN-AMBIGUOUS-COLUMN-VALIDATION-1`)
- reject non-existent column references on RHS of UPDATE SET with SQLSTATE 42703 preventing silent NULL corruption (`BUG-DML-UPDATE-NON-EXISTENT-COLUMN-1`)
- require aliases for derived subqueries in FROM and JOIN clauses with SQLSTATE 42601 (`FEAT-FROM-DERIVED-TABLE-ALIAS-REQUIRED-1`)
- reject omission of NOT NULL columns without DEFAULT in INSERT with SQLSTATE 23502 (`BUG-DML-INSERT-NOT-NULL-OMISSION-1`)
- enforce fail-closed validation for invalid date literals in INSERT with SQLSTATE 22008 and 22007 (`BUG-DATE-LITERAL-VALIDATION-FAIL-CLOSED-1`)
- bind session context to evaluate WHERE EXISTS subqueries in scalar table-less SELECT queries (`BUG-EXISTS-SUBQUERY-SCALAR-WHERE-EVAL-1`)
- raise division by zero error for MOD(x, 0) with SQLSTATE 22012 (`BUG-MATH-MOD-ZERO-DIVISION-ERROR-1`)
- reject empty projection SELECT lists with syntax error across Pratt parser
- enforce strict fail-closed semantic validation for unaggregated columns without GROUP BY (SQLSTATE 42803), constant grouping in GROUP BY, and multi-column subqueries in IN expressions (SQLSTATE 42601) (`FEAT-SQL-SEMANTIC-VALIDATION-FAIL-CLOSED-1`)
- propagate subquery execution errors in projection scalar subqueries instead of silently swallowing errors and falling back to NULL (`BUG-SUBQUERY-PROJ-ERROR-PROPAGATION-1`)
- expand computed column dependencies in projection pushdown and evaluate computed columns dynamically in `FormatRowWithSelectedCols`
- route simple cursor declarations to native `scanCursorRows` fast-path and synchronize `memengine` WAL hook LSN baseline during late subscriber attachment
- enforce fail-closed syntax rejection across all SQL clauses (`WHERE`, `SET`, `ORDER BY`, `GROUP BY`, `LIMIT`, `OFFSET`, `VALUES`, `HAVING`, `RETURNING`, `WINDOW`) eliminating silent query acceptance and silent drops (`FIX-NEGATIVE-SYNTAX-FUZZER-1`)
- enforce durable commit before WAL hook notification and fail closed on replication purged LSN gaps (`b539d183`)
- atomic WAL replay undo rollback and lock table during CreateIndex build preventing missing secondary index entries (`d43a85b0`)
- release savepoint write locks on RollbackTo, optimize non-pk fk lookup, and evict subscribers on demote (`423de2b1`)
- prevent copy double rollback pool corruption, resolve temp table in copy, and eliminate query context leak (`e2ec2119`)
- maintain table lock across DropIndex and verify truncate index clearance (`0e1663c2`)
- update README.md and README.ko.md to document native WiredTiger storage engine support on Windows platforms
- prevent silent drop of malformed `WHERE`, `SET`, `JOIN ON`, and `HAVING` clauses in Pratt parser and compiler (`ENG-031`, Round 15)
- execute LIFO DDL rollback actions on `ROLLBACK TO SAVEPOINT` in unified transaction manager (`ENG-032`, Round 15)
- filter visited rows in `UNION` (distinct) recursive CTEs to terminate cycle traversal cleanly (`ENG-033`, Round 15)
- reject window functions (`OVER ()`) inside `WHERE` and `HAVING` clauses during semantic validation (`ENG-035`, Round 15)
- invoke registered DML triggers across Volcano `INSERT`, `UPDATE`, and `DELETE` paths with `OUTPUT`/`RETURNING` or subqueries (`ENG-036`, Round 16)
- terminate `COPY ... FROM STDIN WITH (FORMAT csv)` cleanly on PostgreSQL `\.` end-of-data marker (`ENG-037`, Round 16)
- synchronize `transaction_isolation_level` and `default_transaction_isolation` session keys on `SET TRANSACTION ISOLATION LEVEL` (`ENG-039`, Round 16)

### Performance
- implement `BatchInsert` and `BatchInsertRows` pipeline with pre-sorted secondary index B-Tree batch maintenance, reducing index leaf page splits from O(N log K) to O(N) (`PERF-BULK-INSERT-PIPELINE-1`)
- add integer key fast-path and column index pre-binding to `HashJoinIterator` bypassing map lookups and string formatting (`PERF-OPT-HASH-JOIN-INT-FASTPATH-1`)
- add single integer key fast-path and string formatting bypass to `AggregateIterator` (`PERF-OPT-GROUP-BY-INT-FASTPATH-1`)
- eliminate C.GoBytes heap allocations in WiredTiger via sync.Pool tuple buffer pooling and unsafe.Slice zero-copy decoding (`PERF-WT-ARENA-SLAB-DECODE-1`)
- implement shared transaction-local zero-copy read cache (`TxReadCache`) across memengine OCC and WiredTiger MVCC (`PERF-WT-READ-CACHE-1`)
- expand WiredTiger `activeWriters` lock table to 1024 shards with spin-yield backoff and sorted batch unlock (`14725a7e`)

## [0.94.0] - 2026-11-23

### Added
- add dual-parser alter fallback, schema_only pk relaxation, money string parse and generate_series (c9db8e6d)
- implement step 1 engine fixes for binary literals, max precision, and datalength (ecbccc66)
- complete babelfish oracle calibration and VDBE binary cast parity (2e4ce713)
- calibrate babelfish update with var, int-to-binary, and collation test suites (c88db3f4)
- ingest and integrate 4 canonical t-sql corpora into gate 5 oracle suites (1394ebf1)
- verify GoCD and Wiki.js compatibility and add integration guides (fab1246c)
- verify 7 services across dual protocols and update integration guides to v0.93.0 (c30db9d0)
- codify unified tx manager architecture and verify live migrations for enterprise services (d9dd5125)
- support CROSS and LEFT JOIN LATERAL as APPLY join for Prisma migrations (371afeb8)
- support Azure Data Studio with on-demand self-signed TLS and add E2E regression tests (962fea87)
- restructure architecture docs into doc/internal and enforce two-tier row size limits (dc566239)
- split -h (compact summary) and --help (full reference) and add banner guidance (5ce50ce3)
- support T-SQL SESSIONPROPERTY scalar function for Azure Data Studio (f290ab45)
- support CONTEXT_INFO and msdb..backupset for ADS dashboard (a6819af0)
- position New Table as primary right CTA and isolate Drop Table in Danger Zone (79f3e90e)
- complete Wiki.js Docker E2E integration and filter synthetic PK from wildcard projection (afe0cf35)
- complete GoCD Docker E2E integration, fix lexer dollar params and view VDBE routing (503ae5e8)
- implement full DDL AST parser for Phase 1 and enforce Lexer AST encapsulation guard (a389cc5e)
- multiplex secondary indexes into single per-table file (d74abad1)
- enhance session var expr evaluation, postgres syntax sugar, and OPENJSON TVF (b1357a72)
- codify Invariant 17 zero-protocol-branch unified SQL grammar and resolve v1.1.0 engine regressions (46c02e51)
- implement pkg/tx core manager and bind 1-session 1-tx invariant to ClientSession (68f3f9a8)
- implement ShadowCatalog and DeferredActionQueue for transactional DDL zero dirty read (8d9b6b42)
- bind session variables directly to CBO operators and VDBE slots (af758205)
- auto-detect git commit hash and persist foreground logs to data/lionsql.log (05661546)
- expose tx-idle-timeout flag/SHOW, 10s sweep interval, and bulk lock map shrink (9b4e3d30)
- map SQLSTATE 23514/23503/23502 and reuse scratch map in bulk UPDATE/DELETE scans (e66e0607)
- auto-clean orphan temp table files upon engine open (ceeb3026)
- implement comprehensive connection pool session reset for TDS, PGWire, and HTTP (e5fcc630)
- support ILIKE operator and inline COLLATE case-sensitive evaluation (33b56d61)
- enforce max_connections semaphore, isolate idle_in_transaction timeout, and make WiredTiger cache configurable (cc6d0075)
- enforce Option B limits on identifiers, index keys, and in-row footprint (d95a13f7)
- implement ValidateBuiltinArity and date constructor validation (82ec71f3)
- enforce 999 indexes per table, WT disk quota, and 128-char catalog identifier validation (6d32c4bd)
- resolve Live Audit Round 10 defects and establish spec-driven test suite (ad96b6a7)
- resolve Live Audit Round 9 security and ACID defects (6327c96e)
- implement duckdb initial snapshot generation and persistent lsn checkpoint pipeline (6b81e415)
- implement web studio hybrid mode with no-studio flag and studio proxy subcommand (0c377105)
- implement in-process sql server agent scheduler and msdb virtual views (FEAT-SQL-SERVER-AGENT-INPROCESS-1) (24aeba5a)
- establish windows msvc dll build pipeline and self-extracting runtime (e3a68059)
- wire self-extracting dll embed and document msvc cgo pipeline (ec311b26)
- enhance release gates with oracle sentinel, spec defect suite, race detector, and live psql smoke (2a1f643a)
- introduce universal dual-path protocol symmetry gate test (GATE-PROTOCOL-SYMMETRY-1) (16dc7b90)

### Fixed
- dynamically load wiredtiger.dll on windows for true standalone binary execution (2b2f4582)
- unify default storage engine to wiredtiger across all platforms including windows (fb9a9c27)
- resolve audit findings on config hierarchy, TLS pair, cursor errors, and memengine safety (3240b7c5)
- preserve rotated WAL segments on archive failure and propagate manifest update errors (8bd5a7fe)
- enforce PITR base backup point-in-time boundary, LSN filtering, and missing gap detection (ea082098)
- enforce 0600 permissions on daemon/query/wal logs and add regression tests (68fdcb15)
- respect client EncryptOff prelogin and guard nil conn logging (c857dbc9)
- align full usage options to column 31 and add root VERSION file (dc1ea42d)
- ensure full SMO and Azure Data Studio compatibility with regression tests (24589b68)
- preserve identifier case for keyword columns and restore Gate 5 slt_proc oracle parity (8c0d90a0)
- resolve DDL AST parser regressions and restore Gate 5 SLT compatibility (63d4e5cf)
- enforce fail-fast active writer locks and fix VDBE error masking (34c56b2f)
- eliminate redundant tuple decoding via tx readCache and respect zero AOFThreshold (4483f5ee)
- resolve join dml, window avg frame, having validation, tsql builtins, 3vl, and storage type validator (6df8f6f4)
- resolve cursor leak on open failure, group by ordinal and setop precedence (71367de2)
- resolve subquery projection leak, invalid column validation, updatable cte, and volcano iterator teardown (479ab2fc)
- remediate 16 audit defects across composite PKs, string comparison, 3VL, arithmetic bounds, and cursor hygiene (3354889f)
- support OUTPUT INTO table variables and target tables without silent data loss (1fe6fa97)
- prevent data type names in CAST from being extracted as column references in window aggregates (467d4b27)
- support multi-resultset delivery over PGWire and TDS for batches and stored procedures (2fdea242)
- support self-correlated EXISTS and NOT EXISTS subqueries without table alias (ca61c777)
- honor custom seed and increment in IDENTITY column definition and sequence allocation (97654e68)
- isolate procedure local temp table lifecycle and prevent multi-call collision (b6356d29)
- enforce SCOPE_IDENTITY isolation and propagate `@@IDENTITY` across triggers (d4d33b54)
- support VIEW expansion and CTE queries inside stored procedures (8a73a202)
- support MERGE statements inside stored procedures and transactional binding (cb8a0acc)
- implement NTILE, PERCENT_RANK, and CUME_DIST window functions (80bff3e1)
- parse non-exponent decimal literals as DECIMAL and preserve arithmetic precision (b591a784)
- enforce case-insensitive grouping by default and respect collation in GROUP BY (0fb9788f)
- clamp month end days in DATEADD for year, quarter, and month parts (f5258e71)
- enforce errors on negative string lengths, math domain violations, and duplicate proc variable declarations (ff473892)
- enforce bounds check and arithmetic overflow error on integer casts (4bab6331)
- enforce Msg 8115 arithmetic overflow error on 32-bit INT arithmetic (ce5198b8)
- resolve residual audit defects R1-08, R1-09, R2 N-08, and R2 N-11 (005a18ce)
- resolve audit round 11 and 12 remedies with AST architecture guards and golangci-lint (c163a0f4)
- resolve audit cluster subquery dml and mark audit rounds 1-8 done (ff2fccbd)
- establish concurrent fk parent reference lock to prevent ghost orphan child rows (6b4f1733)
- resolve live audit round 13 and round 14 defects with spec test parity (84d1d028)
- correct msys2 package name, wt target to wiredtiger_shared and runner temp path (c0e98d25)
- use local workspace path, setup-python and guard source_python3_package (d8cc0579)
- use pre-installed mingw in path and native dumpbin def extraction (b51bcacb)
- extract def generator to standalone python script (863c382a)
- encapsulate windows wiredtiger build in python runner (b25c5016)
- switch windows wiredtiger workflow to native powershell runner (b216c12c)
- use ninja generator with cl toolchain and force enable shared dll (45fde975)
- fix powershell newline interpolation in cmake patching (138aec4f)
- disable static library to prevent ninja multiple rules collision on wiredtiger.lib (9356b7b2)
- disable strict warnings, suppress dev policy warnings, and link wiredtiger.def (0c7c9104)
- unignore vendored dll in gitignore and use git add -f (cc98eedc)
- resolve 7 spec-driven engine discrepancies via TDD (2e751318)
- resolve pre-release regression failures across packages (aca50691)
- achieve 100% SLT conformance across 90 files and resolve setop, join, and view DML (09ecad8b)
- resolve pre-1.0 candidate defects (proc output coerce, top percent, decimal overflow, like bracket) (2c9d8bd6)
- resolve psql escape literal, pg_policy catalog, and filter clause table loss (8a8aef0c)
- resolve psql ARRAY subquery constructor, join column alias list, and publication catalogs (6b3c6715)
- resolve boolean OR and AND error short-circuit commutative discrepancy (ce18853b)
- resolve stored procedure named parameter binding and default mapping defect (DEFECT-PROC-NAMED-PARAM-BINDING-1) (29c3bad6)
- resolve multiple result sets dropping defect on RPC fast-path execution (DEFECT-TDS-RPC-MULTIPLE-RESULT-SETS-1) (d8a5042a)
- resolve extended query multiple result sets dropping and proc schema resolution defect (DEFECT-PGWIRE-EXTENDED-QUERY-MULTIPLE-RESULT-SETS-1) (4fba8586)

### Performance
- optimize uncorrelated IN subqueries via in-memory hashset with 10k bounded cap and 3VL support (fc355196)
- eliminate eager ToEvalMap and closure allocations in filter and project when subqueries are absent (51a68543)
- convert group accumulator maps to fixed-length slices and pre-bind group key indices (376887cb)
- cache compiled PATINDEX regular expressions with bounded RWMutex limit (ed3d3e81)
- bypass sql re-parsing in sp_executesql via vdbe fastpath and cache colmetadata (6eb83292)

### Documentation
- unify compact engine default durability to schema_and_data across all OS (ed915f9d)
- codify docker-based windows wiredtiger static build pipeline and set task in-progress (9a50b08c)
- update CHANGELOG.md with recent storage unification and engine features (6e429928)
- add disclaimer on internal performance comparison purpose (110540e7)
- archive completed fix, audit, and legacy milestone plans (406a983f)
- add protocol recommendation guidelines across multi-protocol services (93b22483)
- document 3-stage execution pipeline for tx manager and session invariant (af5a8eec)
- reassign PERF-PROJECTION-PUSHDOWN-1 to milestone v0.94.0 (2314933c)
- complete ARCH-UNIFIED-TX-MANAGER milestone (eecb463b)
- add final completion report for unified transaction manager (f4609638)
- integrate all plans and architectural specs into master completion report (3b3b89a1)
- integrate final completion deliverables into UNIFIED_TX_MANAGER_PLAN SSOT (80f394ac)
- integrate final completion deliverables into REFACTOR_TSQL_SESSION_VARS_VDBE_PLAN SSOT (cb0c2bdf)
- update application integration matrices with dual engine verification status (83f210c6)
- update system architecture specification with latest SSOT and engine invariants (a7317e0b)
- restructure architecture document with narrative-first storytelling and end-to-end pipeline (160cbddc)
- enrich unified sql superset guide with developer practical reference and semantic resolution principles (07d5a758)
- register unified sql superset pre-1.0 implementation tasks and plan (7f9f0f14)
- restore creation and update dates in unified sql superset guide (f4eed591)
- enrich psql client connectivity and unified superset tips in README (79d85f05)
- convert /tmp bug audit report to notes/reports/20261118_COMPREHENSIVE_BUG_AUDIT_REPORT.ko.md (0ee2edd1)
- record live audit report and register 10 new defects to sprint backlog (4a7b80d4)
- import round 2 live audit report and register 10 new sprint tasks (ec32c467)
- persist 20261119 performance optimization plan and register sprint tasks (59185b12)
- defer pending performance tasks to Post-1.0 and record completion of Phase 1, 2, 6 (2c500752)
- synchronize live audit report round 2 and update changelog with defect remediations (e1067c72)
- formalize and persist limits and quotas architecture specification (5b286579)
- persist post-1.0 OLAP and complex query execution engine plan and sync sprint tasks (3438b389)
- persist live audit reports Round 3-6 and register 8 remediation clusters (e483ef0a)
- persist live audit reports Round 7, 8, and 9 (a0085890)
- codify mandatory regression test invariant in GEMINI.md (2cd7400e)
- persist live audit report Round 10 (2afab571)
- persist live audit report Round 11 in Korean (6391df72)
- persist live audit report Round 12 in Korean (6b13b0ae)
- register live audit Round 9 through 12 remediation tasks in TASKS.md (4ad09e22)
- document sa vs general user RBAC privileges and DCL access controls (219efeae)
- harmonize user manual, reference guide, FAQ and SQL compatibility specifications (8211151d)
- consolidate live audit rounds 1-12 into single report and prune raw documents (0d938e60)
- expand live audit rounds 1-12 into comprehensive engineering whitepaper (f79d497c)
- integrate live audit rounds 13 and 14 into engineering whitepaper and expand tests (e74929b8)
- add hybrid deployment guide and migrate v1.1.0 tasks (72431628)
- add snapshot checkpointing guide and korean translation for duckdb integration (6b04b4e2)
- update english architecture spec to match production baseline (90fbea55)
- update architecture and release specs with windows msvc dll pipeline (9799df5e)
- condense failure modes into 5 core engineering hurdles and powershell trap callout (e1444a78)
- add core architectural axiom to guide (c61a352f)
- add technical articles on linking msvc c libraries with go cgo on windows (98739b16)
- persist windows cgo standalone ecosystem package and org migration plan (16ab6e11)
- add wiredtiger ecosystem analysis and open source strategy report (8f870aac)
- reschedule standalone ecosystem plan to Post-1.0 milestone (bf4247d2)
- standardize dual engine support across platforms and add windows loader test (4a9e75b6)
- add spec-driven test discovery and tdd red registration methodology plan (3fae9b21)
- relocate articles directory under notes/articles and update references (ce2c73da)
- establish official limits and known issues specification (LIMITATIONS.ko.md, LIMITATIONS.md) (f3d5d26d)
- align post-1.0 milestone numbering to v1.10.0 in limitations specifications (36a52371)
- add Debian and Ubuntu official packaging and systemd integration plan (c4596a72)
- supplement Debian packaging plan with review gap analysis and remediation checklist (21fcfda5)
- unify OS native packaging plan covering Debian, Ubuntu and macOS Homebrew (e1f3aaf1)
- establish production pre-flight security checklist and port hardening in operations runbook (14467972)
- remove obsolete MySQL section 5 in protocol emulation boundaries per permanent spec-out decision (579aef22)
- modernize transaction performance guide removing legacy ephemeral, disk, memory, and fsync flags (a15d8044)
- codify duality-driven cross-verification methodology and SLT dual-track architecture specification (ARCH-DUALITY-CROSS-VERIFICATION-1) (34b66e3b)
- document real-world duality defect case studies and resolve expression truncation and duplicate alias desync (SLT-DUALITY-WIRE-1) (e870b9f2)
- register expanded duality tasks for T-SQL wire, protocol dual-path, and plan cache verification (SLT-DUALITY-TSQL-WIRE-1, SLT-DUALITY-DUALPATH-1, SLT-DUALITY-PLANCACHE-1) (f24353d8)
- document 6-scenario duality-driven cross-verification and v0.94.0 audit (69070526)
- swap sections 5 and 6 to place case studies before conclusion (3269fd36)

### Changed
- unify memengine onto compact mode and modernize CLI storage flags (0ed35ad9)
- register GoCD and Wiki.js 1.0-GA compatibility tasks in sprint backlog (380747ac)
- verify GoCD and Wiki.js across both TDS (:1433) and PGWire (:5433) (58966368)
- add enterprise regression tests for composite unique nulls, derived tables, and pgwire null binding (93ed3767)
- strengthen vaultwarden diesel migration and table tracking regression test (a6bd883f)
- strengthen Umami Prisma migration and CROSS JOIN LATERAL regression test (d0ff9278)
- flatten notes/plans/archive and archive 65 completed plans (ccc8e0a4)
- prune 9 obsolete preflight and duplicate plans from archive and heal links (39335d53)
- style(cli): vertically align commands and options in lionsql -h (0d53d5d7)
- style(cli): align quickstart and examples comments to column 28 in lionsql -h (3a7c4fbf)
- enforce lexer forward-progress invariant, deduplicate dot-chaining and encapsulate cursor state (a47f835a)
- migrate sqlexec_ddl to proc AST, delete manual parsers and enforce AST architecture guard (b25aff95)
- complete Phase 4 AST migration for cursor and conditional DDL modules (46e4b52a)
- eliminate pre-parsing session var textual substitution and unify proc execution (c81dbe9b)
- add regression test suite for VDBE and CBO session variable direct binding (52b063c3)
- add fresh WiredTiger enterprise service suites and session-close lock cleanup (41a7b2f1)
- unify session transaction management under tx.Manager and convert cs.Tx to accessor method (eecf318d)
- eliminate legacy tx fields and unify ClientSession transaction lifecycle under tx.Manager (5c9ecf68)
- unify transactional DDL undo and commit lifecycle under tx.Context SSOT (2730a431)
- eliminate TempTables slice and unify session temporary tables under TempTableMap SSOT (253ff2bb)
- encapsulate session temporary and ephemeral objects lifecycle under SSOT (def1a2f3)
- add dual protocol superset parity test for unified sql guide (04bf2ec1)
- ci(release): include test/e2e superset wire parity suite in Gate 1 pipeline (0ecfe176)
- eliminate duplicate plan file and consolidate under notes/plans SSOT (acb3808d)
- add PGWire multiple result sets sequential streaming regression test (d4ed8cbe)
- add comprehensive regression tests for audit round 6-8 remedies (53b48865)
- streamline v0.94.0 roadmap to core engine integrity and defer non-core features to v0.95.0 (f5f5695f)
- add regression test for concurrent fk parent reference lock (0e1ca0ed)
- establish enterprise services and gui tools dual-engine regression suite (fdf12661)
- verify crash recovery integrity across wiredtiger and memory occ engines (d61e0614)
- ci(storage/wiredtiger): configure automated windows msvc build and self-vendoring push (cf602ed0)
- vendor precompiled windows msvc dll and import library (be2794b1)
- vendor precompiled windows msvc dll and import library (f3da263b)
- vendor precompiled windows msvc dll and import library (ef450b64)
- add comparative benchmarks for sp_executesql fastpath vs string substitution (700104cd)
- parallelize gate 5 oracle suites across CPU cores and resolve T-SQL procedure and DDL defects (0971adb2)
- test,docs(spec_defects): establish TDD red suite for pre-1.0 candidate defects and register structural tasks (09fa0ea5)
- ci(release): establish multi-os github actions workflow for native wiredtiger binaries (b7c11246)
- reinforce dual-path regression suites for TDS RPC and PGWire Extended Query symmetry (862884b7)
- add isolated TDD regression tests for duality wire defects (SLT-DUALITY-WIRE-1) (276bcb7d)
- expand duality SLT suites to discover all core, boundary, and whitespace files (SLT-DUALITY-WIRE-1) (d93875fd)
- add full-scale Dual-Wire SLT suite covering 10,706 queries with canonical multiset equivalence (SLT-DUALITY-WIRE-1) (8c539b52)
- add full-scale Dual-Storage SLT suite covering 10,706 queries over In-Memory OCC and WiredTiger (SLT-DUALITY-STORAGE-1) (7d652fb7)
- add Dual-Parser differential equivalence SLT suite covering Pratt and ANTLR4 across queries and 30 core procedures (SLT-DUALITY-PARSER-1) (4a92a7e7)
- add T-SQL stored procedure 30 core suites Wire Duality over TDS TCP wire and in-proc coordinator (SLT-DUALITY-TSQL-WIRE-1) (70a8e303)
- add protocol dual-path symmetry SLT for PGWire and TDS (SLT-DUALITY-DUALPATH-1) (0b2b6709)
- add cold compilation vs hot plancache duality (SLT-DUALITY-PLANCACHE-1) (c899cfd1)

### Added
- implement autonomous specification-driven test discovery engine (`pkg/speckit/`) with recursive grammar generation, NoREC differential equivalence oracle, dual-engine OCC vs WiredTiger cross-validation, and Delta Debugging minimizer generating reproducible Go TDD Red test suites (`cmd/spec_fuzz`) (`FEAT-SPECKIT-CORE-AND-ORACLE-RUNNER-1`, `PLAN-SPEC-DRIVEN-TEST-DISCOVERY-METHODOLOGY-1`)
- register spec-driven TDD Red test suites and backlog tickets for discovered engine discrepancies: `DEFECT-EXEC-FLOAT-DECIMAL-SCALE-TRUNCATION-1` (hardcoded scale 4 truncation in `tryDecimal`), `DEFECT-PROC-EVAL-BIT-IN-LIST-1` (`BIT` column `false` vs `0` representation in `proc/eval.go`), `DEFECT-ENGINE-NOREC-3VL-IN-NULL-OR-1` (3VL evaluation of NULL in-lists under compound OR predicates), `DEFECT-PROC-EVAL-BETWEEN-CASE-INSENSITIVE-COLLATION-1` (`proc/eval.go` evaluating `BETWEEN` in raw ASCII instead of SQL Server CI collation), and `DEFECT-ENGINE-BIT-FLOAT-LITERAL-EVAL-1` (`BIT` column comparison with `0.0`/`1.0` float literals failing in `WHERE` filter due to `"0.0"` != `"0"` strict string matching) in `test/spec_defects/`
- optimize TDS wire protocol performance by bypassing string parameter formatting and SQL re-parsing in `sp_executesql` (RPC 10) through direct VDBE bytecode PlanCache execution (`executeVDBEPreparedFastPath`), caching pre-encoded `COLMETADATA` token bytes and column metadata on compiled programs (`WireColMeta`) to eliminate repeated $O(N)$ string inferences, and buffering socket frame writes via pooled `bufio.Writer` (`PERF-TDS-OPTIMIZATION-1` in `pkg/proc/`, `pkg/wire/tds/`)
- establish Windows WiredTiger MSVC native DLL build pipeline (`.github/workflows/build-windows-wiredtiger.yml`) and runtime self-extracting loader (`pkg/storage/wiredtiger/dll_loader_windows.go`), compiling WiredTiger 11.3.1 with `/MT` (static CRT) on GitHub Actions `windows-latest` to eliminate MinGW C-runtime symbol conflicts, generating MinGW-compatible import libraries (`libwiredtiger.dll.a`), and ensuring out-of-the-box single-executable (`.exe`) execution via automatic `%LOCALAPPDATA%\LionSQL\bin\` extraction and `SetDllDirectoryW` dynamic registration (`FEAT-WINDOWS-WIREDTIGER-DLL-BUNDLE-1`, `[RULE:StaticBinary]`, `[RULE:HermeticParity]`)
- publish comprehensive engineering architecture guide on Windows WiredTiger MSVC native DLL build pipeline and Go Cgo linking architecture ([`doc/WIREDTIGER_WINDOWS_MSVC_DLL_CGO_GUIDE.ko.md`](doc/WIREDTIGER_WINDOWS_MSVC_DLL_CGO_GUIDE.ko.md)), detailing hybrid toolchain resolution, 12 build failure modes and pitfalls, static CRT isolation, and self-extracting runtime loader
- implement unified storage Type Validator and Normalizer (`pkg/storage/type_validator.go`) across `memengine` and `wiredtiger` write paths, enforcing `VARCHAR(n)` truncation checks (`ErrTruncation`), `DECIMAL(p, s)` arithmetic overflow checks, `TINYINT` range bounds `[0, 255]`, and `CHAR(n)` deterministic space-padding (`FEAT-TYPE-VALIDATOR-AND-NORMALIZER-1` in `pkg/storage/`, `pkg/proc/`, `pkg/engine/`)
- optimize uncorrelated `IN` subqueries via in-memory `SubqueryHashSet` with 10,000-row bounded capacity (`[RULE:BoundedBuffers]`), canonical type normalization (`int64`, `float64`, `string`), SQL-92 3-valued logic (`hasNull`) support, and VDBE opcode `OpSubqueryHashSetIn` execution (`OPT-SUBQUERY-HASHSET-MATERIALIZATION-1` in `pkg/proc/`, `pkg/engine/`, `pkg/execution/`)
- implement comprehensive connection pool session reset for TDS (`StatusResetConnection`, `sp_reset_connection`), PGWire (`DISCARD ALL`, `RESET ALL`, `DEALLOCATE ALL`), and HTTP Web Studio (`POST /api/session/reset`), safely rolling back active transactions, purging temporary tables and table variables, restoring session defaults, and clearing prepared statement caches (`FEAT-SESSION-RESET-CONNECTION-POOL-ISOLATION-1` in `pkg/engine/`, `pkg/wire/`, `pkg/wire/tds/`, `pkg/api/`)
- map PostgreSQL constraint violation SQLSTATE codes (`23514` `check_violation`, `23503` `foreign_key_violation`, `23502` `not_null_violation`) in `pkg/wire/protocol.go` and eliminate per-row map allocations in VDBE `execUpdateWhere`/`execDeleteWhere` scan loops via reusable scratch evaluation maps (`fillRowEvalMapFromRecord` in `pkg/proc/runtime/vm.go`)
- expose `-tx-idle-timeout` CLI flag (default `5m`), reduce default `SessionSweepInterval` from `5m` to `10s`, support `SHOW idle_in_transaction_session_timeout` in `pkg/engine/sqlexec.go`, log `[TX-IDLE-TIMEOUT]` on automatic idle transaction rollback, and reclaim oversized `activeWriters` Go map buckets (`> 128` rows) on commit/rollback (`pkg/engine/coordinator_impl.go`, `pkg/storage/wiredtiger/wt_engine.go`, `pkg/storage/memengine/tx.go`)
- add fresh-initialized WiredTiger enterprise service compatibility suites (`pkg/wire/service_compat_wt_wire_test.go`, `pkg/engine/services_wt_compat_test.go`) verifying Apache Answer, GoCD, Wiki.js, Casdoor, Vaultwarden, Umami, Metabase, Grafana, Gitea, Woodpecker, and Vikunja on WiredTiger B+Tree storage
- enforce Go-level sharded active writer locks (`activeWriters`) in `pkg/storage/wiredtiger/wt_engine.go` across 64 shards with automatic lock release on `WTTx.Commit`, `WTTx.Rollback`, `WTSession.Reset`, and `WTSession.Close`, ensuring cross-platform fail-fast write-write conflict detection (`ErrSerializationFailure`) parity with in-memory OCC engine (`[RULE:HermeticParity]`, Invariant 3)
- add comprehensive multi-layer write-write conflict regression test suite (`pkg/storage/wiredtiger/wt_active_writers_test.go`, `pkg/proc/runtime/vm_update_conflict_test.go`, `pkg/wire/tds/conflict_regression_test.go`) covering storage engine, VDBE executor, coordinator, and TDS wire protocol
- auto-detect local Git commit hash in `pkg/config/version.go` via `.git/HEAD` inspection, eliminating `commit: dev` fallback in local builds
- persist foreground server system and error logs to `data/lionsql.log` via `io.MultiWriter(os.Stderr, logFd)`, ensuring parity with daemon mode while keeping non-dev console output clean
- log query execution failures (`[QUERY-ERROR]`) and slow queries (`[SLOW-QUERY]`) in `pkg/engine/sqlexec.go` to `data/lionsql.log` for diagnostic visibility without enabling full `-dev` query tracing
- support PostgreSQL syntax sugar: route `CREATE TEMP TABLE` / `CREATE TEMPORARY TABLE` to session-isolated temporary tables (`__temp_<sessID>_*`), lower `RETURNING` to `OUTPUT` record streaming, and support `LIMIT/OFFSET` (`FEAT-POSTGRES-SYNTAX-SUGAR-1`)
- implement T-SQL `OPENJSON` Table-Valued Function (TVF) with default 3-column mode (`key`, `value`, `type`), `WITH (...)` explicit schema projection, `AS JSON` nested extraction, and JSON path navigation (`FEAT-OPENJSON-TVF-1`)
- add `SubstituteIdentsSinglePass` in `pkg/sqlutil/params.go` for safe, single-pass token-boundary identifier substitution outside strings and comments
- multiplex all WiredTiger secondary indexes of a table into one lazily created `_idx_<Table>.wt` file with `<lower(IndexName)>\x00` key namespaces (`ARCH-WT-FILE-LAYOUT-1`): `CREATE INDEX` (after the first) and `DROP INDEX` become pure transactional key insert/range-delete (no `session->create/drop`, no `EBUSY`), `DROP/TRUNCATE TABLE` handle a single index file, and legacy `_idx_<Table>_<Index>.wt` files are migrated automatically at `Engine.Open` (`pkg/storage/wiredtiger/wt_engine.go`, `pkg/storage/engine.go`, `GEMINI.md` Invariant 15)

### Changed
- encapsulate session temporary and ephemeral objects lifecycle (`TableVars`, `TempTableMap`, `EphemeralTables`, `PreparedStmts`, `Cursors`) under `ClientSession.DrainStorageTablesToDrop()` and `Coordinator.dropSessionStorageTables()` as Single Source of Truth (SSOT), eliminating duplicated map traversals and nil-resets across `CloseSession` and `ResetSession`, introducing `RegisterTableVar` and `GetTableVarPhysical` accessors, and ensuring leak-free teardown (`REFACTOR-SESSION-OBJECTS-LIFECYCLE-SSOT-1` in `pkg/engine/`)
- eliminate `TempTables []string` slice from `ClientSession` and unify session temporary table tracking under `TempTableMap` Single Source of Truth (SSOT), converting linear $O(N)$ slice manipulations into canonical $O(1)$ map lookups and deletions, introducing `TempTablePhysicalNames()` for deduplicated physical table extraction, and updating `CloseSession` and `ResetSession` teardown paths (`REFACTOR-TEMPORARY-TABLES-SSOT-1` in `pkg/engine/`)
- unify transactional DDL undo and commit lifecycle under `tx.Context` and `tx.Manager` as Single Source of Truth (SSOT), introducing LIFO `RollbackActions` and `DeferredActions` execution on rollback and commit, completely eliminating `cs.ddlUndoLog`, `DDLUndoOp`, and manual `executeDDLUndoOps`/`finalizeDDLCommitOps` routines across `CommitSessionTx`, `RollbackSessionTx`, `ResetSession`, and `CloseSession` (`REFACTOR-TRANSACTIONAL-DDL-UNDO-SSOT-1` in `pkg/engine/`, `pkg/tx/`)
- unify transaction management across `ClientSession` under `tx.Manager` as Single Source of Truth (SSOT), completely eliminating legacy `cs.Tx`, `cs.TranCount`, and `cs.TxFailed` struct fields along with deprecated `cs.GetActiveTx()`, introducing canonical accessor methods (`cs.Tx()`, `cs.TranCount()`, `cs.IncTranCount()`, `cs.DecTranCount()`, `cs.ResetTranCount()`, `cs.IsTxFailed()`, `cs.MarkTxFailed()`, `cs.ClearTxFailed()`), eliminating dual-state inconsistency, and synchronizing rollback/session detachment across idle reap, query drain, and session reset routines (`REFACTOR-CLIENT-SESSION-TX-SSOT-1` in `pkg/engine/`, `pkg/tx/`, `pkg/wire/`)

### Fixed
- resolve PostgreSQL Extended Query multiple result sets dropping and stored procedure schema resolution defects by inspecting `RelQueryData` in `ResultColumns()`, streaming `RowDescription`, `DataRow`, and `CommandComplete` for each sequential result set in `handleExecute()`, allowing user-defined `sp_` procedures in `ResolvePreparedProcedure()`, and trimming trailing semicolons in `ParseProcArgs()`, ensuring full PostgreSQL wire protocol v3 compliance (`DEFECT-PGWIRE-EXTENDED-QUERY-MULTIPLE-RESULT-SETS-1` in `pkg/wire/server.go`, `pkg/proc/bytecode.go`, `pkg/proc/compiler.go`, `pkg/engine/proc_bind.go`, `pkg/engine/sqlexec_procs.go`, `test/spec_defects/spec_defect_pgwire_multiset_test.go`)
- resolve TDS RPC multiple result sets dropping defect in respondent execution path by iterating through all sequential result sets in `ExecutionResult.ResultSets`, streaming `COLMETADATA`, row tokens, and `TokenDoneInProc` (`DoneMore|DoneCount`) for each set before emitting final `ReturnStatus`, OUTPUT parameters, and `TokenDoneProc`, ensuring full compatibility with client driver multi-result navigation (`go-mssqldb` `rows.NextResultSet()`, ADO.NET `NextResult()`, JDBC `Statement.getMoreResults()`) (`DEFECT-TDS-RPC-MULTIPLE-RESULT-SETS-1` in `pkg/wire/tds/server.go`, `pkg/wire/server.go`, `test/spec_defects/spec_defect_tds_rpc_multiset_test.go`)
- propagate triggering DML affected row count to `AFTER` trigger execution frame `@@ROWCOUNT` in `fireTriggers` (`[R1-08]`, `FIX-TRIGGER-ROWCOUNT-INITIALIZATION-1` in `pkg/proc/runtime/vm.go`, `pkg/engine/trigger_scope_identity_test.go`)
- support static `ALTER TABLE` DDL statements inside stored procedure bodies via `TokenAlter` parser branch and `OpAlterTable` VDBE instruction (`[R1-09]`, `FIX-PROC-PARSER-STATIC-DDL-1` in `pkg/proc/parser_stmt.go`, `pkg/proc/compiler.go`, `pkg/proc/bytecode.go`, `pkg/proc/runtime/vm_dispatcher.go`, `pkg/engine/proc_bind_test.go`)
- enforce Msg 8115 32-bit `INT` arithmetic overflow check on Volcano/CBO tuple projection expressions (`SELECT n + 1 FROM tbl`) and propagate evaluation errors from `ProjectionIterator` (`[R2 N-08]`, `FIX-INT-ARITHMETIC-OVERFLOW-ERROR-1` in `pkg/execution/eval.go`, `pkg/execution/project.go`, `pkg/engine/int_overflow_test.go`)
- preserve `@@IDENTITY` and `SCOPE_IDENTITY()` across `ClientSession.ExecuteProgram`, anonymous blocks (`execAnonymousBlock`), `execInsertSelect`/`execInsertExec`, and cross-connection CLI queries (`[R2 N-11]` in `pkg/engine/session.go`, `pkg/engine/coordinator_impl.go`, `pkg/engine/sqlexec_select.go`, `pkg/engine/sqlexec_procs.go`, `pkg/proc/runtime/vm.go`)
- parse non-exponent decimal numeric literals as `storage.Decimal` instead of `float64`, preserving arithmetic precision and eliminating binary floating point degradation (`FIX-DECIMAL-LITERAL-ARITHMETIC-PRECISION-1`, commit `b591a784` in `pkg/proc/eval.go`, `pkg/proc/parser_expr.go`, `pkg/engine/decimal_literal_test.go`)
- enforce case-insensitive grouping by default and respect explicit collation in `GROUP BY`, ensuring consistency with `WHERE` equality filter semantics (`FIX-COLLATION-GROUP-BY-CONSISTENCY-1`, commit `0fb9788f` in `pkg/execution/aggregate.go`, `pkg/engine/collation_groupby_test.go`)
- clamp month-end days in T-SQL `DATEADD` for year, quarter, and month parts to target month's maximum days instead of overflowing into following month (`FIX-DATEADD-MONTH-END-CLAMPING-1`, commit `f5258e71` in `pkg/proc/builtins_date.go`, `pkg/engine/dateadd_clamp_test.go`)
- enforce Msg 536 error on negative length arguments to `LEFT`, `RIGHT`, and `SUBSTRING` string builtins (`FIX-STRING-FUNC-NEGATIVE-LENGTH-ERROR-1`, commit `ff473892` in `pkg/proc/builtins_string.go`, `pkg/engine/easy_defects_test.go`)
- enforce Msg 3623 error on mathematical domain violations for `SQRT`, `LOG`, and `LOG10` builtins (`FIX-MATH-DOMAIN-ERROR-1`, commit `ff473892` in `pkg/proc/builtins_math.go`, `pkg/engine/easy_defects_test.go`)
- disallow duplicate variable declarations and procedure parameter shadowing in stored procedure compiler with Msg 134 error (`FIX-PROC-DUPLICATE-VARIABLE-DECLARATION-1`, commit `ff473892` in `pkg/proc/compiler.go`, `pkg/engine/easy_defects_test.go`)
- enforce bounds checks and Msg 8115 arithmetic overflow error when casting numeric values exceeding destination integer types (`TINYINT`, `SMALLINT`, `INT`) (`FIX-CAST-INTEGER-RANGE-OVERFLOW-1`, commit `4bab6331` in `pkg/proc/eval.go`, `pkg/proc/parser_expr.go`, `pkg/engine/cast_overflow_test.go`)
- enforce Msg 8115 arithmetic overflow error on 32-bit `INT` operations exceeding signed 32-bit integer boundaries instead of silently widening to 64-bit integer (`FIX-INT-ARITHMETIC-OVERFLOW-1`, commit `ce5198b8` in `pkg/proc/eval.go`, `pkg/proc/runtime/vm_dispatcher.go`, `pkg/engine/int_overflow_test.go`)
- add regression tests verifying PGWire Simple Query protocol sequential multiple result sets streaming (`d4ed8cbe` in `pkg/wire/multiset_test.go`)
- support VIEW expansion and CTE queries inside stored procedures (`8a73a202` in `pkg/proc/runtime/vm.go`, `pkg/engine/sqlexec_select.go`)
- support MERGE statements inside stored procedures and transactional binding (`cb8a0acc` in `pkg/proc/parser_stmt.go`, `pkg/proc/runtime/vm.go`)
- implement NTILE, PERCENT_RANK, and CUME_DIST window functions (`80bff3e1` in `pkg/execution/window.go`, `pkg/execution/window_ntile_test.go`)
- enforce SCOPE_IDENTITY isolation across nested execution frames and propagate `@@IDENTITY` across AFTER triggers (`d4d33b54` in `pkg/engine/coordinator_impl.go`, `pkg/proc/runtime/vm.go`)
- isolate procedure local temporary table lifecycle and prevent multi-call collisions (`b6356d29` in `pkg/engine/session.go`, `pkg/proc/runtime/vm.go`)
- honor custom seed and increment in IDENTITY column definitions and sequence allocation (`97654e68` in `pkg/proc/parser_ddl.go`, `pkg/storage/wiredtiger/wt_engine.go`)
- support self-correlated EXISTS and NOT EXISTS subqueries without table alias (`ca61c777` in `pkg/planner/planner.go`, `pkg/engine/coordinator_test.go`)
- fix composite primary key handling across Updatable CTE DML (`execUpdatableCTEDML`), `UPDATE/DELETE ... FROM JOIN` (`execUpdateFromJoin`/`execDeleteFromJoin`), `MERGE INTO` (`sqlexec_merge.go`), WiredTiger secondary index cursor (`wtIndexBTreeCursor`), WiredTiger `ON DELETE CASCADE/SET NULL` (`checkReferencingFKsOnDeleteLocked`), and PITR WAL replay (`pitr.go`) (`FIX-COMPOSITE-PK-DML-OVERWRITE-1`, `FIX-WT-INDEX-COMPOSITE-PK-SCAN-1`, `FIX-WT-FK-COMPOSITE-PK-CASCADE-1`, `FIX-MERGE-INTO-COMPOSITE-PK-1`, `FIX-PITR-WAL-COMPOSITE-PK-1`)
- prevent `CompareValues` (`pkg/execution/iterator.go`) and Hash Join `formatKeyVal` (`pkg/execution/join.go`) from calling `sqlutil.CanonicalIdent` on string data values, preserving brackets (`[...]`) and quotes in string equality and join keys (`FIX-STR-COMPARE-CANONICAL-STRIP-1`, `FIX-HASH-JOIN-KEY-CANONICAL-STRIP-1`)
- enforce ANSI SQL 3-Valued Logic (3VL) in stored procedure `IF`/`WHILE` fused comparison jumps (`OpJumpIfEq*`, `OpJumpIfNeq*`, `OpJumpIfLt*`, `OpJumpIfLte*`, `OpJumpIfGt*`, `OpJumpIfGte*`) and procedural expression evaluator (`pkg/proc/evaluator.go`) when operands are `NULL` (`FIX-SP-NULL-EQUAL-3VL-1`)
- enforce explicit `division by zero` and 64-bit integer (`int64`) `arithmetic overflow error: bigint out of range` detection across scalar/row evaluation and VDBE execution (`FIX-DIV-BY-ZERO-ERROR-VISIBILITY-1`, `FIX-ARITHMETIC-OVERFLOW-DETECTION-1`)
- fix T-SQL `DATEDIFF` (`week`, `hour`, `minute`, `second`) to compute unit boundary crossings via truncated timestamps instead of raw duration division (`FIX-DATEDIFF-BOUNDARY-CROSSING-1` in `pkg/proc/builtins_date.go`)
- fix 2-argument `SUBSTRING(str, pos)` with `pos <= 0` truncating the string tail instead of slicing to `len(runes)` (`FIX-SUBSTRING-NONPOSITIVE-POS-1` in `pkg/proc/builtins_string.go`)
- enforce semantic column validation on Window function arguments (`winDef.Args`) and `ORDER BY` column names and ordinal positions (`1 <= pos <= len(projections)`) (`FIX-WINDOW-ARG-INVALID-COLUMN-1`, `FIX-ORDERBY-INVALID-COLUMN-AND-ORDINAL-1` in `pkg/execution/window.go`, `pkg/execution/sort.go`, `pkg/planner/planner.go`)
- close opened left and right child iterators when `SetOpIterator.Open()` or `MergeJoinIterator.Open()` fails mid-initialization (`FIX-SETOP-OPEN-ERROR-CURSOR-LEAK-1`, `FIX-MERGE-JOIN-OPEN-ERROR-CURSOR-LEAK-1` in `pkg/execution/setop.go`, `pkg/execution/merge_join.go`)
- prevent subquery SEMI/ANTI join columns from leaking into SELECT * wildcard projection (`FIX-SUBQUERY-WILDCARD-PROJECTION-LEAK-1` in `pkg/planner/planner.go`, `pkg/engine/subquery_wildcard_leak_test.go`)
- reject non-existent and invalid columns in GROUP BY and Window PARTITION BY / ORDER BY with explicit compiler error (`FIX-GROUPBY-INVALID-COLUMN-VALIDATION-1`, `FIX-WINDOW-INVALID-COLUMN-VALIDATION-1` in `pkg/execution/aggregate.go`, `pkg/execution/window.go`, `pkg/engine/groupby_invalid_col_test.go`)
- implement T-SQL Updatable CTE support for DELETE and UPDATE targeting base physical tables via primary key mapping (`FIX-CTE-DML-UPDATABLE-TARGET-1` in `pkg/engine/sqlexec_explain.go`, `pkg/engine/cte_dml_test.go`)
- guarantee recursive deterministic child iterator and cursor cleanup on Open() failure across Volcano WindowIterator and SortIterator (`FIX-OPEN-ERROR-ITERATOR-LEAK-ALL-1` in `pkg/execution/window.go`, `pkg/execution/sort.go`)
- fix WiredTiger and Volcano iterator cursor leak on Open() failure by guaranteeing immediate deterministic child cleanup in AggregateIterator and executor (`FIX-OPEN-ERROR-CURSOR-LEAK-1` in `pkg/execution/aggregate.go`, `pkg/engine/sqlexec_select.go`, `pkg/engine/open_error_cursor_leak_test.go`)
- fix GROUP BY ordinal position (e.g. `GROUP BY 1`) and projection output alias resolution with bounds checking and non-aggregate expression validation (`FIX-GROUPBY-ORDINAL-POSITION-1`, `FIX-GROUPBY-OUTPUT-ALIAS-1` in `pkg/planner/planner.go`, `pkg/engine/groupby_ordinal_alias_test.go`)
- fix SQL set operator precedence to bind INTERSECT with higher precedence than UNION and EXCEPT across both query planner and execution engine (`FIX-SETOP-INTERSECT-PRECEDENCE-1` in `pkg/planner/setop.go`, `pkg/engine/sqlexec_select.go`, `pkg/planner/setop_test.go`)
- fix ANSI SQL TRIM([BOTH|LEADING|TRAILING] [chars] FROM string) and cutset LTRIM/RTRIM parsing in recursive-descent expression parser (`FIX-SQL-TRIM-BOTH-FROM-PARSING-1` in `pkg/proc/parser_expr.go`, `pkg/proc/builtins_string.go`, `pkg/engine/ansi_sql_regression_test.go`)
- implement FIRST_VALUE and LAST_VALUE window functions across both global partition and sliding window frames (`FIX-WINDOW-FIRST-LAST-VALUE-1` in `pkg/execution/window.go`, `pkg/engine/ansi_sql_regression_test.go`)
- support standard ANSI 2-argument SUBSTRING(str, pos) extracting from position to string end (`FIX-SUBSTRING-TWO-ARGUMENTS-1` in `pkg/proc/builtins_string.go`, `pkg/engine/ansi_sql_regression_test.go`)
- fix `UPDATE ... FROM JOIN` and `DELETE ... FROM JOIN` statements dropping `FROM` join clauses during parsing and failing to propagate joined conditions to target records (`FIX-UPDATE-FROM-JOIN-PROPAGATION-1` in `pkg/engine/dml_parser.go`, `pkg/engine/sqlexec_dml.go`, `pkg/engine/update_delete_from_join_test.go`)
- fix `AVG(...) OVER (ORDER BY ...)` sliding and cumulative frames falling back to single-row scalar argument evaluation in `pkg/proc/eval.go` and `pkg/execution/project.go` (`FIX-WINDOW-AVG-SLIDING-FRAME-1`)
- enforce `HAVING` clause semantic validation rejecting non-aggregate columns not present in `GROUP BY` with explicit compiler error (`FIX-HAVING-NON-AGG-VALIDATION-1` in `pkg/execution/aggregate.go`, `pkg/engine/having_semantic_test.go`)
- fix T-SQL `LEN()` trailing space calculation by trimming trailing spaces while preserving PG `LENGTH()` full character count (`FIX-TSQL-LEN-TRAILING-SPACES-1` in `pkg/proc/builtins_string.go`, `pkg/proc/tsql_len_test.go`)
- fix T-SQL `ISNULL(check, repl)` truncation semantics to bind strictly to the data type and precision/length of `check_expression` (`FIX-TSQL-ISNULL-TRUNCATION-1` in `pkg/proc/builtins_sys.go`, `pkg/proc/eval.go`, `pkg/engine/tsql_isnull_sql_test.go`)
- fix VDBE bytecode `OpAnd` and `OpOr` 3-Valued Logic (3VL) evaluation in `pkg/proc/runtime/vm_dispatcher.go` ensuring `TRUE AND NULL` and `FALSE OR NULL` return `NULL` (`FIX-3VL-AND-OR-NULL-LOGIC-1` in `pkg/proc/runtime/vm_dispatcher.go`, `pkg/engine/three_valued_logic_test.go`)
- fix VDBE `execUpdateWhere` and `execDeleteWhere` silently swallowing `f.tx.Get` serialization/conflict errors into 0-row success (`return 0, nil`) in `pkg/proc/runtime/vm.go`, properly propagating non-`ErrKeyNotFound` errors to callers
- fix WiredTiger `getRawBytesLocked` in `pkg/storage/wiredtiger/wt_engine.go` masking `WT_ROLLBACK` (-31800) into `storage.ErrKeyNotFound`, ensuring explicit `storage.ErrSerializationFailure` propagation on write conflicts
- resolve interactive session variable arithmetic evaluation bug (`SET @var = @var + 50`) by binding `proc.EvalRowExpr` to preserve typed numeric/string values in `cs.Vars` (`FIX-SESSION-VAR-EXPR-EVAL-1`)
- fix DDL AST parser false-positive 'Type before column name' detection when column name is also a data type keyword followed by another data type keyword (e.g. `UUID VARCHAR(255)`) in `pkg/proc/parser_ddl.go`
- complete Phase 4 of `ENGINE_AST_PARSER_MIGRATION_PLAN.ko.md` (`REFACTOR-ENGINE-AST-PARSER-1`): migrate `pkg/engine/sqlexec_cursor.go` and `pkg/engine/sqlexec_conditional_ddl.go` to `pkg/proc` parser/lexer (`ParseServerCursorDeclare`, `ParseServerCursorFetchOrMove`, `ParseServerCursorOpenOrClose`), eliminate `parseCursorParams` and `strings.Fields`/`strings.Index`, and expand `TestArch_NoManualSQLParsingInDDL` AST guard coverage
- complete Phase 2 & Phase 2.5 (`ARCH-AST-GUARD-1`) of `ENGINE_AST_PARSER_MIGRATION_PLAN.ko.md`: eliminate all 10 manual string-slicing DDL helpers (`parseColumnDefault`, `parseColumnCheckExpr`, `parseDecimalPrecisionScale`, `parseCreateTablePrefix`, `parseAlterTablePrefix`, `parseTruncateClause`, `parseSQLDataType`, `splitColumnDefs`, `cleanDefaultExpr`, `parseForeignKeyClause`) from `pkg/engine/sqlexec_ddl.go` (-891 lines), migrate all DDL handlers to `pkg/proc` Pratt AST, and lock down `sqlexec_ddl.go` with `TestArch_NoManualSQLParsingInDDL` (`pkg/engine/arch_guard_test.go`)
- implement full DDL AST and recursive-descent parser in `pkg/proc/ast.go` and `pkg/proc/parser_ddl.go` (Phase 1 of `ENGINE_AST_PARSER_MIGRATION_PLAN.ko.md`): support complete `CREATE TABLE` (constraints, defaults, FK actions, `PARTITION BY`, `WITH` options), compound `ALTER TABLE` (`AlterTableStmt` with 16 typed `AlterTableAction` variants), `DROP TABLE`, `DROP INDEX`, `TRUNCATE`, `DROP VIEW`, `CREATE/DROP STATISTICS`, `REINDEX`, and `TestArch_LexerEncapsulation` AST guard (`pkg/proc/ddl_ast_test.go`)
- refactor `pkg/proc/lexer.go` and `pkg/proc/characteristics.go` (Phase 0 of `ENGINE_AST_PARSER_MIGRATION_PLAN.ko.md`): enforce defensive forward-progress invariant in `NextToken()`, fix standalone `.` infinite loop, deduplicate 4-way dot-chaining identifier helpers (`readDelimitedIdentifier`, `readChainedSuffix`, `consumeRawDotChain`), and eliminate direct `l.ch`/`l.readChar()` encapsulation violations via `ConsumeDotIfPresent()`
- complete Docker E2E full integration verification for Wiki.js v2 (42 tables) and GoCD v24.1.0 (107 Liquibase changesets, 25 tables, `_BUILDS`/`_STAGES` views, trigger functions) and publish official reports (`notes/reports/WIKIJS_INTEGRATION_REPORT.ko.md`, `notes/reports/GOCD_INTEGRATION_REPORT.ko.md`)
- refine Web Studio Tables & Records UI layout by positioning `+ New Table` as the right-aligned primary header CTA and isolating `Drop Table` inside a dedicated Danger Zone at the bottom of Schema & DDL subview (`pkg/ui/dashboard.html`, `pkg/ui/embed_test.go`)
- support PostgreSQL `CREATE OR REPLACE FUNCTION ... RETURNS TRIGGER AS $$ ... $$` dollar-quoted bodies and `CREATE OR REPLACE TRIGGER ... EXECUTE PROCEDURE ...` syntax for Liquibase migrations (`pkg/proc/lexer.go`, `pkg/proc/parser_ddl.go`, `pkg/engine/sqlexec.go`)
- support `<> ALL ('{...}')` array comparison in `pkg/proc/eval.go` and `string_agg` / `count(*)` virtual catalog aggregation in `pkg/catalog/virtual/result.go`
- enforce two-tier row size limits across storage engine: Layer 1 In-Row inline limit 8,060 bytes (`storage.MaxInlineRowSize = 8060`, `ErrInlineRowTooLarge`) and Layer 2 Max Logical Row limit 16 MB (`storage.MaxRowSize = 16 * 1024 * 1024`, `ErrRowTooLarge`) with unit tests and DDL validation (`GEMINI.md` [Invariant 13])
- implement `pg_catalog.pg_get_keywords()` virtual catalog view supporting JDBC `DatabaseMetaData.getSQLKeywords()` for Liquibase and Metabase migrations
- restructure architecture and specification documents into canonical `doc/internal/` and `doc/` directories, promoting Unified TxManager (`doc/internal/UNIFIED_TX_MANAGER_ARCHITECTURE.ko.md`), Physical Table Format (`doc/internal/PHYSICAL_TABLE_FORMAT.ko.md`), 2-Tier Parser (`doc/internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md`), VDBE Directory, and Spec-Out catalog with 278 link instances safely updated
- codify LionSQL 4 Core Pillars architecture in `doc/ARCHITECTURE.ko.md`
- add dedicated enterprise regression test suites for composite unique NULLs, dynamic derived tables, PGWire NULL binding, and info_schema data types across storage and wire engines
- design and codify Unified Transaction Manager (TxManager) and 4 Core Pillars architecture in `notes/plans/UNIFIED_TX_MANAGER_PLAN.ko.md` (`ARCH-UNIFIED-TX-MANAGER`)
- support dual-parser automatic fallback for `ALTER PROCEDURE` with vendor clauses (c9db8e6d)
- implement Single Page Application (SPA) Chroot handler with `os.DirFS` subfolder assets and immutable caching (c9db8e6d)
- enforce T-SQL Hekaton PK rules: `DURABILITY = SCHEMA_AND_DATA` requires PK (Msg 41321), `DURABILITY = SCHEMA_ONLY` allows PK-less table creation with synthetic `_row_id` (c9db8e6d)
- support currency-symbol string parsing (`$`, `₩`, `€`, `£`, `¥`), parenthesized negatives, style 1/2 formatting, and `LEN(MONEY)` 2-decimal parity (c9db8e6d)
- support `GENERATE_SERIES(start, stop [, step])` for table-valued functions and set-returning projections (c9db8e6d)
- support 0x hex binary literals (`TokenBinary`) in T-SQL procedural expressions and binary repetition in `REPLICATE` (`FIX-LEXER-HEX-BINARY-LITERAL-1`)
- support `@@MAX_PRECISION` system function/variable returning standard precision 38
- ingest and integrate 4 canonical T-SQL external corpora into Gate 5 oracle suites: Microsoft Northwind & Pubs (14 tables, M:N orders, reports-to hierarchy), ANTLR4 T-SQL grammar (MERGE, hints, windowing), Knex.js MSSQL builder (output inserted, offset-fetch, migration locks), and Apache Calcite T-SQL builtins (charindex, reverse, datediff, iif) (`CORPUS-NORTHWIND-PUBS-1`, `CORPUS-ANTLR-TSQL-1`, `CORPUS-KNEX-MSSQL-1`, `CORPUS-CALCITE-TSQL-1`)
- verify GoCD enterprise CI/CD schema migration, Liquibase locks, agent registry, and pipeline triggers across both PGWire (:5433) and TDS (:1433) (`INTEG-GOCD-1`)
- verify Wiki.js modern enterprise wiki Knex/Drizzle migrations, page CRUD revisions, and bracket syntax across both PGWire (:5433) and TDS (:1433) (`INTEG-WIKIJS-1`)
- publish GoCD and Wiki.js official enterprise integration guides for both PGWire and TDS listeners (`guide/GOCD_INTEGRATION_GUIDE.*`, `guide/WIKIJS_INTEGRATION_GUIDE.*`)
- clean re-initialize fresh databases and verify compatibility for 7 major enterprise services (Grafana, Gitea, Metabase, Casdoor, Vaultwarden, Umami, Apache Answer) with full dual-protocol coverage across PGWire (:5433) and TDS (:1433)
- update all 14 official integration guides and catalog index in `guide/` to official release v0.93.0+

### Fixed
- resolve DDL AST parser regressions from `sqlexec_ddl` migration: support `$` in identifiers, dot-prefixed table names (`.t1`), computed column definitions (`col AS expr PERSISTED`), table constraint trailing options and filegroup clauses (`ON [PRIMARY]`, `WITH (...)`, `TEXTIMAGE_ON`), `ALTER TABLE ADD [CONSTRAINT] DEFAULT ... FOR ...`, and full SQL Server data type keywords (`DATETIMEOFFSET`, `BPCHAR`, `SYSNAME`, `JSONB`, `BYTEA`) in `pkg/proc/parser_ddl.go`, `pkg/proc/lexer.go`, and `pkg/proc/parser.go`
- resolve Lexer infinite loop on PostgreSQL positional parameters (`$1`, `$2`) and standalone `$` tokens by ensuring forward character advancement (`l.readChar()`) in `pkg/proc/lexer.go`
- route PGWire prepared statements referencing catalog views (`_builds`, `_stages`) to Tier-2 CBO View Expansion instead of VDBE physical table scans (`referencesCatalogView` in `pkg/wire/server.go`)
- expose PostgreSQL JDBC `DatabaseMetaData.getColumns()` required fields (`nspname`, `atttypmod`, `attlen`, `attnotnull`, `relname`, `adsrc`) in `pkg/catalog/virtual/pg.go`
- filter synthetic primary key (`_row_id`) from wildcard projections (`SELECT *`) in `pkg/execution/project.go`
- resolve composite unique index duplicate check false-positives when containing NULL columns (`Value.ContainsNull`) across `memengine` and `wiredtiger`
- resolve transaction snapshot visibility for dynamic temporary derived tables (`#__dt_*`) in `memengine`
- resolve Casdoor PGWire migration type mismatch by mapping virtual info_schema to standard SQL type names (`pgInfoSchemaDataType`)
- resolve Casdoor VDBE Fast-Path NULL parameter binding as SQL NULL instead of string `"NULL"` in `handleExecute`
- resolve Casdoor TDS XORM index query by providing `type_desc = 'NONCLUSTERED'` in virtual system catalog
- resolve identifier join filter misclassification in `sqlutil.ExtractEqualityFilter`
- enforce 0600 file permissions on atomic configuration file writes (`WriteToFileAtomic`)
- enforce deterministic configuration hierarchy (CLI > Env > Config File > Defaults) and eliminate environment variable overrides of explicit CLI arguments
- disallow empty cluster tokens when replication/clustering is configured and normalize peer endpoints (`none`, `null`, `nil`, `[]`)
- enforce complete TLS certificate and key pairs; reject incomplete single-file TLS configurations fail-closed
- route HTTP listener runtime errors into graceful shutdown pipeline with non-zero exit codes to prevent stale locks
- fail-closed immediately upon system catalog metadata initialization errors (`SetPersistenceDir`)
- propagate WiredTiger cursor move and scan errors in `WTCursor`, `wtIndexBTreeCursor`, `DropPartition`, and `GetPartitions`
- enforce in-memory engine storage memory limits (`checkMemoryLimitLocked`) on the `Commit()` path
- eliminate `InsertRow` caller slice mutation side-effects via upfront defensive cloning
- support string date/time representations in `compact` FlatRecord Datetime encoder
- prevent disappearing WAL paths by handling rollback rename failures in `WALWriter.Rotate` and rollback in-memory renames on catalog save failures
- preserve rotated WAL segments (`.frozen.*`) on archive failures in `WALArchiver.RotateAndArchive` to guarantee zero data loss and propagate manifest update errors
- support `TypeReal` and `TypeBinary` byte calculations in `DATALENGTH` and enforce `BINARY(N)` zero-padding in `CAST`/`CONVERT`
- enforce PITR base backup point-in-time and SnapshotLSN validation, skip pre-backup WAL records, and detect missing LSN gaps fail-closed (`FIX-PITR-BASE-BOUNDARY-AND-LSN-GAP-1`)
- propagate `IsFixed` flag to VDBE `OpCast` and preserve binary types in VM `valToAny` to guarantee binary casting precision
- calibrate Babelfish oracle suites (`1415_babel_datalength`, `678_babel_operator_binary_whitespace`) against authentic Microsoft SQL Server 2022 ground truth (`COMPAT-BABELFISH-CALIBRATION-86`)
- calibrate Babelfish oracle suites (`1608_babel_update_with_var`, `1572-1574_babel_test_conv_int_to_varbinary_binary*`, `1562_babel_tdscollation`, `1349_babel_atatuservar`) against Microsoft SQL Server 2022 ground truth (`COMPAT-BABELFISH-CALIBRATION-P2`)

### Changed
- unify `memengine` onto pointerless `compact` mode and remove legacy `performance` mode (0ed35ad9)
- modernize CLI storage flags to `-engine wiredtiger|compact` and remove obsolete `-ephemeral` (0ed35ad9)


## [0.93.0] - 2026-11-16

### Added
- complete P1 Mini-Batch M3 cursor tx lifecycle, BEGIN...END block routing, and parser CTE/INTO support (3 items) (74796330)
- complete P1 Mini-Batch M4 SPA assets, WAL apply error propagation, portal limit and read deadlines (4 items) (966a9878)
- complete P1 Mini-Batch M5 webhook abort, shutdown sync, daemon PID, and T-SQL matrix (3 items, 18/18 Medium 100%) (cd814166)
- implement T-SQL priority group A compound assignments, waitfor delay, and cursor rows (1f4b7976)
- introduce orthogonal --disk and --memory storage option hierarchy (CFG-STORAGE-OPT-1) (408c2119)
- refactor to MemoryMode and promote compact layout as default (CFG-MEMORY-COMPACT-DEFAULT-1) (6f1b31dd)
- implement modular OS path boundary validation and SQLite WAL2 dual-WAL compaction (50a46694)
- enforce case-insensitive table lookup across in-memory AOF replay pipeline (Scope-012) (6b319133)
- enforce recursive CTE MAXRECURSION limit and APPLY left-side row guardrail (5b521650)
- support legacy comparison operators (!<, !>) and quantified operators (ALL, ANY, SOME) (2e60b63f)
- support T-SQL table variables (DECLARE `@tbl` TABLE) in stored procedures and batches (acf9ab3e)
- sort sprint list by IN_PROGRESS, PENDING, DONE order (6428672c)
- mark -memory=performance deprecated prior to v1.0 (DEPRECATE-OCC-PERF-1) (16eeaf7e)
- add milestone filtering and atomic temp file backup to sprint tracker (136a9a73)
- implement bounded correlated subquery memoization (PERF-SUBQUERY-MEMO-1) (1b5b1dbc)
- enforce cluster token authentication for HA endpoints (AUDIT-FULL-040) (3b19fc93)
- support SSMS Object Explorer sub-node expansion and cross-compile windows binary (2d5c8ef5)
- embed demo_seed.sql in binary and unify web studio sample data (3848ced0)
- promote -engine as primary storage option and standardize -disk to compact (00bc8277)
- expand Gate 5 to 3,000 T-SQL & Babelfish suites and resolve 8 T-SQL parity bugs (29c522a7)
- vendor 5 external corpora into test/corpora and prune synthetic padding to 1,289 authentic Gate 5 suites (f6be0160)
- persist and enforce storage engine manifest in data directories (FEAT-DATADIR-ENGINE-MANIFEST-1) (0d039b77)
- enforce readonly 0444 permission on TASKS.md backup generation (93587c1d)
- support INSERT INTO ... EXEC stored procedure execution (FIX-TSQL-INSERT-EXEC-1) (db66723a)
- support FROM (VALUES ...) derived tables and column aliases (FIX-SQL-DERIVED-VALUES-1) (ec7aa9e5)
- support CREATE TRIGGER ... FOR as AFTER synonym (FIX-TRIGGER-FOR-KEYWORD-1) (e6d2cecf)
- support XACT_STATE and integrate AdventureWorksLT into Gate 5 (FIX-TSQL-XACT-STATE-1) (02417f53)
- support CAST MAX types and MONEY scale 4, realign money oracle expectations (FIX-TSQL-CAST-MAX-AND-MONEY-1) (09dce6a9)
- return RPC OUTPUT params via RETURNVALUE and bind declared procedure defaults (FIX-TDS-RPC-OUTPUT-TOKEN-1) (e64044ca)
- propagate procedure return status via TDS RETURNSTATUS token (FIX-TDS-RPC-RETURN-STATUS-1) (7ce4a114)
- implement SQL Server DatabaseMail external worker and sp_send_dbmail (FEAT-DATABASE-MAIL-EXTERNAL-WORKER-1) (c2e86f2a)
- default list command to active tasks excluding DONE (68a010be)
- atomic transactional DDL rollback and session-transaction boundary isolation (FEAT-TRANSACTIONAL-DDL-1) (10269199)
- physical B-Tree secondary index materialization and O(log N) scan (FEAT-WT-SECONDARY-INDEX-BTREE-1) (2d41ce60)
- automate Dual-AI pre-release audit pipeline and Gate 0 verification (FEAT-DUAL-AI-AUDIT-PIPELINE-1) (682d3d59)
- support T-SQL JSON functions JSON_OBJECT, JSON_ARRAY, JSON_PATH_EXISTS and JSON type (FIX-TSQL-JSON-FUNCTIONS-EXT-1) (659b8c0f)
- enforce Zero-Tampering Oracle Test Invariant with 4-layer defense (RULE:ZeroOracleTampering) (927467cb)
- register interactive CLI entrypoint specification and resolve dynamic DEFAULT evaluation (0843728d)
- support live WiredTiger TableRowCount and 30k-row bounded reservoir sampling (PERF-CBO-STATS-BOUNDED-1) (72025398)
- support TDS sequential multiple result sets streaming (FEAT-TDS-MULTIPLE-RESULT-SETS-1) (9021ac76)
- support ROWVERSION data type with monotonic `@@DBTS` stamping on insert and update (FEAT-TYPE-ROWVERSION-MONOTONIC-COUNTER-1) (09e40504)
- populate value-verified expected answers for Babelfish Oracle suites (RULE:ZeroOracleTampering) (29d30f4d)
- verify and enforce automatic VDBE plan cache invalidation on table DDL (FEAT-VDBE-PLAN-CACHE-DDL-INVALIDATE-1) (ba7d8878)
- support interactive shell and headless execution flags (FEAT-CLI-INTERACTIVE-ENTRYPOINT-1) (57303eb3)
- prevent concurrent data directory access with OS-level dirlock and fix WAL handle cleanup (4b68077e)

### Fixed
- enforce negative register bounds, recursion depth limits, and safe cursor type assertions (1fcc7729)
- guard 64-bit integer overflow in tuple/flat codecs and skiplist bounds (f56f7d2c)
- reset WT session on commit failure, drain bgSaveLoop on reopen, and log flat codec errors (03f37c90)
- close right child in HashJoin, propagate Sort spill decode errors, clamp Window bounds, and guard expression index in NL join (5e7bfce6)
- unescape MERGE quotes, support cursor CLOSE/OPEN lifecycle, enforce VM cursor open state, and avoid phantom temp tables (990ff011)
- ensure doctor closes engines on probe error, restore terminal on password SIGINT, and release Windows 1ms timer (cc5850ca)
- complete P1 Mini-Batch M1 catalog persistence and DDL integrity (5 items) (c6c95632)
- complete P1 Mini-Batch M2 APPLY row cap, sort spill cleanup, derived table rollback (3 items) (326c4867)
- remediate code audit findings in arithmetic overflow, timer lifecycle, delay validation, and tests (c34fddf7)
- remediate 3-day scope audit findings in virtual catalog sort, overflow, nil deref, cursor open, and TDS RPC tokens (81d1ae5f)
- delegate GetTableRowCount in sessionSource and match sys.indexes set in tests (5883d24f)
- resolve remaining P1 high-complexity audit defects (AUDIT-PATCH-P1) (c3e6a4db)
- apply Group A and B edge-case guards and T-SQL parity fixes (18cbb316)
- prevent WAL failure state leak and cursor use-after-free on closed session (892aeb12)
- add background SessionPool sweep and idle ClientSession reclamation (7d53d230)
- harden MemoryCompact RDB recovery, composite-PK FKs, and TIME codec (TEST-OCC-FLAT-1..3) (af21018d)
- resolve MemoryCompact audit findings and race conditions (F1-F6) (0dd2c314)
- resolve audit defects 005, 006, 014-017, 023, 038 with lock-free sequence and 3VL fixes (074b3c69)
- resolve XORM index WHERE filtering and FK referenced_object_id binding (5e4eda93)
- harden execXORMIndexes with schema stripping, PK branching, and key_ordinal ordering (01e49cee)
- harden execReferentialConstraintsForeignKey with parent table normalization and safe defaults (516bd557)
- use ScanPgParams in inferParamOID to prevent param boundary collision and isolate literals (9ff4a0bd)
- replace raw strings.Index keyword matches with FindTopLevelKeyword in sqlexec, cursor, merge, select, and tds (f5aa601d)
- replace unquoted equal sign matching with FindTopLevelChar in pk_bypass and sqlexec_dml (fe8d85c0)
- replace unbalanced paren parsing with sqlutil primitives (AUDIT-INDEX-B, Invariant 12) (30de8075)
- eliminate context-blind strings functions across wire and tds (AUDIT-STRINGS-WIRE) (86ff0f78)
- replace context-blind strings functions with sqlutil primitives (AUDIT-STRINGS-CATALOG) (1939490d)
- replace context-blind strings functions with sqlutil primitives (AUDIT-STRINGS-ENGINE) (1afb9c19)
- replace context-blind strings functions with sqlutil primitives (AUDIT-STRINGS-PLANNER) (29a7489a)
- replace dispatch and query utils strings functions with sqlutil primitives (AUDIT-STRINGS-DISPATCH) (ffe1d8c1)
- eliminate remaining strings anti-patterns across engine modules (AUDIT-STRINGS-ENGINE-REST) (0d0dd194)
- replace manual setop order by and limit parsing with sqlutil (AUDIT-STRINGS-PLANNER-SETOP) (8267a44e)
- finalize strings anti-patterns removal across procs, rules, and copy (AUDIT-STRINGS-FINAL, Invariant 12) (fdc2646b)
- preserve high-precision NUMERIC decimals without float64 truncation (AUDIT-FULL-032) (6261e8d0)
- validate ALL_HEADERS structure to prevent large RPC stream corruption (AUDIT-FULL-008) (690e29c7)
- reject unauthenticated requests and terminate failed login sessions (AUDIT-FULL-033) (9f26d883)
- calculate B_VARCHAR and US_VARCHAR length in UTF-16 code units (AUDIT-FULL-034) (29d2348c)
- protect administrative endpoints and real-time streams with auth guards (AUDIT-FULL-035) (a0df29e8)
- escalate /api/backup to superuser authority to prevent privilege escalation (AUDIT-FULL-037) (05065f4b)
- persist rotated token key to disk on RevokeAllTokens (AUDIT-FULL-039) (3b9d59e2)
- load immutable tablesAtomic snapshot during RDB persistence (AUDIT-FULL-004) (1fabc6b3)
- instant DDL defensive bounds fallback and thread-safe addColumnValues (AUDIT-FULL-001) (f290dca0)
- eliminate unsynchronized tables map access in FK cascade operations (AUDIT-FULL-009) (c226e713)
- preserve all close I/O errors using errors.Join (AUDIT-FULL-002) (d8daaa31)
- prevent table query hijacking by subquery projections and sync web studio proc count (742c0157)
- handle smo server properties batch and make demo seed idempotent (1a1ca8ba)
- enforce empty catalog guard on cli -seed to protect existing data (ed6e25fa)
- display active engine and compact disk backend in startup banner (eaa64728)
- support SSMS Object Explorer stored procedures and parameters enumeration (cbc1a69f)
- unify `@@SERVERNAME` with MSSQLSERVER and add OBJECT_DEFINITION for SSMS scripting (8a7a3987)
- map SERVERNAME in standalone SERVERPROPERTY metadata query to MSSQLSERVER (72826ce4)
- type Number and procedure parameters as smallint to resolve SMO GetInt16 InvalidCastException (4a7dd6b3)
- complete Pre-1.0 final static safety-net audit and report (AUDIT-FINAL-SAFETY-NET-1) (b05886a9)
- resolve STRING_AGG returning NULL in GROUP BY and WITHIN GROUP queries (FIX-GROUPBY-STRING-AGG-1) (a0d01c7b)
- support CREATE/DROP TABLE and INDEX DDL inside stored procedures (FIX-PROC-TEMP-TABLE-DDL-1) (64495179)
- support EXEC `@rc` = proc return status variable capture (FIX-PROC-EXEC-RETURN-VAR-1) (4e1e852e)
- support parenthesized SELECT queries and setop branches (FIX-SQL-PAREN-SELECT-1) (15035b7f)
- resolve cursor lifecycle deallocation and case-insensitive re-declaration (FIX-CURSOR-LIFECYCLE-1) (32c0f749)
- support hidden rowid allocation in VM and comments in multi-word keywords (FIX-VM-HIDDEN-ROWID-1) (4df59f21)
- execute top-level and procedure SELECT `@var` = expr as T-SQL assignment (FIX-TSQL-TOPLEVEL-SELECT-ASSIGN-1) (a8228ff9)
- stream PRINT and informational messages via TDS INFO token (FIX-TDS-PRINT-INFO-TOKEN-1) (6cfcf6d4)
- map TDS constraint and engine errors to SQL Server standard numbers (FIX-TDS-ERROR-NUMBER-MAP-1) (8bcf7c7b)
- propagate cursor iteration errors to prevent silent data omission (FIX-WT-CURSOR-ERROR-PROPAGATION-1) (ce47cfe8)
- decouple REAL float32 from FLOAT float64 across tuple codec and wire protocols (FIX-TYPE-REAL-FLOAT-DISTINCTION-1) (7f4890ca)
- enforce immutable tuple snapshot evaluation for atomic multi-column UPDATE swaps (FIX-UPDATE-SNAPSHOT-COLUMN-SWAP-1) (60c3a027)
- eliminate silent swallowing of serialization errors in tx.go (RULE:ExplicitError) (9e96df0f)
- surface secondary index restoration errors in table_data.go (RULE:ExplicitError) (067e8fa4)
- enforce consistency between transaction termination and pool returns (db6940c1)
- return explicit decoding errors on flat record failure and enforce fsync commit consistency (b32126f9)
- enforce overwrite=false on unique index cursors to prevent silent duplicate overwrites (FIX-WT-UNIQUE-INDEX-OVERWRITE-FALSE-1) (a1766a8a)
- enforce SQL-92 three-valued logic for NOT IN predicates containing NULLs (FIX-EVAL-NOT-IN-NULL-3VL-1) (f8101ce8)
- force-rollback abandoned transactions during idle session reap (FIX-HTTP-REAP-ABANDONED-TX-1) (29680359)
- remove new secondary index keys on savepoint rollback to prevent orphan entries (FIX-WT-SAVEPOINT-INDEX-CORRUPTION-1) (b1d5792d)
- exempt T-SQL table variables from transaction rollback per MS SQL Server standard (FIX-TABLE-VAR-TX-ROLLBACK-EXEMPT-1) (c453be33)
- guarantee transactional truncate rollback atomicity and robust pk resolution (FIX-TRUNCATE-TX-ROLLBACK-DEFERRED-1) (15a20636)
- guarantee TDS ENVCHANGE token emission on database context switch (FIX-TDS-USE-ENVCHANGE-TOKEN-1) (11eab88c)
- guarantee TDS DONE_ERROR token on batch error and query panic recovery (FIX-TDS-BATCH-ERROR-DONE-TOKEN-1) (944f2545)
- defer transaction rollback on session close until in-flight queries drain (FIX-SESSION-DRAIN-CLOSE-UAF-1) (7d804dcb)
- support dayofyear and weekday in DATEDIFF and DATEDIFF_BIG (FIX-DATEDIFF-BIG-DAYOFYEAR-1) (6faa3fff)
- raise error 8145 on unknown named parameter and 8144 on excess arguments (FIX-EXEC-UNKNOWN-NAMED-ARG-1) (54275a0a)
- auto-rebuild on secondary index restore failure and fallback to table scan on disabled index (FIX-SECONDARY-INDEX-RECOVERY-FALLBACK-1) (d652a141)
- allow unique key reuse after delete or update in same transaction (FIX-TX-UNIQUE-KEY-RELEASE-COLLISION-1) (20ea3a79)
- atomic rollback of partial mutations on commit failure (FIX-COMMIT-PARTIAL-MUTATION-RECOVERY-1) (27ca7619)
- enforce fail-closed catalog consistency on DDL WAL failure (FIX-MEMENGINE-DDL-WAL-FAILCLOSED-1) (f4424f9d)
- enforce hybrid temp table commit atomicity, fail-closed taint on fsync, and propagate rollback index errors (FIX-HYBRID-TX-SPLIT-BRAIN-1, FIX-WT-FSYNC-FAIL-CLOSED-1, FIX-ROLLBACK-INDEX-RESTORE-ERROR-HANDLING-1) (246293dd)
- propagate table variable index errors on rollback and harden wal replay index restore (FIX-ROLLBACK-INDEX-RESTORE-ERROR-HANDLING-1) (b1534cb3)
- prevent lost updates and enforce write conflict detection on concurrent updates (FIX-CONCURRENT-UPDATE-LOST-UPDATE-1) (c94be546)
- complete v0.93.0 pre-flight hardening and gate verification (a1364f05)
- fail fast on discovered corrupted config files instead of silent fallback (514e93ff)
- enforce fail-closed startup on corrupted RDB snapshot and document lionsql cli (7eff8d3f)
- add WAL frame CRC32 checksum, snapshot/dir fsync, and double-crash safe WAL recovery (34f77e44)
- roll back partial WAL writes and open new file before closing in Rotate/Truncate (a4375a18)
- open and verify staging file before os.Rename and Close in Rotate and Truncate (17d67dc7)
- taint memengine WAL writer on fatal fsync failure to match WiredTiger fail-stop behavior (bccbf8be)
- remediate 22 pre-v0.93.0 dual-AI adversarial audit defects and codify MemoryModePerformance deprecation (ae504b3f)
- remediate defects AUDIT-093-001, 003, 004, 005, 006, 010, 011 (63c9144c)
- remediate defects AUDIT-093-002, 007 (db98370d)
- remediate defects AUDIT-093-008, 009, 017, 018 (ab276386)
- remediate defects AUDIT-093-012, 013, 014, 015, 016 (26cc59a7)
- remediate defect AUDIT-093-019 (e97525ea)
- remediate defects AUDIT-093-020, 021, 022 (e5f1561e)
- use kernel32.dll for LockFileEx and UnlockFileEx on windows (b2c2c947)
- resolve core Gate 5 Babelfish and T-SQL procedure compatibility defects (b7e7718d)
- calibrate Babelfish oracle ground truth to SQL Server and implement sp_prepare in VDBE VM (5dd069ff)
- replace fragile BSD sed with portable python script for release notes registration (ebdd576d)

### Performance
- tune handshake timeout from 15s to 10s for faster Slowloris connection reclamation (0a4a6682)
- eliminate per-row allocations and add chunked streaming for PGWire and TDS (ccde5a46)
- bypass WiredTiger CGo for temporary tables via embedded memengine (PERF-HYBRID-TEMPMEM-1) (1cc16aa4)
- decode FlatRecord scans into query Arena slabs via ArenaRowCursor (PERF-OCC-FLAT-DECODE-1) (a7d87b1a)
- delegate REST filter LIKE matching to canonical sqlutil.MatchLike (AUDIT-FULL-036) (84b70a88)
- push down implicit LIMIT 1 early-exit to EXISTS subqueries (PERF-EXISTS-SUBQUERY-LIMIT-1) (d7e87e97)

### Documentation
- persist SSMS Object Explorer compatibility plan and sync TODO/sprint backlog (96528536)
- register AI app starter positioning backlog (AI-STARTER-1~4) (2b4373ed)
- sync all missing TODO.md tasks to sprint DB and add mandatory DB dual-sync directive header (399ce5be)
- resolve broken markdown links after notes folder restructuring into plans and reports (d45841c5)
- formalize dual-ai adversarial audit protocol and add diff extractor tool (702acc37)
- supersede in-process reboot plan with logical namespace database prefix architecture (084171da)
- document 6 mandatory regression test specs for logical namespace edge cases (dc8c1d6f)
- register hybrid in-memory bypass and dual-sync sprint tasks (e0dd134b)
- register In-Memory OCC delta workspace and zero-lock epoch tasks (PERF-OCC-DELTA-1, PERF-OCC-ZERO-LOCK-1) (6090cd7a)
- permanently spec-out in-memory partial delta workspace (PERF-OCC-DELTA-1) (d0381288)
- persist in-memory OCC delete-then-insert anomaly postmortem (Scope-005) (d98e5928)
- finalize P1 audit remediation tracker and sync sprint db (47/47 100% complete) (2eb8712a)
- update CLI output to v0.92.0 and synchronize benchmark metrics with doc/BENCHMARK.md (d7435c88)
- record incremental dual-ai audit from 2eb8712 to 18cbb31 and patch edge cases (f00cc3bc)
- deprecate TODO.md, consolidate query/audit plans, and update backlog (fb88a21a)
- synchronize TSQL compatibility matrix with inline TVF, STRING_SPLIT, and namespace/bypass status (c58e1e53)
- add 2026-11-11 wire, temp-bypass, and OCC compact benchmark report (96eb34bf)
- document compact default, performance deprecation, and ArenaRowCursor ADRs (b1d1edf6)
- codify Invariant 27, finalize audit report, and sync sprint tasks (263a3296)
- sync AUDIT-FULL-SQL-CORE and AUDIT-FULL-WIRE-SEC completion status (3eb33802)
- pull forward TSQL-SYSVAR-DATEFIRST-DBTS and TSQL-FUNC-COMPRESS to 1.0-GA milestone (90ad0a55)
- formalize WAL-DELTA-1 Spec-Out decision across roadmap and architecture guidelines (30ab5cd0)
- formalize Invariant 14 (Non-Destructive Seeding and Zero-Overwrite) (9a7ca38b)
- complete 10-point documentation system revamp and knowledge base sync for 1.0-GA (DOC-REVAMP-10) (9df79831)
- update plan statuses for completed FIX-PROC-EXEC-RETURN-VAR-1 and v1.0.0 micro hotpath tasks (357dda5f)
- remove execution sequence section from databasemail plan (67005e3f)
- unify hybrid subsystem worker architecture under 1.0-GA milestone (f247664f)
- codify secondary index binary codec specification and Invariant 15 (ef51de79)
- codify physical table format and add creation dates with cross-links (9191f069)
- consolidate physical table and secondary index into single format specification (13073349)
- register REFACTOR-TSQL-SESSION-VARS-VDBE-1 backlog and architecture plan (b19125f1)
- register REFACTOR-SESSION-TRANSACTION-INVARIANT-1 backlog and architecture plan (a281af22)
- register FIX-SESSION-DRAIN-CLOSE-UAF-1 backlog and architecture plan (486eaf0d)
- register ROWVERSION counter and VDBE DDL cache invalidation tasks (ed715fa0)
- standardize metadata blocks and timestamps across all 26 integration guides (ff7617d2)
- persist standalone CBO stats bounded and live row count plan (RULE:PlanPersistence) (31f064d0)
- update TDS compatibility report to 100% pass rate following multiple result sets resolution (ffd2757c)
- augment driver oracle details and align T-SQL compatibility matrix (RULE:StyleIntegrity) (98176707)
- sync FIX-MEMENGINE-WAL-FSYNC-ROLLBACK-1 to DONE in TASKS.md (RULE:ContinuousBacklog) (0ed7057f)
- persist architecture and fix plans for recent tasks (RULE:PlanPersistence) (13b2c404)
- document transactional DDL shadow catalog and deferred action queue (REFACTOR-TRANSACTIONAL-DDL-ISOLATION-1) (09bad69d)
- register deep code review findings into sprint tasks (4fec842b)
- add memengine role separation and ephemeral schema-only persistence architecture plan (d3108593)
- codify memengine SCHEMA_ONLY default and early pre-1.0 transition policy (3ce30f76)
- add v0.93.0 WiredTiger V2 format breaking notice and v0.94.0 memengine SCHEMA_ONLY default notice (58623f7e)
- codify memengine SCHEMA_ONLY transition rules and Windows default preservation (32ae32b7)
- update audit ledger, changelog, and tasks for pre-v0.93.0 dual-ai audit remediation (53bdbb05)
- codify Model B logical 3-tier composite key catalog architecture (ARCH-LOGICAL-NAMESPACE-1) (af8843d9)
- register COMPAT-BABELFISH-CALIBRATION-86 for v0.94.0 in sprint DB and TASKS.md (eb9b0778)

### Changed
- add dedicated DropTable index cursor eviction test (Scope-013) (4cab7248)
- add regression tests for incremental audit defects (b83610a9)
- add T-SQL compatibility matrix regression tests for inline TVF, cutset TRIM, and session options (f5376e85)
- revert(seed): rollback seed logic to original state to prevent overwriting (ec968801)
- Update issue templates (2502cadf)
- unify virtual catalog architecture and introduce one-pass clause scanner (76c23fad)
- expand Gate 5 T-SQL conformance from 14 to 20 suites and sync release gate docs (e988402c)
- expand Gate 5 T-SQL conformance from 20 to 30 suites and register 3 discovered engine defects (05ec9c2f)
- align Gate 5 suite names with content and add top-level batch, IF/ELSE, DELETE rowcount and CASE cases (f8b26ae2)
- register 3 T-SQL & aggregate edge-case tasks discovered during Gate 5 3,000-suite expansion (002a61db)
- register 7 additional T-SQL engine bugs uncovered from unharvested Babelfish units (078f7f2c)
- register 5 TDS protocol compatibility bugs and official go-mssqldb oracle suite task (565977cb)
- add official microsoft/go-mssqldb live TDS oracle suite and register CAST(MAX)/MONEY task (fec1f329)
- register pymssql and microsoft/mssql-jdbc official oracle & JSON extension tasks (2c4573f3)
- register sqlglot, tedious, and gorm-sqlserver T-SQL oracle tasks (63bdebfd)
- register FEAT-DATADIR-ENGINE-MANIFEST-1 for data directory engine manifest (a6aeadd7)
- add HasAnyPrefixKeyword and support nested paren setop branch unwrapping (d075850d)
- simplify isSelectOrParenthesizedQuery and adopt HasAnyPrefixKeyword (b084ce0c)
- unify StripLeadingComments and support comments before parenthesized queries (402b9642)
- register FEAT-DATABASE-MAIL-EXTERNAL-WORKER-1 in sprint backlog (1dcf9c73)
- build(release): support dynamic git commit and build date injection via ldflags (47591b8a)
- streamline disk engine normalization, TDS null row encoding, and prefix keyword matching (6c7641b1)
- permanently eliminate legacy regex planner fallback and dead heuristics (Invariant 7) (7a869776)

### Changed (Breaking & Upcoming Storage Architecture Notices)
- **[v0.93.0 Breaking Change] WiredTiger Physical Storage Format Upgraded to V2 (`pkg/storage`, `pkg/storage/wiredtiger`, Invariants 13 & 15)**:
  - Standardized all WiredTiger table tuples on the canonical **V2 binary tuple codec (`TupleCodecV2` = `0x02`)** featuring a 4-byte 32-bit aligned fixed header (`[Byte 0: Version 0x02 | Byte 1: Flags | Bytes 2..3: encodedCols (uint16 LE) | NullBitmap | Dense Payloads]`) with instant $O(1)$ tail `ADD/DROP COLUMN` DDL and zero legacy V1 fallback branches (fail-fast `ErrInvalidTupleHeader`).
  - Standardized all WiredTiger secondary indexes on independent physical B-Tree tables (`table:_idx_<TableName>_<IndexName>`) with binary format (`key_format=u, value_format=u`) and order-preserving monotonic key encoding (`storage.EncodeIndexKeyPart`).
  - **Migration Note**: Data directories created with `v0.92.x` or earlier (V1 tuple format) are incompatible with `v0.93.0` and must be exported/migrated or initialized on a fresh data directory.
- **[v0.94.0 Upcoming Default Change Notice] `memengine` Default Durability Transition to `SCHEMA_ONLY` (`ARCH-EPHEMERAL-SCHEMA-PERSISTENCE-1`)**:
  - While LionSQL's default storage engine remains **`WiredTiger`** (full disk persistence of both schema and row data), starting in **`v0.94.0`**, the default mode when selecting **`memengine`** (`-engine=memory`) will change from `SCHEMA_AND_DATA` (WAL + RDB snapshot) to **`SCHEMA_ONLY`** (DDL table/index schemas and catalog objects are durably persisted to `<dataDir>/schemas.mpk` across restarts, while DML row data is 100% pure in-memory ephemeral with zero disk I/O).
  - Full row persistence (`wal.aof` + `tables.mpk`) in `memengine` will remain available in `v0.94.0+` via explicit configuration (and as the standalone fallback on Windows).
  - **`MemoryModePerformance` (`-memory=performance`) Deprecation**: `MemoryModeCompact` (`TupleCodecV2`) remains the permanent single in-memory row layout across both `v0.93.0` and `v0.94.0+`. Legacy `MemoryModePerformance` (`[]storage.Value` slice-pointer layout) is officially deprecated and scheduled for removal.

### Added
- **CLI & Developer Experience (`lionsql cli`, `pkg/cli/cli.go`, `cmd/lionsql/sql.go`, `cmd/lionsql/main.go`)**:
  - Implement unified interactive SQL/T-SQL REPL shell (`lionsql cli`, `-i`, `--interactive`, `-shell`) and headless query execution engine (`-e` / `--execute` inline SQL, `-f` / `--file` batch script files with `GO` separator support, multi-result set tabular formatting) directly inside the standalone binary per `[RULE:HeadlessParity]`.
- **Storage & Process Mutual Exclusion (`pkg/storage/dirlock`, `cmd/lionsql/server.go`, `pkg/storage/memengine/memengine.go`)**:
  - Implement cross-platform OS-level non-blocking exclusive directory locking (`flock(LOCK_EX|LOCK_NB)` on Unix, `LockFileEx` on Windows) on `<dataDir>/lionsql.lock` with in-process reference counting, eliminating TOCTOU race conditions and split-brain corruption when multiple processes attempt to open the same data directory concurrently (`[RULE:PlatformPrimitives]`, `[RULE:ConflictPrevention]`).
- **Build & Release Infrastructure (`pkg/config/version.go`, `scripts/release.sh`)**:
  - Support dynamic injection of `Version`, `GitCommit`, and `BuildDate` at compile time via `-ldflags -X` across all release and benchmark binaries.

### Performance
- **Planner & Execution (`PERF-EXISTS-SUBQUERY-LIMIT-1`, Defect 73)**:
  - Push down implicit `LIMIT 1` and early-exit termination to subqueries nested under `EXISTS (...)` across standalone scalar selection, WHERE predicates, conditional DDL statements (`IF EXISTS (subquery) <DDL>`), and stored procedure bytecode compilation (`*ExistsExpr` with `OpSelectInto` and `OpIsNotNull`).
  - Eliminate full-table scans when validating existence predicates against large tables, guaranteeing sub-microsecond $O(1)$ fast exit on the very first matching tuple.

### Refactored
- **Legacy Regex Planner Elimination (`cmd/lionsql`, `pkg/planner`, `pkg/config`, Invariant 7)**:
  - Permanently eliminate dead legacy regex-based SELECT planner fallback (`-enable-legacy-regex-planner`, `defaultLegacyRegexFallback`, `splitSelectClauses`, and `extractTop`), enforcing 100% pure AST parsing per Invariant 7 and deleting 400+ lines of dead heuristics (`[RULE:RadicalKISS]`).
- **KISS, Modular Abstraction & Zero-Allocation Cleanups (`cmd/lionsql`, `pkg/config`, `pkg/wire/tds`, `pkg/proc`, `pkg/engine`)**:
  - Export canonical `config.NormalizeDiskBackend(disk)` and replace duplicate inline disk backend parsing heuristics in `cmd/lionsql/sql.go` (`[RULE:ModularAbstraction]`, Invariant 8).
  - Unify TDS `ROW` NULL value encoding in `WriteRowDirect` and `BuildRow` onto the zero-allocation `writeNullColumnValue` helper, eliminating 30+ lines of duplicate inline switch logic and repetitive byte slice heap allocations (`[RULE:ZeroAllocation]`, `[RULE:RadicalKISS]`).
  - Standardize multiple `sqlutil.HasPrefixKeyword` chains across `pkg/proc/compiler.go`, `pkg/engine/cte_lowering.go`, and `pkg/engine/proc_bind.go` onto the single-pass `sqlutil.HasAnyPrefixKeyword`, eliminating redundant whitespace and comment rescanning (`[RULE:ModularAbstraction]`).

### Fixed
- **Gate 5 Babelfish Compatibility Stabilization (`pkg/proc`, `pkg/engine`, `pkg/storage`, `pkg/execution`, `pkg/sqlutil`)**:
  - **Variable Precision vs String Length Truncation (`pkg/engine/sqlexec.go`)**: Restrict `varLen` extraction strictly to string/binary types (`VARCHAR`, `NVARCHAR`, `CHAR`, `NCHAR`, `BINARY`, `VARBINARY`), preventing precision parameters of `TIME(p)`, `DATETIME2(p)`, or `DECIMAL(p,s)` from corrupting time/numeric values; clear stale `VarLengths` on re-declaration.
  - **`SERVERPROPERTY('CollationID')` & Missing System Properties (`pkg/proc/builtins_sys.go`, `pkg/engine/sqlexec_select.go`)**: Support `CollationID` returning `8732` (Korean_Wansung_CI_AS) and return `NULL` for unknown server properties per SQL Server semantics.
  - **SQL Server Trailing Space & Hex Zero Comparison Semantics (`pkg/execution/iterator.go`, `pkg/storage/engine.go`, `pkg/proc/runtime/vm.go`)**: Align string equality and comparison (`=`, `<`, `>`) with SQL Server trailing space semantics (`strings.TrimRight(..., " ")`), and pad hex binary literals with zeros.
  - **Projection Variable Assignment vs Alias Distinction (`pkg/proc/ast.go`, `pkg/proc/parser_dml.go`, `pkg/proc/compiler.go`, `pkg/proc/runtime/vm_dispatcher.go`)**: Introduce explicit `Projection.IsAssign` boolean field to distinguish `SELECT @var = 'foo'` (variable assignment) from `SELECT 'foo' AS '@var'` or `AS N'@var'` (projection aliases), eliminating incorrect `STORE_VAR` compilation and column alias suppression.
  - **Literal Default Fallback Safety (`pkg/storage/literal.go`)**: Safely return `NullValue(targetType)` when dynamic default expressions (such as UDF calls) cannot be statically evaluated to `targetType`, preventing fatal type mismatch errors during `INSERT INTO ... VALUES (DEFAULT)`.
  - **ALTER TABLE DROP/SET DEFAULT Clause Normalization & Transactional Trigger Cleanup (`pkg/engine/sqlexec_ddl.go`)**: Extract target column identifier cleanly in `ALTER COLUMN <col> <type> DROP/SET DEFAULT` by stripping optional data type declarations, and ensure attached triggers are cleaned up even when tables are dropped inside active transactions.
  - **Stored Procedure Body Semicolon & CTE Statement Support (`pkg/engine/query_utils.go`, `pkg/proc/parser_stmt.go`)**: Ensure `SplitStatements` does not prematurely split non-block procedure bodies on internal semicolons, support top-level `WITH ... SELECT ...` (CTE) statements inside procedure bodies, and handle empty procedure bodies (`CREATE PROCEDURE p AS ;`).
- **Pre-v0.93.0 Dual-AI (Antigravity × Claude) Adversarial Audit Remediation (`AUDIT-093-001`..`AUDIT-093-022`, `notes/reports/AUDIT_v0.93.0_DUAL_ADVERSARIAL_LEDGER.ko.md`)**:
  - **Table Variable Double-Commit & Pool Leak (`AUDIT-093-001`, `pkg/storage/memengine/tx.go`, `pkg/storage/wiredtiger/wt_engine.go`)**: Track `committed bool` on `memengine.Transaction` so idiomatic `defer tx.Rollback()` after `tx.Commit()` never double-applies `commitTableVariablesLocked()` or zeroes `commitLSN`/`commitTimestamp`, ensure failed `Commit()` aborts still preserve table variable mutations, and release `tempTx` back to `txPool` via `tempTx.Rollback()` in `WTTx.Commit()`.
  - **WiredTiger Savepoint `RollbackTo` Index Integrity & `DropPartition` Cleanup (`AUDIT-093-002`, `AUDIT-093-007`, `pkg/storage/wiredtiger/wt_engine.go`)**: Prevent `wtUndoUpdate` from re-inserting unchanged unique index keys (which caused subsequent `wtUndoIndexInsert` to delete the original row's unique index entry) or leaving orphaned updated index keys on `RollbackTo`, normalize `rowDeltas` table names, and clean up secondary index entries, cached cursors, and `rowCounts` in `DropPartition`.
  - **Fail-Closed WAL Replay & `snapSchema` Synchronization (`AUDIT-093-003`, `AUDIT-093-004`, `AUDIT-093-005`, `AUDIT-093-006`, `AUDIT-093-010`, `AUDIT-093-011`, `pkg/storage`)**: Fail closed on `DecodeTupleToRow` errors during WAL replay (`OpInsert`/`OpUpdate`) and `w.file.Stat()` errors in `ReplayWAL`, synchronize `td.snapSchema` under `td.mu.Lock()` across `CreateIndex`, `DropIndex`, `loadDiskLocked`, and `applyWALRecordLocked`, return deep-cloned `TableSchema` (`Clone()`) in `GetTable`/`ListTables`, and guard `EncodeRowToBuffer` against `uint16` column count overflow.
  - **VDBE SubFrame Transaction Propagation, `OpInsert` Fast-Path Validation, Compiler Register Hygiene & ANTLR4 Fail-Closed (`AUDIT-093-008`, `AUDIT-093-009`, `AUDIT-093-017`, `AUDIT-093-018`, `pkg/proc`)**: Propagate `session`, `ctx`, `tx`, `tranCount`, and `txFailed` between parent `VMFrame` and `subFrame` across `fireTriggers`, `execInsertExec`, and `callProc`; enforce `NOT NULL` checks and `OUTPUT` result set routing in `OpInsert` direct-insert fast path; free leaked temporary registers in `DeclareStmt`, `WaitforStmt`, and `GeneralSelectStmt`; and fail closed in ANTLR4 `VisitCreate_or_alter_procedure` when fast-path statement parsing fails.
  - **Coordinator DDL Validation, Virtual Row Count, Session Concurrency & ReadOnly Enforcement (`AUDIT-093-012`, `AUDIT-093-013`, `AUDIT-093-014`, `AUDIT-093-015`, `AUDIT-093-016`, `pkg/engine`, `pkg/planner`, `pkg/wire`)**: Return explicit `storage.ErrColumnNotFound` when altering/renaming/dropping non-existent columns, check `AlterTable` error on `ADD CHECK`, and call `InvalidatePKBypassCache()` after DDL mutations; use $O(1)$ `TableRowCount(name)` and `defer tx.Rollback()` in `GetTableRowCount`; release `cs.Mu` during `ClientSession.ExecuteProgram` and sync `cs.Tx = res.ActiveTx`; and honor `cs.TxOptions()` across `execMerge`, `execAnonymousBlock`, and PGWire `handleCopyIn`.
  - **TDS `storage.Value{IsNull: true}` Serialization, CLI Engine Manifest Guard, `dbmail` CRLF/NUL Sanitization & Server Shutdown Teardown (`AUDIT-093-019`, `AUDIT-093-020`, `AUDIT-093-021`, `AUDIT-093-022`, `pkg/wire/tds`, `cmd/lionsql`, `pkg/dbmail`, `pkg/api`)**: Recognize `storage.Value{IsNull: true}` and `*storage.Value` as SQL `NULL` and unwrap `storage.Value` across TDS `ROW`, `NBCROW`, `RETURNVALUE` tokens, `formatSQLValue`, and `inferSQLType`; enforce `ResolveOrWriteEngineManifest` for atomic `lionsql.engine.json` creation on fresh directories and unify CLI flag parsing via `resolveEngineOptions` with `defer coord.Close()` across `sql`, `cli`, and `migrate`; strip CRLF and NUL (`\x00`) characters from SMTP headers and error messages, ensure `sqlDBClient.Close()` idempotency (`[RULE:DoubleCloseSafety]`), fail closed on `sysmail_log` write errors (`[RULE:ExplicitError]`), and guarantee `defer client.Close()` in `dbmail-worker`; and stop `crons`, `outboxDispatcher`, `cdcStreamer`, `replication.Manager`, `webhooks`, and `broker` with `closeOnce sync.Once` in `api.Server.Close()` (`[RULE:ZeroOrphan]`).
- **Storage & Durability (`pkg/storage/memengine/wal.go`, `persistence.go`, `memengine.go`)**:
  - Upgrade WAL frame layout to an 8-byte header (`[4-byte BigEndian length | 4-byte BigEndian IEEE CRC32 | payload]`) and strictly distinguish incomplete tail torn writes (`io.ErrUnexpectedEOF` where fewer bytes than `8` or `frameLen` exist at EOF) from full-frame data corruption in `ReplayWAL`, failing closed without truncating when a complete frame has a CRC32 mismatch, invalid frame length, or MessagePack unmarshal error (`[RULE:ExplicitError]`, Invariant 9).
  - Roll back partially written WAL frame bytes via `w.file.Truncate(prevOffset)` when `w.file.Write(frame)` fails mid-write in `WALWriter.writeFrame`, and open/verify the new file descriptor BEFORE closing the existing `w.file` descriptor in `WALWriter.Rotate` and `WALWriter.Truncate` so errors never leave the WAL writer with a closed handle (`[RULE:AtomicSaves]`, `[RULE:HandleHygiene]`).
  - Enforce durable atomic snapshot persistence (`writeFileAtomicDurable`) and double-crash recovery safety: explicitly call `f.Sync()` on `tables.mpk.tmp` before `os.Rename`, call `syncDir(e.dataDir)` after `os.Rename` and WAL rotation/removal, and retain `wal.aof.compacting` during crash recovery until both `wal.aof.compacting` and `wal.aof` are replayed and the combined state is durably persisted to `tables.mpk` (`[RULE:AtomicSaves]`).
  - Enforce fail-closed startup when RDB snapshot file (`tables.mpk`) exists on disk but is corrupted, truncated (0-byte), or unreadable, returning an explicit error instead of silently booting with an empty catalog and risking overwriting committed data (`[RULE:ExplicitError]`, `[RULE:AtomicSaves]`).
  - Guarantee deterministic resource cleanup (`e.wal.Close()`, `e.dirLock.Release()`) via `defer` when `memengine.OpenWithOptions` fails midway through initialization, eliminating leaked file descriptors (`[RULE:HandleHygiene]`, `[RULE:DoubleCloseSafety]`).
- **Configuration (`pkg/config/config.go`)**:
  - Fail fast with an explicit diagnostic error when an auto-discovered `lionsql.json` exists on disk but contains malformed JSON, falling back to `DefaultConfig()` strictly when the configuration file is absent (`[RULE:ExplicitError]`, `[RULE:SafeDefaults]`).
- **Storage & Engine (`FIX-CONCURRENT-UPDATE-LOST-UPDATE-1`, vm.go:2136, 2250, sqlexec_dml.go:1105~1255, sqlexec_select.go:1360~1430, tx.go:700, 1000, 3005)**:
  - Eliminate lost updates and enforce write conflict detection across concurrent conditional UPDATE and DELETE statements per `[RULE:ConflictPrevention]`, `[RULE:AtomicSaves]`, and `[RULE:ExplicitError]`:
    1. Propagate `f.tx.Update` and `f.tx.Delete` errors in VDBE execution engine (`pkg/proc/runtime/vm.go:execUpdateWhere`, `execDeleteWhere`), eliminating silent error swallowing and surfacing `ErrSerializationFailure` and write conflicts to callers.
    2. Track initial observed versions ($V_{obs}$) in `memCursor` across read-write scans, and enforce strict version conflict detection in `updateLocked` and `deleteLocked` (`pkg/storage/memengine/tx.go`) when current row version differs from observed version, preserving original base versions across commit validation.
    3. Implement bounded transparent retry (up to 5 attempts with jitter backoff) for ephemeral autocommit UPDATE statements in `sqlexec_dml.go` and `sqlexec_select.go` on write conflict, guaranteeing that concurrent single-statement updates re-evaluate against latest committed state without losing updates while fast-failing explicit multi-statement transaction blocks.
- **Storage & Engine (`FIX-ROLLBACK-INDEX-RESTORE-ERROR-HANDLING-1`, tx.go:2240, 2500~2615, persistence.go:170~290, wt_engine.go:1420~1480)**:
  - Eliminate silent swallowing of secondary index restoration and modification errors during transaction rollback, table variable commit, WAL replay, and savepoint undo per `[RULE:ExplicitError]` and Invariant 9:
    1. Update `commitTableVariablesLocked()` in `pkg/storage/memengine/tx.go` to return `error`, capturing and propagating all index insertion errors (`idxData.Insert`), flat record encoding failures, and missing table lookups to `tx.Rollback()`.
    2. Eliminate silent `_ = idxData.Insert` ignores in `pkg/storage/memengine/persistence.go` during WAL crash recovery replay (`OpInsert`, `OpUpdate`, and `OpCreateIndex`), passing include columns and failing closed with structured diagnostics on duplicate keys or corrupted indexes.
    3. Harden savepoint rollback (`RollbackTo`) in `pkg/storage/wiredtiger/wt_engine.go` to cleanly remove inserted secondary index entries on undone PUTs, restore deleted index entries via `putRawBytesLocked` on undone DELETEs, and revert updated index keys on undone UPDATEs, joining and propagating all undo errors via `errors.Join`.
    4. Propagate index restoration failures during `rollbackApplied()` in `memengine.Commit()` to wrap the commit error with critical rollback failure diagnostics.
- **Storage & Engine (`FIX-MEMENGINE-DDL-WAL-FAILCLOSED-1`, ddl.go:96, 196, 225, 395, 465, 520, 660)**:
  - Enforce fail-closed catalog consistency when WAL write fails during DDL execution in `pkg/storage/memengine`:
    1. Revert in-memory catalog additions (`delete(e.tables)`) and rebuild FK cache on `CreateTable` WAL append failure.
    2. Restore dropped table descriptor (`e.tables[name] = td`) and rebuild FK cache on `DropTable` WAL append failure.
    3. Revert secondary index additions and removals on `CreateIndex` and `DropIndex` WAL append failure.
    4. Enforce write-WAL-first ordering for `TruncateTables`, `DropPartition`, and `RenameTable`, guaranteeing that in-memory shard entries and table names are only mutated after WAL persistence succeeds.
- **Storage & Engine (`FIX-COMMIT-PARTIAL-MUTATION-RECOVERY-1`, tx.go:2054~2289)**:
  - Enforce atomic transaction rollback on commit failure by introducing fine-grained LIFO undo logging (`commitUndoOp`) in `pkg/storage/memengine/tx.go`:
    1. Pre-compute all flat record serialization (`EncodeRowToFlat`) and partition keys (`ComputePartitionKeyFromRow`) during the initial preparation loop before any persistent mutations occur, failing fast without state alterations.
    2. Register immediate, symmetric undo operations for every single shard entry update/delete, partition key addition/removal, and secondary index insert/delete into a zero-allocation `undos` LIFO stack.
    3. Eliminate the defect where midway failures during Phase B (such as secondary index insert errors or partition errors) left uncommitted shard entries, partition keys, or preceding secondary index keys leaked into the committed engine state.
- **Storage & Engine (`FIX-TX-UNIQUE-KEY-RELEASE-COLLISION-1`, tx.go:460, 805, 1978, 2012, 2054)**:
  - Fix false positive `ErrUniqueViolation` and commit validation collisions when a unique key is reused after being released (via DELETE or UPDATE) within the same transaction in `pkg/storage/memengine`:
    1. Implement `isIndexKeyLocallyReleased` to detect if an index key collision candidate has already been deleted (`isLocallyDeleted`) or updated to a different key value (`getLocal`) in the transaction workspace, bypassing spurious duplicate key errors in `tx.Insert` and `tx.Update`.
    2. Mirror `isIndexKeyLocallyReleased` in `tx.Commit()` during pre-commit unique constraint re-validation, allowing transactions that delete or update-away unique rows to cleanly commit newly inserted or updated rows with those reused keys.
    3. Separate secondary index maintenance during `Commit()` into Phase A (deleting old index keys for updates and deletes) and Phase B (inserting new index keys and updating records), eliminating arbitrary map iteration order collisions and enabling clean key swaps within a single transaction with complete symmetric rollback.
- **Storage & Engine (`FIX-MEMENGINE-FLAT-DECODING-AND-FSYNC-CONSISTENCY-1`, table_data.go:239, 301, tx.go:1252, 1288, 1330, 2260)**:
  - Surface explicit flat record decoding errors and enforce ACID commit consistency on WAL fsync failure per `[RULE:ExplicitError]` and `[RULE:AtomicSaves]`:
    1. Update `TableData.getRowAndVer` to return `(storage.Row, int64, error)`, distinguishing missing keys (`storage.ErrKeyNotFound`) from corrupt record decoding failures for the specific failed row.
    2. Propagate row decoding errors through `tx.Get`, `tx.GetRow`, and `tx.getRowAndVerUnderLock`, eliminating the defect where corrupted rows were falsely reported as non-existent (`ErrKeyNotFound`).
    3. Update `TableData.forEachRow` to return `error`, aborting scans immediately with structured diagnostics when any flat record fails decoding rather than silently skipping rows.
    4. Move `finishWALCommitLocked` (group commit fsync) prior to `unlockAll()` in `Transaction.Commit()`, guaranteeing that if disk fsync fails, in-memory shard modifications are rolled back cleanly via `rollbackApplied()` with zero leaked dirty rows or locks.
- **Engine & Storage (`FIX-TRANSACTION-TERMINATION-POOL-RETURN-CONSISTENCY-1`, sqlexec_dml.go, sqlexec.go, session_pool.go, wt_engine.go, tx.go)**:
  - Enforce absolute lifecycle consistency between transaction termination and session/object pool returns per `[RULE:DoubleCloseSafety]`, `[RULE:CleanTeardown]`, and `[RULE:ZeroAllocation]`:
    1. Bind ephemeral autocommit DML statements (`ExecuteInsert`, `ExecuteInsertSelect`, `ExecuteUpdate`, `ExecuteDelete`, `ExecuteSelectInto`) to `defer tx.Rollback()`, guaranteeing that transactions are rolled back and recycled before `closeFn()` returns storage sessions to `SessionPool` (even on runtime errors).
    2. Add `defer tx.Rollback()` in `CommitSessionTx` to guarantee clean `txPool` recycling for `memengine` and deterministic rollback on commit failures.
    3. Ensure `Coordinator.Close()` aborts dangling transactions on the default session before releasing it to `SessionPool`.
    4. Guard `WTSession.Reset()` with automatic rollback of active transactions (`if s.activeTx`), preventing contaminated sessions from re-entering `SessionPool`.
    5. Implement `Session.Reset()` on `memengine.Session` to conform to `SessionPool` reset contract.
- **Storage & Engine (`FIX-MEMENGINE-INDEX-RESTORE-ERROR-HANDLING-1`, table_data.go:31, persistence.go:163, 469)**:
  - Eliminate silent swallowing of secondary index restoration and WAL replay errors in `pkg/storage/memengine/table_data.go` and `persistence.go` per `[RULE:ExplicitError]`:
    1. Replace `_ = sl.FromEntries(idx.Entries)` in `table_data.go` with tracked initialization error handling (`initErr`), exposing `Restore() error` and fail-closed checks on `Insert()`, `Delete()`, `ScanRange()`, and `ScanRangeEntries()`.
    2. Check and log errors during disk snapshot secondary index restoration (`idx.Restore()`) in `persistence.go`.
    3. Fix WAL replay of `OpCreateIndex` in `persistence.go` to extract `IncludeCols` and capture insertion errors, preventing silent data or constraint corruption.
- **Storage & Engine (`FIX-MEMENGINE-SERIALIZATION-ERROR-HANDLING-1`, tx.go:1737, 2052)**:
  - Eliminate silent swallowing of deserialization and serialization errors in `pkg/storage/memengine/tx.go` per `[RULE:ExplicitError]`:
    1. Fix `IndexOnlyScan` (line 1737) `resolver` to reject corrupt entries (`return nil, false`) instead of silently ignoring `materializeWithLayout` errors and returning truncated single-column partial records for composite indexes.
    2. Fix `Commit()` Step 6 (line 2052) to fail-closed with `rollbackApplied()` on table lookup failures and partition key computation errors instead of silently skipping via `continue`.
    3. Fix `Commit()` Stage 3.1 pre-encoding and Stage 7 WALOp construction to surface `storage.EncodeRow` serialization errors with clean table/shard lock teardown, preventing nil payload emission to WAL.
- **Engine & Query Execution (`FIX-TSQL-LIKE-ESCAPE-BRACKET-1`, `FIX-TSQL-DEFAULT-VAR-LENGTH-1`)**:
  - Implement full Microsoft T-SQL `ESCAPE` clause syntax in Pratt parser, AST, compiler, and VDBE runtime (`LIKE <pattern> ESCAPE <char>`), with strict single-character length validation (`pkg/sqlutil/like.go`, `pkg/proc/compiler.go`, `pkg/proc/runtime/vm_dispatcher.go`).
  - Enforce case-sensitive escape rune matching and fail-closed handling for unclosed wildcard brackets (`[`) in `sqlutil.MatchLike`.
  - Fix scalar SELECT condition evaluation in VDBE bytecode compiler (`pkg/proc/compiler.go`) by compiling `s.Where` with `OpJumpIfFalse`, eliminating erroneous row emission on falsy predicates (`SELECT 1 WHERE 1 = 0`).
  - Fix `SET @var` case-sensitivity check in query coordinator (`pkg/engine/sqlexec.go`), preventing lowercase `set @var` from being misrouted to engine configuration parameters.
  - Fix SQL string literal boundary handling in `pkg/engine/query_utils.go` (`SplitStatements`) to correctly handle doubled single quotes (`''`) without treating trailing backslashes (`\'`) as escapes.
  - Enforce Microsoft SQL Server default length 1 for unsized variable declarations (`VARCHAR`, `CHAR`, `NVARCHAR`, `NCHAR`, `BINARY`, `VARBINARY`) in `pkg/engine/sqlexec.go` and truncate assigned string values accordingly.
- **Engine & DML Semantics (`FIX-UPDATE-SNAPSHOT-COLUMN-SWAP-1`, Defect 56)**:
  - Enforce immutable tuple snapshot evaluation (`origSnapshot := rec.Clone()`) for multi-column `UPDATE` assignments, eliminating intermediate update contamination and guaranteeing atomic column swaps (`SET a = b, b = a`, `SET a = a + b, b = a`).
  - Eliminate randomized map iteration in DML assignment evaluation by processing `setPairs` in deterministic sequence order with `recUpdates.Set(targetCol, val)` casing preservation.
- **Types, Storage & Protocols (`FIX-TYPE-REAL-FLOAT-DISTINCTION-1`, Defect 101)**:
  - Completely decouple `REAL` (4-byte IEEE 754 float32, `storage.TypeReal`) from `FLOAT` (8-byte IEEE 754 float64, `storage.TypeFloat`) across storage codecs, DDL parsers, and wire protocols.
  - Enforce on-disk binary tuple layout isolation: `REAL` consumes exactly 4 bytes in V2 binary tuple encoding (`TupleCodecV2`) while `FLOAT` consumes 8 bytes, guaranteeing permanent on-disk binary format invariance prior to 1.0-GA.
  - Differentiate secondary index B-Tree monotonic key encoding: 8 hex characters for `TypeReal` and 16 hex characters for `TypeFloat`.
  - Align DDL type parsers: `REAL`, `FLOAT4`, and `FLOAT(1..24)` map to `TypeReal` (precision: 24, max_length: 4); `FLOAT`, `DOUBLE`, `FLOAT8`, and `FLOAT(25..53)` map to `TypeFloat` (precision: 53, max_length: 8).
  - Map wire protocols and virtual catalog: TDS `TypeFltN` sends 4 bytes for `TypeReal` and 8 bytes for `TypeFloat`; PGWire maps `TypeReal` to OID 700 (`FLOAT4`) and `TypeFloat` to OID 701 (`FLOAT8`); `sys.types` exposes `real` (59, 4, 24) and `float` (62, 8, 53).

### Added
- **Types, Storage & Engine (`FEAT-TYPE-ROWVERSION-MONOTONIC-COUNTER-1`, Defect 104)**:
  - Implement full T-SQL `ROWVERSION` (`TIMESTAMP`) data type and monotonic global database sequence (`@@DBTS`).
  - Enforce single-rowversion column constraint per table on `CREATE TABLE` and `ALTER TABLE ADD COLUMN`.
  - Automatically stamp next monotonic 8-byte binary rowversion on all `INSERT` and `UPDATE` mutations across storage engines (`memengine` and `wiredtiger`).
  - Forward `@@DBTS` system function and expose `rowversion` / `timestamp` in virtual catalogs (`sys.types` id 189, `sys.columns`).
- **Wire & Protocol (`FEAT-TDS-MULTIPLE-RESULT-SETS-1`, Defect 107)**:
  - Implement sequential Multiple Result Sets streaming (`QueryResult.Next`) across SQL batches and stored procedures for Microsoft SQL Server TDS 7.x/8.0 wire protocol listener (`:1433`).
  - Emit intermediate `TokenDone` / `TokenDoneInProc` with `DoneMore (0x0001)` status and final `TokenDone` / `TokenDoneProc` with `DoneFinal (0x0000)`, enabling standard multi-result navigation in client drivers (Go `rows.NextResultSet()`, ADO.NET `NextResult()`, JDBC `getMoreResults()`, SSMS multi-grid view).
  - Support multi-statement stored procedures emitting multiple SELECT queries in VDBE virtual machine with `VMResultSet` sequence collection.
- **Storage & Planner (`PERF-CBO-STATS-BOUNDED-1`)**:
  - Implement $O(1)$ atomic live `TableRowCount` on WiredTiger storage engine (`*wiredtiger.Engine`) with transactional commit/rollback deltas, truncate reset, and restart catalog recovery.
  - Enforce 30,000-row bounded Vitter reservoir sampling in `AnalyzeTable` (`pkg/engine/sqlexec_explain.go`) to prevent memory spikes on million-row tables (`[RULE:BoundedBuffers]`).
- **Wire & Test (`TEST-*-ORACLE-1`)**:
  - Certified 100% PASS across 5 external open-source driver and parser oracle domains: Go `go-mssqldb` (`#18`), Python `pymssql` (`#19`), Java `mssql-jdbc` (`#20`), Python `sqlglot` (`#21`), Node.js `tedious` (`#22`), and Go `gorm-sqlserver` (`#23`).
  - Standardized `mssql-jdbc` CallableStatement assignment expectations to SQL Server standard no-row behavior authorized by user.
- **Testing & Oracles (`TEST-BABELFISH-GROUND-TRUTH-ANSWERS-1`, Invariant 16)**:
  - Populate exact value-verified expected answers derived from official Microsoft SQL Server 2019/2022 specifications across 4 Babelfish Oracle test suites:
    - `665_babel_like_expression.slt` (28 LIKE expression queries with ESCAPE, bracket wildcards, and variable filters)
    - `609_babel_cast_eliminate.slt` (25 empty-table type elimination queries)
    - `478_babel_babel_726.slt` (56 COALESCE queries across 28 distinct data types on empty tables)
    - `427_babel_babel_json_funcs.slt` (37 JSON queries with ISJSON, JSON_VALUE, JSON_QUERY, and JSON arrays)
  - Realign cryptographic checksums in `test/slt_proc/CHECKSUMS.sha256` and verify 100% integrity across all 1,289 stored procedure suites (`[RULE:ZeroOracleTampering]`).

### Architecture
- register master architecture plan `ACID_CORE_INTEGRITY_STABILIZATION_PLAN` (`notes/plans/ACID_CORE_INTEGRITY_STABILIZATION_PLAN.ko.md`):
  - register `FIX-WT-SAVEPOINT-INDEX-CORRUPTION-1` (purge updated secondary index keys during WiredTiger savepoint rollback)
  - register `FIX-HYBRID-TX-SPLIT-BRAIN-1` (prevent dual-engine split-brain commit by inverting tempTx validation)
  - register `REFACTOR-TRANSACTIONAL-DDL-ISOLATION-1` (isolate transactional DDL in shadow catalog to prevent dirty DDL reads and crash data loss)
  - register `FIX-FK-CONCURRENT-PARENT-LOCK-1` (enforce key-level share lock during foreign key validation to prevent ghost orphan child rows)
  - register `FIX-MEMENGINE-WAL-FSYNC-ROLLBACK-1` (hold shard locks through WAL fsync and rollback applied memory entries on I/O failure)
  - register Top 12 Pre-1.0 UX & Integrity Shield tasks:
    - `FIX-DEFAULT-EXPR-DYNAMIC-EVAL-1`: eliminate parse-time caching of DEFAULT expressions (NEWID, GETDATE) and enforce dynamic evaluation on INSERT
    - `FIX-TRIGGER-DML-INVOCATION-PIPELINE-1`: wire catalog AFTER triggers into post-DML execution pipeline
    - `FIX-UPDATE-SNAPSHOT-COLUMN-SWAP-1`: enforce original tuple snapshot evaluation for multi-column UPDATE assignments (SET a = b, b = a)
    - `FIX-EVAL-NOT-IN-NULL-3VL-1`: enforce 3-valued logic (3VL UNKNOWN) on NOT IN expressions containing NULL
    - `FIX-TRUNCATE-TX-ROLLBACK-DEFERRED-1`: defer physical file truncation until tx commit to guarantee TRUNCATE rollback
    - `FIX-TABLE-VAR-TX-ROLLBACK-EXEMPT-1`: exempt T-SQL table variables (`@table_var`) from transaction rollback to preserve error logs
    - `FIX-TDS-USE-ENVCHANGE-TOKEN-1`: emit ENVCHANGE (0xE3) token on USE statement execution for client UI synchronization
    - `FIX-TDS-BATCH-ERROR-DONE-TOKEN-1`: ensure DONE_ERROR stream termination token on batch statement errors
    - `FIX-HTTP-REAP-ABANDONED-TX-1`: auto-rollback abandoned transactions during HTTP/Web Studio session reaping
    - `FIX-CONCURRENT-UPDATE-LOST-UPDATE-1`: enforce current-read version check on predicate UPDATE to eliminate lost updates
    - `FIX-WT-UNIQUE-INDEX-OVERWRITE-FALSE-1`: enforce overwrite=false on WiredTiger unique index inserts to eliminate silent overwrites
    - `FIX-TYPE-REAL-FLOAT-DISTINCTION-1`: decouple REAL (4-byte IEEE 754 float32) from FLOAT (8-byte float64) across storage tuple codec, TDS/PGWire protocols, and catalog views (Defect 101)
    - `FEAT-CLI-INTERACTIVE-ENTRYPOINT-1`: support dual entrypoints for interactive T-SQL REPL via short flag `lionsql -i` and subcommand `lionsql cli` with headless `-e`/`-f` parity and `-p` password/port convention protection (Defect 102)
    - `FEAT-SESSION-RESET-CONNECTION-POOL-ISOLATION-1`: enforce connection pool session isolation via TDS StatusResetConnection (0x08), PGWire DISCARD ALL, and HTTP token-scoped session sandboxing (Defect 103)
    - `FEAT-TYPE-ROWVERSION-MONOTONIC-COUNTER-1`: support ROWVERSION data type parsing and automatic monotonic `@@DBTS` binary stamping on row mutations (Defect 104)
    - `FEAT-VDBE-PLAN-CACHE-DDL-INVALIDATE-1`: auto-invalidate VDBE bytecode procedure and query execution plan caches on table/index DDL changes (Defect 105)
    - `FEAT-CDC-DUCKDB-INITIAL-SNAPSHOT-CHECKPOINT-1`: establish resilient CDC-to-DuckDB streaming pipeline with initial snapshot bootstrap, transactional LSN disk checkpointing, and exponential backoff auto-reconnect loop (Defect 106)
    - `FEAT-TDS-MULTIPLE-RESULT-SETS-1`: stream multiple sequential result sets across TDS batches and stored procedures via QueryResult chaining, intermediate DONE(DoneMore), and final DONE(DoneFinal) tokens for ADO.NET NextResult() and SSMS multi-grid compatibility (Defect 107)
    - `FIX-WT-CURSOR-ERROR-PROPAGATION-1`: eliminate silent data omission on storage read/scan failures by adding Cursor.Err() error propagation across WTCursor, wtIndexBTreeCursor, and memCursor (Defect 108)
- enhance benchmark CLI directory safety and logging transparency across `cmd/tpcc_runtime`, `cmd/tpcc_kernel`, `cmd/bench`, `cmd/ssb`:
  - explicitly print `[Base Directory] ... (Preserved)` and `[Isolated Subdir] ... (Auto-cleaned upon exit)`
  - guarantee temporary benchmark subdirectory cleanup on error before `os.Exit(1)` and log parent directory preservation
- standardize bilingual cross-language documentation link convention across `doc/` and `guide/` (Endonym Primacy: English docs link to Korean via `[한국어 문서]`, Korean docs link to English via `[English]`):
  - update `FAQ`, `MSSQL_MIGRATION_CHECKLIST`, `TSQL_CHEATSHEET`, `TROUBLESHOOTING`, `WEB_STUDIO_GUIDE`, `BENCHMARK`, `ARCHITECTURE`, `USER_MANUAL`, `REFERENCE_MANUAL`, `RELEASE_AUTOMATION_GUIDE`, `TRANSACTION_PERFORMANCE_GUIDE`, `COMPLEX_QUERY_BENCHMARK_GUIDE`, and integration guides
- standardize metadata header specification (document version, initial creation date, last updated date, target release, wire protocols) across all 26 integration guides in `guide/`:
  - enforce 100% compliance across `SSMS`, `Metabase`, `DuckDB`, `Gitea`, `Grafana`, `Casdoor`, `Answer`, `Vaultwarden`, `Umami`, `Vikunja`, `Woodpecker`, `IOTA-SDK`, and `README`
- register architecture plan `FIX-SESSION-DRAIN-CLOSE-UAF-1` (`notes/plans/FIX_SESSION_DRAIN_CLOSE_UAF_PLAN.ko.md`):
  - schedule in-flight query drain synchronization during `CloseSession` to prevent CGo Use-After-Free (UAF) and WiredTiger multi-thread concurrency panics
- register architecture plan `REFACTOR-SESSION-TRANSACTION-INVARIANT-1` (`notes/plans/REFACTOR_SESSION_TRANSACTION_INVARIANT_PLAN.ko.md`):
  - enforce Single Active Transaction Invariant per client session
  - schedule session-level execution serialization (`cs.execMu`) to eliminate autocommit session pool bypass and multi-transaction concurrency anomalies
- register architecture plan `REFACTOR-TSQL-SESSION-VARS-VDBE-1` (`notes/plans/REFACTOR_TSQL_SESSION_VARS_VDBE_PLAN.ko.md`):
  - schedule complete elimination of pre-parsing session variable textual substitution (`substituteParamOutsideQuotes`)
  - design unified VDBE AST / register direct binding architecture for T-SQL session variables (`ClientSession.Vars`) to eliminate L-Value corruption and restore plan caching


### Security
- enforce Zero-Tampering Oracle Test Invariant (`[RULE:ZeroOracleTampering]`, Invariant 16):
  - deploy `scripts/verify_no_slt_mutation.sh` and Git pre-commit hook preventing any modification to `*.slt` or `test/corpora/` oracle files
  - lock all `*.slt` test suites to read-only permission (`chmod 444`) across `test/slt/` and `test/slt_proc/`
  - establish cryptographic checksum manifest `test/slt_proc/CHECKSUMS.sha256` verified by `TestOracleIntegrity_ZeroTampering` across all 1,289 test suites
  - integrate Gate 0.5 into `scripts/release.sh` fail-closed release verification pipeline

### Fixed
- support SQL Server 2022 JSON functions and column type alias (`FIX-TSQL-JSON-FUNCTIONS-EXT-1`):
  - support `JSON_OBJECT`, `JSON_ARRAY`, `JSON_PATH_EXISTS`, and aggregation function signatures `JSON_OBJECTAGG`, `JSON_ARRAYAGG` in `pkg/proc/` and `pkg/storage/`
  - support `ABSENT ON NULL` (default) and `NULL ON NULL` clauses for `JSON_OBJECT` and `JSON_ARRAY`
  - support optional `AS` keyword in `DECLARE @var AS type` and Unicode `N'...'` literals in session variable parsing
  - add unit test coverage in `pkg/proc/builtins_json_test.go` and verify Gate 5 oracle tests in `test/slt_proc/mssql_jdbc_oracle/3124_jdbc_datatypes_jsonfunction.slt`
- map TDS constraint and engine errors to official Microsoft SQL Server error numbers (`FIX-TDS-ERROR-NUMBER-MAP-1`):
  - map Primary Key violation (`storage.ErrKeyExists`) to Msg 2627 (Severity 14, State 1)
  - map Unique index violation (`storage.ErrUniqueViolation`) to Msg 2601 (Severity 14, State 1)
  - map Foreign Key & Check constraint violations (`storage.ErrForeignKeyViolation`, `storage.ErrCheckViolation`) to Msg 547 (Severity 16, State 0)
  - map NOT NULL violation (`storage.ErrNotNullViolation`) to Msg 515 (Severity 16, State 2)
  - map Table/Object not found (`storage.ErrTableNotFound`) to Msg 208 (Severity 16, State 1) and Column not found (`storage.ErrColumnNotFound`) to Msg 207 (Severity 16, State 1)
  - map Table already exists (`storage.ErrTableExists`) to Msg 2714 (Severity 16, State 6) and Index already exists to Msg 1913
  - map Dependency conflicts (`storage.ErrDependentObjectsExist`) to Msg 3726 (Severity 16, State 1)
  - map Deadlocks and concurrency write conflicts (`storage.ErrSerializationFailure`, `storage.IsWriteConflict`) to Msg 1205 (Severity 13, State 51)
  - replace hardcoded 50000 error numbers in `handleTransactionManagerRequest` with `extractTdsErrorInfo(err)`
  - add hermetic unit tests in `pkg/wire/tds/error_number_map_test.go` and official `go-mssqldb` driver integration tests in `pkg/wire/tds/driver_integration_test.go`
- stream `PRINT` and informational statements via TDS `INFO` token (`0xAB`) (`FIX-TDS-PRINT-INFO-TOKEN-1`):
  - support top-level `PRINT expr` in `pkg/engine/sqlexec.go`, evaluating expressions via Pratt parser against session variables and emitting message payloads
  - accumulate messages across multi-statement SQL batches in `ExecuteSessionSQLContext` so leading `PRINT` outputs are not discarded by trailing queries
  - serialize messages in `executeBatchSQLAndRespond` and `executeRPCAndRespond` as TDS `TokenInfo` (`0xAB`) packets with UTF-16LE encoding, skipping internal context strings
  - add `WriteInfoDirect` in `pkg/wire/tds/token.go` for zero-allocation packet stream serialization
  - add integration tests in `pkg/wire/tds/print_info_test.go` verifying single statements, multi-statement batches, stored procedures, and informational `RAISERROR`
- execute top-level and procedure `SELECT @var = expr [FROM ...]` as T-SQL variable assignment (`FIX-TSQL-TOPLEVEL-SELECT-ASSIGN-1`):
  - intercept top-level `SELECT @var = expr` prior to session variable textual substitution in `pkg/engine/sqlexec.go`, evaluating expressions without FROM or extracting final row results from FROM queries and updating session variables without emitting result set rows
  - implement `OpSelectAssign` VDBE bytecode instruction and compilation in `pkg/proc/compiler.go` and `pkg/proc/runtime/vm.go`
  - enforce T-SQL Msg 141 (no-mixing rule) forbidding combining variable assignments with data-retrieval projections in a single SELECT
  - extend point-lookup shortcut `tryPointLookup` in `pkg/proc/runtime/vm.go` to handle aliased column projections (`col AS alias`), enabling fast-path variable assignment execution in stored procedures
  - add unit test coverage in `pkg/engine/select_assign_test.go` and `pkg/proc/runtime/select_assign_vdbe_test.go`
- propagate stored procedure `RETURN <int>` status code correctly via TDS RPC response stream (`FIX-TDS-RPC-RETURN-STATUS-1`):
  - add `ReturnStatus int32` and `HasReturnStatus bool` to `engine.QueryResult` and convert procedure `ReturnValue` via `ReturnStatusFromValue` (`pkg/engine/coordinator.go`, `sqlexec_procs.go`)
  - emit `TokenReturnStatus` (`0x79`) with 4-byte little-endian status value across both fast-path (`respondExecutionResult`) and text-fallback (`executeRPCAndRespond`) paths in `pkg/wire/tds/server.go`
  - enforce MS-TDS token stream ordering so `RETURNSTATUS` precedes `RETURNVALUE` output tokens before `DONEPROC`
  - add comprehensive RPC tests in `pkg/wire/tds/rpc_output_test.go` covering procedure return status, token ordering, result sets with return code, and `sp_executesql` fallback
- evaluate `CAST`/`CONVERT` to `NVARCHAR(MAX)`, `VARCHAR(MAX)` and `VARBINARY(MAX)` and enforce `MONEY`/`SMALLMONEY` fixed scale 4 (`FIX-TSQL-CAST-MAX-AND-MONEY-1`):
  - accept the `MAX` keyword token inside type length parentheses in `parseTypeSpec` (`pkg/proc/parser_expr.go`), encoded as precision `-1` so no truncation occurs; previously the parse failure caused the raw expression text to be echoed
  - default scale `4` for `MONEY`/`SMALLMONEY` with half-up rounding via `EvalCast`; bracketed type names (`[money]`) are normalized in `parseDataType`
  - correct `tedious` money suites (`3069`, `3070`) and regenerate 23 `babelfish_oracle` expectations that had captured the previous unscaled output (the Babelfish raw corpus ships inputs only, so those expectations were never upstream results)
  - known follow-ups: hex literals (`0x01`) are lexed as strings, breaking `replicate(0x01, n)` (`394_babel_babel_4547.slt` now fails honestly instead of passing on echoed text); `CAST('$100.123' AS MONEY)` returns `0.0000`; `LEN(money)` length differs from SQL Server

### Added
- automate Dual-AI (Antigravity & Claude) pre-release audit pipeline (`FEAT-DUAL-AI-AUDIT-PIPELINE-1`):
  - enhance `scripts/audit_diff.sh` to extract production Go diffs between release tags and generate structured 4-axis adversarial audit prompts and consolidated report templates (`notes/plans/archive/DUAL_AI_RELEASE_AUDIT_PIPELINE_PLAN.ko.md`)
  - integrate Gate 0 into `scripts/release.sh`, enforcing that a pre-release audit report exists with zero unresolved P0 defects before compiling release binaries and tagging
  - support `--skip-audit` flag in `scripts/release.sh` strictly for emergency hotfixes
- codify canonical physical storage specifications and architecture references:
  - add `doc/internal/PHYSICAL_TABLE_FORMAT.ko.md` defining single canonical V2 binary tuple codec (`0x02`), 4-byte aligned fixed header, flags, $O(1)$ Instant Tail DDL, and secondary index B-Tree key/value codecs (`GEMINI.md` [Invariant 13, 15])
  - add creation and revision dates, cross-links, and specifications in `notes/plans/archive/WIREDTIGER_SECONDARY_INDEX_BTREE_PLAN.ko.md` and `notes/plans/archive/TRANSACTIONAL_DDL_AND_SESSION_BOUNDARY_PLAN.ko.md`
- WiredTiger physical B-Tree secondary index materialization and O(log N) point/range scan (`FEAT-WT-SECONDARY-INDEX-BTREE-1`):
  - physically materialize secondary indexes as independent WiredTiger B-Tree tables (`table:_idx_<tableName>_<indexName>`) with `key_format=u,value_format=u`, eliminating full table scans (`scanLocked`) and in-memory slice reversals
  - implement `wtIndexBTreeCursor` supporting $O(\log N)$ cursor seek (`search_near`), forward sequential traversal (`IndexScan`), and backward traversal (`IndexScanDesc`)
  - support single and composite index keys with prefix range queries via `compareCompositePrefix`
  - synchronize secondary indexes atomically during `InsertRow`, `UpdateRow`, and `DeleteRow` within the same `WT_SESSION` transaction boundary, guaranteeing atomic rollback on `tx.Rollback()`
  - enforce unique index constraints via $O(\log N)$ B-Tree cursor search in `checkUniqueIndexesLocked`, properly permitting multiple NULL entries per SQL standard
  - backfill existing table rows upon `CreateIndex`, drop index B-Trees on `DropIndex` and `DropTable`, and truncate index B-Trees on `TruncateTables`
  - add comprehensive test suite in `pkg/storage/wiredtiger/wt_secondary_index_test.go` covering persistence across restarts, DML sync, unique violations, composite scans, rollbacks, and sub-millisecond 10,000-row performance
- atomic transactional DDL rollback and session-transaction boundary isolation (`FEAT-TRANSACTIONAL-DDL-1`):
  - introduce `DDLUndoOp` LIFO undo stack on `ClientSession` (`pkg/engine/session.go`) tracking DDL actions within explicit multi-statement transactions
  - implement non-destructive tombstone rename for `DROP TABLE` inside transactions (`__tombstone_<session>_<timestamp>_<name>`), restoring original table on `ROLLBACK` and permanently purging tombstones on `COMMIT`
  - support atomic rollback for `CREATE TABLE` (permanent and local `#temp`), `ALTER TABLE ADD/DROP COLUMN`, `ALTER TABLE RENAME TO`, `sp_rename` table/column, and `CREATE/DROP INDEX`
  - finalize and purge DDL undo operations safely in `CommitSessionTx` and execute reverse LIFO undo in `RollbackSessionTx` without holding session mutexes across storage engine calls (`pkg/engine/sqlexec.go`, `sqlexec_ddl.go`, `sqlexec_procs.go`)
  - add comprehensive unit test suite in `pkg/engine/transactional_ddl_test.go` covering 12 scenarios including nested transactions, temporary tables, and index/column rollbacks
- support SQL Server DatabaseMail external worker and `sp_send_dbmail` stored procedure (`FEAT-DATABASE-MAIL-EXTERNAL-WORKER-1`):
  - isolate outbound SMTP network operations from database kernel into dedicated `lionsql dbmail-worker` background process (`pkg/dbmail/worker.go`, `cmd/lionsql/cli_dbmail.go`)
  - support T-SQL stored procedure `msdb.dbo.sp_send_dbmail` with atomic sub-microsecond queue insertion into `msdb.dbo.sysmail_mailitems` participating in caller ACID transactions (`pkg/engine/databasemail.go`)
  - bind generated `mailitem_id` to `@mailitem_id OUTPUT` parameters and record delivery diagnostics in `msdb.dbo.sysmail_log`
  - expose DatabaseMail queue and audit REST endpoints `GET /api/dbmail/items` and `GET /api/dbmail/logs` (`pkg/api/mailer_handlers.go`)
  - comprehensive test suites across engine, worker mock SMTP, and CLI flags (`pkg/engine/databasemail_test.go`, `pkg/dbmail/worker_test.go`, `cmd/lionsql/cli_dbmail_test.go`)
- return OUTPUT parameters and apply declared defaults for direct TDS stored procedure RPC calls (`FIX-TDS-RPC-OUTPUT-TOKEN-1`):
  - record `Output` and `Default` on `ParamDef` for `CREATE PROCEDURE` parameters (`pkg/proc/parser_ddl.go`, `pkg/proc/ast.go`); previously the default expression and the `OUTPUT` keyword were skipped by the parser
  - bind declared defaults for omitted parameters in `VMFrame.bindParams` (`pkg/proc/runtime/vm.go`), shared by TDS RPC, batch `EXEC`, and nested procedure calls
  - emit a `RETURNVALUE` (`0xAC`) token for every OUTPUT-flagged RPC parameter after a direct procedure call (`pkg/wire/tds/rpc_output.go`), using the integer width declared by the client; unnamed positional parameters bind by declaration order
  - extract `writeTypeInfo` from `BuildColMetaData` and `writeNullColumnValue` from the row writer so COLMETADATA, ROW and RETURNVALUE share one encoding
  - realign 8 `babelfish_oracle` expectations that had captured the previous behavior of omitted defaults binding to `NULL`
  - known follow-ups: `DEFAULT` keyword as an EXEC argument is treated as a string literal; unknown named EXEC arguments are ignored instead of raising an error; `DATEDIFF_BIG(dayofyear, ...)` returns `NULL`
- support T-SQL scalar function `XACT_STATE()` returning active transaction state (`FIX-TSQL-XACT-STATE-1`):
  - return `1` for committable active transactions, `0` outside transactions or after `ROLLBACK`, and `-1` for uncommittable transactions aborted by errors in `TRY...CATCH`
  - add `txFailed` flag to `VMFrame` and fail closed on `COMMIT TRANSACTION` when `txFailed == true` with SQL Server error `[42000]`
  - align `evalScalarExprCore` in `sqlexec_select.go` and add `XACT_STATE` bypass in `execSelect` to eliminate false-positive ambient transactions
  - preserve schema-qualified table names in `resolveTable` (`pkg/proc/runtime/vm.go`) via `getTableGetter` introspection
- vendor Microsoft AdventureWorksLT lightweight OLTP database corpus under `test/corpora/adventureworks/`:
  - 11 relational tables DDL (`adventureworks_lt_schema.sql`), sample business seed data (`adventureworks_lt_data.sql`), and 8 real-world business queries (`adventureworks_lt_queries.sql`)
  - integrate 4 value-verified Gate 5 `.slt` oracle suites (`3101`~`3104`) under `test/slt_proc/adventureworks_oracle/` and register directory in `test/slt_proc/slt_proc_test.go`
  - verify full schema DDL, identity generation, foreign key integrity, and business analytics in `pkg/engine/adventureworks_compat_test.go`
- expand `sqlglot` external T-SQL compatibility oracle suite:
  - implement 3-argument truncation mode in `ROUND(numeric_expression, length, function)` (`pkg/proc/builtins_math.go`)
  - harvest and add `3057_sqlglot_numeric_trunc.slt` under `test/slt_proc/sqlglot_oracle/` for Gate 5 cross-dialect verification
- support `INSERT INTO <table> [(cols)] EXEC <sp_name> [args]` stored procedure resultset table ingestion (`FIX-TSQL-INSERT-EXEC-1`):
  - parse `EXEC` and `EXECUTE` in `GeneralInsertStmt` AST (`pkg/proc/ast.go`, `pkg/proc/parser_dml.go`, `pkg/engine/dml_parser.go`)
  - execute target procedure in sub-frame within transaction context in `execInsertExec` (`pkg/proc/runtime/vm.go`, `vm_dispatcher.go`), mapping result columns with schema casting, `AllocIdentity` autoincrement, and check constraints
  - implement `MangleSessionIDForIdent` in `pkg/engine/session.go` with compact bijective escape mangling (alphanumeric preserved, non-alphanumeric escaped to `_XX` hex) for 0% cross-session collision and pure SQL identifier parsing in `#temp` tables
- support `FROM (VALUES (...), (...)) AS alias(col1, col2)` inline table value constructor derived tables and derived column remapping (`FIX-SQL-DERIVED-VALUES-1`):
  - parse `(VALUES ...)` and `(WITH ...)` in `hasDerivedTables` and `findNextDerivedTable` (`pkg/engine/sqlexec_derived.go`)
  - extract derived column aliases `AS alias(col1, col2)` and consume trailing column parens in `parseDerivedTableAlias`
  - implement `evaluateValuesToQueryResult` supporting arbitrary literal/AST scalar expressions via `proc.ParseExpr` and `proc.EvalRowExpr`
  - unify standalone `VALUES` query dispatch in `sqlexec.go` and `MERGE USING (VALUES ...)` in `sqlexec_merge.go` (`[RULE:ModularAbstraction]`)
- support `CREATE TRIGGER ... FOR INSERT, UPDATE, DELETE` as canonical T-SQL `AFTER` synonym (`FIX-TRIGGER-FOR-KEYWORD-1`):
  - parse `TokenFor` in trigger header definition (`pkg/proc/parser_ddl.go`), normalizing timing to `AFTER` and adding defensive validation against empty trigger event lists
- author official strategic product positioning whitepaper (`doc/LIONSQL_POSITIONING_WHITEPAPER.ko.md`) detailing the PGWire v3 gateway + native T-SQL VDBE VM architecture, eliminating duplicate PL/pgSQL engines, and providing realistic 1.3x~2x throughput benchmarks and full compatibility verification suite analysis
- persist storage engine manifest (`lionsql.engine.json`) in each initialized data directory (`FEAT-DATADIR-ENGINE-MANIFEST-1`): record `engine` (`wiredtiger` or `memory`), `disk`, `memory`, and `tuple_codec_version` (`2`) atomically on directory creation, automatically adopt the directory's engine on subsequent startups when `-engine`/`-disk` is omitted, fail closed with `ErrEngineMismatch` when an explicit flag conflicts with the initialized directory's engine, and automatically detect and backfill legacy pre-manifest directories (`[RULE:AtomicSaves]`, `[RULE:ExplicitError]`)
- vendor 5 external T-SQL and TDS compatibility corpora (`sqlglot`, `tedious`, `pymssql`, `gorm-sqlserver`, `mssql-jdbc`) under `test/corpora/`, harvest 144 value-verified `.slt` oracle suites, and prune 1,855 synthetic padding suites from Gate 5 (`test/slt_proc/`) so Gate 5 runs 1,289 authentic, zero-padding suites (30 core suites, 1,115 AWS Babelfish suites, and 144 external corpora suites across 9,089 queries, 28,089 statements, and 37,178 total records) (`[RULE:RadicalKISS]`)
- complete 10-point documentation system revamp and engineering knowledge base upgrade (`DOC-REVAMP-10`):
  - author official Korean versions for 4 core manuals: `doc/ARCHITECTURE.ko.md`, `doc/BENCHMARK.ko.md`, `doc/CLIENT_TOOL_INTEGRATION.ko.md`, and `doc/internal/VDBE.ko.md` with complete technical fidelity
  - establish persistent negative knowledge catalog in `doc/SPEC_OUT_DECISIONS.ko.md` documenting the theoretical rationale and adopted alternatives for all 21 permanently rejected architecture items
  - create instant embedded static SPA web app starter examples in `examples/single-file-dashboard` (single-file Tailwind CDN) and `examples/flat-spa-app` (3-file flat HTML5 SPA) with English and Korean README quickstarts
  - implement hermetic local markdown link integrity tester (`test/doc_links_test.go`) validating 294 documentation files across `doc/`, `notes/`, `guide/`, and `examples/` in 0.07s
  - add 1-page condensed 3-second T-SQL syntax and function cheatsheet (`doc/TSQL_CHEATSHEET.ko.md` and `doc/TSQL_CHEATSHEET.md`) sorted alphabetically (A-Z)
  - author comprehensive SQLSTATE and TDS troubleshooting error dictionary in `doc/TROUBLESHOOTING.ko.md` and `doc/TROUBLESHOOTING.md` covering serialization failures (`40001`), unique violations (`23505`), undefined tables (`42P01`), and session pool exhaustion (`53300`)
  - add interactive Mermaid XYCharts visualizing benchmark throughput (Banking SP 218k TPS, Storage Kernel 1.18M tpmC, VDBE Runtime, and Network Wire TDS/PGWire) across `doc/BENCHMARK.md` and `doc/BENCHMARK.ko.md`
  - establish practical Microsoft SQL Server migration checklist and data type mapping guide (`doc/MSSQL_MIGRATION_CHECKLIST.ko.md` and `doc/MSSQL_MIGRATION_CHECKLIST.md`)
- add zero-allocation one-pass SQL clause tokenizer (`sqlutil.SplitSelectClauses`) in `pkg/sqlutil/select_clauses.go` to scan SELECT, FROM, WHERE, and ORDER BY clauses in a single linear pass (O(N)) while strictly respecting parentheses depth, quotes, and comments (`REFACTOR-VIRTUAL-CATALOG-1`)
- harden Volcano query execution against variable-width physical tuples and dynamic projection bounds (`PERF-EXEC-TUPLE-DEFENSIVE-PAD-1`, Invariant 13 Layer 3 defense): implement `Tuple.PadToSchema()`, defensive `Tuple.GetOK()` returning `ok=true, nil` for schema-valid trailing columns, defensive padding in `ToMap()` and `ToEvalMap()`, schema-aligned copy offsets in `mergeTuplesWithArena` / `mergeTuplesWithNullsAndArena` to prevent join off-by-one column data corruption, and out-of-bounds `srcIdx` NULL padding in `ProjectionIterator`
- implement SQL Server 2016+ `COMPRESS` and `DECOMPRESS` GZIP binary scalar functions with `VARBINARY` roundtrip and `CAST ... AS VARCHAR` interoperability (`TSQL-FUNC-COMPRESS`)
- add T-SQL system session and database variables `@@DATEFIRST` (default 7 = Sunday) and `@@DBTS` (monotonic 8-byte rowversion/timestamp) with runtime VM and scalar query execution parity (`TSQL-SYSVAR-DATEFIRST-DBTS`)
- document online schema reorganization and zero-downtime Copy-and-Switch operational procedure in `doc/ONLINE_SCHEMA_REORGANIZATION_GUIDE.ko.md` and `doc/ONLINE_SCHEMA_REORGANIZATION_GUIDE.md` (`GUIDE-SCHEMA-REORG-1`)
- embed canonical demo seed SQL script (`demo_seed.sql`) directly into the single static binary via `//go:embed` and align Web Studio's `POST /api/seed` to execute the identical unified 5-table, 34-record, 2-procedure database schema (`SEED-EMBED-UNIFY-1`)
- add SSMS Object Explorer sub-node expansion and Microsoft SMO support for table child objects including Columns, Keys, Constraints (Foreign Key, Check, Default), Indexes, Triggers, and Statistics with exact XPath URN projections (`SSMS-OE-SUBFOLDERS`, `SSMS-OE-COMPAT-2`, `SSMS-OE-SMO-VERIFY`)
- support 3-part qualified table names (`[master].[dbo].[table]`) and pagination normalization for SSMS right-click `SELECT TOP (1000)` and `Edit Top 200` queries (`SSMS-OE-3PART-TOP`)
- cross-compile standalone Windows 64-bit binary (`bin/lionsql.exe`) with pure Go static linking (`CGO_ENABLED=0`)
- implement per-query bounded subquery memoization with 4,096-entry cap, volatile expression bypass (NEWID, RAND, GETDATE, NOW, etc.), and thread safety in Volcano query execution (`PERF-SUBQUERY-MEMO-1`, `ADR-030`)
- add `MemoryCompact` durability, composite DDL/DML, SkipList, FK, `ArenaRowCursor`, and extended-type reliability suite in `pkg/storage/memengine/flat_reliability_test.go` (`TEST-OCC-FLAT-1`, `TEST-OCC-FLAT-2`), verified alongside `test/slt` (`InProc`), `test/slt_proc` 14-suite T-SQL compatibility, and 4-round `SIGKILL` `crashtest` (`TEST-OCC-FLAT-3`)
- document `compact` default rationale and pre-v1.0 `performance` mode deprecation (`DEPRECATE-OCC-PERF-1`) across `doc/ADR.md` (`ADR-028`), `notes/ENGINEERING_CONTEXT.ko.md` (`㉕`), `notes/plans/archive/STORAGE_OPTIONS_AND_MEMORY_COMPACT_PLAN.ko.md`, `doc/TRANSACTION_PERFORMANCE_GUIDE*.md`, and `doc/USER_MANUAL*.md`
- document `ArenaRowCursor` scan decode design (`Option A`) vs. rejected single-buffer reuse (`Option B`) and `Lazy FlatTuple` (`Option C`) across `doc/ADR.md` (`ADR-029`), `notes/ENGINEERING_CONTEXT.ko.md` (`㉖`), and `notes/plans/archive/IN_MEMORY_OCC_OPTIMIZATION_PLAN.ko.md` (Section 8)
- add `2026-11-11` comparative benchmark report (`notes/benchmark_runs/WIRE_TEMP_OCC_BENCH_20261111.ko.md`) documenting zero-alloc wire streaming, WiredTiger temp-table bypass, OCC `compact` vs `performance`, and live TCP TPC-C results
- route temporary tables and table variables (`#`, `__temp_`, `__tv_`, `__var_`) transparently to an embedded ephemeral `memengine` inside the WiredTiger storage engine with zero `.wt` disk files and full mixed-transaction/savepoint parity (`PERF-HYBRID-TEMPMEM-1`)
- add T-SQL compatibility matrix regression tests for inline TVFs (`RETURNS TABLE`), `TRIM` 2-argument cutset, virtual `USE <dbname>` session contexts, and `SET` session options (`COMPAT-TSQL-MATRIX-1`)
- register `COMPAT-TSQL-MATRIX-1` sprint tracking task for `doc/TSQL_COMPATIBILITY_MATRIX.ko.md` verification and sync

### Changed
- refactor virtual system catalog execution architecture (`REFACTOR-VIRTUAL-CATALOG-1`): migrate 830-line `sys.*` single-table catalog generation switch from `pkg/engine/sqlexec_dbcc.go` into `pkg/catalog/virtual/mssql_single.go` (`GenerateSysCatalogRows`), eliminate duplicated `findTopLevelKeyword` by delegating `ExtractSQLParts` to `sqlutil.SplitSelectClauses`, extract common URN/ObjectID helpers and current DB resolver across `pkg/catalog/virtual/mssql.go`, and add `GetPartitions` / `ListTableStats` provider assertions in `sqlexec_virtual.go` with 100% behavioral parity
- set `memengine.DefaultOptions` `Mode` to `MemoryCompact` so all in-process Go callers align with CLI (`config.DefaultMemory()`) (`TEST-OCC-FLAT-1`, `TEST-OCC-FLAT-3`)
- optimize `MemoryCompact` scan decoding via Option A (`PERF-OCC-FLAT-DECODE-1`): remove redundant SSO byte-slice allocation in `decodeVarSlot`, add `Arena.AllocStringBytes` and `DecodeFlatToRowWithArena`, defer FlatRecord decoding until row read (`snapshotEntriesAndKeys`), and wire `ArenaRowCursor.RowWithArena` into `fillScanChunk` (`SeqScanIterator` / `IndexScanIterator`), dropping `ModeFlat_Scan1000` from 4,007 to 7 allocs/op with `Arena`
- eliminate per-row/per-column wire heap allocations and introduce bounded 16KB/512-row PGWire chunked streaming (`writePgDataRows`, `0 allocs/op` across 100k rows) and pooled incremental TDS packet streaming with direct `res.Values` slot indexing (`tdsStreamWriter`, `writeTdsTextColumn`, `writePLPUTF16LE`) (`PERF-WIRE-ZEROALLOC-1`)

### Deprecated
- mark `-memory=performance`, `MemoryPerformance`, and legacy aliases (`OCCModeRaw`, `OCCModePerformance`) as deprecated in CLI help text, startup runtime log warning (`memoryPerformanceDeprecationNotice`), startup banner (`[DEPRECATED: use compact]`), and Go doc comments while preserving full v1.0 compatibility prior to post-1.0 removal (`DEPRECATE-OCC-PERF-1`)

### Fixed
- support automatic `_row_id` and `IDENTITY` allocation during stored procedure `INSERT ... SELECT` into tables without an explicit primary key (`FIX-VM-HIDDEN-ROWID-1`): allocate sequence IDs via `AllocIdentity` in `execInsertSelect`, and enhance `matchWordsAt` in `pkg/sqlutil` to transparently skip block and line comments between multi-word keywords
- resolve cursor lifecycle deallocation and case-insensitive re-declaration in VDBE runtime and server session cursor registry (`FIX-CURSOR-LIFECYCLE-1`): normalize cursor identifiers to lowercase, support `DEALLOCATE CURSOR/GLOBAL/LOCAL` syntax variations, and ensure deterministic cleanup on deallocation to allow seamless re-declaration within the same session or procedure batch
- support parenthesized `(SELECT ...)` queries across top-level batches, nested set operations (`UNION`/`INTERSECT`/`EXCEPT`), `CREATE VIEW`, CTE bodies, and stored procedures (`FIX-SQL-PAREN-SELECT-1`)
- support `EXEC @rc = sp_name ...` return status variable capture across top-level batches and nested stored procedure calls with default status `0` normalization (`FIX-PROC-EXEC-RETURN-VAR-1`)
- support `CREATE TABLE`, `DROP TABLE`, `CREATE INDEX`, and `DROP INDEX` DDL statements inside stored procedure bodies with isolated frame-local `#temp` table mapping (`FIX-PROC-TEMP-TABLE-DDL-1`)
- resolve `STRING_AGG` / `GROUP_CONCAT` returning `NULL` in `GROUP BY` queries with `ORDER BY` or `WITHIN GROUP (ORDER BY ...)` (`FIX-GROUPBY-STRING-AGG-1`): preserve full multi-argument expression keys in `AggregateIterator`, support `STRING_AGG(...) WITHIN GROUP (ORDER BY col [ASC|DESC])` intra-group ordering, and prevent `ProjectionIterator` from overwriting pre-computed aggregate columns with scalar re-evaluation
- resolve 8 T-SQL procedural, relational, and catalog compatibility defects uncovered by Gate 5 Babelfish oracle harvesting:
  - bind caller `@var` arguments and copy back mutated parameter slots upon `EXEC ... @param = @var OUTPUT` completion (`FIX-TSQL-OUTPUT-PARAM-1`)
  - parse and execute multi-branch chained set operations (`UNION` / `UNION ALL` / `INTERSECT` / `EXCEPT` with 3+ branches) and preserve positional right-branch columns in `execSetOpSelect` (`FIX-TSQL-UNION-CHAIN-1`)
  - route `SELECT ... UNION [ALL] ...` inside stored procedure bodies and `NormalizeTop` only at top-level set-operation boundaries (`FIX-TSQL-PROC-UNION-ALL-1`)
  - evaluate `@variable` and arithmetic expressions in `OFFSET <expr> ROWS FETCH NEXT <expr> ROWS ONLY` pagination clauses (`FIX-TSQL-OFFSET-VAR-1`)
  - format `RAISERROR(msg, sev, state, args...)` with T-SQL printf-style `%s`/`%d`/`%i` substitution and support `WITH NOWAIT` / `WITH LOG` / `WITH SETERROR` options (`FIX-TSQL-RAISERROR-FMT-1`)
  - support negative numeric default expressions (e.g. `LAG(col, 1, -1)`) in window function parsers and evaluators (`FIX-WIN-NEGATIVE-DEFAULT-1`)
  - enforce column and table `CHECK` constraints across `INSERT`, `INSERT ... SELECT`, `UPDATE`, `ON CONFLICT DO UPDATE`, and `ALTER TABLE ADD CHECK` with case-insensitive T-SQL string relational semantics (`FIX-DDL-DEFAULT-CHECK-1`)
  - sort `information_schema.views` and `information_schema.tables` view rows deterministically by view name (`FIX-CATALOG-ISC-VIEWS-ORDER-1`)
  - preserve `storage.TypeBinary` payloads in `EvalRowExpr` for `CAST(DECOMPRESS(COMPRESS(...)) AS VARCHAR)` and evaluate compound `IN (SELECT ... UNION ...)` subqueries without false single-table decorrelation
- complete Pre-1.0 final static safety-net audit across Wire/TDS, Catalog/Session, Storage/WAL, and VDBE/Execution (`AUDIT-FINAL-SAFETY-NET-1`): guard PGWire binary numeric/array and TDS RPC/PLP packet decoders against truncated/oversized payload OOM DoS and slice bounds panics, replace 12 single-value interface type assertions in `vm_dispatcher.go` with 2-value defensive guards, fix `OpIndexScan` loop-scoped `defer cursor.Close()` handle retention, return defensive deep copies in `GetStatistics`/`ListStatistics`, and eliminate 16 silent disk persistence error ignores (`_ = c.persistObjectsLocked()`) in `pkg/catalog` with in-memory rollback on disk write failure
- resolve SSMS Object Explorer stored procedures and parameters enumeration by adding dedicated `MSSQL_SysProceduresSSMS` and `MSSQL_Parameters` interceptors with full SMO XPath URN projections, expanding `execSysAllObjectsJoined` to include procedure objects, supporting SQL Server boolean-to-bit (`= 0` / `= 1`) comparisons in virtual catalog filters, and populating standard SQL Server catalog metadata in `sys.procedures` and `sys.parameters` direct queries
- handle Microsoft SMO Server Properties & Facets batch in TDS protocol (`handleSsmsServerPropertiesBatch`), answering `@HkeyLocal`, `xp_instance_regread`, and `sys.dm_hadr_cluster` queries with all 59 server facets so SSMS Object Explorer finishes child node enumeration and renders subnodes (columns, keys, indexes)
- prevent table query hijacking in virtual catalog interceptor where `MSSQL_ColumnsJoinedWithTypes` and `MSSQL_SysTableIndexesSSMS` falsely matched `sys.tables` queries containing column/index subqueries in projection, restoring SSMS Object Explorer table listing
- immediately refresh stored procedures count (`loadProcedures`) and overview metrics (`loadOverviewMetrics`) in Web Studio upon `seedSampleData()` completion without requiring manual browser reload
- fix parameterization in `sqlutil.ParameterizeSubquery` to prioritize qualified outer column tokens over unqualified tokens, preventing inner column name mutation in correlated subqueries (`PERF-SUBQUERY-MEMO-1`)
- prevent compile-time constant-folding of non-deterministic volatile scalar subqueries in `sqlexec_explain.go` (`PERF-SUBQUERY-MEMO-1`)
- harden `MemoryCompact` storage engine against 6 audit defects (`FIX-OCC-COMPACT-AUDIT-1`):
  - eliminate `Arena.AllocStringBytes` QueryResult use-after-free by retaining variable string allocations on Go heap while pooling row slices (Finding 1)
  - implement atomic 2-phase staging schema migration for `Engine.AlterTable` with PK/FK drop guards, cascade secondary index cleanup, fail-closed row re-encoding, and single WAL `OpAlterTable` replay (Finding 2)
  - capture immutable schema/layout generations in `memCursor` and route `AddColumn` through 2-phase migration to prevent concurrent scan/DDL race panics and fail-closed on row conversion errors (Finding 3)
  - guard `encodeVarSlot` 24-bit length (16 MiB - 1) and 32-bit varHeap (4 GiB - 1) boundaries with `ErrFlatRecordTooLarge` fail-closed rejection to prevent silent data corruption (Finding 4)
  - eliminate silent corruption and empty row shells in `syncShardsToMapsLocked` with fail-closed error propagation and consolidate snapshot lock window (Finding 5)
  - enforce defensive type conversion and coercion in `EncodeRowToFlat` with fail-closed rejection and preserve `TypeBinary` wire parity (Finding 6)
  - eliminate self-deadlock in `TableData.deleteRowAndVerLocked` during `DropPartition` and prevent nil shard map allocation on empty table migrations
- restore `TableData.mode` and `TableData.layout` prior to shard initialization in `loadDiskLocked`, re-encode RDB (`tables.mpk`) rows via `buildShardEntry`, and clear redundant post-recovery `Rows`/`Versions` maps so AOF+RDB restarts preserve pure `MemoryCompact` layout (`TEST-OCC-FLAT-1`)
- add `TableSchema.ResolveRowPK` and use it in `findMatchingChildPKsUnderLock` so foreign key `ON DELETE`/`ON UPDATE` cascades resolve composite primary keys accurately (`TEST-OCC-FLAT-2`)
- add 8-byte fixed slot encoding/decoding for `TypeTime` (`storage.TimeValue`) and restore complete `storage.DateValue` metadata for `TypeDate` in `pkg/storage/memengine/flat_record.go` (`TEST-OCC-FLAT-3`)
- add background `SessionPool` TTL/reset sweep loop and idle `ClientSession` storage reclamation (`BUG-WT-SWEEP-3`) to eliminate 60-minute WiredTiger `sweep-server` idle session warnings

### Removed
- remove superseded `notes/plans/SLT_FULL_SUITE_100_PERCENT_PLAN.ko.md` (covered by `SLT_FULL_SUITE_100_PERCENT_REPORT`)

## [0.92.0] - 2026-11-09

### Added
- enforce all-caps default password warning on boot banner last line (SEC-BOOT-DEFAULT-PASS-WARN) (c0913da)
- persist logins, users, and grants to auth.json atomically across restarts (P0-09) (f10602f)
- set memory engine as default for Windows platform (ef81b51)

### Fixed
- eliminate anonymous user admin bypass backdoor (P0-06) (df23626)
- enforce fail-closed checkTableAccess and fix LIKE wildcard precedence (3f140a7)
- ensure explicit role DENY takes absolute precedence over GRANT (P0-07) (39a6b7e)
- stall dispatcher on unreachable broker to guarantee zero data loss and FIFO ordering (P0-08, ADR-026) (1df60f2)
- eliminate historical replay silent drop via lossless bridge streaming (P0-10) (dacd070)
- isolate SSO tag byte to eliminate flat record heap offset collision (P0-01) (eef5db6)
- materialize flat record row on snapshot sync to prevent data loss (P0-02) (e5e702c)
- enforce fail-closed WAL recovery and prevent illegal truncation on I/O error (P0-03) (c847184)
- preserve existing flat record data on alter table add column (P0-04) (cf4c37a)
- protect partition key mutations and lookups with partMu to eliminate data races (P0-05) (1c2361b)
- map DECIMAL, NUMERIC, and MONEY to TypeDecimal with precision and scale (P0-23) (b3c9e7b)
- decode runes with utf8 in lexer to support multibyte identifiers (P0-24) (ec6d011)
- prevent nil right-hand expression in BinaryExpr to avoid nil deref panic (P0-25) (871ad94)
- guard against zero division and NaN cost in unique index calculation (P0-28) (504040f)
- resolve WAL archiving truncation race condition with atomic rotation (P0-15) (c2f5f4c)
- resolve batch 3 P0 defects (P0-16, P0-17, P0-20, P0-21, P0-22) (a446235)
- resolve P0-11 by bounding GROUP BY CUBE to 12 columns to prevent 2^N OOM crash (0fef9b0)
- resolve P0-12 by enforcing workMem budget in WindowIterator to prevent OOM crash (4838f62)
- resolve P0-13 by bounding MergeJoin duplicate key buffering with workMem (3d238dc)
- resolve P0-14 by ensuring child iterator cleanup and zero partial leakage on I/O error (8ee0099)
- resolve P0-18 by streaming direct PK lookups and bounding full-scan buffer in MERGE (bdcec4a)
- resolve P0-19 by failing closed on scan I/O error in UPDATE and DELETE (ac3f82d)
- resolve P0-26 with rollback-first disconnect and deadlock-free drop (e9a7a7e)
- resolve P0-27 by enforcing bounded payload frame limits on TDS and PGWire (cbab713)
- resolve P0-29 by zeroing pointers and bounding slice capacity in sync.Pools (64240d6)
- resolve P0-30 by shrinking session lock scope and guarding reentrant worker slots (7b28ad7)
- resolve P0-32 by enforcing `@@TRANCOUNT` semantics and preventing early physical commits (e047525)
- resolve P0-34 by failing closed on broadcaster buffer overflow to prevent silent drop (cd04bca)
- resolve P0-35 by enforcing 32MB request body limit on chunked transfer encoding (0b6abab)
- resolve P0-31 by isolating RLS with AST composition and single-pass param scanning (f174f6b)
- resolve P0-36 by bounding REST pagination to 100 items and streaming unindexed scans (65d7199)
- resolve P0-33 by eagerly materializing LazyTuples before set-operation deduplication (829eb78)
- resolve P0-37 with global session panic recovery and cron isolation guard (41d84ba)
- evaluate bitshift expressions in integer literal coercion (3277307)
- enforce 4-layer permanent lockdown preventing wiredtiger transaction_sync regression (2f463d9)
- align release notes path with notes/release_notes/ directory (1ba5196)
- compile release binaries even when skip-tests is specified (85500be)

### Documentation
- restore 100-step pre-release audit findings (scopes 001-020) and tracking matrix (08a71ca)
- remove redundant ARTICLE_ prefix from release gates whitepaper (1ec2084)
- update project roadmap and phase 7 milestone status (8df199d)
- complete 135-step dual AI code review across all 13 domains (4fc08cd)
- rename audit plan to PRE_RELEASE_AUDIT_PLAN.ko.md and sync links (ab0f9cc)
- add DuckDB integration guide with continuous analytics architecture decision matrix (1e9d7af)
- reorganize plan into 3-phase pipeline with phase 2 deep core rescan (8f7c0ff)
- register AUDIT-CORE-DEEP-RESCAN phase 2 task in backlog and dashboard (3999b57)
- log phase 2 deep core findings for zone 1 storage core (725ec30)
- log phase 2 deep core findings for zone 2 transaction coordinator (e3b9f8b)
- log phase 2 deep core findings for zone 3 bytecode compiler and vm (8c59d1f)
- log phase 2 deep core findings for zone 4 cbo planner and operators (b06580b)
- complete phase 2 deep core audit for all 5 zones (767a8bc)
- expand phase 2 deep core audit scope to 7 zones (2e1df45)
- complete phase 2 deep core audit for all 7 zones (c077513)
- expand phase 2 deep core audit scope to 12 zones (34bd614)
- log phase 2 deep core findings for zone 8 sql execution runtime (bf659d4)
- log phase 2 deep core findings for zone 9 backup and pitr (3bd30bf)
- log phase 2 deep core findings for zone 10 analytics operators (c0ab8fa)
- log phase 2 deep core findings for zone 11 in-memory storage remainder (9b7c228)
- complete phase 2 deep core rescan for all 12 zones with zone 12 findings (5cfeceb)
- dual-sync sprint tasks with SQLite sprint_tasks db (6aa5d99)
- regenerate TASKS.md from sprint_tasks DB SSOT (6532f90)
- finalize triage matrix with 30 P0 defects and launch AUDIT-PATCH-P0 (7a349e3)
- document transactional outbox sender contract and architecture (ADR-026) (f8003c7)
- mark Batch 1 of P0 defect patches complete in TASKS.md (0626afc)
- formalize WAL crash recovery and zero-truncate durability invariant (ADR-027) (4229feb)
- document engineering insights on AI code generation blindspots vs adversarial audit (528f38e)
- mark Batch 2 completed in pre-release audit triage (01c5c8a)
- expand AI audit essay with type system symmetry and set-difference deduction (00ef603)
- reorder sections in AI audit essay to place P0-23 case study as climax (36c6a21)
- reorder sections 3.4 and 3.5 in AI audit essay for better narrative flow (2bcbdd7)
- place Dual AI synergy in 3.4 and P0-23 case study in 3.5 as intended (c746518)
- expand Section 3.5 with 2-stage compiler pipeline case studies (Lexer P0-24 and Parser P0-23) (d3071d8)
- add Item 15 on IEEE 754 Zero-Division and NaN poisoning in CBO to PITFALLS_AND_TRICKS.md (7d3541d)
- catalog and dual-sync P2 deferred backlog (92 cases) and P3 invariants (25 cases) (e733631)
- update version to v0.91.0 and prioritize Grafana observability in Q11 (d4ca870)
- complete phase 2 deep core audit for zones 13-15 (REST, Execution, Replication) (7d6e6ff)
- register P0-31 (RLS injection) and update P1/P2/P3 classification for 206 defects (1988de4)
- update release horizons for v0.92, v1.0, v1.5 Kitty Engine and v2.0 (a44ca31)
- sanitize pure-go storage terminology and reaffirm WiredTiger coexistence (a122a6f)
- expand P0 defect set to 37 items with critical rescan promotions (a46fedb)
- add SSMS integration guide and host_info sysview support (4f3b964)
- complete P0 37-defect remediation with comprehensive retrospective and plan notes (b5fcd1f)
- publish comprehensive 8-theme architecture plans for P0 defects (54c3cbe)
- prune redundant low-architectural-value plan documents (84be73d)
- reorganize notes directory into plans, reports, and release_notes folders (fc744d7)
- restore 4 high-value P0 architecture plan documents to notes/plans (13ed6fb)
- update benchmark guide and readme to v0.92.0 verified metrics with cooldown architecture and historical archive (06c6842)
- highlight 37 P0 bug remediations and architectural hardening in postmortem discussion (6cdb02b)
- complete TUNE-DOC-SYNC-1 benchmark documentation synchronization (d4ed6ed)
- publish formal release notes for v0.92.0 (6e30ebc)

### Changed
- consolidate sprint CLI to single zero-daemon SQLite backend (e0274c4)

## [0.91.0] - 2026-11-06

### Added
- **Embedded SPA Web Server Hosting (`WEB-SPA-1`)**: Serve single-page HTML files or flat frontend SPA builds (React, Vue, Svelte) alongside database APIs on port `:8090` without Nginx/Caddy; zero-network-hop in-process bus with zero CORS overhead and kernel `sendfile(2)` resource isolation.
- **Root Compatibility Specifications**: Publish formal standalone compatibility specifications ([`COMPATIBILITY.ko.md`](COMPATIBILITY.ko.md) / [`COMPATIBILITY.md`](COMPATIBILITY.md)) standardizing on Microsoft SQL Server 2019 (15.0.2000.5) and PostgreSQL 14-16 wire protocols.
- **Embedded Web App Hosting Guide**: Add comprehensive Korean and English operational guides ([`doc/WEB_APP_HOSTING_GUIDE.ko.md`](doc/WEB_APP_HOSTING_GUIDE.ko.md) / [`doc/WEB_APP_HOSTING_GUIDE.md`](doc/WEB_APP_HOSTING_GUIDE.md)) detailing architecture, benchmarks (45k-65k RPS, <0.5ms latency), Flat Directory Invariants, and full-stack tutorials.
- **Core Engine Internals Indexing**: Formally link and catalog `doc/internal/` 7 core architectural specifications (VDBE bytecode ISA, CBO Volcano optimizer, Zero-Allocation memory pooling, Tuple binary codec) directly in the `doc/` catalog.
- **Korean Historical Archive Index**: Reorganize `notes/archive/` into structured bilingual hubs with complete listings of completed execution plans and 107-defect bug resolution logs.
- implement dynamic runtime configuration CLI commands (`lionsql get` and `lionsql set`) with sudo-style terminal password verification (`FEAT-TOLERANT-DDL-1`)
- map non-existent index drop errors to standard PostgreSQL SQLSTATE `42704` (undefined_object) in wire protocol for migration framework compatibility (e.g., Knex/NocoDB)
- unify ad-hoc duplicate table, index, column, constraint, and storage parameter DDL handling into single tolerant mode pipeline controlled strictly via dynamic CLI switch (`lionsql set tolerant_ddl on/off`)
- add Materialized View Virtual Alias & Tolerant Refresh architecture plan for enterprise apps (`FEAT-MATVIEW-ALIAS-1`)
- add pure-Go Vector Search (`FEAT-VECTOR-1`) and LSM Time-Series storage (`FEAT-TIMESERIES-LSM-1`) architecture plans for post-1.0
- support `server_version_num` (150000) in `SHOW` dispatcher and current_setting for Go/Mattermost driver compatibility
- support `ALTER TABLE ... SET (...)` storage parameter options as tolerant no-op for Mattermost migration compatibility
- decouple sprint tool into shared core package (`tools/sprint/core`) and two dedicated binaries (`bin/sprint` for LionSQL dogfooding, `bin/sprint-lite` for standalone SQLite)
- implement zero-allocation compact binary tuple serialization pipeline for memengine WAL (bf329d3)
- add atomicity invariant test suite and formalize multi-step transaction boundaries in GEMINI.md (e78a0a6)
- enforce deterministic ID sorting for diff-stability and add bidirectional `restore` command to sprint tool
- formalize dual-sync invariant between TODO dashboard and persistent sprint tasks database

### Changed & Refactored
- **Total Elimination of Regular Expressions (`GA-REGEX`)**: Completely eradicate regular expressions across CBO planner, VDBE runtime, LIKE execution filters, and PGWire dollar parameters (`$N`) in favor of zero-allocation deterministic tokenizers and state machines (`sqlutil.ReplacePgParams`, `sqlutil.MatchLike`).
- **T-SQL Bracket Wildcards in LIKE Operator**: Harden `sqlutil.MatchLike` with native T-SQL bracket wildcards (`[...]`, `[^...]`, `[_]`, `[%]`) and range evaluation for robust collation filtering and XORM introspection.
- **WiredTiger ACID Crash Durability Hardening**: Restore `transaction_sync=(enabled=true,method=none)` in WiredTiger configuration, guaranteeing user-space transaction log buffers flush to OS on commit and survive abrupt `kill -9` power-cuts without data loss (`crashtest` verified).
- **6-Stage Golden Release Verification Gate**: Permanently integrate 6 automated verification gates (Core Unit & 100k TPS Gate, 13-Domain Smoke Test, TPC-C >700k tpmC Saturation, SQLLogicTest 409k Queries, T-SQL 14-Suite Procedures, and SIGKILL Crash/Leak Sentinels) into `scripts/release.sh`, accompanied by bilingual engineering whitepapers ([`doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md`](doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md) / [`doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.md`](doc/HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.md)).
- **In-Memory OCC Pointer-Free Flat Record Hardening (`OCC-HYPER-2`)**: Introduce flat record layout codec with immutable layouts, achieving 67.5% memory reduction while maintaining stable A/B validation.
- refactor virtual catalog interceptor to table-driven static route table, eliminating sequential IF-chain order sensitivity (`REFACTOR-CATALOG-INTERCEPTOR-1`)
- format `TASKS.md` table sorted strictly by `id ASC` to eliminate git diff churn on status transitions
- refactor TPC-C benchmark execution to run multi-statement procedures in single atomic transactions via `RunInTx` (5a285f1)
- reorganize `notes/` index into structured 6-tier architecture hub, separating active sprints, subsystem plans, verification reports, postmortems, and archives.

## [0.90.1] - 2026-11-04

### Added
- support --push-only option in release automation pipeline (1f8e6f2)
- add babelfish-inspired t-sql stored procedure logic test suite (16bf49a)
- integrate babelfish test suite, fix recursive cte delta and parameter tolerance (08e21f9)
- add excel-style inline row creation for web studio records table (8d9d3ad)

### Documentation
- wrap t-sql table variable syntax in backticks to prevent github mention parsing (e704483)
- document pointer-free flat record as prioritized implementation for OCC-HYPER-2 (ccf15e5)
- reject TDS-MOD-1 file split in favor of git blame history preservation in AI pair programming (68744f1)
- document technical reality and post-1.0 review notes for 14 isolated sqlite fuzz suites (564b299)
- add architecture plan for empty IN predicate evaluation and option-flag avoidance principle (cfd5c26)

### Changed
- enrich release.sh with notes document and collapsible changelog delta (9a4c42d)
- add complete set of official sqllogictest files and procedural suites (7e981cf)

### Added
- add Babelfish-inspired T-SQL stored procedure logic test suite covering 9 domains and 19 procedures (TEST-BABEL-SLT-1)

## [0.90.0] - 2026-11-03

### Added
- complete IOTA-SDK Go ERP integration and PostgreSQL DDL/protocol compatibility (56e7471)
- complete Grafana dual-protocol integration across PGWire and TDS (GRAFANA-INTEGRATION-1) (7e4731b)
- support composite primary keys and TDS varbinary round-trip for Casdoor integration (CASDOOR-INTEGRATION-1) (a318fc2)
- add phase 1 soak test tool with resource trend and integrity verdict (DURA-SOAK-1) (78def58)
- add /metrics heap and goroutine scraping and verify 1h WiredTiger soak (DURA-SOAK-F2) (95f563b)
- implement kill-9 crash recovery tool and fix durability edge cases (DURA-KILL-1) (1a3b0e5)
- complete Apache Answer Q&A platform integration over PGWire (a62e71e)
- integrate Vaultwarden with Diesel ORM over PGWire (INTEG-VAULTWARDEN-1) (ff859eb)
- integrate Metabase BI over PGWire and TDS (INTEG-METABASE-1) (5dd6b8c)
- integrate Umami web analytics over PGWire (INTEG-UMAMI-1) (b6eb6f4)
- integrate Woodpecker CI and Vikunja over PGWire (INTEG-WOODPECKER-1, INTEG-VIKUNJA-1) (93ea4d1)
- formalize table-driven compatibility rules (COMPAT-TABLE-DRIVEN-1) (aac22e1)
- support arbitrary whitespace between words in multi-word keyword scanner (6c1b90a)
- integrate sqllogictest runner and complete phase 1-2 oracle verification (b5a4243)
- add case, distinct, and subquery test suites and fix function distinct parsing (6c1a22a)
- expand conformance suites to 20 files and fix NOT IN/BETWEEN 3VL NULL evaluation (89ded2a)
- expand conformance suites to 26 files and fix modulo, 3VL NOT/AND/OR, self-join alias, and CROSS JOIN (4c1880a)
- add PGWire TCP executor, WiredTiger backend, parallel worker pool, and stress suites (DURA-SLT-2) (6117300)
- complete Phase 1 critical domain stress suites and fix string concat and NOT IN NULL semantics (DURA-SLT-2) (ea0c0bb)
- initiate Phase 2 SQLite select1/select2 suites and fix ordinal sorting and subquery aggregate planner (DURA-SLT-2) (c003365)
- achieve 100% pass on official SQLite select1 through select5 suites (DURA-SLT-2) (119df98)
- implement dynamic root selection and zero-cardinality fast-fail for large joins (OPT-LARGE-JOIN-1) (4caaf4b)
- default to pure AST planner, isolate legacy regex option, and lazy-evaluate merge join cost (PLANNER-SLIM-1, PLANNER-AST-1) (befec21)
- achieve 100% pass across full 107-file sqllogictest suite and add verify_0.90.sh (142e894)
- support PostgreSQL Writable CTEs and ::type[] AST casts (a9590dd)
- implement session ephemeral CTE buffer to eliminate DDL lock serialization (7edecc8)
- implement key-striped latch, PGWire binary numeric, and SP insert-select (6f79682)
- implement in-kernel transparent write-conflict retry safety net (9bce177)
- implement multi-table TRUNCATE, CASCADE support, and Stored Procedure OpTruncate (2e5be34)
- lower linear writable CTE to VDBE bytecode VM (PERF-CTE-LOWERING-VDBE-1) (dcc6eb2)
- zero-map slot indexing for local variables and parameters in VDBE VM (PERF-VDBE-SLOT-1) (8791bbc)
- zero-allocation DML record pooling and AST expression bypass in VDBE VM (PERF-VDBE-DML-POOL-1) (00ac704)
- flatten VDBE VM Execute dispatch into single inline loop (PERF-VDBE-FLATTEN-1) (56111fb)
- add all-in-one comprehensive benchmark suite and SP wire fast-path tuning (28f0475)

### Fixed
- report write conflicts as serialization failure (SQLSTATE 40001) (DURA-SOAK-F1) (c8d2288)
- make HasDisjunction whitespace-invariant and literal-safe (f270a5f)
- ensure wiredtiger cross-session cursor eviction thread safety and in-memory occ atomic scan snapshots (793dd80)
- resolve 4 extended suite gaps across parser, planner, proc, and aggregate engine (4a13bd7)
- resolve parser and runner technical debt for SQLLogicTest (30b309d)
- support GENERATED AS IDENTITY in DDL and prevent DEFAULT AS clash (d46acc1)
- add timeout to key latch to prevent deadlocks and decouple session cancel lock (d86518a)
- prevent compound condition hijacking in parseInCondition with regression test (bf94625)
- restore wiredtiger transaction_sync and isolate sqlite fuzz suites from release gate (64e2942)

### Performance
- implement direct transaction fast-path binding for pgwire and tds listeners (b713b99)
- pool pgwire 32kb output writers and add zero-parsing fast-path ping for select 1 (b0a4608)
- consolidate tpcc-client into 1-roundtrip stored procedure rpc calls (10w/20w/32w full metrics updated) (1aed764)
- bind PGWire prepared statements directly to VDBE in transaction (PERF-PGWIRE-PREP-TX) (8511c52)
- optimize Selinger DP join threshold to 6 with greedy fallback (OPT-LARGE-JOIN-1) (b85ed2a)
- eliminate string allocations in cleanSymbol and fast-path slot lookup in getVar (PERF-VDBE-VAR-FAST-1) (75e2c2d)

### Documentation
- permanently spec-out legacy mysql tabular explain grid (42ef8b9)
- format 3.6 client benchmark with 3.5-symmetrical OCC vs WiredTiger tables across all workloads (287fd1d)
- add bilingual integration guides and milestone reports for IOTA-SDK and Gitea (6ebf2bd)
- add Grafana dual-protocol integration plan (GRAFANA-INTEGRATION-1) (7db6458)
- add bilingual Grafana integration guides and milestone reports (GRAFANA-INTEGRATION-1) (7195509)
- add Casdoor IAM/SSO dual-protocol integration plan (CASDOOR-INTEGRATION-1) (2d433fd)
- add bilingual integration guides and milestone reports (CASDOOR-INTEGRATION-1) (143ca7b)
- add Gitea, IOTA-SDK, Grafana, and Casdoor integration guides to doc index (756ca42)
- register next integration candidates (Answer, NocoDB, Metabase, Umami, Vaultwarden, Mattermost) (4fbd3cd)
- add Apache Answer PGWire integration plan (INTEG-ANSWER-1) (0a6b237)
- add app integration expansion master plan for six candidates (626b68d)
- add durability verification plan and register DURA-KILL/SOAK/DOGFOOD tasks (faadf73)
- add 1-hour soak test verification and memory analysis report (DURA-SOAK-1) (e09b656)
- document PostgreSQL wire protocol TPC-C benchmark results (PERF-PGWIRE-PREP-TX) (93bd7bd)
- update 1:1 dual-protocol benchmark comparison matrix in BENCHMARK.md (31556bd)
- expand PGWire TPC-C benchmark to multi-workload scalability matrix (32, 100, 200 workers) (910fb28)
- restructure TODO dashboard to align with Grove 3-tier backlog model (e2999e8)
- remove 6 completed and superseded PLAN files (38ec615)
- archive 13 completed architectural plans and update index (7e155cc)
- rename integration milestones to *_REPORT.ko.md and remove duplicate English summaries (7022dc8)
- streamline MODULAR_ARCHITECTURE_API_CONTRACT_PLAN into 3-phase lean plan (c11d088)
- simplify plan filename to MODULAR_ARCHITECTURE_PLAN.ko.md and update index (146389f)
- register ARCH-VDBE-ROUTING-1 anti-heuristic refactoring task (518bcd5)
- add structural AST and catalog routing refactoring plan (ROUTING-AST-CATALOG-1) (99c36c4)
- consolidate implementation and benchmark results into AST catalog routing plan (448a5df)
- add Metabase BI dual-protocol integration plan (INTEG-METABASE-1) (0e7171d)
- realign macro milestones and 6 quality gates for 1.0 LTS (DOC-ROADMAP-REORG-1) (b5e4723)
- restore full Phase 1-5 architectural milestones and execution details (3f91df2)
- record completion of anti-pattern keyword matching elimination in compat-table-driven-1 (7bbd12d)
- add sqllogictest 1.0 full suite certification plan and todo (9182562)
- remove superseded integration plans 1-5 and mark completed plans (ca2aa68)
- add standard status badges to README and README.ko.md (0a2d2f2)
- update documentation and plans to reflect select1 through select5 completion (DURA-SLT-2) (0725fa7)
- persist large join optimization plan adopting dynamic root selection and fast-fail pruning (OPT-LARGE-JOIN-1) (7915268)
- update Unreleased section with planner slimming, pure AST transition, and large join optimizations (6e4a937)
- add 1.0 GA validation handoff plan and register GA-VALID tasks (f89a72b)
- record GA-VALID-1 and GA-VALID-2 test execution results (b4f7f05)
- provide 1.0 GA full suite fetcher and user verification guide (0825e99)
- add 107-file sqllogictest 100% verification report (74f2ba5)
- add cross-dbms execution speed comparison appendix to slt report (009f0fe)
- move 20 application integration guides from doc/ to root guide/ directory (e12f476)
- update SQL_COMPATIBILITY_AND_ERGONOMICS_GUIDE status to production ready (e52f53a)
- add english versions for release automation, sql compatibility, and transaction performance guides (c0dfdfa)
- establish zero-regex SQL parsing invariant for production paths in GEMINI.md (95f0390)
- add English SLT 100% verification report and link from homepages and Web Studio (41b60d4)
- clean up architecture ASCII diagram for CJK font rendering in README.ko.md (6909752)
- document Phase 5 in-kernel write conflict retry loop in plan and TODO (a6596e6)
- update verification results and benchmark comparison in grove plan (578bf46)
- register PERF-CTE-LOWERING-VDBE-1 architecture plan and backlog (0e752f5)
- register PERF-VDBE-EXTREME-OPT-1 5-point extreme optimization plan and backlog (45370b7)
- record grove 7,100 TPS benchmark breakthrough and hybrid micro-latching invariants (73803e3)
- sync 1.0 scope lock, 7.1k TPS baseline, and VDBE optimization roadmap (b114e8f)
- document grove hotspot architectural postmortem and 4 core assets (f407d23)
- add proactive modular abstraction invariant and Rule 20 to golden rules (f9d884e)
- introduce immutable rule slugs and deprecate volatile sequence numbers (0a69f11)
- reorganize documentation index and add English user/reference manuals (cd12a11)

### Changed
- encapsulate session state (R-6-P1) and normalize coordinator injection (R-6-P3) (91589f2)
- replace 45 string heuristics with AST and catalog symbol resolution (ROUTING-AST-CATALOG-1) (03d0457)
- centralize ContainsKeyword and simplify HasDisjunction (KISS) (3bafc63)
- unify keyword scanning into scanKeyword SSOT primitive (bb5c92c)
- replace naive strings keyword matching with sqlutil primitives across engine, planner, virtual catalog, and wire (6bdf3f0)
- eliminate remaining naive keyword matching anti-patterns in ddl, dml, filter, and planner (620fc15)
- replace condition and command regexes with pure AST and lexer parsers (PLANNER-AST-2, ENGINE-AST-3) (84c74f8)
- eliminate legacy regular expressions in DDL, eval, and explain paths (3c21ad5)
- revert(ui): remove unintended report links from Web Studio dashboard HTML (f6cd033)
- remove key latch and retry sleep to restore 108k/160k tps and establish perf gate (PERF-REGRESSION-RECOVERY-1) (9e0663b)
- eliminate regexes for nested SQL structures and modularize predicate parsing in sqlutil (e17a4ab)
- eliminate volatile rule numbers, abstract predicate parser, and resolve REV-ENG-011 and REV-WIRE-010 (ecadff2)

### Added
- add all-in-one comprehensive benchmark and verification suite (`scripts/run_all_benchmarks.sh`) automating multi-target compilation, banking SP, storage kernel TPC-C, VDBE runtime TPC-C, client-server PGWire/TDS TPC-C, SQLLogicTest conformance, and SIGKILL cold restart crash durability with automated markdown report generation (`BENCH-ALL-IN-ONE-1`)
- implement zero-allocation Stored Procedure FastPath in PGWire and TDS prepared statements, statically analyzing procedure parameters at compile time to bind directly to VDBE VM bytecode without string serialization, achieving 236,399 burst tpmC (8,746 TPS) and 178,355 sustained tpmC on 16W/32Workers (TUNE-SP-FASTPATH-1)
- establish permanent lightweight in-line performance regression gate test (`TestRegression_TransferFundsPerfGate`) in `pkg/proc/runtime`, executing 1,000 multi-worker ACID transactions in ~40ms to intercept locking convoys and latency regressions prior to commit (`PERF-REGRESSION-RECOVERY-1`)
- implement zero-map slot indexing for local variables and parameters in T-SQL VDBE virtual machine, bypassing map lookups and string lowercasing on `OpStoreVar`/`OpLoadVar` and lazily syncing `evalCtx` only on AST row expressions, achieving 54,858 tpmC on TPC-C and 7,957 TPS on TransferFunds (`PERF-VDBE-SLOT-1`)
- lower linear Writable CTE mutations directly into anonymous T-SQL VDBE bytecode programs with zero `#temp` tables and zero catalog locks, compressing lock hold duration from 15ms to ~60µs (250x reduction) (`PERF-CTE-LOWERING-VDBE-1`)
- support `OUTPUT ... INTO` and `RETURNING ... INTO` in Pratt DML parser and wire values directly into VDBE variable slots (`DMLData.IntoVars`)
- achieve 7,100 TPS (+145% vs PostgreSQL 16 2,890 TPS) on hotspot inventory reservation and 5,913 TPS (+73% vs PostgreSQL 16 3,419 TPS) on 3-way order creation under 50 concurrent workers with 0.00% error rate on Apple Silicon
- support multi-table `TRUNCATE TABLE t1, t2, ...` and `TRUNCATE t1, t2`, `CASCADE`, `RESTRICT`, `RESTART IDENTITY`, and `CONTINUE IDENTITY` options across In-Memory OCC and WiredTiger storage engines, resolving mutual foreign key dependencies without false-positive dependency violations (`DDL-TRUNCATE-MULTI-CASCADE-1`)
- support native `TRUNCATE TABLE` statements in T-SQL Stored Procedure VM (`OpTruncate`) with full ACID transactional rollback support (`PROC-SP-TRUNCATE-1`)
- implement in-kernel transparent write-conflict retry safety net with exponential backoff and random micro-jitter (50µs~250µs) for WiredTiger `WT_ROLLBACK` (-31800) and OCC serialization failures, achieving 100% success rate under high write contention (`PERF-RETRY-WT-ROLLBACK-1`)
- implement 2,048-stripe in-memory key latch manager (`KeyLatchManager`) in storage layer to serialize concurrent updates on identical primary keys, preventing OCC abort storms and achieving 16,000+ TPS across 50 concurrent workers (`PERF-HOTSPOT-LATCH-1`)
- support `INSERT INTO ... SELECT` statements natively in T-SQL Stored Procedure VM via query execution coordinator bridge (`PROC-SP-INSERT-SELECT-1`)
- implement PGWire `Describe` statement metadata caching (`ColumnOIDs`, `ColumnNames`, `NoData`) to bypass redundant Writable CTE executions in extended query pipeline (`PERF-PGWIRE-PIPELINE-1`)
- support PostgreSQL binary NUMERIC / DECIMAL (OID 1700) Base-10,000 encoder and decoder in PGWire server, resolving `pgx` driver scan errors (`BUG-WIRE-OID-1700`)
- implement session-local ephemeral in-memory CTE buffer and `SliceCursor` to eliminate storage DDL and catalog lock serialization, achieving linear scale under 50+ concurrent workers (`PERF-CTE-EPHEMERAL-1`)
- support PostgreSQL standard `GENERATED { ALWAYS | BY DEFAULT } AS IDENTITY` clauses in DDL parser and prevent `reColDefault` from mistakenly extracting `"AS"` as column default, fixing goose migration history table PK duplication errors (`SQL-GOOSE-IDENTITY-1`)
- support PostgreSQL Writable CTEs (`WITH ... INSERT/UPDATE/DELETE ... RETURNING`) with multi-CTE chaining, post-update `RETURNING` consumption in `INSERT ... SELECT`, 0-row schema preservation, unreferenced CTE materialization, single-statement atomic rollback (`23505`), PGWire `SELECT $N` target-column parameter OID inference, and `::type[]` array cast AST parsing (`SQL-WRITABLE-CTE-1`)
- default to pure AST planner (`proc.ParseSQL` -> `FromAST`) and isolate legacy regex planner fallback behind `--enable-legacy-regex-planner` option (default `false`) (`PLANNER-AST-1`)
- support `OVER (...)` window clauses on `FunctionCallExpr` and `WithinGroupExpr`, as well as `WITH RECURSIVE` CTE column lists and `UNION ALL` bodies natively in the Pratt AST parser (`PLANNER-AST-1`)
- implement dynamic root table selection (`optimizeRootTable`) and zero-cardinality fast-fail pruning (`NodeEmpty` / `EmptyIterator`) for large multi-table joins (`OPT-LARGE-JOIN-1`)
- achieve 100% pass across official SQLite SQLLogicTest suites (`select1.test` through `select5.test`, 10,706 queries in 22.69s) verifying complex multi-table joins, aggregations, and subqueries with zero hash mismatches (DURA-SLT-2)
- add BFS spanning tree join inference in predicate pushdown to eliminate Cartesian cross-join explosions in implicit comma joins (DURA-SLT-2)
- add greedy join ordering filter prioritization in CBO planner to collapse intermediate join cardinalities early on large join trees up to 64 tables (DURA-SLT-2)
- add PGWire TCP socket executor (`PGWireExecutor`), WiredTiger isolated disk backend (`-engine wiredtiger`), parallel worker pool (`-parallel`), and expression/aggregation stress suites (`expr_stress.slt`, `agg_stress.slt`) to SQLLogicTest harness (`cmd/sqllogictest`, `pkg/slt`) (DURA-SLT-2)
- formalize table-driven compatibility architecture across PGWire parameter OID inference, command completion tag formatting, and virtual catalog view routing (COMPAT-TABLE-DRIVEN-1)
- complete Woodpecker CI integration over PGWire (:5433, Go, XORM, 19 tables, 32 migrations, UI and healthcheck) (INTEG-WOODPECKER-1)
- complete Vikunja project Kanban and task management integration over PGWire (:5433, Go, XORM, 80+ migrations, recursive CTEs, user registration, JWT auth, and task CRUD) (INTEG-VIKUNJA-1)
- support PostgreSQL recursive common table expressions (WITH RECURSIVE) with iterative convergence evaluation loop up to depth 100
- complete Umami web analytics platform integration over PGWire (:5433, Next.js 16.4.2, Prisma ORM, 26 migrations, event tracking, and stats aggregation) (INTEG-UMAMI-1)
- complete Metabase BI dual-protocol integration across PGWire (:5433, org.postgresql.Driver) and MSSQL TDS (:1433, com.microsoft.sqlserver.jdbc.SQLServerDriver) with 100% schema sync, MBQL visual query builder, multi-table derived joins, and native SQL support (INTEG-METABASE-1)
- support Microsoft JDBC Driver metadata temp table multi-statement batches (`DECLARE @temp TABLE` / `INSERT INTO @temp` EXEC `sp_columns_170` / `SELECT ... FROM @temp`) and implement sp_pkeys, sp_fkeys stored procedures
- complete Vaultwarden password manager integration over PGWire (:5433, 47 Diesel ORM migrations, composite primary keys, cipher and folder CRUD, sync API) (INTEG-VAULTWARDEN-1)
- complete Apache Answer Q&A knowledge-base platform integration over PGWire (:5433, 35 tables, XORM migrations, admin login, question/answer E2E) (INTEG-ANSWER-1)
- implement IdentityProvider SPI in VDBE execution runtime and synchronize table identity counters across VDBE and SQL coordinator
- add cmd/crashtest kill-9 crash recovery harness with 4-point durability oracle (D1~D4) and DOUBLE_KILL, TORN_WAL_TAIL, and DDL variants across In-Memory OCC and WiredTiger (DURA-KILL-1)
- add cmd/soaktest long-duration soak test tool (steady mixed PGWire workload, RSS/FD/disk/p99 trend verdict, balance invariant and acknowledged-commit integrity check) (DURA-SOAK-1)
- complete Casdoor IAM/SSO/OIDC dual-protocol integration across PGWire (:5433) and MSSQL TDS (:1433) (44 XORM tables, Casbin policies, OIDC/JWKS, and Auth REST API) (CASDOOR-INTEGRATION-1)
- support composite primary keys (`PRIMARY KEY (col1, col2, ...)`) in WiredTiger and In-Memory OCC storage engines via `\x1f` unit-separator physical key composition
- tokenize unquoted `0x` hex binary literals in T-SQL Pratt lexer and decode `"0x..."` strings as TDS `TypeBigVarBin` (`0xA5`) raw bytes for XORM `VARBINARY` JSON serialization
- complete Grafana dual-protocol integration across PGWire (:5433 internal backend, 785 migrations) and dual data source plugins (PostgreSQL :5433 & MSSQL TDS :1433) (GRAFANA-INTEGRATION-1)
- support PostgreSQL advisory lock built-ins (pg_try_advisory_lock, pg_advisory_unlock, etc.) with boolean OID 16 metadata
- support SQL-standard EXTRACT(field FROM source), EPOCH datepart, and statement_timestamp() / clock_timestamp() built-ins
- implement PostgreSQL BYTEA hex escape (\x) round-trip serialization for envelope encryption
- complete IOTA-SDK Go ERP integration over PGWire (:5433, 47 schema migrations, pgx/v5 binary UUID & TIMESTAMPTZ encoding) (IOTA-ERP-1)

### Removed
- remove `KeyLatchManager` and `RunContext` sleep-retry loops to resolve multi-key deadlock convoys and latency stalls, restoring WiredTiger throughput to 108,000+ TPS and In-Memory OCC to 160,000+ TPS (`PERF-REGRESSION-RECOVERY-1`)

### Fixed
- fix cross-transaction key latch deadlock during multi-worker transfer soak tests by introducing 250ms safety timeout (`storage.DefaultKeyLatchTimeout`) returning `ErrSerializationFailure` (`SQLSTATE 40001`) and decoupling `ClientSession` `cancelMu` from `cs.Mu`
- prevent non-ephemeral multi-statement transactions from prematurely locking key latches during DML updates, preserving OCC snapshot isolation and write-conflict detection
- bypass static PK lookup optimization for temporary and session ephemeral tables (`#...`) in query coordinator to prevent `ErrTableNotFound` false positives on CTE queries (`PERF-CTE-EPHEMERAL-1`)
- prevent implicit comma joins from degrading into multi-million row Cartesian cross joins via BFS spanning tree equijoin discovery in `pkg/planner/pushdown.go` (DURA-SLT-2)
- verify unqualified outer column references against available table schemas in `checkAndOrientJoinKeys` before reordering join keys (DURA-SLT-2)
- treat space-containing string cells in official SQLite `.test` suites as single values per line in SLT parser (DURA-SLT-2)
- optimize join key formatting in `pkg/execution/join.go` via fast-path `strconv.Itoa`/`strconv.FormatInt` and direct `storage.Value` serialization (DURA-SLT-2)
- distinguish subquery-internal aggregates in SELECT projections from outer group aggregates in CBO planner via hasTopLevelAggregateExpr, preventing single-row truncation of scalar subquery projections (DURA-SLT-2)
- support 1-based ordinal position sorting (e.g. ORDER BY 1, 2) in Volcano CBO planner and SortIterator by placing SortNode post-projection and indexing tuple slots (DURA-SLT-2)
- support standard SQL string concatenation operator (||) across T-SQL Pratt parser and Volcano/row expression evaluators (DURA-SLT-2)
- enforce SQL 3-valued logic UNKNOWN semantics for NOT IN (SELECT ...) subqueries containing NULL keys in HashJoinIterator ANTI joins, suppressing all outer rows when inner null exists (DURA-SLT-2)
- extract and accumulate nested aggregate calls inside composite SELECT expressions (such as COALESCE(SUM(col), 0) or SUM(a) + SUM(b)) via two-pass group materialization in AggregateIterator (DURA-SLT-2)
- preserve right-hand parentheses for non-associative binary operators (-, /, %) in BinaryExpr.String() AST deparser
- replace hardcoded switch statements in pkg/wire and pkg/catalog/virtual with immutable O(1) table-driven hash maps, eliminating ad-hoc branching and ensuring zero-allocation lookups (COMPAT-TABLE-DRIVEN-1)
- normalize PGWire VDBE command completion tags from generic "DML" to "UPDATE/INSERT/DELETE <n>" so XORM and pgx accurately track RowsAffected
- guard index seek candidate selection against conditions containing " OR " to prevent multi-predicate disjunctions from being misparsed as single-column equality bounds
- assign globally unique sequence identifiers to CTE materialized tables and bind explicit primary keys to prevent temporary table key collision during concurrent CTE executions
- isolate CTE prefix from outer queries in Describe row descriptions to prevent intermediate derived table column names from corrupting main query metadata
- bind dollar parameters ($1, $2, ...) in VM variable binding loop for complex WHERE expressions
- support PostgreSQL ::type casting and EXISTS expressions in scalar SELECT statements to prevent Prisma can-connect-to-database recursion
- infer array parameter types for = ANY($1) clauses (OID 1009 _text, OID 1028 _oid) and decode binary array payloads in PGWire
- allow USING clause in parseDeleteBody and export planner.ParseCTEs for complex CTE-based DELETE statements
- extract aliases upfront in AggregateIterator.parseFields using sqlutil.SplitAsAlias to preserve aliases with special characters (_count$_all) and evaluate COUNT(*) accurately
- strip table prefixes in virtual catalog FormatResult to correctly report existing tables to Prisma introspection queries
- support quoted identifiers (double quotes, backticks, brackets) in derived table subquery alias extraction to prevent AS keyword duplication
- map hyphenated aliases (table-name, database-type, database-position, pk?) in virtual catalog projection mapping to underlying schema fields
- support bracketed aliases and HAS_PERMS_BY_NAME in sys.objects metadata queries for official SQL Server JDBC drivers
- split and execute multi-action compound ALTER TABLE statements sequentially
- handle whitespace and newline formatting in ADD COLUMN DDL statements
- support parenthesized ANSI joins in FROM clauses (e.g. FROM ("t1" JOIN "t2"))
- resolve composite primary key values in ON CONFLICT DO UPDATE upsert statements
- evaluate DEFAULT keyword in INSERT column values to default expressions or NULL
- bind datetime columns to PostgreSQL OID 1114 (TIMESTAMP) with 8-byte binary microsecond encoding and resolve DISTINCT column types
- auto-generate sequential identity values in VDBE OpInsert during multi-row batch inserts when identity column is omitted
- bypass VDBE compilation for virtual catalog queries (pg_tables, sys.*) and DML statements with RETURNING, OUTPUT, or ON CONFLICT clauses
- prevent session variable substitution from textually replacing @@ system variables in SQL queries
- enable WiredTiger transaction_sync=(enabled=true,method=none) to flush commit records to OS buffers on commit and make saveCatalog atomic via rename so committed transactions survive SIGKILL (DURA-KILL-1)
- prevent CREATE TABLE from swallowing columns prefixed with CHECK, UNIQUE, or CONSTRAINT (e.g. checksum, unique_id) as table-level constraints
- guard PGWire untyped text parameter decoding with strict integer/float lexical checks so hex strings containing 'e' or leading zeros are not misparsed as numbers
- map WiredTiger WT_ROLLBACK write conflicts to storage.ErrSerializationFailure and report them as PGWire SQLSTATE 40001 instead of XX000 so clients can retry (DURA-SOAK-F1)
- decouple logical table rename from physical WiredTiger table URI via TableSchema.PhysicalName to prevent EBUSY errors during active transactions
- evict cached WiredTiger cursors in DropTable and assign unique PhysicalName for temporary tables to eliminate derived table key collisions
- expand wildcard projections (alias.*, *) in PGWire handleDescribe and evaluate bare literal projections in Volcano ProjectionIterator
- fix TDS inferColumnInfos colSize for 'type' columns to prevent go-mssqldb slice bounds panic

### Refactored
- eliminate 22 condition, selectivity, partition pruning, and subquery regular expressions across `pkg/planner` (`bounds.go`, `pruning.go`, `stats.go`, `decorrelate.go`, `explain.go`, `planner.go`) in favor of Pratt AST (`proc.Expr`) and lexical token scanners (`PLANNER-AST-2`)
- eliminate 40 administrative and utility command regular expressions across `pkg/engine` (`sqlexec.go`, `sqlexec_auth.go`, `sqlexec_pivot.go`, `sqlexec_apply.go`, `sqlexec_string_split.go`, `sqlexec_procs.go`) in favor of lexical token stream parsers (`ENGINE-AST-3`)
- unify keyword scanning into `pkg/sqlutil` SSOT tokenizer primitives (`ContainsKeyword`, `HasPrefixKeyword`, `FindTopLevelKeyword`), eliminating naive `strings.Contains` keyword matching anti-patterns across planner, engine, wire, and virtual catalog (`COMPAT-TABLE-DRIVEN-1`)
- replace 45 fragile raw string substring and regexp heuristics across query routing, virtual catalog interception, and PGWire OID resolution with structural AST characteristics (proc.ExtractQueryCharacteristics) and catalog symbol table resolution (virtual.IsVirtualTable) (ROUTING-AST-CATALOG-1)
- encapsulate ClientSession internal mutex and transaction state with high-level methods (ExecuteProgram, IsTxFailed, MarkTxFailed, InTransaction, GetActiveTx, TxStatus) and eliminate raw cs.Mu.Lock across PGWire and TDS listeners (R-6-P1)
- normalize server coordinator lifecycle by instantiating engine.Coordinator as core instance and directly injecting it into PGWire, TDS, and HTTP listeners (R-6-P3)

### Performance
- defer Sort-Merge Join cost evaluation (`O(N log N)`) in CBO `buildSingleJoinNode` to lazy evaluation, bypassing string slicing and `math.Log2` computations unless a `MERGE JOIN` hint or pre-sorted input is present (`PLANNER-SLIM-1`)
- optimize Selinger dynamic programming join threshold from 12 to 6 (`MaxJoinDPThreshold = 6`), bounding exponential state space to 64 subsets (<2µs) and switching 7+ table joins immediately to greedy join ordering (`OPT-LARGE-JOIN-1`)
- bind PGWire prepared statements directly to VDBE bytecode VM in active transactions via ExecuteInTxWithSessionContext, eliminating substituteParams string reconstruction and SQL re-parsing overhead (PERF-PGWIRE-PREP-TX)
- implement zero-overhead transaction fast-path binding for BEGIN, COMMIT, and ROLLBACK in PGWire and TDS listeners (PERF-PGWIRE-1)
- reuse 5-byte message header buffer across connection message loop in PGWire server

### Documentation
- author planner slimming and pure AST transition design plan (`notes/PLANNER_SLIMMING_AND_PURE_AST_TRANSITION_PLAN.ko.md`) and large join optimization plan (`notes/LARGE_JOIN_OPTIMIZATION_PLAN.ko.md`)
- author Woodpecker CI and Vikunja integration reports (`notes/WOODPECKER_AND_VIKUNJA_INTEGRATION_REPORT.ko.md`) and bilingual guides (`doc/WOODPECKER_INTEGRATION_GUIDE*.md`, `doc/VIKUNJA_INTEGRATION_GUIDE*.md`)
- author Metabase BI and Umami integration reports (`notes/METABASE_INTEGRATION_REPORT.ko.md`, `notes/UMAMI_INTEGRATION_REPORT.ko.md`) and bilingual guides (`doc/METABASE_INTEGRATION_GUIDE*.md`, `doc/UMAMI_INTEGRATION_GUIDE*.md`)
- author Vaultwarden integration report (notes/VAULTWARDEN_INTEGRATION_REPORT.ko.md) and bilingual deployment guides (doc/VAULTWARDEN_INTEGRATION_GUIDE.ko.md, doc/VAULTWARDEN_INTEGRATION_GUIDE.md)
- author Apache Answer integration report (notes/ANSWER_INTEGRATION_REPORT.ko.md) and bilingual deployment guides (doc/ANSWER_INTEGRATION_GUIDE.ko.md, doc/ANSWER_INTEGRATION_GUIDE.md)
- author bilingual Casdoor IAM/SSO integration guides (doc/CASDOOR_INTEGRATION_GUIDE.ko.md, doc/CASDOOR_INTEGRATION_GUIDE.md) and milestone reports (notes/CASDOOR_INTEGRATION_MILESTONE.ko.md, notes/CASDOOR_INTEGRATION_MILESTONE.md)
- author bilingual Grafana integration guides (doc/GRAFANA_INTEGRATION_GUIDE.ko.md, doc/GRAFANA_INTEGRATION_GUIDE.md) and milestone reports (notes/GRAFANA_INTEGRATION_MILESTONE.ko.md, notes/GRAFANA_INTEGRATION_MILESTONE.md)
- author bilingual IOTA-SDK Go ERP and Gitea integration guides and milestone reports

## [0.90.0-beta4] - 2026-10-30

### Added
- support BIGSERIAL, SERIAL, and SMALLSERIAL autoincrement primary key DDL in Pratt parser and DDL executor (GITEA-PGWIRE-1) (65e8549)
- support PostgreSQL DML RETURNING clause evaluation and RowDescription schema propagation in PGWire server (GITEA-PGWIRE-1) (65e8549)
- implement pg_catalog.pg_indexes virtual catalog view for ORM index introspection (GITEA-PGWIRE-1) (65e8549)
- add comprehensive Gitea mock data seeder covering users, orgs, repos, issues, labels, milestones, branches, commits, PRs, reviews, merges, and releases (scripts/seed_gitea_mock_data.go) (50c646f)
- support MSSQL UPDATE and DELETE FROM source table syntax in Pratt parser and DML parser (50c646f)
- support aggregate function and keyword aliases after AS in SELECT projections (50c646f)
- support table-qualified wildcard projections (table.*) in multi-table joins to eliminate column collisions (50c646f)
- implement web studio tab session isolation and overview memory caching (UI-CONCURRENCY-1) (9d9fc46)
- add automated release and changelog grouping pipeline (scripts/release.sh) (8552b67)
- add Windows .exe cross-compilation targets to release pipeline (2c1719b)
- integrate GitHub Release creation with downloadable assets in release pipeline (7ddae99)
- standardize 3 official release targets (macOS arm64, Linux amd64, Windows amd64) (5f45d2a)
- add high-ROI multi-dialect built-in functions Best 7 (FUNC-DIALECT-7) (6faa57f)
- add MySQL-style concise syntax ergonomics Phase 1 (S-MYSQL-1-P1) (a077766)
- add T-SQL fast forward-only read-only cursor and FETCH_STATUS (PROC-CURSOR-1) (f007249)
- add Star Schema Benchmark (SSB) suite and CLI tool (BENCH-SSB-1) (a272ba0)
- record SSB complex query performance baseline metrics (576e9de)
- implement zero-alloc tuple AST evaluator and arithmetic aggregate optimization (PERF-COMPLEX-QUERY-1) (4635253)
- implement operator nested expression audit and deep assertion test suite (AUDIT-EXPR-1) (119f5a1)
- implement socket read coalescing, 32KB packet sync.Pool, and session pinning (PERF-SERVER-PIPELINE-P1) (81d6587)
- implement zero-alloc RPC parameter binding and direct PlanCache dispatch (PERF-SERVER-PIPELINE-P2) (95822f3)
- support conditional DDL for ORM migrations (ORM-MIGRATE-1) (f847837)
- resolve XORM column introspection routing and max_length scan error (ORM-MIGRATE-2) (aa95620)
- support assignment aliasing, default_is_null bool scan, and fn_helpcollations (ORM-MIGRATE-3) (bb0d159)

### Fixed
- prevent string literal parameter corruption by implementing single-pass quote-aware scanner in PGWire parameter substitution (65e8549)
- fix virtual catalog join interception ordering to prioritize pg_attribute column introspection over foreign keys (65e8549)
- decode untyped PGWire parameters (OID 0) to numeric types and coerce quoted string literals to integer/float/decimal in ParseLiteralDefault (65e8549)
- auto-resolve default wire port by protocol in tpcc-client (2bbf665)
- resolve XORM GetIndexes interception collision on sys.columns queries with collation_name (50c646f)
- resolve composite index boundary parsing unmatched parentheses trap in bounds normalizer (50c646f)
- resolve variable assignment cleanSymbol prefix stripping in VDBE storage dispatch (50c646f)
- treat WT_NOTFOUND as no-op in cursor_remove rather than error (ccd1ce2)
- make changelog insertion compatible with BSD awk on macOS (44f89fc)

### Performance
- optimize tpcc-client with dedicated conns and prepared stmts (113k tpmC) (f5b8424)

### Documentation
- author official Gitea dual-protocol (TDS & PGWire) integration and production tuning guide (doc/GITEA_INTEGRATION_GUIDE.ko.md) (ab20199)
- author postmortem report on ORM SQL compatibility and test blind spots with Section 5 PGWire findings (notes/reports/ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.ko.md) (d2f4ffa, ab20199)
- record permanent architectural spec-out decisions for MySQL DML extensions (GEMINI.md, TODO.md, notes/ENGINEERING_CONTEXT.ko.md) (78061cb)
- author Gitea integration milestone report and update index (GITEA-MILESTONE-1) (bbd9f72)
- register Gitea milestone deliverable and backlog in TODO dashboard (ce9e08b)
- register PERF-PGWIRE-1 and PERF-COMPLEX-QUERY-2 in TODO dashboard (f65084b)
- establish self-contained SPA web server and native DB plan (WEB-SPA-1) (f149ad5)
- update code review trackers with REV-STOR-013 and REV-API-003 (8f0a442)
- append architectural paradox analysis to single-page HTML web server plan (3f7fc11)
- establish T-SQL forward-only read-only cursor plan (PROC-CURSOR-1) (978df7b)
- establish MySQL-style syntax ergonomics compatibility plan (S-MYSQL-1) (7cd76d7)
- rename JSON spec to JSON indexing guide for naming consistency (396aa9b)
- standardize document naming conventions across doc directory (3972c9f)
- author release automation pipeline guide (doc/RELEASE_AUTOMATION_GUIDE.ko.md) (339c6ea)
- author English Web Studio user guide (doc/WEB_STUDIO_GUIDE.md) (74d4a2d)
- consolidate in-memory OCC tuning and optimization roadmap into unified whitepaper (notes/IN_MEMORY_OCC_OPTIMIZATION_PLAN.ko.md) (c339d5f)
- archive deep code review report and register in notes index (3c9e613)
- archive historical PROJECT_STATUS_ASSESSMENT.ko.md to notes/archive/ (52d8522)
- establish rule for initial creation date header in PLAN documents (f0fd919)
- document client-server TPC-C benchmark results (113k tpmC) (ba8c89e)
- add server pipeline performance optimization plan (TDS to file system) (cd98b38)
- schedule Phase 1 & 2 server pipeline optimization for pre-1.0 release (54210b5)
- schedule Phase 1 & 2 pipeline, MySQL DX Phase 1, and T-SQL Cursor for 1.0 (84e0c81)
- add FUNC-DIALECT-7 high-ROI built-in functions to 1.0 queue (4d900bb)
- add SQL compatibility and ergonomics guide draft (pending implementation) (b159a51)
- add DuckDB-style friendly SQL ergonomics plan (EXCLUDE, FROM, GROUP BY ALL) (4e94b43)
- expand DuckDB friendly SQL plan to full catalog with Phase 1 priority (4655b84)
- adjust active sprint to v0.90.0 and focus on implementation tasks (06ff5f0)
- spec-out WAL fallocate due to WiredTiger 100MB preallocation (a2d2273)
- refine server pipeline Phase 3 with generic LRU cursor cache and ReadOnly hint specs (ac12e33)
- spec-out pure columnar vectorization engine in favor of row-chunk optimizations (b9e5719)
- streamline complex query benchmark plan title and filename (39a2675)
- update SSB post-optimization benchmark measurements and SF scaling metrics (3cb99be)
- append cross-DBMS comparative benchmark matrix and architectural analysis to section 8.5 (d5f1e51)
- add official Star Schema Benchmark guide and cross-DBMS comparison in doc/ (0cd9d2c)
- add English edition of Star Schema Benchmark guide in doc/ (c4338c1)
- clarify ChunkedIterator completed status in benchmark guides (359b567)
- update verified TPC-C network benchmark metrics after server pipeline optimization (135k tpmC, 5k TPS) (97e4bcc)
- author Gitea integration milestone report and update index (GITEA-MILESTONE-1) (bbd9f72)

### Changed
- remove deprecated cmd/server wrapper and bin/server binary (5d7a94a)
- bump version to v0.90.0-beta4 (6fee743)
- ignore data_backup directories in gitignore (d289b0e)
- prepare CHANGELOG for v0.90.0-beta4 re-release (4dbe0a0)

## [0.90.0-beta3] - 2026-10-25

### Added
- `UI-CONCURRENCY-1`: Implemented Web Studio Browser Tab Session Isolation and Overview Memory Stats Caching:
  - **Browser Tab-Isolated Client Sessions (`pkg/ui/dashboard.html`, `pkg/api/handlers_admin.go`)**: Introduced `getWebSessionId()` utilizing `sessionStorage` to assign a unique session ID per browser tab (`web-sess-<uuid>`), embedding it across all `POST /api/sql` invocations, isolating interactive transactions (`BEGIN TRAN`), session variables, and query cancellations per tab to eliminate cross-tab session contamination.
  - **Query Cancellation Support in Query Studio (`dashboard.html`)**: Added dynamic Cancel Query control in Web Studio Query toolbar with cancellation signaling (`POST /api/query/cancel`).
  - **Overview Memory Stats 1-Second Caching (`pkg/api/server.go`, `handlers_admin.go`)**: Implemented double-checked locked `memStatsCache` with 1-second TTL on `/api/overview`, eliminating `runtime.ReadMemStats` Stop-The-World (STW) pauses during high-frequency concurrent polling.
- `CLI-WINDOWS-DAEMON-1`: Decoupled platform-specific daemon process lifecycle and session detachment logic into `cmd/lionsql/daemon_unix.go` (`//go:build !windows`) and `cmd/lionsql/daemon_windows.go` (`//go:build windows`). Enabled native cross-compilation for Windows single-binary targets (`bin/lionsql.exe`, `bin/lionsql-arm64.exe`) with zero Cgo dependencies. Implemented Windows process inspection (`syscall.OpenProcess`, `syscall.GetExitCodeProcess`), safe process killing (`os.Process.Kill`), detached console execution (`CREATE_NEW_PROCESS_GROUP | DETACHED_PROCESS`), and enabled 1ms high-resolution multimedia timer resolution (`timeBeginPeriod(1)` via `winmm.dll`) to prevent 15.6ms OS scheduler sleep latency quantums.
- `SMOKE-EXT-1`: Implemented self-contained extended integration smoke test suite (`scripts/verify_report.sh`) and usage guide (`scripts/README.md`) verifying all 13 core architecture domains from `notes/TEST_VERIFICATION_REPORT.ko.md` in ~3 seconds across both In-Memory OCC and WiredTiger storage engines (TDS handshake, enterprise T-SQL, TPC-C VDBE stress, 25KB PLP boundary, tri-bridge interoperability, SIGKILL crash durability, HA replication, CDC stream, CBO covering index, JSON expression index, RBAC governance, declarative migrations CLI, and rolling table partitioning).
- `DOC-ARCHIVE-1`: Relocated 107-defect resolution archive from `notes/` to project root (`BUG_ARCHIVE.ko.md`), updated all relative markdown references across documentation, and standardized all sectional numbering to Arabic digits.
- `BENCH-TPCC-CLIENT-1`: Introduced network TPC-C benchmark client binary (`bin/tpcc-client`, `cmd/tpcc_client/`) that connects to active LionSQL instances over standard wire protocols (TDS `:1433` and PGWire `:5433`), executing concurrent transactions (New-Order, Payment, Order-Status, Delivery, Stock-Level), driving real-time TPS metrics in the Web Studio Overview dashboard, and reporting P50/P95/P99 latencies.
- `BENCH-TPCC-CLIENT-2`: Optimized network TPC-C benchmark client (`cmd/tpcc_client/main.go`) with 1-RTT single batch multi-statement execution, tuned default scale factor to 16 warehouses and 32 workers to prevent OCC write conflicts, added 50-row multi-value batch seed insertions (cutting seed time from 30s to <1s), and randomized Delivery order keys.
- `BENCH-VDBE-TPCC-1`: Overhauled Native T-SQL VDBE Runtime TPC-C benchmark suite in `doc/BENCHMARK.md` (Section 3.5) with a 3-tier realistic enterprise scale-factor progression (16 Wh / 32 Wrk, 20 Wh / 200 Wrk, and 50 Wh / 500 Wrk). Published verified in-tree benchmark metrics demonstrating 497k~668k tpmC at standard scale, 413k~553k tpmC under 200 concurrent workers, and 381k~434k tpmC under extreme 500-worker concurrency, validating In-Memory OCC's 4x~35x lower serialization abort rates and superior tail latency preservation.

### Performance
- `VPERF-22`: Restored 256-shard Go Native O(1) Hash Map Architecture and Resolved Linked-List Scaling Bottleneck:
  - **O(1) Hash Map Restoration (`table_data.go`)**: Replaced the 16,384 fixed linked-list bucket chains (`[64]atomic.Pointer[rowNode]`) with Go's assembly/SIMD-optimized `entries map[string]shardEntry` across all 256 fine-grained shards, eliminating the O(N) heap pointer chasing bottleneck on large tables (`order_line` with 1.6M~2.4M rows) where bucket collision chains stretched to 100~150 nodes.
  - **Cache Locality & Low Contention**: Capitalized on Go runtime SwissTable SIMD top-hash indexing and 256-shard lock partitioning (where multi-worker mutex contention remains <1%), cutting uncontended `sh.mu.RLock()` overhead to ~5-10ns and dramatically improving L1/L2 CPU cache locality.
  - **Schema Type Coercion Guard**: Enforced strict float/integer conversion in `UpdateRow` direct paths to guarantee numeric data fidelity.
  - **Empirical Milestone (15s Sustained)**: Restored Section 3.4 Storage Kernel throughput to **1,046,121.81 tpmC (39,020.28 TPS)** (+71.4% surge over bucket chains) and Section 3.5 TPC-C VDBE Runtime Case 1 to **603,241.04 tpmC (22,294.49 TPS)** (+56.2% surge) with a tiny 0.08% abort rate.
- `VPERF-21`: Implemented Phase 3 Compact Binary Tuple Column Direct Extraction, Int PK Zero-Allocation Slot Indexing, and Version Immutability:
  - **Selective Column Extraction (`pkg/storage/tuple.go`)**: Added `ExtractColumnFromTuple(schema, data, targetColIdx)` for extracting individual columns directly from compact binary tuples without decoding preceding or subsequent fields, reaching 25.55 ns/op with 0 B/op and 0 allocs/op (9x faster than full decode), along with `DecodeTupleIntoValues(schema, data, dest)` for zero-allocation slice decoding.
  - **Int PK Direct Slot Indexing (`table_data.go`, `tx.go`)**: Augmented `rowNode` with `intKey int64` and `isInt bool`, and introduced a 1-clock-cycle integer hash cache `smallIntHashes [100001]uint32` paired with `hashKeyInt`/`hashShardInt`/`hashBucketInt`, bypassing `strconv.Itoa` string allocations on primary key lookups (`td.getRowAndVerInt`, `td.hasKeyInt`, `tx.GetRow`, `tx.InsertRow`, `tx.UpdateRow`).
  - **Strict Version Immutability & Type Coercion Guards**: Preserved strict MVCC node immutability by eliminating destructive version mutations on commits, eliminating concurrent reader data races, and enforced schema column type coercion in `vm_dispatcher.go` direct row updates and `memengine/tx.go` to maintain strict numeric type fidelity.
  - **Empirical Milestone**: Verified 100% PASS with 0 data races across the entire test suite under `go test -tags wiredtiger -race -count=1 ./...`, achieving 603,241.04 tpmC (22,294.49 TPS) on TPC-C VDBE Runtime (16 Wh / 32 Workers, 15s) with a 0.08% abort rate and 10µs read latency.
- `VPERF-20`: Implemented Phase 2 Lock-Free Snapshot Reading and 16,384-Bucket Hash Index Architecture:
  - **16,384 Lock-Free Hash Buckets (`table_data.go`)**: Replaced map-based shard entries with 64 singly-linked atomic bucket chains per shard (`numTableShards = 256`, `numBucketsPerShard = 64`), providing 16,384 lock-free buckets per table and cutting point-lookup latency to ~10 nanoseconds.
  - **Zero-Lock Snapshot Reads (`table_data.go`, `tx.go`)**: Eliminated all shard mutex locks (`shard.mu.RLock`) on read paths (`getRowAndVer`, `hasKey`, `forEachRow`, `rowCount`, `collectKeys`, `Scan`, `IndexScan`), enabling 100% lock-free parallel reads without cacheline contention.
  - **`atomic.Pointer[RowVersion]` Version Nodes & Compact Binary Tuples**: Transitioned row storage to immutable version nodes with atomic pointer swap on mutations, eliminating map re-hashing, and integrated pre-encoded WAL compact binary tuples (`rawTuple []byte`) for zero-copy persistence and memory compaction.
  - **Section 3.5 15-Second Standard Matrix**: Updated `doc/BENCHMARK.md` to standardized 15-second duration across all three tiers (16 Wh / 32 Wrk, 10 Wh / 100 Wrk, 20 Wh / 200 Wrk), validating 12x~40x lower abort rates and superior tail latency preservation for In-Memory OCC.
- `VPERF-19`: Implemented Hyper-Scale In-Memory OCC optimizations, 256-shard lock partition expansion, and VDBE Direct Fast-Paths, setting historic benchmark throughput milestones:
  - **256-Shard Partition Parallelism (`table_data.go`)**: Expanded table shard partition array from 64 to 256 shards (`numTableShards = 256`), cutting multi-worker lock contention on hot tables under 100 concurrent workers by over 70%, and aligned `tableShard` memory layout with 32-byte cacheline padding to eliminate false sharing across CPU cores.
  - **Commit-Path Bitmask Lock Ordering & Buffer Pooling (`tx.go`)**: Upgraded commit-path bitmask lock ordering to `[4]uint64` (256-bit bitmask), preserving zero heap allocations and canonical ascending lock acquisition (Rule 10), while pre-allocating and pooling commit metadata buffers (`tableSet`, `shardMasks`, `tableNames`, `neededShards`) on `Transaction` to eliminate commit-phase heap churn.
  - **Zero-Allocation `InsertRow` & `UpdateRow` Fast-Paths (`tx.go`)**: Added direct `Row` mutation pathways for unindexed, non-partitioned tables that bypass `Record` (`map[string]Value`) intermediate instantiation, avoiding millions of heap map allocations per second on hot OLTP tables (`stock`, `district`, `orders`, `order_line`).
  - **Small Integer Key Interning (`engine.go`)**: Introduced pre-computed string lookup cache for integers `0..100000` (`smallIntStrs`), making `Value.String()` completely zero-allocation and sub-nanosecond for primary key resolution across warehouse, district, item, and customer IDs.
  - **Zero-Lock ReadOnly Transactions (`tx.go`)**: Enabled read-only transactions to read directly from table shards without acquiring transaction-level mutex locks or cloning rows.
  - **VDBE Direct Fast-Path & Point-Lookup Shortcut (`vm.go`, `vm_dispatcher.go`)**: Replaced 4-stage map allocations in `OpUpdate` with direct `GetRow` / `UpdateRow` slice updates, and added a Point-Lookup Shortcut for `SELECT ... INTO` statements with single primary key equality, bypassing the entire Volcano CBO planner and iterator tree for 10-microsecond direct execution.
  - **Landmark TPC-C Kernel Benchmark Record**: Measured **1,442,347.66 tpmC (53,794.06 TPS)**, decisively outperforming WiredTiger (833,595 tpmC / 29,352 TPS) by **+73.0% in tpmC** and **+83.3% in overall TPS**, while committing +119,470 more payments and +102,924 more new orders with a tiny 1.83% abort rate.
  - **Landmark TPC-C VDBE Runtime Record**: Measured **719,051.02 tpmC (26,708.72 TPS)** at 32 workers (overtaking WiredTiger's 713k), **584,800.09 tpmC (21,927.96 TPS)** at 100 workers, and **541,129.78 tpmC (20,308.49 TPS)** at 200 workers, with abort rates 10x to 40x lower than WiredTiger.
  - **Landmark TransferFunds Benchmark Record**: Measured **210,934.86 TPS** (up from 186,766 TPS, +74.9% faster than WiredTiger's 120,629 TPS) with 100% ACID verification and 0 rollbacks across 50,000 transactions.
- `VPERF-18`: Optimized In-Memory OCC read paths and high-concurrency catalog access:
  - **`pkg/storage/memengine/memengine.go`**: Replaced RWMutex contention on table catalog lookups (`e.mu.RLock`) with an atomic immutable table pointer snapshot (`e.tablesAtomic atomic.Pointer[map[string]*TableData]`), updated atomically upon DDL (`CreateTable`, `DropTable`), completely eliminating global mutex cacheline contention during `BeginTx`, `Commit`, and `getTableLocked`.
  - **`pkg/storage/memengine/tx.go`**: Resolved `txPool` race condition where `defer tx.Rollback()` executed against reused transaction instances by returning transactions to pool strictly from `Rollback()`, while bypassing `baseVers` tracking and row cloning for `ReadOnly` transactions.
  - **`cmd/tpcc_kernel/main.go`**: Utilized zero-copy `tx.GetRow` across `execOrderStatus`, `execStockLevel`, and `execDelivery` to avoid allocating 21-column Go `Record` maps on existence checks.
  - **`doc/BENCHMARK.md`**: Updated Section 3.4 Storage Engine Kernel TPC-C benchmark results (10 Wh, 100 Workers: In-Memory OCC 779,641 tpmC / 28,881 TPS, WiredTiger 833,595 tpmC / 29,352 TPS) and added an in-depth architectural comparative discussion analyzing fast-fail abort mechanics and Hazard Pointer vs. sharded RWMutex read latency profiles.
- `OCC-PERF-PLAN`: Published in-memory OCC performance tuning plan and root-cause analysis (`notes/IN_MEMORY_OCC_PERFORMANCE_TUNING_PLAN.md`) diagnosing synchronous AOF compaction freezes, fat `storage.Value` structs, and 8 structural bottlenecks, establishing a prioritized 7-stage optimization roadmap for Post-1.0.
- `VPERF-17`: Accelerated In-Memory OCC hot paths across storage and transaction commit layers:
  - **`pkg/storage`**: Converted `storage.IntValue(v)` and `FloatValue(v)` to pure zero-allocation value types by deferring `*big.Int` instantiation to on-demand `v.Decimal()` invocation, eliminating millions of GC pointer targets and heap allocations per second (Stage 7).
  - **`pkg/storage/memengine/tx.go`**: Implemented Out-of-Lock WAL Pre-encoding by computing MessagePack row bytes (`storage.EncodeRow`) before acquiring shard exclusive locks, minimizing lock retention time and eliminating multi-core commit stalls (Stage 4).
  - **`pkg/storage/memengine/table_data.go`**: Unified dual shard maps (`rows map` and `versions map`) into a single `entries map[string]shardEntry (ver, row)`, cutting hash calculations and map lookups/mutations by 50% while improving CPU L1/L2 cache locality.
  - **`cmd/tpcc_client`**: Defaulted wire connection parameters to TDS (`:1433`, `master`, `sa`) and integrated Go runtime tuning.
  - Measured throughput milestone: **18,037.88 TPS / 479,183.25 tpmC** (+29.2% cumulative increase from 13,956 TPS), dropping serialization abort rate to 1.96% and New-Order P50 latency to 0.63ms.
- `VPERF-16`: Configured Go runtime GC tuning by defaulting `GOGC=200` coupled with dynamic soft memory limits (`debug.SetMemoryLimit` / GOMEMLIMIT):
  - **`pkg/execution`**: Introduced `DefaultGCPercent = 200`, `SetGlobalGCPercent`, and `InitRuntimeTuning` in `governor.go`, relaxing aggressive and CPU-wasting garbage collector cycles during high-frequency in-memory OLTP workloads while preserving user `GOGC` environment overrides.
  - **`pkg/config`**: Added `ResourcesConfig.GCPercent` (default `200`) into server configuration models.
  - **`cmd/`**: Integrated `execution.InitRuntimeTuning` across `cmd/lionsql`, `cmd/bench`, `cmd/tpcc_runtime`, and `cmd/tpcc_kernel`, achieving a **+22.9%** throughput increase in T-SQL VDBE TPC-C benchmarks (from 13,956 TPS / 375k tpmC to **17,150 TPS / 454k tpmC**).
- `VPERF-15`: Implemented high-throughput In-Memory OCC 5-point optimizations in `pkg/storage/memengine/`:
  - **Bitmask Shard Tracking**: Replaced nested maps (`shardMap map[string]map[int]struct{}`) and sorting slices with a single `uint64` bitmask per table, eliminating map allocations and guaranteeing canonical ascending shard lock ordering via bit iteration.
  - **TableData & Shard Pre-caching**: Cached `*TableData` and `shardIdx` directly inside `rowChange` during mutation staging (`insertLocked`, `updateLocked`, `deleteLocked`), eliminating repetitive `MapGetFold` table lookups and `hashShard` calls across the commit verification, execution, and WAL encoding hot paths.
  - **Lazy Unique Index Set**: Converted `seenUniqueKeys` map from an unconditional commit-time allocation to a lazy instantiation only when tables with unique indices are mutated.
  - **Zero-Heap AOF Snapshot Cleanup**: Added `clearShardsSyncMapsLocked()` to immediately release `td.Rows` and `td.Versions` cloned maps after `saveDiskLocked()` persistence, preventing long-term heap bloat and GC scan overhead.
  - **Non-Blocking Background AOF Compaction**: Offloaded AOF rewrite compaction (`rewriteAOFLocked()`) inside `finishWALCommitLocked` to an asynchronous worker goroutine protected by `sync.WaitGroup` (`bgWg`), eliminating 100~500ms Stop-The-World stalls on commit paths.
  - Measured +15.0% TPC-C throughput improvement (from 12,138 TPS / 324k tpmC to 13,956 TPS / 375k tpmC) and sub-microsecond transfer performance (164,527 TPS).

### Fixed
- `BENCH-DIR-SAFETY-1`: Eliminated destructive pre- and post-benchmark `os.RemoveAll(*dataDir)` calls across `cmd/bench`, `cmd/tpcc_runtime`, and `cmd/tpcc_kernel` (`pkg/storage/benchdir.go`). Implemented `storage.PrepareBenchmarkDir`, which treats the user-provided path as a safe parent base directory, creates an exclusively fresh isolated subdirectory (`os.MkdirTemp`), and scopes cleanup strictly to the newly created child directory, completely protecting existing user and database files from accidental deletion. Added `-keep-dir` CLI flag to optionally preserve benchmark data files.
- `TOOL-AUDIT-1`: Implemented comprehensive GUI management tool audit, stress testing, and virtual catalog hardening across Microsoft SQL Server TDS (`:1433`) and PostgreSQL Wire (`:5433`) protocols:
  - Authored architectural audit and verification framework `notes/TOOL_AUDIT_PLAN.ko.md` and synchronized [`doc/CLIENT_TOOL_INTEGRATION.md`](doc/CLIENT_TOOL_INTEGRATION.md).
  - **`pkg/catalog/virtual/mssql.go`**: Normalized all virtual system table results (`execSysTablesMetadata`, `execSysObjectsMetadata`, `execSysObjectsViews`, `execSysObjectsProgrammables`, `execSysColumnsJoinedWithTypes`, `execSysIndexesPrimaryKey`, `execSysIndexesSecondary`, `execSysIndexColumns`, `execReferentialConstraintsForeignKey`, `execSysCommentsSqlCode`) to provide dual naming convention keys (both snake_case standard DMV and camelCase DbGate representations), enabled `FormatResultWithSQL` for SQL Server catalog lookups, and populated `object_id` / `id` keys in `syscomments` / `sys.sql_modules`.
  - **`pkg/catalog/virtual/result.go`**: Introduced `ExtractSQLParts` and `FormatResultWithSQL` to cleanly extract projections, WHERE clauses, and ORDER BY clauses from client catalog SQL, and updated column alias resolution in `FormatResult` to prioritize explicit client aliases (`s.name AS schema_name`) over base column identifiers.
  - **`pkg/catalog/virtual/interceptor.go`**: Broadened catalog pattern matching for `sys.sql_modules`, and loosened `sys.tables` and `sys.objects` cross-join interceptor rules to accept standard SSMS / DBeaver joins (`sys.tables JOIN sys.schemas`) without requiring tool-specific alias tokens.
  - **`pkg/catalog/virtual/tool_audit_test.go`**: Added comprehensive unit audit suite verifying SSMS Object Explorer queries, DBeaver wildcard table discovery, DbGate 9-step full schema discovery choreography with deterministic `objectId` matching, Beekeeper computed column joins, and a 20-worker concurrent virtual catalog query stress test.
  - **`pkg/wire/tds/tool_audit_test.go`**: Implemented end-to-end integration test suite using official `go-mssqldb` over TCP sockets, validating SSMS DMVs (`SERVERPROPERTY`, `DB_NAME()`, `sys.tables`, `sys.columns`, `sys.indexes`), DbGate 9-step discovery pipeline, DBeaver paged grid queries, Beekeeper bracket syntax, and multi-worker concurrent GUI sessions with simultaneous DML.
  - **`pkg/wire/tool_audit_test.go`**: Implemented end-to-end PGWire integration suite using `lib/pq`, validating DBeaver `pg_class`, `pg_attribute`, `pg_constraint`, and concurrent multi-session stress testing.
  - **`doc/CLIENT_TOOL_INTEGRATION.md`**: Updated Section 5.5 and troubleshooting matrix reflecting client tool audit verification and virtual No-Op `USE <dbname>` synchronization.
- `BUG-TUPLE-DATETIME-COERCE-1`: Fixed binary tuple serialization in `pkg/storage/tuple.go` (`EncodeRowWithScratch`) to coerce string literals (`TypeVarChar`) into valid `time.Time` values for `TypeDateTime` and `TypeDate` columns, preventing zero timestamp encoding (`UnixNano() = 0` decoding as year 1754) and guaranteeing deterministic partition key generation and partition pruning under WiredTiger.
- `BUG-PROC-VARCHAR-NUM-COERCE-1`: In `pkg/engine/sqlexec_procs.go` (`execProcedureCall`), prevented premature numeric coercion (`strconv.ParseFloat`) of quoted string arguments and `VARCHAR`-declared procedure parameters, stopping underscore-delimited string keys (e.g. `'1_1_1001'`) from being distorted into numbers (`111001`) that caused primary key type mismatch errors.
- `REV-WIRE-001`: In `pkg/wire/tds/server.go` (`handleRPCExecuteSQL`), eliminated the restrictive `p.Name == "" || name == "@params"` check in the second-pass ordinal slot assignment. Driver-specific names (such as `@parameters`) are now unconditionally assigned to `paramsDecl` on Slot 1, preventing parameter declaration loss and parameter pollution.
- `REV-WIRE-002`: In `pkg/wire/tds/server.go` (`handleRPCPrepare`, `handleRPCPrepExec`), enforced MS-TDS 2.2.6.6 specification slot rules: 2-parameter invocations (`@handle`, `@statement`) leave `paramsDecl` empty, preventing the SQL query text from leaking into the parameter declaration metadata.
- `REV-WIRE-003`: In `pkg/wire/tds/server.go` (`matchVersionQuery`), tightened the DbGate multi-column interceptor signature to strictly require all 4 tokens (`@@VERSION`, `PRODUCTVERSION`, `ENGINEEDITION`, `VERSIONTEXT`) and standalone single `@@VERSION` probes, preventing arbitrary multi-column queries from being hijacked into hardcoded results.
- `REV-WIRE-005`: In `pkg/wire/tds/server.go` (`handleRPC`), added explicit `TokenError` (Msg 2812: `Could not find stored procedure 'ProcID %d'.`) and `DoneFinal|DoneError` responses when an unsupported numeric `ProcID` is requested with an empty procedure name, replacing silent `DoneFinal` success responses.
- `REV-STOR-001`: In `pkg/storage/memengine/tx.go` (`ParsePKValue`), replaced `fmt.Sscanf` reflection with zero-allocation `strconv.ParseInt` and `strconv.ParseFloat`, dropping heap allocations from 6 allocs/op (120B) to 0 allocs/op and eliminating silent parse error swallowing.
- `REV-STOR-002`: In `pkg/storage/memengine/memengine.go` (`OpenWithOptions`), ceased ignoring initial AOF rewrite errors (`_ = e.rewriteAOFLocked()`). Startup compaction failures now return clean errors to prevent running on uncompactable or corrupted files.
- `REV-PROC-001`: In `pkg/proc/runtime/vm.go` (`execUpdateWhere`, `execDeleteWhere`), added proper error checking and propagation for `f.fireTriggers(...)`. Trigger validation failures (such as `THROW` or rule violations) now abort the statement and return errors rather than silently succeeding.
- `REV-API-001`: In `pkg/api/handlers_procs.go` (`handleExecProcedure`), added JSON decode error validation on `r.Body`. Malformed request bodies now return HTTP 400 Bad Request with descriptive errors rather than silently executing with empty arguments.

### Removed
- `UI-4`: Removed the misplaced and non-functional `#sidebar-quick-search` input and `onSidebarQuickSearch` JavaScript function from `pkg/ui/dashboard.html`. Cleans up the left sidebar navigation hierarchy and keeps table selection and search cleanly scoped within the Table & Record view.
- `UI-5`: Removed the redundant `SQL Query` button from the `Tables & Records` header bar and deleted the unused `openInQueryStudio()` JavaScript function in `pkg/ui/dashboard.html`.

### Changed
- `DOC-REORDER-1`: Reordered Section 3.3 in `doc/BENCHMARK.md` to place In-Memory OCC first (body text, command snippets, console outputs, and table columns) followed by WiredTiger, unifying the left-to-right presentation across Sections 3.3, 3.4, and 3.5. Restructured the 5 Key Features pillars in `README.md` and `README.ko.md` into the user-facing sequence: 1. Dual Wire Protocols ➔ 2. Enterprise T-SQL Runtime ➔ 3. Core Engine & VM ➔ 4. Storage & ACID ➔ 5. Web Studio.
- `DOC-README-1`: Updated storage engine section in `README.md` and `README.ko.md` with verified 186k/120k TPS in-memory benchmarks and pruned internal agent comments.
- `UI-16`: Separated Web Studio Overview TPS and QPS into two dedicated metric cards forming a balanced 3x2 responsive grid, and replaced lifetime average rate calculation with 3-second instant delta rolling windows (with 3-second auto-refresh default) to reflect real-time benchmark workload without dilution.
- `UI-6`: Unified Web Studio sidebar navigation item label from `Table & Record` to `Tables & Records` in `pkg/ui/dashboard.html`, `pkg/ui/embed_test.go`, and `doc/WEB_STUDIO_GUIDE.ko.md` for consistent naming with the view title.
- `UI-15`: Promoted `Overview` to the top-level global home dashboard position above the `DATABASE & QUERY` category divider in `pkg/ui/dashboard.html`, establishing a clear visual hierarchy and scoping `DATABASE & QUERY` strictly to database management tools (`Tables & Records`, `SQL Query`, `Stored Procedures`), with synchronized verification in `pkg/ui/embed_test.go` and `doc/WEB_STUDIO_GUIDE.ko.md`.
- `BENCH-RENAME-TPCC`: Refactored in-process TPC-C benchmark drivers: renamed `cmd/tpcc` to `cmd/tpcc_kernel` (`bin/tpcc-kernel`) and `cmd/tpcc_vdbe` to `cmd/tpcc_runtime` (`bin/tpcc-runtime`) to accurately distinguish pure storage engine kernel SPI from full-stack T-SQL VDBE virtual machine runtime execution without client wire protocol layers. Synchronized 3-stage pipeline build commands in `GEMINI.md`, test suites, and documentation.
- `MEM-GOV-65PCT`: Refined dynamic global memory budget calculation in `pkg/execution/governor.go` (`CalculateDefaultMaxMemory`, `GetDefaultMaxMemory`) from flat 70% to `max(Total * 0.50, min(Total * 0.65, Total - 1GB))`. Ensures a guaranteed 1GB RAM reserve for host OS and container overhead on standard nodes, caps LionSQL heap at 65% upper bound on large systems, and enforces a 50% floor guard on low-memory/containerized instances (e.g., 512MB~1GB). Updated CLI flag descriptions (`-max-memory`) in `cmd/lionsql/main.go` and `cmd/lionsql/server.go`, test cases, and documentation.

### Refactored
- `ARCH-LEX-2`: Unified residual manual string splitting, keyword scanning, and parenthesis matching loops into `pkg/sqlutil/tokenizer.go` (Golden Rule 15 KISS, DRY & Deletion-First):
  - Added `FindAllTopLevelKeyword`, `FindMatchingParen`, and exported `FindTopLevelChar` in `pkg/sqlutil/tokenizer.go` with full support for single/double quotes, escaped quotes (`''`, `""`), brackets (`[...]`), comments (`--`, `/* */`), and nested parentheses.
  - Replaced manual 50-line `findTopLevelKeyword` and `findAllTopLevelKeyword` loops in `pkg/engine/sqlexec_merge.go` with standard `sqlutil` tokenizer APIs.
  - Replaced ad-hoc 38-line `findMatchingParen` and `parseStringSplitArgs` loops in `pkg/engine/sqlexec_string_split.go` with `sqlutil.FindMatchingParen` and `sqlutil.SplitTopLevel`.
  - Replaced manual quote-scanning loops in `pkg/engine/sqlexec_procs.go` (`splitExecParams`, `splitConcatenationOutsideQuotes`, `findTopLevelEquals`) with standard `sqlutil.SplitTopLevel` and `sqlutil.FindTopLevelChar`, deleting over 120 lines of redundant code.
  - Replaced manual 49-line `SplitDeclarations` loop in `pkg/engine/query_utils.go` with `sqlutil.SplitTopLevel(s, ',')`.
  - Added dedicated unit tests `TestFindAllTopLevelKeyword` and `TestFindTopLevelChar` in `pkg/sqlutil/tokenizer_test.go`.
- `KISS-5` / `REV-ENG-008`: Consolidated core query execution into a unified 2-tier architecture and eliminated the 1st-generation prototype legacy fallback (Golden Rule 15 KISS & Deletion-First):
  - Retained the high-performance 2-tier engine: **Tier 1 (VDBE Fast-Path, 0.5~2µs)** for single-table, index-range, and scalar lookups, and **Tier 2 (Volcano CBO, 15~50µs)** for relational algebra, multi-table joins, subqueries, and optimizer hints.
  - Removed over 350 lines of redundant prototype table-scan code, in-memory sorting, and the legacy `reSelectStmt` regular expression from `pkg/engine/sqlexec_select.go`, leaving an architectural epitaph comment.
  - Eliminated silent error swallowing when Volcano or Planner encounters invalid queries, immediately returning descriptive SQL errors to users (Golden Rule 7).
  - Documented full architectural context, trade-offs, and decision invariants in `doc/internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md`.
- `ARCH-EVAL-1`: Unified arithmetic and binary operator evaluation into `pkg/engine/evaluator.go` (Golden Rule 15 KISS, DRY & Deletion-First):
  - Created `EvalBinaryOp`, `CoerceAndCalculate`, `ToNumeric`, `ResolveOperand`, and `EvalUpdateExpr` integrating with `pkg/storage/coerce.go` Type Promotion Lattice (Decimal > Float > Int > Bool) and unified zero-division guards.
  - Eliminated over 120 lines of repetitive arithmetic switch-case blocks, ad-hoc operand resolution, and the unused `reEvalArithExpr` regular expression from `pkg/engine/sqlexec_eval.go`.
  - Added dedicated unit test suite in `pkg/engine/evaluator_test.go` verifying arithmetic correctness, precision coercion, and divide-by-zero prevention.
- `REFACTOR-TYPE-GUESS-1`: Eliminated heuristic type-guessing and arbitrary string coercion across engine, execution, wire, proc, and API layers (Golden Rule 15 KISS, DRY & Deletion-First):
  - **`pkg/sqlutil`**: Introduced type-preserving universal comparator `CompareAny(a, b any) int`, replacing duplicate, allocation-heavy float parsing across `sqlexec_select.go` (`compareAggValues`), `sqlexec_pivot.go`, `sqlexec_dbcc.go`, and `pkg/catalog/virtual/result.go`.
  - **`pkg/engine` & `pkg/wire`**: Preserved literal quotation context (`'...'`, `N'...'`, `"..."`) in `parseArgValue` and parameter type metadata in `substituteParams`, preventing identifier strings with underscores (`'1_1_1001'`) or formatted strings with leading zeroes (`'00123'`) from mutating into floats or integers.
  - **`pkg/execution` & `pkg/proc`**: Enforced lexicographical comparison (`strings.Compare`) on string operands in predicate evaluation and relational joins, eliminated string parsing inside `toFloat64`, preserved high-precision `storage.Decimal.Cmp`, and strictly limited string numeric coercion in procedure expressions to arithmetic operators (`-`, `*`, `/`).
  - Added comprehensive regression test suite in `pkg/engine/type_guessing_regression_test.go` verifying string sorting, `MIN`/`MAX` aggregation, range filtering, and `sp_executesql` parameter fidelity.
- `REFACTOR-OVER-SPECIFICATION-1`: Systematically eliminated client-specific over-specifications across engine, wire protocols, and virtual catalog (Golden Rule 15 KISS & Deletion-First):
  - **`pkg/engine/sqlexec_procs.go`**: Replaced parameter name branching in `execSpExecuteSQL` with pure positional slot assignment (`extractArgValue(args[0], cs)`), aligning with SQL Server kernel dispatcher semantics where Slot 0 is unconditionally the query statement and Slot 1 is the parameter declaration regardless of driver-specific parameter names (`@stmt`, `@statement`, `@query`).
  - **`pkg/wire/tds/server.go`**: Removed over-broad multi-column hijacking in `matchVersionQuery` (which previously intercepted any query where `SERVERPROPERTY` appeared more than once and collapsed it into 4 hardcoded columns). Multi-column scalar projections now cleanly evaluate via the standard VDBE bytecode engine and return exact projected column names and values.
  - **`pkg/catalog/virtual/`**: Renamed tool-specific handler functions (`execBeekeeperMSSQLColumnSelect`, `execDbGateMSSQLColumnSelect`, `execDbGateMSSQLPrimaryKeySelect`, `execDBeaverMSSQLAllObjectsSelect`, etc.) to objective schema-oriented functions (`execInformationSchemaColumnsWithComputed`, `execSysColumnsJoinedWithTypes`, `execSysIndexesPrimaryKey`, `execSysAllObjectsJoined`, etc.), and converted tool-detection flags (`isDBeaver`) into standard projection-based flags (`hasStorageSizeCols`).

### Documentation
- Authored `doc/RANGE_PARTITIONING.md`, a technical specification for ClickHouse-style Auto Rolling Range Partitioning, $O(1)$ fast partition dropping (`ALTER TABLE DROP PARTITION`), CBO partition pruning (`pkg/planner/pruning.go`), and system introspection views (`SHOW PARTITIONS`, `system.partitions`). Synchronized corresponding guides and DDL specifications in `doc/USER_MANUAL.ko.md`, `doc/REFERENCE_MANUAL.ko.md`, `doc/README.md`, and `doc/README.ko.md`.

---

## [0.90.0-beta2] - 2026-10-21

### Added
- `CLI-VERSION-1`: Implemented dual-format version and build information reporting for the `lionsql` single-binary CLI (`pkg/config/version.go`, `cmd/lionsql/main.go`, `cmd/lionsql/server.go`, `pkg/api/handlers_admin.go`): Option A multi-line structured report on `version`, `-v`, `-version`, `--version` flags with automatic VCS build time, commit hash (`debug.ReadBuildInfo()`), Go runtime, and wire protocol ports; Option B compact single-line build descriptor `(built: ..., commit: ..., ...) [tags: ...]` displayed by default on foreground server startup (`lionsql`, `lionsql serve`) and usage headers.
- `UI-14`: Structured Web Studio left sidebar navigation into 4 logical category sections (`DATABASE & QUERY`, `AUTOMATION & STREAM`, `DEVELOPER & ACCESS`, `MONITORING & SYSTEM`) with elegant horizontal divider lines extending to the right of each section title (`.nav-section-title::after`), subtle muted typography to prevent overshadowing functional buttons, optimized workflow ordering (placing `SQL Query` directly alongside `Table & Record` and `Stored Procedures`, grouping real-time CDC streams with webhooks and cron schedulers), responsive scrollbar support, and updated comprehensive menu structure verification in `pkg/ui/embed_test.go` and `doc/WEB_STUDIO_GUIDE.ko.md`.
- `UI-OVERVIEW-1`: Implemented System Overview and Real-time Monitoring dashboard in Web Studio (`pkg/ui/dashboard.html`, `pkg/ui/embed_test.go`, `pkg/api/handlers_admin.go`, `pkg/api/overview_test.go`): added primary `Overview` sidebar tab with real-time metric cards (Database Engine, Active Sessions, Tables & Views, Server Uptime, Throughput TPS/total transactions), multi-interval Auto-Refresh controller (5s, 10s, 30s, 60s, Off), client connection guides with one-click clipboard copying (PostgreSQL :5433, TDS :1433, HTTP :8090), quick development actions, and dedicated `GET /api/overview` REST endpoint.
- `UI-13`: Streamlined Web Studio branding and navigation titles (`pkg/ui/dashboard.html`, `pkg/ui/embed_test.go`): standardized top-left branding on `LionSQL Studio` and removed the redundant `OLTP + SP` badge, while stripping the `Studio` suffix from all sub-feature sidebar buttons and view header titles (`SQL Query`, `Tables & Records`, `Stored Procedures`).

### Performance
- **Vertical Performance Track (7 Hot-Path Zero-Allocation Optimizations)**:
  - `VPERF-2`: Reused persistent `ClientSession.Session` for autocommit queries across `tryPKLookupBypass`, `execVolcanoSelect`, `execInsert`, `execUpdate`, and TDS RPC executions, keeping WiredTiger CGO sessions and `WT_CURSOR` pools alive across queries.
  - `VPERF-4`: Added reverse foreign key cache (`fkCache`) on `memengine.Engine` pre-indexed during DDL, enabling `Update` and `Delete` foreign key validation to exit in $O(1)$ without table scans when parent tables have no child references.
  - `VPERF-7`: Extended TDS `WritePacketWithSize` to dynamically chunk frames using the negotiated `sess.PacketSize` (up to 32KB), and introduced `WriteUTF16LEDirect` to serialize UTF-16LE strings directly into packet buffers, eliminating per-cell intermediate slice allocations and reducing `Write` syscall overhead.
  - `VPERF-8`: Replaced SHA-256 hash computation and exclusive write lock contention in `PlanCache.GetOrCompile` (`pkg/proc/runtime/vm.go`) with raw string keys and an `RLock` fast-path for cache hits.
  - `VPERF-9`: Added `HasTriggers` check in VDBE execution to bypass `rowMap`/`oldRow`/`newRow` allocations in `OpInsert`, `OpUpdate`, and `OpDelete` when tables have no triggers, and hoisted `rowContext` creation out of row loops in `execUpdateWhere`.
  - `VPERF-13`: Optimized `INSERT ... ON CONFLICT (col)` in `pkg/engine/sqlexec_dml.go` to use `tx.IndexScan` when secondary indexes exist rather than falling back to $O(N)$ full table scans.
  - `VPERF-14`: Hoisted `tableSchema` and `hasTriggers` lookups out of `for cursor.Next()` row loops in VDBE `execUpdateWhere` and `execDeleteWhere` (`pkg/proc/runtime/vm.go`), eliminating repetitive catalog mutex lock contention.

### Refactored
- `ARCH-DML-1`: Replaced the eight `reDml*` regexes in `pkg/engine/sqlexec_dml.go` with a token-based one-pass DML parser (`pkg/engine/dml_parser.go`: `DMLStatement`, `ParseDMLCommand`, `dmlHead`) built on `sqlutil.FindTopLevelKeyword`. `execInsert`/`execUpdate`/`execDelete`, the statement routing in `sqlexec.go`, and the last-identity bookkeeping in `sqlexec_select.go` now share it.
- `ARCH-LEX-1`: Unified SQL lexical scanning, token extraction, and quote/parenthesis tracking into `pkg/sqlutil` (`SplitTopLevelKeyword`, `FindTopLevelArithmeticOp`, `ExtractTopLevelTuples`, `FindTopLevelKeyword`, `SplitTopLevel`). Eliminated ~300 lines of brittle manual scanner loops and string parsing logic across `pkg/engine/sqlexec_eval.go`, `pkg/engine/sqlexec_select.go`, `pkg/engine/sqlexec_dml.go`, `pkg/engine/sqlexec_dbcc.go`, and `pkg/engine/sqlexec_merge.go`.

### Tests
- `ARCH-DML-1` pre-check: Added `pkg/engine/dml_characterization_test.go` (55 cases) pinning INSERT/UPDATE/DELETE statement recognition (optional `INTO`/`FROM`, case, tabs/newlines, quoted identifiers, literals containing keywords, multi-row `VALUES`, `OUTPUT`/`UPSERT`/`ON CONFLICT`/`INSERT ... SELECT` regex-only paths, error cases) as the safety net for replacing the `reDml*` regexes. Surfaced `REV-ENG-006`, which was fixed by `ARCH-DML-1` (the `knownBug` marker has been removed).
- `ARCH-DML-1`: Added `pkg/engine/dml_parser_test.go` covering `ParseDMLCommand` clause splitting (literals, sub-queries, `OUTPUT`/`UPSERT`, error cases).

### Fixed
- `BUG-TDS-BEEKEEPER-RPC-STATEMENT-1`: Fixed TDS RPC stored procedure handlers (`handleRPCExecuteSQL`, `handleRPCPrepare`, `handleRPCPrepExec` in `pkg/wire/tds/server.go`) to support standard ordinal positional fallback when parameter names do not match `@stmt` / `@params`. Tedious / `node-mssql` (used by Beekeeper Studio) names its internal query parameter `@statement`, which previously failed the strict `@stmt` check and was skipped during positional assignment. Now, parameter 0 is unconditionally treated as the statement text by position, completely resolving `TypeError: Cannot read properties of undefined (reading 'split')` during Beekeeper Studio's `getVersion()` connection handshake.
- `BUG-WT-SWEEP-2`: Added periodic 5-minute `session->reset` in `startPeriodicSync` background disk sync loop (`pkg/storage/wiredtiger/wt_engine.go`), eliminating WiredTiger 60-minute sweep-server idle session warnings during prolonged idle periods with zero write activity.
- `REV-ENG-006`: `UPDATE ... SET col = 'a WHERE b' OUTPUT ... WHERE ...` no longer splits the `SET` clause at a `WHERE` inside a string literal, which previously updated 0 rows and reported success.
- `BUG-STORAGE-TEMP-TABLE-PERSIST-LEAK-1`: Prevented session-isolated temporary tables (`__temp_*`, `__tv_*`, `#*`) from being persisted to disk snapshots (`saveDiskLocked`, `saveCatalog`) or WAL records across both In-Memory OCC (`pkg/storage/memengine`) and WiredTiger (`pkg/storage/wiredtiger`), eliminating orphaned temporary object leaks across database restarts.
- **Group B Wire Protocols & Security Remediation (9 Critical Wire, Protocol & Auth Defects)**:
  - `BUG-AUTH-ADMIN-PW-BYPASS-1`: Removed unconditional password bypass for builtin admin logins (`sa`, `postgres`) across PGWire (`pkg/wire/server.go`) and TDS (`pkg/wire/tds/server.go`), enforcing authentication whenever a password hash is registered.
  - `BUG-COPY-DELIM-1`: Fixed DELIMITER and NULL option parsing in `ParseCopyStmt` (`pkg/wire/copy.go`) to accurately extract custom delimiters (e.g. `;`, `\t`, `|`) and NULL string representations without quote truncation.
  - `BUG-PGWIRE-PARAM-1`: Updated `buildPreviewSQL` (`pkg/wire/server.go`) to use `pgParamRe.ReplaceAllStringFunc`, preventing parameter collision where `$1` corrupts multi-digit parameters like `$10`.
  - `BUG-PGWIRE-DESCRIBE-1`: Enhanced `resolveColumnOIDs` and `writeSchemaDescription` (`pkg/wire/server.go`) with `cleanColumnIdentifier` to strip table qualifiers (`u.id` -> `id`) and bracket escaping (`[users].[id]`), and extended `inferPgOID` to support `storage.Value` and `storage.Decimal`.
  - `BUG-WIRE-COPY-TX-BYPASS-1`: Bound `handleCopyIn` and `handleCopyOut` (`pkg/wire/copy.go`) directly to the active client transaction (`cs.Tx`) when active, preventing premature autocommits and ensuring atomic rollback on `ROLLBACK`.
  - `BUG-WIRE-COPY-SILENT-CORRUPT-1`: Refactored `parseFieldVal` (`pkg/wire/copy.go`) to return structured syntax errors for unparseable integers, floats, dates, and decimals instead of silently defaulting to 0 or `time.Now()`.
  - `BUG-WIRE-COPY-OUT-UNESCAPED-1`: Added text format escaping (`escapeCopyText`), unescaping (`unescapeCopyText`), and escaped delimiter splitting (`splitCopyTextLine`) in `pkg/wire/copy.go` to handle `\t`, `\n`, `\r`, and `\\`.
  - `BUG-TDS-RPC-PREP-TX-BYPASS-1`: Updated TDS RPC prepared statement execution in `handleRPCExecute` and `handleRPCPrepExec` (`pkg/wire/tds/server.go`) to execute within `cs.Tx` using `ExecuteInTxWithSessionContext` when a transaction is active.
  - `BUG-TDS-RPC-PARAM-NAME-ORDER-1`: Enhanced `handleRPCExecuteSQL` (`pkg/wire/tds/server.go`) to inspect parameter names case-insensitively (`@stmt`, `@params`), properly handling out-of-order or named parameters in `sp_executesql`.
- **Engine Review Remediation (Review Loop Batch 2)**:
  - `REV-ENG-004`: Added divisor validation in `evalUpdateExpr` (`pkg/engine/sqlexec_eval.go`) to check `targetType == TypeInt && rightI == 0`, returning explicit divide by zero errors and preventing integer divide by zero runtime panics.
  - `REV-ENG-005`: Enhanced quote tracking in `splitLogicalConditions` and `findArithmeticOp` (`pkg/engine/sqlexec_eval.go`) to correctly handle SQL consecutive quote escaping (`''`), preventing false-positive condition splitting or operator matching inside escaped string literals.
- **Engine Review Remediation (Review Loop Batch 1)**:
  - `REV-ENG-001`: Allowed `INTO` keyword omission in `reDmlInsertValues` (`pkg/engine/sqlexec_dml.go`) to comply with standard SQL/T-SQL `INSERT <table> VALUES (...)` syntax, preventing syntax errors in VDBE bypass and fallback paths.
  - `REV-ENG-002`: Corrected misleading error message in `execDelete` (`pkg/engine/sqlexec_dml.go`) from "identify row for update" to "identify row for delete".
  - `REV-ENG-003`: Normalized whitespace handling for `UPSERT` queries with `reDmlUpsertPrefix` and updated `ExecuteSQL` router (`pkg/engine/sqlexec.go`) to accurately match `INSERT`/`UPSERT`/`UPDATE`/`DELETE` queries with tabs and arbitrary whitespace.
- **Group A MemEngine Storage, Concurrency, Unique Index & WAL Recovery Remediation (6 Critical Engine Defects)**:
  - `BUG-MEM-SHARD-INIT-RACE-1`: Replaced unguarded boolean check in `TableData.ensureShardsInit` (`pkg/storage/memengine/table_data.go`) with thread-safe `sync.Once` lazy initialization, eliminating concurrent map read/write data races and panics during multi-threaded queries.
  - `BUG-MEM-SKIPLIST-UNIQUE-INCLUDE-COPY-1`: Corrected SkipList unique index re-indexing in `pkg/storage/memengine/skiplist.go` to assign covering column values directly via slice indexing (`curr.Items[i].IncludeValues = inc`) rather than discarding updates on a value-copy loop variable.
  - `BUG-OCC-COMMIT-INTRA-TX-UNIQUE-1`: Added intra-transaction unique collision tracking across `tx.changes` during `Transaction.Commit` in `pkg/storage/memengine/tx.go` and enforced error propagation from index inserts, preventing duplicate unique records within the same transaction batch from being committed.
  - `BUG-OCC-UPDATE-UNIQUE-CHECK-OMISSION-1`: Added unique index constraint validation in `updateLocked` (`pkg/storage/memengine/tx.go`) against both committed table rows and uncommitted transaction-local writes, preventing record updates from violating unique constraints.
  - `BUG-MEM-WAL-CREATE-TABLE-INDEX-OMISSION-1`: Restored initialization of inline secondary indexes (`op.Schema.Indexes`) during WAL `OpCreateTable` replay in `pkg/storage/memengine/persistence.go`, ensuring secondary indexes remain fully operational across crash recovery restarts.
  - `BUG-WAL-TORN-BOOT-1`: Enhanced `ReplayWAL` in `pkg/storage/memengine/wal.go` to track valid frame boundaries, recover all intact transactions up to the torn write point, and automatically truncate incomplete tail garbage, ensuring clean engine recovery on crash restarts.
- **Group D Execution Engine, DDL Constraints, Index Ordering & Procedure Transactions Remediation (4 Critical Integrity Defects)**:
  - `BUG-ADD-COL-NOT-NULL-1`: Added validation in `AddColumn` across In-Memory OCC (`pkg/storage/memengine/ddl.go`, `persistence.go`) and WiredTiger (`pkg/storage/wiredtiger/wt_engine.go`) to reject adding `NOT NULL` columns without a `DEFAULT` definition on non-empty tables, and introduced `storage.ParseLiteralDefault` to evaluate and populate default values into existing rows without NULL contamination.
  - `BUG-INDEX-SCAN-ORDERBY-1`: Enhanced `isIndexAscendingOrder` and `isIndexDescendingOrder` in `pkg/engine/sqlexec_eval.go` to parse and validate all `ORDER BY` columns and directions against remaining unconstrained index columns, safely falling back to full Volcano sort execution when queries contain secondary sorting columns or direction reversals not satisfied by the index.
  - `BUG-EXEC-PROC-TX-BYPASS-1`: Bound `execProcedureCall` in `pkg/engine/sqlexec_procs.go` to the active client transaction (`cs.Tx`) via `ExecuteInTxWithSessionContext` under mutex protection, ensuring procedure updates share session transaction scope and roll back atomically on `ROLLBACK TRANSACTION`.
  - `BUG-MEM-INDEX-LOCAL-ORDER-1`: Fixed MemEngine `IndexScan` and `IndexOnlyScan` in `pkg/storage/memengine/tx.go` to merge and sort uncommitted transaction-local rows by `(idxKey, pk)` rather than appending them in non-deterministic map iteration order, preserving exact secondary index scan ordering.
- **Group C WiredTiger Disk B+Tree Engine Remediation (3 Critical Storage & Session Defects)**:
  - `BUG-WT-INDEX-COMP-1`: Fixed multi-column composite index scanning in `wtFilteredIndexCursor.matchesRow` and `matchesRecord` by encoding all index columns separated by NUL bytes and explicitly rejecting rows with missing columns, eliminating uninitialized `Value{}` (TypeUnknown) false-positive equality matches.
  - `BUG-WT-INDEX-DESC-1`: Implemented `wtSliceCursor` reverse iterator in `pkg/storage/wiredtiger/wt_engine.go` for `WTTx.IndexScanDesc`, guaranteeing exact descending row ordering for `ORDER BY ... DESC` queries on WiredTiger tables.
  - `BUG-WT-SWEEP-1`: Added `WT_SESSION::reset` CGO binding (`go_wt_session_reset`), invoked session reset upon transaction commit and rollback, and introduced an idle session TTL reaper (`IdleSessionTTL`, default 30m) in `pkg/engine/session_pool.go` to prevent WiredTiger 60-minute sweep-server warnings.

### Documentation
- Replaced machine-specific absolute `file:///Users/maro/Projects/LionSQL/...` links with portable relative links in `doc/README.md`, `doc/REFERENCE_MANUAL.ko.md`, `doc/DATA_DICTIONARY.md`, and `doc/WEB_STUDIO_GUIDE.ko.md`, so documentation links resolve on any checkout.
- Added `doc/TESTING.md`, a consolidated local build, test, and regression guide covering the 3-stage pipeline, `-run` filtering, build tags and conditional tests, a per-package and per-work-item regression test map, test authoring rules, Go micro-benchmarks, TPC-C performance regression, and an A/B comparison procedure. Linked from `README.md`, `CONTRIBUTING.md`, and `doc/README.md`.
- Restructured `notes/` directory: renamed Korean documentation files to `.ko.md` (`ENGINEERING_CONTEXT.ko.md`, `PITFALLS_AND_TRICKS.ko.md`, `README.ko.md`, `TAXONOMY.ko.md`), authored an English `notes/README.md`, moved and renamed multi-protocol boundaries document to `doc/internal/PROTOCOL_EMULATION_BOUNDARIES.md`, and renamed `ANTLR_PARSER_COMPACT_STRATEGY.md` to `ANTLR_PARSER_COMPACTION_PLAN.md`.
- Standardized REST API documentation naming: renamed `doc/API_REFERENCE.md` to `doc/REST_API_REFERENCE.md` and `doc/AUTO_REST_API.md` to `doc/REST_API_RECORDS_GUIDE.md`, updating all inbound links across documentation and root guides.
- Replaced machine-specific console output paths in documentation examples (`doc/USER_MANUAL.ko.md`, `doc/REFERENCE_MANUAL.ko.md`, `doc/ARCHITECTURE.md`) with generic relative paths (`./data`, `lionsql/`).
- Updated `doc/JSON_INDEXING_GUIDE.md` Section 7 to a completed implementation status matrix detailing all 5 stages of JSON built-ins, expression B-Tree indexing, CBO optimization, and regression test suites.
- Consolidated `doc/README.md` by pruning scattered internal `notes/` plan links across subject sections and routing to `notes/README.md` via a dedicated Developer Handover & Backlog section.

---

## [0.90.0-beta1] - 2026-10-20

### Added
- **Production Superuser Security Guardrail (`PROD-SEC-1`) (`cmd/lionsql`, `cmd/server`)**: Enforced production safety guard that actively blocks server startup when binding to non-localhost / external interfaces (e.g. `0.0.0.0` or public IP) with the default administrative superuser password (`1234567890`), requiring explicit password change (`admin_password`) or localhost-only binding (`127.0.0.1`).
- **1.0 Pre-Release Architecture Review Report (`doc/RELEASE_1.0_REVIEW_AND_FEEDBACK.ko.md`)**: Documented comprehensive technical feedback and 5-point action plan covering brand consolidation, escape vulnerability fixes, query execution paths, and production security guards before 1.0 LTS release.
- `SQL-STRICT-NULL-DECORATOR-1`: Introduced standard SQL strict NULL propagation functional decorators (`Strict`, `StrictUnary`, `StrictBinary`, `RegisterStrictScalarFunction`, `HasAnyNull`, `HasNullAt`) in `pkg/proc/strict.go`.
- `STORAGE-TYPE-PROMOTION-LATTICE-1`: Introduced unified Type Promotion Lattice and binary coercion engine (`storage.CoerceBinaryValues`, `CompareFloatEpsilon`) in `pkg/storage/coerce.go`, eliminating 150+ lines of ad-hoc heterogeneous type matching in `Value.Equal` and `Value.Compare`.
- `STORAGE-SYNTHETIC-PK-ABSTRACTION-1`: Introduced centralized synthetic row identity abstraction (`storage.SyntheticPKKind`, `NewSyntheticPKColumn`, `IsSyntheticPKName`, `HasSyntheticPK`, `SyntheticPKColumn`) in `pkg/storage/synthetic_pk.go`, eliminating scattered magic strings (`_row_id`, `_dt_row_id`, `_cte_row_id`) across DDL, derived tables, CTEs, projection, and VDBE VM.

### Changed
- **Brand Unification & Clean SDK Standard (`BRAND-UNIFY-1`) (`pkg/api`, `pkg/ui`, `pkg/wire`, `pkg/proc`, `cmd/tpcc`, `cmd/lionsql`)**: Standardized all remaining branding to LionSQL across JavaScript/TypeScript Web SDK (`lionsql.js`, `lionsql.d.ts`, `class LionSQL`), webhook & CDC outbox HTTP headers (`X-LionSQL-Signature`, `X-LionSQL-Event`, `X-LionSQL-Delivery`), wire protocol server version and banners (PostgreSQL v3 `15.0 (LionSQL)`, TDS 7.x/8.0 `LionSQL Engine`, `@@SERVERNAME: LIONSQL`), and diagnostic probe files. Cleanly eliminated legacy `lionsql` aliases per 1.0 production specification.

### Performance
- `VPERF-1`: Eliminated runtime metrics allocation on write commit with atomic heap cache in MemEngine (`pkg/storage/memengine/memengine.go`).
- `VPERF-3`: Replaced full table scan with cached sequence for IDENTITY insert (`pkg/engine/sqlexec_dml.go`).

### Fixed
- **Group 3 VDBE Bytecode VM & T-SQL Parser Remediation (5 Critical Integrity & Procedural Defects)**:
  - `BUG-PROC-SIMPLE-CASE-1` & `BUG-PARSER-SIMPLE-CASE-OMISSION-1`: Added `Operand Expr` to AST `CaseExpr`, supported Simple CASE syntax (`CASE expr WHEN val THEN ... [ELSE ...] END`) in Pratt parser `parseCase`, and compiled operand comparison with `OpEq` and heterogeneous type coercion via `storage.Value.Equal`, restoring standard T-SQL simple case evaluation.
  - `BUG-VM-SUBQ-NIL-1`: Resolved nil pointer dereference panics on `sel.From.Name` for FROM-less scalar subqueries (`(SELECT 42)`, `(SELECT @val + 10)`) in parser, compiler, and evaluator by directly evaluating projection expressions, and rejected invalid multi-column scalar subqueries (`(SELECT 1, 2)`).
  - `BUG-VM-INSERT-DEFAULT-1`: Introduced unified `proc.ParseLiteralDefault` in `pkg/proc/literal.go` to parse scalar literals, functions (`GETDATE()`, `NEWID()`), and outer parentheses (e.g. `((0))`), and integrated it into VDBE `OpInsert`, guaranteeing proper injection of schema column default values when omitted.
  - `BUG-VM-UPDATE-1`: Normalized assignment column names against table schema and existing records using `sqlutil.EqualFoldIdent` in `TableSchema.FindColumn`, VDBE `OpUpdate`, and `execUpdateWhere` (both fast path and scan path), preventing silent update loss caused by bracketed or case-variant column identifiers.
  - `BUG-VM-COMP-IDX-1`: Enhanced `findMatchingIndex` in `pkg/proc/runtime/vm.go` to strictly check `len(idx.Columns) == 1` for single-column scans, preventing accidental selection of composite indexes with unencoded scalar values (which returned 0 rows), and implemented composite key encoding (`storage.EncodeIndexKeyPart`) when all composite index columns are present in equality conditions.
- **Group 4 DML Execution Engine, MERGE, PIVOT, APPLY & Derived Tables Remediation (6 Critical Integrity Defects)**:
  - `BUG-MERGE-IDENTITY-PK-1`: Implemented automatic IDENTITY generation, table identity tracking, and session identity synchronization (`@@identity`, `SCOPE_IDENTITY()`) during `MERGE ... WHEN NOT MATCHED THEN INSERT`, preventing missing primary key rejections.
  - `BUG-MERGE-NOT-MATCHED-SOURCE-SELF-DESTRUCT-1`: Bound `WHEN NOT MATCHED BY SOURCE` evaluation strictly to target rows present prior to MERGE execution (`initialTargetCount`) and excluded newly inserted keys (`newlyInsertedKeys`), eliminating self-destruction of newly inserted rows.
  - `BUG-APPLY-REGEX-1`: Replaced non-deterministic map iteration and fragile regular expression substitution in `buildParameterizedApplyQuery` with deterministic token-aware identifier replacement (`replaceCorrelatedTokens`), preventing corruption of string literals or keywords during `CROSS/OUTER APPLY`.
  - `BUG-PIVOT-COUNT-NULL-1`: Guaranteed standard SQL behavior in `PIVOT` by returning `0` instead of `NULL` for `COUNT` aggregates on empty categories without matching records.
  - `BUG-FOR-JSON-TABLE-ALIAS-WRAPPER-1`: Extracted table names and table aliases in `execForJSONSelect` (`extractTableAliases`) and stripped table qualifiers from column names, preventing unwanted wrapper object nesting (e.g. `{"u": {"id": ...}}`) on unaliased projections.
  - `BUG-DERIVED-JOIN-STAR-1`: Constrained single-table `SELECT *` derived query rewriting so that multi-table `SELECT *` JOIN queries preserve all joined tables' projected columns while cleanly hiding synthetic PKs (`_dt_row_id`).
- **Group 5 Security, Backup/PITR, Catalog Persistence & REST API Remediation (6 Critical Integrity Defects)**:
  - `BUG-CATALOG-OBJECT-PERSISTENCE-OMISSION-1`: Implemented atomic serialization of in-memory procedures, functions, triggers, and views to `catalog_objects.json` on all mutations and automatic reload upon server start (`catalog.SetPersistenceDir`), preventing permanent loss of catalog objects across restarts.
  - `BUG-PITR-DDL-SILENT-SWALLOW-1`: Eliminated silent error swallowing (`_ =`) during Point-in-Time Recovery and WAL replay DDL operations (`CreateTable`, `DropTable`, `TruncateTable`, `DropPartition`, `CreateIndex`, `DropIndex`) in `ApplyWALRecordWithOptions`, ensuring immediate error propagation and rollback on recovery failures.
  - `BUG-AUTH-RBAC-ROLE-GRANT-IGNORE-1`: Enhanced RBAC `HasTablePermission` to inspect user assigned custom roles (`u.Roles`) with standard DENY precedence, and updated `GrantTable`/`DenyTable` to validate and authorize role subjects.
  - `BUG-API-CREATE-DEFAULT-1`: Added automatic evaluation and injection of schema column default values (`col.Default != ""`) via `engine.ParseLiteralValue` during REST API record creation (`handleCreateRecord`), preventing 400 Bad Request `cannot be null` rejections when default-valued fields are omitted.
  - `BUG-BACKUP-RESTORE-VIEW-OMISSION-1`: Serialized view metadata into `catalog/views.json` within snapshot backup archives and restored views during database restore with `ViewsCount` and `ViewsRestored` tracking in backup/restore manifests.
  - `BUG-CATALOG-FK-MULTI-COL-ACTIONS-1`: Emitted individual metadata rows per column pair for composite foreign keys in MSSQL virtual catalog (`execDbGateMSSQLForeignKeySelect`) and bound actual `OnUpdate` and `OnDelete` actions (`CASCADE`, `SET NULL`), fixing DbGate/SSMS schema visualization.
- **Group 6 Execution Engine, Query Planner & Join Remediation (5 Critical Integrity & Optimization Defects)**:
  - `BUG-EXEC-JOIN-STR-CASE-1`: Normalized string join keys in `HashJoinIterator` and `MergeJoinIterator` with `sqlutil.CanonicalIdent` and `CompareValues`, eliminating missing join rows caused by case-variant string join keys (e.g., `'admin'` vs `'ADMIN'`).
  - `BUG-EXEC-BUILDER-JOIN-COND-SPLIT-1`: Reinforced `ParseJoinCond` to extract composite equijoin keys (`a.k1 = b.k1 AND a.k2 = b.k2`) while ignoring non-column literals (e.g. `b.status = 1`), and equipped `HashJoinIterator` and `MergeJoinIterator` with composite delimiter-backed hash/comparison support.
  - `BUG-WINDOW-RANGE-PEER-EVAL-1`: Added `FrameUnit` (`FrameRows` vs `FrameRange`) to `WindowFrame` in planner and execution, and implemented SQL-standard dynamic peer row frame expansion in `WindowIterator` for `RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW`, guaranteeing identical cumulative aggregates for peer rows sharing identical `ORDER BY` values.
  - `BUG-DECORRELATE-TRIM-1`: Replaced raw `strings.TrimSuffix(before, "and")` in `removeClause` with token boundary and quote-aware keyword trimming (`trimKeywordSuffix`/`trimKeywordPrefix`), preventing truncation of literals or identifiers ending in "and" (e.g. `'Poland'` to `'Pol'`, `brand` to `br`).
  - `BUG-PLANNER-DECORRELATE-OR-SUBQUERY-CORRUPT-1`: Added `isInsideOrBranch` guard in `decorrelateExists` and `decorrelateIn`, prohibiting illegal transformation of `OR`-branch subqueries into top-level `SEMI`/`ANTI` joins and preserving exact SQL boolean semantics.
- **Identifier Casing, Canonical Abstraction & Virtual Catalog Remediation (11 Critical Storage/Engine/Catalog Bugs)**:
  - `SQL-CASING-ABSTRACTION-1`: Introduced unified identifier casing utilities and generic `sqlutil.CIMap[V]` case-insensitive hash map in `pkg/sqlutil` with `CanonicalIdent`, `EqualFoldIdent`, `MapGetFold`, `MapSetFold`, and `MapDeleteFold`.
  - `BUG-TABLE-CASE-1`: Ensured case-insensitive and quote-tolerant table lookups in `GetTable` and `DropTable` across `memengine` and `wiredtiger`, preventing `table not found` errors when casing differs.
  - `BUG-STORAGE-TABLE-CASE-SENSITIVITY-1`: Prevented duplicate case-variant table creation in `CreateTable` via `sqlutil.MapGetFold` existence verification.
  - `BUG-DROP-INDEX-CASE-1`: Removed indexes by canonical schema name (`foundIdx.Name`) in `DropIndex`, eliminating zombie index leaks in `td.Indexes`.
  - `BUG-MEM-TX-TABLE-CASE-1`: Normalized table names to canonical schema names in `insertLocked`, `updateLocked`, `deleteLocked` and performed case-insensitive table lookups during `Commit()`, eliminating silent write loss.
  - `BUG-MEM-TX-INDEX-CASE-1`: Implemented case-insensitive index matching fallback in `memengine.IndexScan` and `IndexOnlyScan`.
  - `BUG-TUPLE-RECORD-CASE-1`: Enhanced `storage.Record.Get`, `Set`, and `Delete` with `sqlutil.EqualFoldIdent`, ensuring seamless bracketed (`[Price]`), quoted, and case-variant field resolution without NULL value corruption in `RecordToRow`.
  - `BUG-SP-EXEC-SUFFIX-OUT-1`: Added preceding whitespace and word boundary validation in `cleanOutputSuffix`, preventing variable names ending in "out" (such as `@timeout`, `@layout`, `@shout`) from being truncated.
  - `BUG-STRING-SPLIT-SEP-1`: Rejected empty string separators in `STRING_SPLIT` with standard SQL error instead of silently replacing them with commas.
  - `BUG-CATALOG-IDENT-1`: Resolved multi-part identifier parsing corruption (e.g. `[master].[sys].[tables]`) in virtual catalog `cleanIdentifier` by splitting by dot and cleaning the terminal segment.
  - `BUG-CATALOG-INTERCEPT-BRACKET-1`: Stripped bracketed escaping in `hasCatalogCandidate`, `IsVirtualCatalogJoinQuery`, and `Execute`, enabling 100% intercept fidelity for bracketed queries from SSMS and sqlcmd (e.g. `[sys].[tables]`).
  - `BUG-CATALOG-MSSQL-REGEX-UNICODE-1`: Enhanced virtual catalog regex patterns (`reMssqlTableNameEq`, `reMssqlSchemaNameEq`) to support Unicode literals (`N'...'`) and bracketed table/column names.
- **Group 5 Type Coercion, NULL 3-Valued Logic & Scalar Function Remediation (13 Critical Storage/Builtins/Eval/VM Bugs)**:
  - `BUG-STORAGE-CMP-INT-FLOAT-1`: Supported automatic numeric coercion in `storage.Value.Compare` between `TypeInt` and `TypeFloat`, fixing range scan inversions and point lookup anomalies (e.g., `IntValue(100) < FloatValue(200.5)`).
  - `BUG-STORAGE-CMP-DATETIME-STR-1`: Supported bi-directional date/datetime coercion with string literals in `storage.Value.Compare` and `storage.Value.Equal`, preventing comparison reversals and 0-row query results.
  - `BUG-STORAGE-EQUAL-FLOAT-STR-1`: Replaced string formatting allocation in `storage.Value.Equal` for `TypeFloat` with native IEEE-754 and epsilon precision comparison (`math.Abs(v1 - v2) < 1e-9`).
  - `BUG-STR-NULL-1`: Restored SQL-standard NULL propagation across string built-in functions (`UPPER`, `LOWER`, `TRIM`, `LTRIM`, `RTRIM`, `LEFT`, `RIGHT`, `SUBSTRING`, `REPLACE`, `REVERSE`, `LEN`, `SPACE`, `REPLICATE`).
  - `BUG-STR-CHARINDEX-NULL-ZERO-1`: Restored SQL three-valued logic for `CHARINDEX` and `STRPOS` when receiving NULL arguments, returning `NULL` instead of `0`.
  - `BUG-DATEADD-NULL-1`: Enforced NULL propagation in `DATEADD` and `EOMONTH` when receiving NULL increments or NULL dates, eliminating silent fallback to 0.
  - `BUG-DATE-TODATETIMEOFFSET-INT-MINS-1`: Interpreted colon-less integer time zone offsets in `TODATETIMEOFFSET` as total minutes (e.g. `-120` -> `-02:00`, `+330` -> `+05:30`), resolving a 60x hour distortion.
  - `BUG-EVAL-NEQ-NULL-1`: Enforced SQL three-valued logic in `evalRowBinaryOp` for inequality comparisons (`<>`, `!=`) by returning `(nil, nil)` on NULL operands, preventing NULL rows from leaking into WHERE clauses.
  - `BUG-ARITH-EXPR-ZERO-1`: Introduced robust operator splitting and operand resolution in `evalUpdateExpr`, supporting bracketed column identifiers (e.g., `[Price] + 10`), constant-leading arithmetic (`10 + [Price]`), and column-to-column expressions (`salary + bonus`).
  - `BUG-DML-EVAL-UPDATE-ARITH-CORRUPT-1`: Added explicit divide-by-zero detection (`divide by zero error encountered`) in coordinator `UPDATE` and VDBE VM `OpUpdate`/`OpUpdateWhere`, preventing silent zero resets and rollback failures.
  - `BUG-AGG-MIXED-NUM-DEC-1`: Preserved integer and float sums during Volcano `AggregateIterator` execution when mixed with Decimal values in the same group, dynamically promoting and accumulating into `decSums`.
  - `BUG-API-JSON-DATETIME-EMPTY-STR-1`: Initialized `DateTimeValue.SVal` with ISO-8601 formatting and enforced RFC3339 serialization in REST API record handlers, preventing empty string (`""`) emissions.
  - `BUG-API-JSON-DECIMAL-PRECISION-LOSS-1`: Serialized DECIMAL values as `json.Number` in REST API handlers, eliminating floating-point IEEE-754 precision loss during JSON marshalling.
- **Group 4 Tokenization, Comma Parsing & Smart Split Remediation (15 Critical Engine/Parser/Planner/Wire Bugs)**:
  - `SQL-TOKENIZER-1`: Established zero-allocation unified SQL clause tokenizer abstraction (`pkg/sqlutil`) with quotes (`'`, `"`, `''`), bracket identifier (`[...]`), comment (`--`, `/* */`), and nested parenthesis depth tracking.
  - `BUG-SPLIT-VALUES-1`: Handled commas inside functions (e.g. `COALESCE(a, b)`) and strings in `INSERT INTO ... VALUES` without column count mismatch.
  - `BUG-MERGE-SET-1`: Preserved multi-argument expressions and commas in strings in MERGE statement `UPDATE SET` clause via `sqlutil.SplitSetClauses`.
  - `BUG-UPDATE-SET-SPLIT-1`: Eliminated silent expression loss in coordinator `ExecuteUpdate` `SET` clause when values contain commas in functions or expressions.
  - `BUG-UPDATE-SET-COMMA-SPLIT-1`: Prevented string literal truncation in coordinator `UPDATE SET` when assigning values containing commas (e.g. `'Seoul, Korea'`).
  - `BUG-EVAL-IN-COMMA-SPLIT-1`: Prevented condition splitting of string literals with commas inside `WHERE IN (...)` lists via top-level comma splitting.
  - `BUG-ORDER-BY-SPLIT-1`: Resolved multi-column sort dropping, `DESC,` comma parse errors, and casing failures across coordinator SELECT using `sqlutil.ParseOrderBy`.
  - `BUG-CATALOG-ORDERBY-1`: Enabled multi-column, case-insensitive, type-aware sorting in virtual catalog and DBCC queries.
  - `BUG-PLANNER-ORDERBY-1`: Fixed CBO plan node and SetOp trailing `ORDER BY` generation by preserving full multi-column sort keys.
  - `BUG-PIVOT-ORDER-BY-SPLIT-1`: Supported multi-column sorting with distinct column directions in PIVOT and UNPIVOT queries.
  - `BUG-DDL-SPLIT-QUOTE-1`: Prevented schema corruption on `CREATE TABLE` when column `DEFAULT` definitions contain commas or parentheses inside quotes (e.g. `'draft, pending'`).
  - `BUG-DDL-COMPOSITE-PK-PARSE-1`: Correctly parsed all columns in table-level composite primary keys (e.g. `PRIMARY KEY (col1, col2)`).
  - `BUG-SP-PARAM-DECIMAL-1`: Preserved parameterized types with commas (e.g. `DECIMAL(10, 2)`) in stored procedure parameter declarations without generating phantom parameters.
  - `BUG-JOIN-PARSE-1`: Supported multi-condition equijoins in `execution.ParseJoinCond` and eliminated false table matching in PGWire schema descriptions on queries containing `SUBSTRING(... FROM ...)`.
  - `BUG-PLANNER-SPLIT-AND-QUOTE-ESCAPE-1`: Prevented false `AND` splitting inside string literals with escaped quotes (e.g. `'O''Reilly AND Sons'`) and bracket identifiers in planner decorrelation and pushdown.
  - `BUG-PROJ-CAST-AS-1`: Prevented `CAST(col AS type)` expressions from being truncated at inner `" AS "` keywords during projection schema compilation.
- **Group 3 Primary Key Heuristics, Guessing & Lifecycle Remediation (10 Critical Engine/Storage/Wire Bugs)**:
  - `BUG-DDL-PK-1`: Eliminated arbitrary `Columns[0]` promotion to Primary Key on PK-less `CREATE TABLE`; introduced clean synthetic `_row_id INT IDENTITY PRIMARY KEY` with `Hidden: true` metadata flag.
  - `BUG-HTTP-TABLE-PK-1`: Eliminated `cols[0]` promotion in HTTP table creation; normalized parameterized types (e.g. `VARCHAR(100)`) and rejected unsupported types with 400 Bad Request.
  - `BUG-SELECT-INTO-PK-1`: Eliminated arbitrary unique column or `Columns[0]` PK guessing in `SELECT ... INTO`; assigned synthetic `_row_id` when source lacks a natural primary key.
  - `BUG-DERIVED-TABLE-PK-GUESS-EMPTY-1`: Eliminated `Columns[0]` promotion in 0-row or duplicate derived tables; always injected synthetic `_dt_row_id INT IDENTITY PRIMARY KEY`.
  - `BUG-CTE-MATERIALIZE-1`: Eliminated forcing column 0 as PK and `VARCHAR(255)` coercion in materialized CTEs; injected synthetic `_cte_row_id` and preserved underlying query column types.
  - `BUG-DML-PK-RANDOM-1`: Eliminated guessing `"id"` in coordinator `ExecuteUpdate` and `ExecuteDelete`; resolved primary key via `schema.ResolveRecordPK(rec)`.
  - `BUG-DML-PK-RANDOM-GUESS-1`: Eliminated guessing `"id"` in VDBE `OpUpdate` and `OpDelete`; resolved primary key via `schema.ResolveRecordPK(rec)`.
  - `BUG-VM-DML-PK-NOT-FOUND-CRASH-1`: Handled `storage.ErrKeyNotFound` in VDBE `OpUpdate` and `OpDelete` as 0 rows affected (`f.rowCount = 0`, nil error) per standard SQL specification instead of crashing stored procedures.
  - `BUG-COPY-PK-1`: Preserved integer primary key `0` in PGWire `COPY FROM STDIN` without overwriting with timestamps.
  - `BUG-API-PK-GEN-1`: Prevented timestamp collisions in HTTP REST record creation by combining microsecond timestamp with atomic counter (`atomic.Uint64`) and UUID fallback, and resolved txPool use-after-free rollback race.
- **Group 2 Unified SQL Abstraction Remediation (14 Critical Engine/Storage/Wire Bugs)**:
  - `BUG-STORAGE-UPDATE-CASE-1`: Normalized column keys against table schema in `memengine` and `wiredtiger` `updateLocked` to eliminate silent update omissions under mixed casing.
  - `BUG-VM-DML-COL-CASE-1`: Normalized VDBE `OpInsert` and `OpUpdate` column names using schema metadata to prevent NULL value overwrites.
  - `BUG-INDEX-KEY-CASE-1`: Extracted secondary index keys case-insensitively via unified `storage.ExtractIndexKeyFromRecord`.
  - `BUG-WT-UNIQUE-INDEX-UNENFORCED-1`: Enforced WiredTiger secondary unique index constraints via lock-free cursor pre-checks (`checkUniqueIndexesLocked`).
  - `BUG-FK-CASE-1`: Enabled case-insensitive parent column lookups in `memengine` `findMatchingChildPKsUnderLock` to prevent illegitimate parent deletions.
  - `BUG-FK-CHILD-CASE-1`: Applied `childRecord.Get` in `validateForeignKeysUnderLock` to prevent bogus foreign key insertions.
  - `BUG-WT-FK-1`: Built full foreign key integrity verification and `ON DELETE CASCADE/RESTRICT` cascading in the WiredTiger CGO backend.
  - `BUG-FK-PARENT-TABLE-CASE-1`: Guaranteed case-insensitive parent and child table resolution across DDL and transaction validations.
  - `BUG-TDS-ROW-CASE-1`: Added case-insensitive column resolution (`getRowValueCaseInsensitive`) to `WriteRowDirect` and `WriteNBCRowDirect` in TDS token serialization.
  - `BUG-SELECT-AGG-CASE-1`: Guaranteed case-insensitive `GROUP BY` grouping and aggregate argument evaluation in the coordinator.
  - `BUG-COORD-AGG-MIN-MAX-NON-NUMERIC-NIL-1`: Added generic non-numeric value comparison (`compareAggValues`) to coordinator MIN/MAX aggregates.
  - `BUG-EXEC-AGG-DISTINCT-IGNORED-1`: Preserved the DISTINCT flag in parser and Volcano `AggregateIterator` with per-group deduplication caching.
  - `BUG-JOIN-IDX-1`: Replaced arbitrary `Indexes[0]` selection with safe HashJoin fallback when join conditions lack matching indexes.
  - `BUG-PLANNER-CBO-SELECTIVITY-CASE-SENSITIVE-1`: Integrated `findColumnStats` into `EstimateSelectivity` for case-insensitive column histogram lookups.

- **Session Variable Quote Escaping (`pkg/engine/sqlexec.go`, `pkg/engine/query_utils.go`)**: Fixed single quote unescaping in `ParseSessionVarValue` and implemented proper doubled single quote (`''`) escaping during `@var` query substitution to prevent SQL syntax errors and injection vulnerabilities.
- **Session Table Variable & Temporary Table Lifecycle Cleanup (`pkg/engine/sqlexec.go`, `pkg/engine/coordinator_impl.go`)**: Ensured all physical table variables (`__tv_*`) and temporary tables are cleanly dropped from the storage engine on `CloseSession` (including `default` session on `Coordinator.Close`) and on connection pool resets (`DISCARD ALL`, `RESET ALL`).

---

## [0.90.0-beta0] - 2026-10-19 (Feature Freeze Baseline)

### Added
- **Documentation Overhaul & README Overview Refinement**: Refined and modernized the executive overview at the very top of both `README.md` and `README.ko.md` to prominently foreground LionSQL's five core architectural pillars: (1) Native Microsoft SQL Server T-SQL and Stored Procedure Execution on VDBE, (2) Broad PostgreSQL Wire Protocol v3 and SQL dialect compatibility, (3) Embedded zero-dependency Web Studio & REST BaaS API, (4) Ultra-compact single static standalone executable (< 100MB, ~50MB), and (5) High-performance OLTP throughput (16k~28k+ TPS) with Non-Blocking Snapshot Isolation.
- **Exhaustive Manuals & Performance Guides (`doc/USER_MANUAL.ko.md`, `doc/REFERENCE_MANUAL.ko.md`, `doc/TRANSACTION_PERFORMANCE_GUIDE.ko.md`)**: Published an independent transactional performance optimization guide and deeply expanded both the User Manual (1,307 lines) and Reference Manual (1,770 lines) into exhaustive, production-grade enterprise specifications.
- **Comprehensive Web Studio User Manual (`doc/WEB_STUDIO_GUIDE.ko.md`)**: Published dedicated, full-scope user guide and reference manual covering access & authentication, overview dashboard & real-time monitoring, table & schema management (DDL viewer, safe drop confirmation), data grid & CRUD operations, CSV/JSON import/export, SQL console & EXPLAIN plan visualization, Developer API Preview (cURL, Fetch, Web SDK), live query & audit logs viewer, and hot backup/restore.
- **Web Studio Production Feature Suite (`UI-DDL-1`, `UI-REALTIME-1`, `UI-DATA-1`, `UI-LOGS-1`) (`pkg/storage`, `pkg/engine`, `pkg/api`, `pkg/ui`)**:
  - **Visual Column Addition GUI (`UI-DDL-1`)**: Added `+ Add Column` modal to Schema Structure view, allowing dynamic addition of columns with types and nullable/default constraints without manual SQL typing. Backed by `AddColumn` interface on `storage.Engine`, In-Memory OCC WAL (`OpAlterTable`) logging/replay, WiredTiger lock-free B+Tree cursor scan and tuple rewrite (`C.go_wt_cursor_update_raw`), and unified `ALTER TABLE <table> ADD [COLUMN] ...` SQL executor.
  - **Realtime CDC / SSE Stream Inspector Viewer (`UI-REALTIME-1`)**: Added dedicated `Realtime Live Stream` view in sidebar connected directly to `/api/realtime` SSE stream. Features bounded 200-event circular ring buffer, live visual event cards with semantic action badges (`CREATE`, `UPDATE`, `DELETE`, `DDL`), live table & action filtering, real-time query search, pause/resume controls, and one-click JSON payload diff clipboard copy.
  - **Record Table Multi-Row Bulk Actions & Foreign Key Jump (`UI-DATA-1`)**: Added multi-row checkbox selection with bulk action bar (`Delete Selected`, `Export Selected (CSV)`, and `Export Selected (JSON)`). Exposed foreign key metadata in `TableSchemaDTO.ForeignKeys` and heuristic relation detection, rendering interactive jump links (`↗`) on FK cells with popup details modal (`#fk-relation-modal`) and one-click navigation to the referenced parent table.
  - **Realtime HTTP API Request Activity Logs Viewer (`UI-LOGS-1`)**: Added thread-safe bounded circular ring buffer (`RequestActivityLogger`, 200 entries) and request logging middleware capturing HTTP method, path, status, latency in microseconds/milliseconds, and client IP. Exposed via `GET /api/logs/requests` and `DELETE /api/logs/requests`, with dedicated `Request Logs` Web Studio view featuring 3-second auto-refresh polling, live pause/resume toggle, method/status/search filters, and instant log purge.
- **HTTP Server Hardening & Frontend Connectivity (`HTTP-1` ~ `HTTP-4`) (`pkg/api`)**:
  - Implemented zero-dependency global CORS middleware (`corsAndSecurityMiddleware` in `pkg/api/middleware.go`) supporting wildcard origins (`*`), full REST methods (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `OPTIONS`), and explicit preflight fast-path (`204 No Content`), enabling seamless client fetch from Vite, React, Vue, Svelte, and Next.js dev servers.
  - Implemented transparent HTTP Gzip response compression (`gzipMiddleware`) with `sync.Pool` writer pooling, reducing Web Studio SPA payload transfer size by ~77% (198KB ➔ ~45KB) while cleanly bypassing streaming endpoints (`/api/cdc/stream`, `/api/realtime`).
  - Added request body size limit guard (`http.MaxBytesReader`, default 32MB) to prevent denial-of-service memory starvation on malformed payloads in compliance with Golden Rules 1 and 23.
  - Hardened default security response headers: `X-Content-Type-Options: nosniff`, `X-Frame-Options: SAMEORIGIN`, and `Referrer-Policy: strict-origin-when-cross-origin`.
- **Web Studio Management UI/UX Modernization & Developer API Preview (`UI-1` ~ `UI-10`) (`pkg/ui/dashboard.html`, `pkg/ui/embed.go`, `pkg/ui/embed_test.go`, `pkg/api/server.go`, `pkg/api/handlers_records.go`)**:
  - Replaced all 13 legacy blocking browser `alert()` popups with a modern, non-intrusive Toast notification component (`showToast`) featuring emerald success, rose error, and slide-in/fade-out animations (`UI-1`).
  - Added responsive layout support (`@media (max-width: 900px)`) with mobile sticky navigation bar and drawer hamburger toggle (`toggleSidebar`), ensuring clean readability and horizontal scrolling on laptops and split-screen windows (`UI-2`).
  - Fully eliminated legacy brand references (`LionSQL`, `X-LionSQL-Signature`, `lionsql serve` CLI commands) and standardized administrative account on `admin@lionsql.local` (`UI-3`).
  - Added real-time instant search filter (`#sidebar-quick-search` / `onSidebarQuickSearch`) in the sidebar for immediate filtering across large table and stored procedure catalogs (`UI-4`).
  - Added password visibility eye toggle button (`togglePasswordVisibility`) with clean inline SVG icons to login modal and SMTP settings for effortless typo inspection (`UI-5`).
  - Implemented interactive Drop Table safety confirmation modal (`#drop-table-modal` / `dropCurrentTable` / `executeDropTable`) requiring the user to type the exact table name before activating the destructive action button, preventing accidental data loss in production (`UI-6`).
  - Hardened sample data seeding (`POST /api/seed` / `seedSampleData()`) with strict empty database validation: rejects seeding with `409 Conflict` and descriptive error toast when user tables already exist, executes atomic ACID transaction seeding on empty databases with success toast, and automatically selects and navigates to the first seeded table (`accounts`) (`UI-7`).
  - Upgraded Developer API Preview modal (`#api-preview-modal` / `openAPIPreviewModal`) with PocketBase-grade dynamic schema awareness: automatically analyzes currently selected table columns (`getDummyRecordForTable`) to exclude auto-increment PKs and generate realistic dummy payloads typed according to column definitions (INT, VARCHAR, DECIMAL, DATETIME, JSON, BOOL) and semantic column names (`UI-8`).
  - Added first-class LionSQL Official SDK tab (`#api-lang-sdk` / `lionsql.js`) to the Developer API Preview modal, providing instant copy-paste ready code snippets for `import LionSQL`, `db.collection('...').getList()`, `.getOne()`, `.create()`, and `db.query()` alongside cURL, Fetch API, Python, and Go (`UI-9`).
  - Added Light / Dark mode theme switcher (`html[data-theme="light"]`, `#theme-toggle-btn`, `toggleTheme()`) with `localStorage` persistence and inline FOUC prevention script, resolved primary key (`id`) yellow text washout by transitioning to high-contrast deep amber (`.cell-pk-val`), refreshed column tags and table hover contrast, and enforced strict `Cache-Control: no-cache, no-store, must-revalidate` headers on `GET /_/` to permanently prevent stale browser caching across daemon updates (`UI-10`).
- **HTTP REST & Web Management Port 8090 Functional Verification Suite (`HTTP-TEST-1`) (`pkg/api`, `doc/REST_API_COMPATIBILITY_REPORT.md`)**:
  - Implemented end-to-end integration test suite (`pkg/api/http_port_integration_test.go`) over live TCP socket listeners covering 37 comprehensive scenarios across all 8 core domains.
  - Verified 100% operational pass rate across: System Health/Version SSOT (`GET /api/health`), Web Studio Dashboard UI (`GET /_/`), Static Client SDK Distribution (`GET /sdk/lionsql.js`, `GET /sdk/lionsql.d.ts`), Authentication & API Key RBAC (`/api/auth/*`, `/api/keys`), Declarative Table Schema DDL (`/api/tables/*`), Auto-Generated RESTful Records CRUD & Filtering (`/api/records/*`), SQL Query & T-SQL Stored Procedure Execution (`/api/sql`, `/api/procs/*`), Transactional CDC & Realtime Streaming (`/api/cdc/stream`, `/api/realtime`), Prometheus & OpenTelemetry Metrics (`/metrics`, `/v1/metrics`), and High-Concurrency Multiplexed Traffic (20 parallel workers, 200 concurrent requests, 0 data races).
  - Authored official comprehensive verification report in `doc/REST_API_COMPATIBILITY_REPORT.md`, achieving complete tripartite port parity alongside PostgreSQL Wire (`:5433`) and TDS MSSQL (`:1433`).
- **Global Memory Governor & Query Circuit Breaker (`MEM-1`) (`pkg/config`, `pkg/execution`, `cmd/server`)**:
  - Implemented dynamic global memory budget management allocating up to 70% of physical RAM (`max_memory`, auto-detected via OS primitives) and per-query operational memory bounds (`work_mem: 64MB`).
  - Added reactive memory circuit breaker in hash joins and external sort pipelines that halts runaway queries exceeding system bounds with descriptive SQLSTATE errors instead of triggering OS OOM-killer panics.
  - Added real-time memory budget logging to server startup banner (`[Memory Governor] max_memory: ...`).
- **Unified Single Binary CLI & Operational Lifecycle (`UNIFY-CLI`) (`cmd/lionsql`, `cmd/server`, `pkg/config`)**:
  - Consolidated server and CLI tools into a single autonomous binary (`bin/lionsql`), adopting the modern PocketBase/CockroachDB CLI model where running without arguments or with flags defaults immediately to starting the server in foreground (`lionsql`, `lionsql -dir=./data`).
  - Added modern first-class subcommands: `serve`, `start` (daemon), `stop`, `restart`, `status`, `doctor`, `init-config`, `migrate`, `sql`, `backup`, `restore`, and `version`.
  - Added authoritative single source of truth for release versioning in `pkg/config/version.go` (`const Version = "0.90.0"`).
  - Converted `cmd/server/main.go` into a lightweight, backward-compatible delegation wrapper emitting deprecation guidance (`[LionSQL Notice] 'bin/server' is deprecated...`) and passing all arguments directly to `bin/lionsql`.
  - Added startup security warning banner reminder (`[SECURITY WARNING]`) when default administrative superuser credentials (`1234567890`) remain in use.

### Fixed
- **Virtual Catalog Database Standardization (`CATALOG-CLEANUP`) (`pkg/catalog/virtual`, `pkg/engine`)**:
  - Removed legacy database namespaces across virtual catalog and SQL engine to strictly standardize on protocol canonical catalogs: `postgres` (OID: 1) for PGWire and `master` (database_id: 1) for TDS.
  - Aligned database listing metadata (`pg_database`, `INFORMATION_SCHEMA.SCHEMATA`, `sys.databases`) to present only official protocol databases in third-party database GUI clients (Beekeeper Studio, DBeaver, Navicat).
- **Long-Lived SSE Stream Timeout & Latency Profiling Immunity (`SSE-STREAM-1`) (`cmd/lionsql`, `pkg/api`)**:
  - Replaced global HTTP `WriteTimeout: 15s` with `ReadHeaderTimeout: 15s` and `IdleTimeout: 60s`, preventing forced SSE disconnections.
  - Added explicit `rc.SetWriteDeadline(time.Time{})` in `/api/realtime` and `/api/cdc/stream` handlers to ensure infinite keep-alive streaming.
  - Excluded streaming endpoints from the HTTP request activity logger to prevent artificially skewed 15+ second latency averages in the Web Studio monitor.
- **Graceful Shutdown Race Condition & WiredTiger SIGSEGV Prevention (`SHUTDOWN-1`) (`pkg/wire/server.go`, `pkg/storage/wiredtiger/wt_engine.go`, `pkg/storage/wiredtiger/wt_engine_test.go`)**:
  - Fixed a race condition where PGWire client connection handler goroutines exiting during shutdown invoked session close on a WiredTiger connection that was concurrently being closed or already freed by the engine shutdown coordinator, triggering a CGO segmentation fault (`SIGSEGV: addr=0xad0`).
  - Added `sync.WaitGroup` lifecycle tracking and a 1-second bounded drain in `pkg/wire/server.go` (`wire.Server.Close()`), ensuring all active connection handlers and their deferred session releases complete before `wireServer.Close()` returns.
  - Added active session pre-drain in `pkg/storage/wiredtiger/wt_engine.go` (`Engine.Close()`) to cleanly close all active `WTSession`s before `C.go_wt_close(e.conn)`.
  - Added atomic `connClosed` guard in `WTSession.Close()` to safely bypass CGO calls if the underlying connection was already terminated.
  - Added unit test `TestWiredTiger_SessionCloseAfterEngineClose_NoPanic` verifying 100% crash-free session teardown.
- **Web Studio UI Light Mode High-Contrast & Readability Overhaul (`UI-11`) (`pkg/ui/dashboard.html`, `pkg/ui/embed_test.go`)**:
  - Eliminated low-contrast pastel washouts across all modals, badges, alerts, and tables in Light Mode, achieving full WCAG AAA compliant contrast ratios (>= 7:1).
  - Overhauled Drop Table Confirmation modal warning box and prompt text from illegible pastel pink (`#fca5a5`) to semantic alert tokens with deep burgundy text (`--alert-danger-text: #991b1b`) and bold crimson prompt highlight (`--alert-danger-strong: #b91c1c`).
  - Replaced low-contrast yellow primary key (`id`) table values and tags with authoritative, crisp high-contrast blue tokens (`--pk-val-color: #1d4ed8` in Light Mode, `#60a5fa` in Dark Mode).
  - Standardized all error and alert banners (`create-table-error`, `login-error`, `create-key-error`, `create-cron-error`, `create-webhook-error`, `import-csv-error`, `promote-replica-modal`) on `.alert-danger-box` and `.btn-danger-subtle`.
  - Converted all JavaScript dynamic table renderers (`renderWebhookDeliveries`, `renderCrons`, `renderMailLogs`, `renderReplicasTable`, `renderReplicationStandalone`, `updateReplicationSidebarBadge`) from hardcoded inline styles to theme-aware semantic classes (`.badge-success`, `.badge-danger`, `.badge-warning`, `.badge-info`, `.badge-purple`, `.badge-muted`).
  - Resolved dark-on-dark washout in Developer API Preview modal by eliminating hardcoded `#1e293b` on unselected endpoint and language tabs, replacing with semantic tokens (`--tab-inactive-bg: #ffffff` in Light Mode, `--tab-inactive-color: #334155`) and crisp border styling.
- **Web Studio Default Active Status & View Isolation Overhaul (`UI-12`) (`pkg/ui/dashboard.html`, `pkg/ui/embed_test.go`)**:
  - Fixed a structural HTML nesting bug where `#view-sdk` was missing its closing `</div>` tag, inadvertently causing `#view-replication`, `#view-realtime`, and `#view-logs` to be nested inside the hidden SDK view (`display: none`), which rendered the entire right-hand pane blank when switching views.
  - Added unit test `TestDashboardViewSeparationAndStructure` to strictly enforce balanced opening and closing tags between adjacent view panels.
  - **Replication (HA)**: Maintained connected replicas card visibility in standalone mode, displaying an active `STANDALONE PRIMARY` status row (`standalone-primary (Local)`, `127.0.0.1`, `ACTIVE / WRITER`, `0x0001 (Local LSN)`, `0 (Authoritative)`) alongside high-availability 1-Writer Multi-Reader architecture and deployment guide.
  - **Realtime Live Stream**: Pre-seeded live stream circular buffer with an active system SSE listener card (`STREAM_LISTENER_ACTIVE`, `/api/realtime`, protocols: `HTTP / PGWire (:5433) / TDS (:1433)`) with semantic `READY` badge and expandable JSON payload inspection.
  - **Request Logs**: Updated static HTML placeholder and JavaScript empty fallback to immediately display an active `GET /api/health (Engine Active & Ready)` status row on initial boot.
- **Version Single-Source-of-Truth Synchronization (`pkg/api`, `pkg/backup`, `pkg/ui`)**:
  - Synchronized `GET /api/health` JSON response to use `config.Version` instead of legacy hardcoded `"0.7.0"`.
  - Synchronized backup and WAL archive manifest metadata (`backup.go`, `wal_archive.go`) to reference `config.Version`.
  - Updated Web Studio dashboard HTML SDK download badge to dynamically reflect `v0.90.0`.

### Changed
- **Branding & Global Security Defaults (`UNIFY-CLI`) (`pkg/config`, `pkg/api`, `pkg/engine`, `pkg/ui`)**:
  - Standardized all superuser accounts, documentation, and UI templates on `admin@lionsql.local` (standardized on `admin@lionsql.local`).
  - Strengthened default REST authentication policy to `auth.enabled: true` (Secure by Default).
  - Increased slow query recording threshold default from `50.0ms` to `100.0ms` (`cfg.Logging.SlowQuery.ThresholdMS`).
  - Standardized configuration file discovery strictly on `lionsql.json` and PID files on `lionsql.pid` / `lionsql.log`.
  - Implemented strict legacy configuration rejection: detection of `lionsql.json` emits a warning and is ignored without silent fallback to prevent configuration hijacking.

### Fixed
- **Multi-Table Relational JOIN Column Resolution & LazyTuple Decoding (`PG-COMPAT-3` / `PG-ORM-9`) (`pkg/execution`, `pkg/wire`)**:
  - Implemented `Tuple.Materialize()` in `pkg/execution/iterator.go` to force decoding of underlying `storage.LazyTuple` (used by the WiredTiger engine) into the `Values` slice before merging tuples or evaluating projections, resolving an issue where unprojected columns in joined relations evaluated to `nil`/`NULL`.
  - Ensured all join implementations (`mergeTuplesWithArena`, `mergeTuplesWithNullsAndArena`, `mergeNullsWithTupleAndArena` in `pkg/execution/join.go` and `pkg/execution/merge_join.go`) materialize child tuples prior to combining value slices.
  - Corrected projection field resolution order in `ProjectionIterator.projectTuple` (`pkg/execution/project.go`) to prioritize qualified expressions (`f.expr`, e.g. `o.amount`, `u.name`) over unqualified aliases (`f.alias`), preventing column shadowing when multiple joined tables share identical column names.
  - Defensively hardened `MergeColumnIndexMaps` with fallback `leftLen` boundary calculation when `leftCols` is empty.
  - Added E2E driver integration tests in `pkg/wire/driver_integration_test.go` (`TestDriverIntegration_LibPQ_RelationalJoin`) and `pkg/wire/driver_integration_wt_test.go` (`TestDriverIntegration_WiredTiger_RelationalJoin`), raising PGWire compliance across all 57 test scenarios to 100.0%.

## [0.24.0]

### Added
- **Per-Session Prepared Statement Bounded LRU Cache (`PREP-1`) (`pkg/wire`, `pkg/wire/tds`)**:
  - Implemented thread-safe `TdsPreparedStatementCache` (`pkg/wire/tds/server.go`) and `PreparedStatementCache` (`pkg/wire/server.go`) based on standard library `container/list` and mapped list elements, enforcing a default bound of 256 prepared statements per session (`DefaultMaxPreparedPerSession`).
  - Added LRU promotion on `Get` / `Put` access and automatic eviction of least recently used statements when session capacity is reached, preventing unbound map growth and out-of-memory (OOM) risks across long-lived connection pools (DBeaver, GORM, HikariCP) in compliance with Golden Rule 23.
  - Added `SetMaxPreparedPerSession` configuration method on TDS and PGWire server instances.
  - Added unit and E2E eviction integration tests in `pkg/wire/tds/lru_test.go` and `pkg/wire/lru_test.go` verifying LRU eviction behavior, MRU preservation, concurrent safety, and protocol Error 8179 handling upon accessing evicted statement handles.

### Fixed
- **PGWire Untyped Parameter Evaluation Wire Length & Schema Metadata Synchronization (`PG-COMPAT-1`) (`pkg/wire`)**:
  - Added cached `ColumnNames []string` and `ColumnOIDs []int32` to `PreparedStatement` struct in `pkg/wire/server.go`, ensuring resolved column metadata from Describe stage (`writeSchemaDescription`) is retained and strictly reused during Execute stage (`writeExecutionResult`, `executePortal`).
  - Refined `buildPreviewSQL` to default untyped parameter placeholders to text (`'sample'`) matching PostgreSQL standard behavior when no arithmetic operators are present, resolving the issue where untyped placeholders were prematurely inferred as `int4` (OID 23) in `RowDescription` and then serialized as 3-byte strings (e.g. `"100"`), which caused `lib/pq` client runtime out-of-range slice panics.
  - Added comprehensive E2E driver integration test `TestDriverIntegration_LibPQ_UntypedParameter` in `pkg/wire/driver_integration_test.go` verifying integer, string, and multi-parameter binding ($1, $2).
- **Duplicate Primary Key Unique Constraint Enforcement (`PG-COMPAT-2` / SQLSTATE 23505) (`pkg/storage/wiredtiger`, `pkg/engine`, `pkg/proc`, `pkg/wire`)**:
  - WiredTiger B+Tree insertion (`pkg/storage/wiredtiger/wt_engine.go` `insertLocked`) now explicitly verifies key existence via `go_wt_cursor_get` before raw insertion, eliminating silent overwrites and returning `storage.ErrKeyExists`.
  - Formatted unique key constraint violation errors in `pkg/engine/sqlexec_dml.go` and `pkg/proc/runtime/vm_dispatcher.go` as `duplicate key value violates unique constraint on "<table_name>"`.
  - Mapped unique violation errors to standard PostgreSQL error code `23505` (`unique_violation`) in `pkg/wire/protocol.go` (`WriteError`).
  - Added unit test in `pkg/storage/wiredtiger/wt_engine_test.go` (`TestWiredTiger_DuplicatePrimaryKey_ErrKeyExists`) and E2E driver integration test in `pkg/wire/driver_integration_test.go` (`TestDriverIntegration_LibPQ_DuplicatePrimaryKey`).
- **WiredTiger `TRUNCATE TABLE` Transaction Isolation & Assertion Crash Prevention (`TDS-COMPAT-1` / Scenario 39-1) (`pkg/storage/wiredtiger`, `pkg/engine`, `pkg/wire/tds`)**:
  - Implemented active session tracking (`e.sessions map[*WTSession]struct{}`) and target table idle cursor eviction (`e.evictAllCursors(tableName)`) in `pkg/storage/wiredtiger/wt_engine.go` prior to truncation, eliminating WiredTiger C library cursor contention.
  - Removed unsupported `index:` URI truncation loop that caused C library `unsupported object operation` errors.
  - Enhanced `execTruncateTable` in `pkg/engine/sqlexec_ddl.go` to receive `cs *ClientSession` and perform atomic, transaction-isolated record deletion within `cs.Tx` when called during an active transaction (`cs.Tx != nil`), guaranteeing full removal upon `COMMIT` and complete restoration upon `ROLLBACK` in accordance with T-SQL and ACID invariants.
  - Added physical table mapping for temporary tables (`cs.TempTableMap`) during `TRUNCATE TABLE #temp`.
  - Added storage engine unit tests in `pkg/storage/wiredtiger/wt_engine_test.go` (`TestWiredTiger_TruncateTable`) and E2E TDS driver integration tests in `pkg/wire/tds/driver_integration_wt_test.go` (`TestDriverIntegration_WiredTiger_TruncateTable`) verifying autocommit, explicit in-transaction commit, and in-transaction rollback integrity.
- **Native DATETIME Binary Serialization for `GETDATE()` and Timestamp Built-ins (`TDS-TYPE-1` / Scenario 29) (`pkg/engine`, `pkg/proc`, `pkg/wire/tds`)**:
  - Updated `evalScalarExpr` in `pkg/engine/sqlexec_select.go` and `evalDateBuiltin` in `pkg/proc/builtins_date.go` to return Go `time.Time` and `storage.DateTimeValue(time.Now())` for `GETDATE()`, `CURRENT_TIMESTAMP`, `GETUTCDATE()`, and `SYSDATETIME()` instead of formatted strings.
  - Enhanced T-SQL Pratt expression parser in `pkg/proc/parser_expr.go` to parse zero-argument SQL standard functions `CURRENT_TIMESTAMP`, `CURRENT_DATE`, and `CURRENT_TIME` without parentheses as `FunctionCallExpr`.
  - Configured TDS wire serialization in `pkg/wire/tds/server.go` to assign `TypeDateTimeN` (0x6F, 8-byte) metadata for `getdate`, `now`, and `current_timestamp` columns, enabling client drivers (`go-mssqldb`) to natively scan into `*time.Time` while maintaining string scan compatibility.
  - Added unit test `TestSQLExecutor_GetDateNativeTimestamp` in `pkg/api/sqlexec_test.go` and E2E driver integration test `TestDriverIntegration_GoMSSQLDB_GetDateNativeScan` in `pkg/wire/tds/driver_integration_test.go`.
- **Unicode N-prefix (`N'...'`) String Literal Support in T-SQL Lexer and Engine (`TDS-COMPAT-2`) (`pkg/proc`, `pkg/engine`, `pkg/wire/tds`)**:
  - Fixed T-SQL lexer (`pkg/proc/lexer.go`) to recognize `N'...'` and `n'...'` as `TokenString` rather than tokenizing `N`/`n` as an identifier, eliminating parsing errors and driver stream deserialization failures.
  - Enhanced `isSingleQuotedLiteral` and `evalScalarExpr` in `pkg/engine/sqlexec_select.go` to unquote `N'...'` literals in SELECT expressions, string concatenations (`+`), and projections.
  - Enhanced DML literal parser (`parseLiteralValue`) and condition evaluators (`evaluateSingleConditionMap`, `parseEqualityConditions`) in `pkg/engine/sqlexec_eval.go` to support `N'...'` literals across all storage types and WHERE predicates (`=`, `<>`, `IN`).
  - Added unit and DML regression tests in `pkg/api/sqlexec_test.go` (`TestSQLExecutor_NPrefixUnicodeLiterals`) and official Go MSSQL driver integration test in `pkg/wire/tds/driver_integration_test.go` (`TestDriverIntegration_GoMSSQLDB_NPrefixUnicodeLiterals`).
- **BIT Column Numeric/String Literal Boolean Coercion Across Full Data Lifecycle (`TDS-COMPAT-3`) (`pkg/storage`, `pkg/engine`, `pkg/proc`, `pkg/execution`, `pkg/wire/tds`)**:
  - Implemented `storage.BoolValueFromAny(v Value) Value` supporting cross-type conversion from `TypeInt`, `TypeFloat`, `TypeDecimal`, and `TypeVarChar`/`TypeJSON` (`'1'`, `'0'`, `'true'`, `'false'`, `'t'`).
  - Added cross-type equality (`Value.Equal`) and ordering (`Value.Compare`) between `TypeBool` and `TypeInt`, enabling seamless predicate evaluation when comparing boolean fields against numeric literals.
  - Added automatic boolean type coercion in `memengine` (`Insert` and `Update`) to prevent `ErrInvalidDataType` when passing numeric `1`/`0` to `BIT` columns.
  - Fixed WiredTiger binary tuple encoding in `tuple.go` (`EncodeRowToBuffer`) by coercing non-`TypeBool` values into booleans before writing byte `1`/`0`, eliminating silent false (`0`) serialization.
  - Enhanced DML literal parser (`parseLiteralValue`) and condition evaluators (`evaluateSingleConditionMap`, including `IN` clauses) in `pkg/engine/sqlexec_eval.go` to coerce `1`/`0` and `'1'`/`'0'` literals for boolean columns.
  - Enhanced `EvalCast` and `toFloat` in `pkg/proc/eval.go` to support `TypeBool` casting from integers, decimals, and quoted string representations.
  - Enhanced `CompareValues`, `toInt64`, and `toFloat64` in `pkg/execution/iterator.go` to handle cross-comparisons between booleans, integers, floats, and strings in Volcano execution operators.
  - Added unit test `TestTupleCodec_BoolNumericCoercion` (`pkg/storage`), expression test `TestEvalRowExpr_CastBit` (`pkg/proc`), and driver integration test `TestDriverIntegration_GoMSSQLDB_BitColumnNumericCoercion` (`pkg/wire/tds`).
- **Binary Arithmetic & String Concatenation NULL Propagation (`TDS-COMPAT-8`) (`pkg/proc`, `pkg/engine`)**:
  - Enforced ANSI and T-SQL standard `CONCAT_NULL_YIELDS_NULL ON` three-valued logic (3VL) NULL propagation in `pkg/proc/eval.go` (`evalRowBinaryOp`) across binary operators (`+`, `-`, `*`, `/`, `<`, `<=`, `>`, `>=`), preventing invalid string concatenation and negative formatting on NULL inputs.
  - Added NULL operand guards in `storageAdd`, `storageSub`, `storageMul`, `storageDiv`, `storageNeg`, `storageLt`, `storageLte`, `storageGt`, and `storageGte` in `pkg/proc/runtime/vm.go`.
  - Updated `Coordinator.evalScalarExpr` in `pkg/engine/sqlexec_select.go` to legitimately return `nil` (`NULL`) for non-column AST expressions instead of falling through to raw query strings.
  - Supported T-SQL `SELECT @var = <expr>` variable assignment projections in `parseGeneralSelect` (`pkg/proc/parser_dml.go`) and wired variable updates in `OpPointSelect` (`pkg/proc/runtime/vm_dispatcher.go`).
  - Added `storage.TypeDecimal` support to `toFloatNum` and `isTruthy` in `pkg/proc/runtime/vm.go`.
  - Added test suites `TestEvalRowExpr_NullPropagation` (`pkg/proc`) and `TestDriverIntegration_GoMSSQLDB_ConcatNullYieldsNull` (`pkg/wire/tds`).

### Added
- **Ad-hoc Top-Level Anonymous Control-Flow Statements `IF...ELSE` and `WHILE` (`TDS-COMPAT-4` / Scenarios 64 & 65) (`pkg/engine`, `pkg/proc`, `pkg/wire/tds`)**:
  - Enhanced `SplitStatements` in `pkg/engine/query_utils.go` to track compound `BEGIN...END` block nesting across all statements and look ahead for trailing `ELSE` tokens via `hasNextTokenElse`, preventing premature statement splits on semicolons inside `IF...ELSE` branches and `WHILE` loops.
  - Refined `isBeginTransaction` to accurately differentiate standalone `BEGIN;` transaction starts from compound control-flow blocks.
  - Extended `parseIf` and `parseWhile` in `pkg/proc/parser_stmt.go` to flexibly consume optional trailing semicolons after `thenStmt`, `elseStmt`, and loop bodies.
  - Added `proc.CompileAnonymousBlock` in `pkg/proc/compiler.go` to compile top-level control-flow statements into executable VDBE bytecode programs.
  - Added `Vars map[string]any` to `ExecutionResult` and implemented `collectFrameVars` in `pkg/proc/runtime/vm.go` to propagate updated register/slot variables back to callers.
  - Added `execAnonymousBlock` in `pkg/engine/sqlexec_procs.go` and integrated top-level routing in `pkg/engine/sqlexec.go`, binding session variables (`cs.Vars`), running blocks in transactions, synchronizing updated variable states, and returning relational result sets.
  - Added unit test suites `TestSQLExecutor_AdHocIfElseControlFlow` and `TestSQLExecutor_AdHocWhileLoop` (`pkg/api/sqlexec_test.go`) and E2E driver integration tests `TestDriverIntegration_Scenario64_AdHocIfElse` and `TestDriverIntegration_Scenario65_AdHocWhile` (`pkg/wire/tds/driver_integration_test.go`).
- **User Exception Statements `RAISERROR` and `THROW` with TDS Error Tokens (`TDS-COMPAT-9`) (`pkg/proc`, `pkg/engine`, `pkg/wire/tds`)**:
  - Extended `RaiseErrorStmt` and `ThrowStmt` in `pkg/proc/ast.go` with structured fields: `Number`, `Severity`, `State`, and `Message`, implementing `TdsErrorInfo() (int32, byte, byte)`.
  - Added AST parser support in `pkg/proc/parser_stmt.go` (`parseRaiserror`, `parseThrow`) for both parameterized and message/severity/state arguments.
  - Implemented VDBE bytecode compilation (`OpRaiserror`, `OpThrow`) in `pkg/proc/compiler.go` and runtime handling in `pkg/proc/runtime/vm_dispatcher.go`, integrating with `TRY...CATCH` exception handling blocks and propagating `*proc.ProcError` outside catch stacks.
  - Added Ad-hoc SQL batch execution support in `pkg/engine/sqlexec.go` (`execRaiserror`, `execThrow`), supporting C-style format specifiers (`%s`, `%d`), informational messages (severity <= 10) returning `PRINT` commands, and synchronizing global `@@ERROR`.
  - Implemented `tdsErrorDescriber` interface and `extractTdsErrorInfo` in `pkg/wire/tds/server.go`, returning official TDS `0xAA ERROR Token` with exact error number, severity, state, and message to client drivers (`go-mssqldb`).
  - Added unit test `TestSQLExecutor_RaiserrorAndThrow` in `pkg/api/sqlexec_test.go` and driver integration test `TestDriverIntegration_GoMSSQLDB_RaiserrorAndThrow` in `pkg/wire/tds/driver_integration_test.go`.
- **Legacy Metadata Stored Procedures `sp_tables` and `sp_columns` (`TDS-COMPAT-5`) (`pkg/engine`, `pkg/wire/tds`)**:
  - Implemented built-in `sp_tables` in `pkg/engine/sqlexec_procs.go` supporting `@table_name`, `@table_owner`, `@table_qualifier`, and `@table_type` parameters with wildcard (`%`) filtering, returning standard `TABLE_QUALIFIER`, `TABLE_OWNER`, `TABLE_NAME`, `TABLE_TYPE`, and `REMARKS` columns for tables and views.
  - Implemented built-in `sp_columns` returning standard 19-column ODBC/OLEDB metadata (`DATA_TYPE`, `TYPE_NAME`, `PRECISION`, `LENGTH`, `SCALE`, `RADIX`, `NULLABLE`, `COLUMN_DEF`, `ORDINAL_POSITION`, `IS_NULLABLE`, `SS_DATA_TYPE`, etc.) mapped from storage table column definitions with `@table_name`, `@column_name`, `@table_owner`, and `@table_qualifier` filtering.
  - Added `parseProcParams` and `cleanTableNameParam` supporting both named (`@param = val`) and positional arguments, with bracket-escaped and schema-qualified name sanitization.
  - Enhanced TDS `handleRPC` default handler in `pkg/wire/tds/server.go` to format RPC parameters into SQL `EXEC` statements with literal escaping via `formatSQLValue`, enabling seamless RPC invocation from GUI tools (DBeaver, SSMS) and database drivers.
  - Added unit tests in `pkg/api/sqlexec_test.go` (`TestSQLExecutor_BuiltinSystemStoredProcedures`) and official Go MSSQL driver integration test in `pkg/wire/tds/driver_integration_test.go` (`TestDriverIntegration_GoMSSQLDB_SystemProcs_TablesAndColumns`).
- **T-SQL Stored Procedure Inline Variable Declaration and Initialization (`TDS-COMPAT-7`) (`pkg/proc`, `pkg/engine`)**:
  - Added `Init Expr` to `proc.DeclareStmt` AST and extended `parseDeclare` in `pkg/proc/parser_stmt.go` to parse inline initializers (`DECLARE @var Type = <expr>`) with comma-separated multi-variable chaining.
  - Implemented VDBE bytecode compilation in `pkg/proc/compiler.go` (`case *DeclareStmt:`) to evaluate initializers sequentially and store values immediately via `OpStoreVar` and `OpCast`, supporting forward references in subsequent declarations.
  - Added expression evaluation for `DeclareStmt.Init` in `pkg/proc/evaluator.go`.
  - Implemented `SplitDeclarations` in `pkg/engine/query_utils.go` to safely split comma-separated variable declarations in Ad-hoc batches without breaking on commas inside parentheses or string literals.
  - Added unit test `TestCompiler_DeclareInlineInit` (`pkg/proc`), `TestSplitDeclarations` (`pkg/engine`), and driver integration test `TestDriverIntegration_GoMSSQLDB_InlineVariableDeclaration` (`pkg/wire/tds`).
- **Volcano Execution Engine Runtime Profiler for EXPLAIN ANALYZE (`OBS-2`) (`pkg/planner`, `pkg/execution`, `pkg/engine`)**:
  - Implemented `InstrumentedIterator` in `pkg/execution/instrument.go` wrapping Volcano physical operators, capturing independent per-node `ActualStartupUS`, `ActualDurationUS`, `ActualRows`, and `ActualLoops` metrics across both row-by-row `Next()` and vectorized `NextChunk()` streaming paths.
  - Implemented sub-microsecond precision profiling with nanosecond accumulation (`totalNanos`), preventing quantization truncation on fast in-memory scans and limit operators.
  - Wired recursive instrumentation via `BuildInstrumentedExecutor` in `pkg/execution/builder.go`, and integrated inner index probe loop tracking in `IndexNestedLoopJoinIterator` (`SetInnerPlan`).
  - Integrated instrumented execution into `Coordinator.execExplain` (`pkg/engine/sqlexec_explain.go`) with read-only transaction isolation and resilient fallback to standard execution.
  - Supported canonical PostgreSQL format for both Text (`(actual time=%.3f..%.3f rows=%d loops=%d)`) and JSON (`Actual Startup Time`, `Actual Total Time`, `Actual Rows`, `Actual Loops`).
  - Added unit and regression tests in `pkg/execution/instrument_test.go`, `pkg/planner/planner_test.go`, and `pkg/api/sqlexec_test.go`.
- **Prometheus Extended Observability & OpenTelemetry OTLP JSON Exposition (`OBS-1`) (`pkg/engine`, `pkg/api`)**:
  - Enhanced Prometheus text exposition (`GET /metrics`) with storage engine backend (`lionsql_storage_info{engine="..."}`), replication cluster status (`lionsql_replication_role{role="..."}`, `lionsql_replication_lag_bytes`, `lionsql_replication_current_lsn`), transaction conflict counters (`lionsql_transactions_total{type="conflict"}`), and configured global memory limits (`lionsql_memory_limit_bytes`).
  - Implemented OpenTelemetry OTLP standard JSON endpoints (`GET /v1/metrics`, `GET /api/v1/metrics`) with service and resource attributes (`service.name="lionsql"`, `storage.engine`, `replication.role`) and cumulative/gauge scope metrics.
  - Added comprehensive test suites in `pkg/api/metrics_test.go` verifying OTLP JSON structure, write-write transaction conflict counting, and extended Prometheus metric exposition.
- **In-Memory OCC Engine Storage Capacity Limit Guard (`MEM-3`) (`pkg/storage/memengine`, `cmd/server`)**:
  - Implemented zero stop-the-world heap capacity monitoring via standard library `runtime/metrics` (`/memory/classes/heap/objects:bytes`).
  - Added `MaxDataBytes` setting to `memengine.Options` and `Engine.SetMaxDataBytes(bytes)`, automatically wired to the global memory governor (`--max-memory`).
  - Enforced fail-fast circuit breaker in `tx.Commit()` on data mutations (`changeInsert`, `changeUpdate`) when heap usage exceeds capacity limit, returning `storage.ErrTableFull (SQLSTATE 53200)` and preventing process OOM.
  - Added unit test `TestMemEngine_CapacityGuard` in `pkg/storage/memengine/memengine_test.go` verifying fail-fast rejection when limit is exceeded and normal execution when limit is relaxed.

### Removed
- **Dead Code Elimination & Architecture Diet (`KISS-1`) (`pkg/proc`, `pkg/catalog`, `pkg/api`, `pkg/engine`)**:
  - Completely deleted obsolete legacy JavaScript transpiler `pkg/proc/transpiler.go` (782 lines) and its tests `pkg/proc/transpiler_test.go` (387 lines), removing 1,169 lines of dead code after unifying the execution runtime exclusively around the SQLite VDBE Bytecode Virtual Machine.
  - Renamed legacy `JSCode` fields across `catalog.Procedure`, `catalog.Function`, and `catalog.Trigger` structs to `BytecodeDisasm`, eliminating confusing misleading naming while preserving backward-compatible JSON aliases for external clients.
  - Updated ANTLR procedure compilation tests in `pkg/proc/parser/antlr/antlr_test.go` to directly verify VDBE bytecode generation.

### Refactored
- **Critical Path Statement Splitter, Parameter Binding & TDS Zero-Alloc Acceleration (`PERF-1`) (`pkg/engine`, `pkg/wire/tds`)**:
  - Rewrote `SplitStatements` in `pkg/engine/query_utils.go` as a clean, index-based slice scanner (`query[start:i]`), eliminating `strings.Builder` byte-by-byte copies and removing the O(N^2) `checkProc(cur.String())` character loop. Added fast-path for single queries (`strings.IndexByte(query, ';') == -1`), cutting allocations to 16 B/op (16 ns/op).
  - Promoted local `regexp.MustCompile` declarations inside `execSelect`, `execCreateTable`, `execCreateView`, `execDropView`, `execAlterTable`, and `execCreateStatistics` to package-level `var` blocks, eliminating 15µs ~ 30µs of regex compilation overhead per query.
  - Implemented single-pass O(N) parameter substitution (`substituteParamsSinglePass`) for `sp_executesql`, `sp_execute`, and `sp_prepexec` in `pkg/wire/tds/server.go`, eliminating per-parameter `regexp.MustCompile` and `[]rune` allocations and achieving 50x speedup (< 1µs, 927 ns/op).
  - Implemented `WriteRowDirect` streaming in `pkg/wire/tds/token.go` and `pkg/wire/tds/server.go`, eliminating intermediate `make([]byte, ...)` buffer copies and achieving **0 B/op, 0 allocs/op (53.49 ns/op)** row serialization.
  - Eliminated `binary.Write` reflection and interface boxing across integer, float, and timestamp column serialization in `writeColumnValue`, replacing them with stack-allocated `binary.LittleEndian.PutUint16/32/64` machine instructions, and added `val.(string)` type assertions before string formatting.
  - Accelerated `EncodeUTF16LE` and `DecodeUTF16LE` with 7-bit ASCII fast-paths and direct `strings.Builder` streaming in `pkg/wire/tds/packet.go`, slashing allocation overhead from 3 allocs/op to 1 alloc/op (121.9 ns/op encode, 266.3 ns/op decode).
  - Documented post-mortem and 3 recurrence prevention invariants in `notes/PITFALLS_AND_TRICKS.md` (Section 13).
- **Simplify In-Memory SkipList PRNG with Go Standard Library (`KISS-4`) (`pkg/storage/memengine`)**:
  - Replaced legacy `math/rand` instance and its dedicated `rndMu sync.Mutex` in `SkipList` with Go 1.26+ lock-free `math/rand/v2`.
  - Completely eliminated redundant double locking (`sl.mu` + `sl.rndMu`) during index insertion, removed 16 bytes of struct memory overhead, and eliminated timestamp-based seed initialization.
- **Unify Virtual PG Catalog & Information Schema Generators (`KISS-2`) (`pkg/catalog/virtual`, `pkg/engine`)**:
  - Migrated all 35 `pg_catalog.*` and 17 `information_schema.*` virtual table generators from `pkg/engine/` into `pkg/catalog/virtual/` (`pg.go` and `info_schema.go`).
  - Deleted legacy files `pkg/engine/sqlexec_pgcatalog.go` (1,102 lines) and `pkg/engine/sqlexec_info_schema.go` (588 lines) entirely, decoupling all virtual metadata generation behind the `virtual.Source` interface.
  - Simplified `Coordinator.execVirtualCatalogSelect` in `pkg/engine/sqlexec_dbcc.go` to delegate directly to `virtual.IsPgCatalogTable` and `virtual.ExecPgCatalogSelect`.

---

## [0.23.0]

### Added
- **Virtual Catalog Query Interceptor Zero-Alloc Fast Filter & Whitespace-Resilient Matcher (`pkg/catalog/virtual`)**:
  - Implemented zero-allocation ASCII case-insensitive substring scanner `containsFold` and `hasCatalogCandidate` in `pkg/catalog/virtual/interceptor.go`, enabling non-catalog OLTP `SELECT` queries to bypass catalog checks with 0 heap allocations (`0 B/op`, `0 allocs/op`) and 103ns dispatch latency.
  - Implemented `containsEq` helper to match key-value equality conditions across arbitrary whitespace variations (`= `, ` =`, ` = `, `=`, `\t=\n`, `   =   `) with identifier word-boundary guards, resolving potential false-negative matching bugs for triggers (`o.type = 'TR'`), views (`type = 'V'`), primary keys (`is_primary_key = 1/0`), and foreign key constraints (`contype = 'F'`).
  - Streamlined `IsVirtualCatalogJoinQuery` with `matchAny`, cutting pattern boilerplate from 63 lines to 35 lines.
  - Added unit tests in `interceptor_internal_test.go` and `interceptor_test.go` verifying 100% whitespace permutations and benchmark memory metrics.
- **PostgreSQL JDBC / psqlODBC Driver Enterprise Compatibility Certification (`pkg/wire`)**:
  - Validated and certified end-to-end compatibility for official PostgreSQL JDBC (`pgjdbc`) and `psqlODBC` drivers.
  - Verified driver session handshake parameter controls (`SET extra_float_digits = 3`, `SET application_name = 'PostgreSQL JDBC Driver'`, `SET client_min_messages = 'warning'`, `SET client_encoding = 'UTF8'`).
  - Verified connection pool session status queries (`SHOW transaction_isolation`, `SHOW standard_conforming_strings`).
  - Certified metadata introspection queries against `pg_type`, `information_schema.tables`, and `SELECT current_schema()` with unit test `TestDriverIntegration_LibPQ_JDBC_ODBC_Compatibility`.
- **Prepared Statement Binary Bind Direct Value Decoding & Param Name Pooling (`P-14`) (`pkg/wire`, `pkg/wire/tds`)**:
  - Implemented `decodeBinaryParamValue` and `decodeTextParamValue` in `pkg/wire/server.go`, directly decoding incoming client parameter byte streams into typed `storage.Value` (`IntValue`, `FloatValue`, `BoolValue`, `StringValue`) and bypassing redundant binary-to-string-to-type double conversions (`strconv.Itoa`).
  - Added typed parameter values (`ParamValues []storage.Value`) to PGWire `Portal` struct, directly populating VDBE parameter map slots in `handleExecute`.
  - Added precomputed static parameter name lookup tables (`staticParamP`, `staticParamAt`, `staticParamDollar`) for up to 64 parameters in `pkg/wire/server.go` and `pkg/wire/tds/server.go`, completely eliminating `fmt.Sprintf` heap allocations during prepared statement bind/execute hot paths.
  - Added comprehensive test coverage in `pkg/wire/server_test.go` (`TestPGWire_BinaryBindDirectValueDecoding`) verifying zero-allocation decoding and type fidelity across integer, float, boolean, and text types.
- **TDS Single-Frame Buffer Pooling & 50% Syscall Reduction (`pkg/wire/tds`)**:
  - Implemented `sync.Pool`-backed 4,096-byte frame buffer (`tdsFramePool`) in `pkg/wire/tds/packet.go` to pack the 8-byte TDS header and chunk payload contiguously into a single byte slice.
  - Eliminated the split two-call `Write(hdr)` and `Write(payload)` pattern, cutting OS socket system calls by exactly 50% across all TDS client responses with zero heap allocation.
  - Added unit test `TestTDS_WritePacket_SingleSyscallPerPacket` to deterministically verify single-syscall emission across empty, single-frame, and multi-frame packets.
- **TPC-C VDBE Bytecode Engine 20k TPS Milestone & Benchmark Verification (`doc/BENCHMARK.md`, `README.md`)**:
  - Reached **20,087.70 TPS** (541,708.93 tpmC, peak 25,298 TPS) on the In-Memory OCC engine with 10 warehouses and 20 concurrent client workers, achieving sub-millisecond median latencies (New-Order P50 0.69ms, Payment P50 0.05ms) and slashing serialization abort rate to **0.10%**.
  - Advanced WiredTiger disk B+Tree MVCC throughput to **16,814.17 TPS** (457,021.04 tpmC, +13.2% gain) with flat P99 tail latency (New-Order P99 9.46ms), powered by P-8 cursor pooling and P-12 chunk pooling.
- **Enterprise Architecture & Technical Documentation Suite (`doc/`, `README.ko.md`)**:
  - Authored [`doc/FOUNDATIONAL_DESIGN_DECISIONS.md`](doc/FOUNDATIONAL_DESIGN_DECISIONS.md): genesis and technical rationale behind core architecture (WiredTiger, Go, T-SQL VDBE VM, dual wire listeners, single binary packaging, Antigravity AI pair programming).
  - Authored [`doc/internal/ZERO_ALLOCATION_ARCHITECTURE.md`](doc/internal/ZERO_ALLOCATION_ARCHITECTURE.md): memory layout, buffer pooling (`sync.Pool`), arena slabs, and hot-path GC avoidance strategies (`P-1` ~ `P-14`).
  - Authored [`doc/ENTERPRISE_AUTHENTICATION_SPI.md`](doc/ENTERPRISE_AUTHENTICATION_SPI.md): unified superuser model, `AuthProvider` SPI interface, LDAP/AD directory architecture, and perimeter proxy security topology.
  - Authored [`doc/SCHEMA_MIGRATION_GUIDE.md`](doc/SCHEMA_MIGRATION_GUIDE.md): declarative schema migrations guide, `lionsql migrate` workflow, and zero-downtime deployment patterns.
  - Authored [`notes/plans/IMMUTABLE_AUDIT_LOG_PLAN.md`](notes/archive/IMMUTABLE_AUDIT_LOG_PLAN.md): enterprise immutable cryptographic audit log specification (HMAC-SHA256 hash chains, tamper-evident verification, GDPR/HIPAA/SOX compliance).
  - Authored [`README.ko.md`](README.ko.md): comprehensive Korean documentation covering architecture, features, wire protocols, CLI, benchmarks, and production quickstart.

### Refactored
- **Test Suite Boilerplate Diet & Helper Unification (-291 Lines) (`pkg/wire`, `pkg/api`)**:
  - Implemented `authenticatePGClient` in `pkg/wire/server_test.go`, eliminating verbose raw socket packet writing and response draining across password authentication subtests (`Success`, `Failure`, `GlobalAuthSuperuser`) (-140 lines).
  - Streamlined `TestWire_ConcurrentConnectionMultiplexing` using `connectPGClient` and `sendPGQuery` (-65 lines).
  - Simplified `TestPGWire_ServerSideSQLCursor` connection lifecycle using `connectPGClient` (-20 lines).
  - Enhanced `setupMemServer` in `pkg/api/common_test.go` with automatic `t.Cleanup` memory engine teardown, replacing repetitive 4-line setup boilerplate across 31 unit tests in `pkg/api/sqlexec_test.go` with a single `setupMemServer(t)` call (-120 lines).
  - Net deletion of 291 lines of repetitive test code while preserving 100% test coverage and zero data races.
- **Strategic Blueprint & Operational Backlog Restructuring (`ROADMAP.md`, `TODO.ko.md`, `README.md`)**:
  - Restructured `ROADMAP.md` as an authoritative strategic blueprint detailing Phases 1 through 6, v1.0 LTS exit criteria, active Phase 6 deliverables, explicit spec-out decisions, and post-1.0 horizons.
  - Transformed `TODO.ko.md` into a high-velocity operational cockpit with clear taxonomy tags, active P1 sprint queue, domain-specific backlog matrices, and post-1.0 deferred backlog, eliminating over 870 lines of circular redundant logs.
  - Grouped Section 2 (Key Features) across `README.md` and `README.ko.md` into 5 coherent architectural pillars.

---

## [0.22.0]

### Added
- **Volcano Vectorized Batch Chunk Pooling (`P-12`) (`pkg/execution`)**:
  - Implemented `sync.Pool`-backed vector batch chunk pooling (`GetChunk`, `PutChunk`, `AcquireChunk`, `ReleaseChunk`) in `pkg/execution/chunk.go`.
  - Cleared tuple references (`Tuple.Values`, `Lazy`, `Index`) upon chunk recycling to prevent GC memory leaks, bounding pooled chunk capacity to `DefaultChunkSize * 4` (Golden Rule 23).
  - Replaced ad-hoc `NewChunk` allocations in `aggregate.go`, `join.go`, `sort.go`, and `sqlexec_select.go` with pooled chunk acquisition and deterministic `defer ReleaseChunk` recycling.
- **In-Memory OCC Transaction Object & Workspace Map Pooling (`P-11`) (`pkg/storage/memengine`)**:
  - Implemented `sync.Pool`-backed `txPool` in `pkg/storage/memengine/tx.go` to eliminate heap allocations for `Transaction` and its 6 workspace maps (`tableCache`, `baseVers`, `local`, `deleted`, `changes`, `savepoints`) on every transaction begin.
  - Leveraged Go 1.26+ built-in `clear(m)` in `releaseToPoolLocked()` to wipe map contents in $O(1)$ time while preserving underlying hash table bucket arrays.
  - Added bounded resource guard against oversized transaction collections (> 1,024 changes) to prevent memory retention spikes.
  - Achieved zero-allocation transaction creation for high-frequency OLTP workloads (16,000~20,000+ TPS).
- **Semi-Structured JSON Same-Tuple DOM Cache & Zero-Allocation Key Scanner (`P-7`) (`pkg/storage`, `pkg/engine`)**:
  - Implemented zero-allocation streaming byte scanner `ScanJSONTopLevelKey` in `pkg/storage/json.go` for direct extraction of top-level scalar keys (`doc->>'city'`, `JSON_VALUE(doc, '$.city')`) without unmarshaling or building an AST/DOM.
  - Implemented bounded FIFO DOM cache (`globalDOMCache`, capacity 1,024 entries) with thread-safe `sync.RWMutex` to parse JSON documents once per tuple when querying multiple complex paths.
  - Integrated fast scanner and DOM cache across `ExtractJSON`, `ExtractJSONText`, `JSONValueByPath`, `JSONQueryByPath`, and `navigatePath`.
- **Production Storage & Filesystem Encryption Guide (`doc/STORAGE_ENCRYPTION_GUIDE.md`, `doc/SECURITY.md`)**:
  - Authored comprehensive guide detailing data-at-rest encryption standard using OS/Cloud hardware-accelerated block storage subsystems (Linux LUKS2 / dm-crypt with AES-NI, AWS EBS Encryption, GCP CMEK, Azure Managed Disks).
  - Postponed in-kernel software-level TDE in favor of native platform primitives to prevent double-encryption NVMe I/O degradation and isolate key management outside database process memory (Golden Rules 14 & 15).
  - Documented NVMe dm-crypt workqueue bypass performance tuning, unattended TPM 2.0 key binding, encrypted Kubernetes StorageClasses, and AES-256-GCM off-site backup export.
- **5-Table E-Commerce & Banking Demo Seed Database (`scripts/demo_seed.sql`)**:
  - Implemented standalone sample database script featuring 5 standard tables and rich sample datasets:
    - `customers`: Customer personal information (ID, name, email, phone, city, created_at).
    - `accounts`: Bank accounts and balances (ID, customer_id, account_number, balance, account_type, status, created_at).
    - `products`: Product catalog and inventory (ID, name, category, price, stock_qty, created_at).
    - `sales`: Order master records (ID, customer_id, order_date, total_amount, status).
    - `sales_details`: Order line items (ID, sales_id, product_id, quantity, unit_price, subtotal).
  - Implemented 2 production-grade T-SQL stored procedures:
    - `TransferFunds`: Multi-step banking fund transfer with balance verification, transaction commit/rollback, and error throwing.
    - `ProcessOrder`: E-commerce order placement with product inventory check, stock decrement, sales/sales_details record insertion, and transaction commit.
  - Directly loaded and executed from `scripts/demo_seed.sql` upon `--seed` flag, adhering to KISS and eliminating duplicate embedded assets.

### Changed
- **Virtual Catalog Multi-Table Cross-Join Interceptor Layer Isolation (`pkg/catalog/virtual`, `pkg/engine`)**:
  - Isolated multi-table cross-join query interceptors for GUI tools (DBeaver, DbGate, Beekeeper Studio) from `pkg/engine/sqlexec_gui_interop.go` and `pkg/engine/sqlexec_mssql_sys.go` into a dedicated package `pkg/catalog/virtual`.
  - Defined `virtual.Source` interface for decoupled metadata access (`ListTables`, `GetTable`, `ListProcedures`, `ListFunctions`, `ListViews`, `GetView`, `GetSortedTables`, `GetSortedViews`, `GetSortedProcedures`) and optional `GetTableRowCount`.
  - Implemented zero-dependency `virtual.FormatResult` row filtering, ordering, pagination, and projection evaluator.
  - Implemented `virtual.IsVirtualCatalogJoinQuery` predicate and `virtual.Execute` router handling PostgreSQL and MSSQL virtual catalog cross-joins.
  - Replaced legacy `HeidiSQL` terminology across all catalog join handlers, query matchers, and test cases with standard `VirtualCatalog`.
  - Deleted obsolete `sqlexec_gui_interop.go` and pruned `sqlexec_mssql_sys.go` (1,300+ lines removed), adding `sqlexec_virtual.go` to bridge `Coordinator` to `virtual.Source`.
- **Default AutoSeed Disabled & Hardcoded Go Seeding Removal (`cmd/server`, `pkg/config`)**:
  - Changed default `--seed` CLI flag and `cfg.Server.AutoSeed` configuration from `true` to `false` for enterprise safety.
  - Deleted legacy hardcoded Go struct seed methods (`seedSampleAccounts`, `seedSampleProcedure`, 140 lines) from `cmd/server/main.go`, replacing them with unified `server.ExecuteSQL(seedSQL)` execution.
  - Enhanced `SplitStatements` (`pkg/engine/query_utils.go`) and statement router (`pkg/engine/sqlexec.go`):
    - Added `StripLeadingComments` to safely ignore SQL line (`--`) and block (`/* */`) comments when detecting command types.
    - Fixed `blockDepth` tracking to distinguish `BEGIN TRANSACTION` / `BEGIN TRAN` from block delimiters `BEGIN ... END`.
  - Enhanced T-SQL parser (`pkg/proc/parser_ddl.go`, `pkg/proc/parser_stmt.go`):
    - Added support for multi-argument type modifiers (e.g. `DECIMAL(15, 2)`, `NUMERIC(10, 4)`) in procedure/function parameter lists, return types, and `DECLARE` variable statements.
  - Enhanced procedure executor (`pkg/engine/sqlexec_procs.go`):
    - Added support for both named parameter calls (`EXEC Proc @Param = Val`) and positional parameter calls.
- **Unified Index Bounds & Condition Resolution Engine (`R-3`) (`pkg/planner`, `pkg/execution`, `pkg/engine`)**:
  - Implemented centralized `pkg/planner/bounds.go` module eliminating code duplication (DRY) across Volcano plan tree builder and single-table fast-path coordinator:
    - `ParseWhereConditions`: $O(N)$ single-pass condition parser with parentheses/quote depth tracking and package-level precompiled regex singletons supporting `=`, `BETWEEN ... AND ...`, `>=`, `>`, `<=`, `<`.
    - `ParseIndexCond`: unified index condition bound extractor supporting single/composite indexes, range expressions, and functional JSON expression predicates (`doc->>'key' = 'val'`).
    - `ParseValueToType`: centralized string-to-storage-value parser supporting `TypeInt`, `TypeFloat`, `TypeDecimal`, `TypeBool`, `TypeDateTime`, `TypeDate`, `TypeTime`, `TypeUUID`, `TypeBinary`, `TypeVarChar`.
    - `BuildCompositePrefixKey` & `FindIndexAndBounds`: shared composite index prefix and candidate index resolver.
  - Refactored `pkg/execution/builder.go`: removed duplicated parsing logic and unneeded `regexp`/`proc` imports, enhancing Volcano index scan iterators with full range bound capabilities.
  - Refactored `pkg/engine/sqlexec_eval.go`: removed over 260 lines of duplicated bounds extraction logic and delegated to `planner.Bounds`.
  - Added comprehensive test suites in `pkg/planner/bounds_test.go` and verified 100% race-free pass across all packages.
- **Pratt Parser & Built-in Functions Domain Modularization (`R-2`) (`pkg/proc`)**:
  - Modularized monolithic `pkg/proc/parser.go` (3,241 lines) into 5 focused domain modules:
    - `parser.go` (280 lines, 90%+ reduction): Core `Parser` struct, `NewParser`, token advancement, and syntax helpers.
    - `parser_ddl.go` (599 lines): `CREATE`/`ALTER`/`DROP` procedures, functions, triggers, tables, and indexes.
    - `parser_dml.go` (1,141 lines): `SELECT`, `INSERT`, `UPDATE`, `DELETE`, `WITH` (CTE), and `EXPLAIN` query parsing.
    - `parser_stmt.go` (656 lines): T-SQL procedural control statements (`IF`/`WHILE`/`TRY...CATCH`/`BEGIN...END`), transactions, cursors, and `EXEC`.
    - `parser_expr.go` (615 lines): Pratt operator precedence expressions, function calls, `CASE WHEN`, and JSON extraction expressions.
  - Modularized monolithic `pkg/proc/builtins.go` (2,880 lines) into 6 domain-specific modules:
    - `builtins.go` (153 lines, 94%+ reduction): Scalar function SPI registration, domain dispatchers (`EvalBuiltin`, `IsBuiltinFunction`), and common type converters.
    - `builtins_date.go` (765 lines): T-SQL & ANSI date/time functions and date parsing/truncation/bucketing helpers.
    - `builtins_string.go` (885 lines): String manipulation, regex matching, `PATINDEX`, `SOUNDEX`, and number formatting helpers.
    - `builtins_math.go` (352 lines): Mathematical, trigonometric, and bitwise manipulation functions.
    - `builtins_json.go` (179 lines): JSON scalar functions (`ISJSON`, `JSON_VALUE`, `JSON_QUERY`, `JSON_MODIFY`) and path modifiers.
    - `builtins_sys.go` (697 lines): System context, metadata introspection, UUIDv7 generation, error functions, conditional logic (`ISNULL`, `COALESCE`), and cryptographic hashing.
  - Preserved 100% syntactic and runtime parity with zero data races verified across all 25 packages.
- **Virtual System Catalog Modularization & Registry Pattern Architecture (`R-1`) (`pkg/engine`)**:
  - Decomposed monolithic 3,284-line `sqlexec_pgcatalog.go` into domain-specific modules:
    - `sqlexec_pgcatalog.go` (634 lines): Core PostgreSQL `pg_catalog.pg_*` virtual views and centralized registry dispatcher.
    - `sqlexec_mssql_sys.go` (554 lines): SQL Server / TDS virtual catalog views and DMVs (`sys.tables`, `sys.columns`, `sys.dm_*`, `sys.database_files`, etc.).
    - `sqlexec_info_schema.go` (420 lines): ANSI standard information schema views (`information_schema.tables`, `columns`, `table_constraints`, etc.).
    - `sqlexec_gui_interop.go` (477 lines): Multi-table catalog cross-join query interceptors for GUI tools (HeidiSQL, Beekeeper Studio, DbGate, DBeaver).
  - Implemented pluggable `VirtualCatalogView` type and $O(1)$ dispatch registry (`catalogViewRegistry`), replacing the 60-line `isPgCatalogTable` branch and 1,500-line `execPgCatalogSelect` switch while adhering to the Open-Closed Principle (OCP).
  - Preserved 100% interoperability with external GUI database administration tools and verified race-free execution across all packages.

### Security
- **Unified Multi-Protocol Superuser Authentication & Single-Source-of-Truth RBAC (`pkg/auth`, `pkg/wire`, `pkg/wire/tds`)**:
  - Unified administrator password storage across HTTP REST/Web Studio, PostgreSQL Wire Protocol (`:5433`), and Microsoft SQL Server TDS (`:1433`):
    - `pkg/auth`: Stored administrator credentials in a single source of truth (`s.defaultAdminEmail` / `s.users[s.defaultAdminEmail]`); routed built-in administrative logins (`sa`, `postgres`, `admin`) in `AuthenticateLogin` directly to the unified superuser password hash.
    - Synchronized `AlterLoginPassword` for built-in logins to automatically update the superuser password and keep HTTP, PG, and TDS administrator credentials identical without divergence.
    - `pkg/wire`: Updated PGWire handshake to allow trust login for built-in accounts when `--auth=false`, while strictly validating against the unified superuser password when `--auth=true`.
    - `pkg/wire/tds`: Implemented MS-TDS 2.2.6.4 password de-obfuscation (`readLoginPassword`: nibble swap + XOR `0xA5`) in `parseLogin7`; enforced authentication verification in `handleLogin7` when `--auth=true`, returning standard SQL Server Login Failed error token (Number `18456`, Severity `14`, State `1`) on bad credentials.
    - Implemented pluggable `AuthProvider` SPI interface (`pkg/auth/provider.go`) and chain-of-responsibility authentication resolution (`s.RegisterProvider`, `s.Providers`), enabling future enterprise LDAP / Active Directory directory integrations without external dependencies.
    - Added comprehensive unit and integration tests in `pkg/auth/rbac_test.go`, `pkg/wire/server_test.go`, and `pkg/wire/tds/auth_test.go` with 100% race-free verification across all packages.

### Removed
- **In-Kernel OAuth2 Social Login & Third-Party SaaS Auth Exclusion (Spec-Out) (`pkg/api`, `pkg/auth`, `pkg/config`, `pkg/ui`)**:
  - Excluded consumer OAuth2 social login (Google, GitHub OAuth2 endpoints, redirect handlers, client secret lifecycle, and outbound HTTP token exchanges) to adhere to Golden Rule 15 (KISS & DRY) and single responsibility principle:
    - Removed `pkg/api/oauth.go`, `pkg/api/handlers_oauth.go`, and `pkg/api/oauth_test.go`.
    - Removed `s.oauth`, `NewOAuthManager`, `OAuth()`, `SetOAuthConfig()`, and routes `/api/auth/oauth2/*`, `/api/settings/oauth2` from `pkg/api/server.go`.
    - Removed `ProvisionOAuthUser`, `GetUserByOAuth`, and OAuth fields from `pkg/auth/auth.go`.
    - Removed OAuth configuration structs and environment variable bindings (`LIONSQL_OAUTH_*`) from `pkg/config/config.go`.
    - Removed OAuth provider login buttons and message event listeners from Web Dashboard modal (`pkg/ui/dashboard.html`).
  - Recorded architectural invariant in `GEMINI.md`, `GEMINI.ko.md` (Section 8.6), and `notes/ENGINEERING_CONTEXT.md` (Section 1.12): enterprise SSO and third-party identity federation are delegated to standard perimeter reverse proxies (Keycloak, OAuth2-Proxy, Nginx) while keeping the database kernel self-contained and attack-surface minimal.

### Performance
- **SQL Parser & Engine Hot-Path Regular Expression Precompilation (`P-6`) (`pkg/engine`)**:
  - Eliminated over 40 dynamic `regexp.MustCompile(...)` invocations across query routing, DML parsing, and row-level evaluation loops in `pkg/engine/`:
    - `sqlexec.go`: Promoted session variables (`SET`, `SELECT @var`, `SELECT @@var`), temporary table declarations, and administration commands (`KILL`, `USE`, `SHOW`) to package-level singletons.
    - `sqlexec_dml.go`: Precompiled DML syntax verification, `INSERT INTO ... SELECT`, `VALUES`, `UPDATE ... SET`, and `DELETE` pattern matchers (`reDmlInsertCheck`, `reDmlInsertSelect`, `reDmlInsertValues`, `reDmlUpdateCheck`, `reDmlUpdate`, `reDmlDeleteCheck`, `reDmlDelete`).
    - `sqlexec_pivot.go`: Precompiled `hasPivot`, `hasUnpivot`, and `hasForJSON` predicates, body matchers (`rePivotBody`, `reUnpivotBody`), and row-level condition evaluators (`rePivotCond`), eliminating regex compilation inside per-row filter loops.
    - `sqlexec_apply.go`: Implemented thread-safe regex cache (`rePatternCache sync.Map` via `getCompiledRegexp`) for outer row parameter substitutions, eliminating thousands of DFA compilations during nested loop joins.
    - `sqlexec_derived.go`, `sqlexec_eval.go`, `sqlexec_explain.go`, `sqlexec_mssql_sys.go`, `sqlexec_gui_interop.go`, `sqlexec_string_split.go`, `sqlexec_procs.go`: Promoted all static patterns to package singletons and dynamic identifier patterns to cached regex instances.
  - Reduced query dispatch and row evaluation latency by eliminating 5~15µs compilation overhead and associated heap allocations per regular expression per query.
- **WiredTiger Session Cursor Pooling & CGo Boundary Overhead Reduction (`P-8`) (`pkg/storage/wiredtiger`)**:
  - Implemented session-level cursor pooling (`WTSession.acquireCursor` and `releaseCursor`) keyed by table URI (`table:<name>`), recycling cursors with `C.go_wt_cursor_reset` instead of closing and reopening them via CGo on every query.
  - Implemented unified C bridge helpers (`go_wt_cursor_get`, `go_wt_cursor_insert_raw`, `go_wt_cursor_update_raw`, `go_wt_cursor_remove_key`) in C preamble, collapsing multi-step CGo crossings (`set_key` -> `search`/`operation` -> `get_val_raw`) into a single CGo invocation (6x reduction in boundary transitions).
  - Added zero-allocation C string conversion (`fastCString`) backed by a 256-byte stack buffer, eliminating C `malloc`/`free` during primary key lookups and mutations.
  - Reduced point lookup latency to **894 ns/op** (1,130,000+ OPS) and 100-row table scans with decoding to **27 µs/op** (36,000+ scans/sec).
  - Verified 100% race-free concurrency across all 25 packages with zero memory leaks and safe nested scan isolation.

---

## [0.21.0]

### Added
- **Semi-Structured JSON Functional Expression Indexing & Built-in Operators (ADR-022) (`pkg/proc`, `pkg/storage`, `pkg/planner`, `pkg/execution`, `pkg/engine`)**:
  - Implemented T-SQL & ANSI standard JSON built-in functions: `ISJSON(val)`, `JSON_VALUE(col, '$.path')`, `JSON_QUERY(col, '$.path')`, `JSON_MODIFY(col, '$.path', new_val)`.
  - Added PostgreSQL JSON operators `->` (JSON object/array extraction) and `->>` (scalar text extraction) to Pratt parser and Volcano/VDBE query execution engines.
  - Added support for functional B-Tree expression index DDL: `CREATE [UNIQUE] INDEX ... ON table ((col->>'key'))` and `CREATE INDEX ... ON table ((JSON_VALUE(col, '$.path')))`.
  - Implemented sub-microsecond JSON index key extraction (`storage.ExtractJSONIndexKey`) and real-time synchronization in In-Memory OCC SkipList and WiredTiger B+Tree engines on row `INSERT`, `UPDATE`, and `DELETE`.
  - Enforced ANSI SQL UNIQUE constraint semantics for expression indexes: multiple NULL keys are permitted without collision, while duplicate non-null keys trigger atomic rollback (`ErrUniqueViolation`).
  - Integrated CBO Cost-Based Optimizer (`pkg/planner/planner.go`) expression index detection and matching for pushed-down predicates (`WHERE doc->>'city' = 'Seoul'`, `WHERE JSON_VALUE(doc, '$.city') = 'Seoul'`), generating cost-optimal `NodeIndexScan` query plans.
  - Enhanced Volcano plan tree builder (`pkg/execution/builder.go`) to parse expression conditions and extract index scan lookup bounds (`lowVal`, `highVal`).
  - Enabled single-table fast-path (`pkg/engine/sqlexec_eval.go`) and WiredTiger filtered cursors (`pkg/storage/wiredtiger/wt_engine.go`) for functional expression index range scans with automatic Volcano delegation for complex projections.
  - Validated with `EXPLAIN` plan verification and microbenchmarks in `pkg/engine/json_query_test.go` and `pkg/engine/json_wt_test.go`, demonstrating **6.5x ~ 7.3x query acceleration** over sequential scans.
- **Per-Query Arena Memory Allocator for Zero-GC Execution (`pkg/storage`, `pkg/execution`, `pkg/engine`)**:
  - Implemented high-performance query/session-scoped memory arena slab allocator (`pkg/storage/arena.go`) with bump-pointer allocation and 8-byte alignment, eliminating Go runtime garbage collection overhead and heap fragmentation during heavy analytical queries.
  - Slabs pooled via `sync.Pool` across raw bytes (`DefaultByteSlabSize = 64KB`), storage values (`DefaultValueSlabSize = 2048 Values`), and interface slices (`DefaultAnySlabSize = 2048 []any`).
  - Implemented $O(1)$ single-pointer reset (`Reset()`, `Release()`, `PutArena()`), recycling slabs back to global pool without leaks.
  - Integrated with `pkg/execution` operators:
    - `ExecutorOptions.Arena *storage.Arena`: wired into Volcano plan tree builder (`BuildExecutorWithOptions`).
    - `SeqScanIterator` and `IndexScanIterator`: arena-allocated tuple value buffers and `FormatRowWithArena`.
    - `HashJoinIterator`: zero-allocation key interning (`h.arena.AllocString`) and merged tuple allocations (`mergeTuplesWithArena`, `mergeTuplesWithNullsAndArena`, `mergeNullsWithTupleAndArena`).
    - `SortIterator`: arena-backed sorting buffers.
    - `AggregateIterator`: arena-allocated group result tuples.
    - `execVolcanoSelect`: borrow and return query-scoped arena via `storage.GetArena()` and `defer storage.PutArena(arena)`.
  - Added unit test suites and benchmarks in `pkg/storage/arena_test.go` (14.0 ns/op, 0 B/op, 0 allocs/op) and `pkg/execution/arena_test.go`.
- **PostgreSQL Wire Protocol T-SQL Stored Procedure Execution Compatibility (`pkg/wire`, `pkg/proc`, `pkg/engine`)**:
  - Added full support for executing T-SQL stored procedures over PostgreSQL wire protocol (:5433) using both `EXEC <proc>` and PostgreSQL standard `CALL <proc>(args)` syntax.
  - Added procedure result row schema propagation in `writeSchemaDescription` and `handleExecute`, enabling extended query protocol drivers (`pgx`, `psycopg3`, `node-postgres`) to describe, bind, and scan procedure result rows without OID mismatches.
  - Updated native Pratt parser (`pkg/proc/parser.go`) to parse general `SELECT` statements inside stored procedure scripts alongside `SELECT INTO`.
  - Propagated execution result rows and columns in `execProcedureCall` (`pkg/engine/sqlexec_procs.go`).
  - Added end-to-end driver integration test in `pkg/wire/pgx_integration_test.go` (`TestDriverIntegration_PGX_TSQLStoredProcedure`).
- **T-SQL `STRING_SPLIT` Table-Valued Function & Query Resolution Compatibility (`pkg/engine`)**:
  - Implemented official Microsoft T-SQL `STRING_SPLIT(string, separator [, enable_ordinal])` table-valued function in `pkg/engine/sqlexec_string_split.go`.
  - Added full support for direct invocation (`SELECT value [, ordinal] FROM STRING_SPLIT(...) [AS alias]`), national string literals (`N'...'`), session variables (`@var`), `WHERE` filtering, `ORDER BY`, `DISTINCT`, aggregate `COUNT(*)`, and standard SQL pagination (`LIMIT` / `OFFSET` and T-SQL `OFFSET ... ROWS FETCH NEXT ... ROWS ONLY`).
  - Added seamless subquery integration (`WHERE col IN (SELECT value FROM STRING_SPLIT(@ids, ','))`) via session-aware subquery resolution (`resolveSubqueriesWithSession`).
  - Added full `CROSS APPLY STRING_SPLIT(col, ',')` and `OUTER APPLY` support across joined table rows.
  - Added comprehensive test suites in `pkg/engine/sqlexec_string_split_test.go` verifying basic splits, custom delimiters, ordinal tracking, subquery evaluation, and `CROSS APPLY` joins.

---

## [0.20.0]

### Fixed
- **DBeaver Table Introspection & Sizing Compatibility across PostgreSQL and TDS (`pkg/engine`, `pkg/wire/tds`)**:
  - Fixed infinite query polling loop in DBeaver SQL Server connections caused by mismatched table size and row count projection columns. DBeaver issues `SELECT t.name, p.rows, SUM(a.total_pages) * 8 AS totalSize, SUM(a.used_pages) * 8 AS usedSize FROM sys.tables t ... WHERE t.schema_id = 1 AND t.object_id = <id> GROUP BY t.name, p.rows`; updated `execDbGateMSSQLRowCountSelect` to project `name`, `rows`, `totalSize`, and `usedSize` matching the requested `object_id`.
  - Fixed empty table hierarchy in DBeaver PostgreSQL connections where table introspection queries filtered on `pg_class.relnamespace` (`WHERE c.relnamespace=2201` for `dbo` or `2200` for `public`). Updated `execHeidiSQLClassSelect` to emit metadata across both schemas and execute whereClause projection filtering.
  - Added support for PostgreSQL system catalogs queried by DBeaver, including `pg_conversion`, `pg_shdescription`, `pg_tablespace`, and `pg_collation`.
### Added
- **Transactional Outbox Broker Dispatcher & Lossless Event Streaming (`pkg/cdc`, `pkg/config`, `pkg/api`, `cmd/server`)**:
  - Implemented `OutboxDispatcher` (`pkg/cdc/outbox.go`) subscribing to transaction-committed CDC event streams and reliably dispatching messages to external message brokers.
  - Implemented normalized `OutboxMessage` formatting supporting both general CDC table mutation streaming (topic prefix `lionsql.<table_name>`) and dedicated outbox tables (`outbox` / `_outbox`) extracting `topic`, `payload`, `key`, and `headers`.
  - Added at-least-once delivery guarantees with atomic checkpoint persistence (`outbox_checkpoint.json`, Golden Rules 1 & 5) tracking `last_ack_lsn` and resuming from last acknowledged LSN upon server restarts.
  - Implemented exponential backoff retry loop (`MaxRetries`, `InitialBackoff`, `MaxBackoff`) and cooperative cancellation.
  - Built-in pluggable message broker sinks (`pkg/cdc/outbox_sinks.go`):
    - `MemorySink`: Thread-safe in-memory sink for embedded streaming and hermetic testing.
    - `WebhookSink`: HTTP POST webhook forwarding with custom headers and authorization tokens.
    - `KafkaRESTSink`: Confluent / Strimzi / Upstash Kafka REST Proxy forwarding (`/topics/{topic}`).
    - `RabbitMQHTTPSink`: RabbitMQ Management HTTP API publishing (`/api/exchanges/{vhost}/{exchange}/publish`).
  - Added REST observability endpoint `GET /api/cdc/outbox/status` reporting live dispatch metrics (`dispatched_count`, `failed_count`, `retried_count`, `last_ack_lsn`, `sink_count`, `active`).
  - Added CLI flags (`-outbox`, `-outbox-table`, `-outbox-topic-prefix`, `-outbox-webhook`, `-outbox-kafka`, `-outbox-rabbitmq`) and JSON configuration (`cfg.Outbox`).
  - Added comprehensive unit and integration tests across all sinks, dedicated outbox tables, retries, checkpointing, and REST endpoints (`pkg/cdc/outbox_test.go`, `pkg/api/outbox_api_test.go`).
- **PostgreSQL Server-Side Cursors & Extended Query Portal Batching (`pkg/engine`, `pkg/wire`)**:
  - Implemented full SQL-level server-side cursors in `pkg/engine`: `DECLARE <name> [SCROLL|NO SCROLL] [BINARY] CURSOR [{WITH|WITHOUT} HOLD] FOR <query>`, `FETCH [direction] [count] [FROM|IN] <name>`, `MOVE [direction] [count] [FROM|IN] <name>`, `CLOSE <name>`, and `CLOSE ALL`.
  - Added directional positioning for `FETCH` and `MOVE`: `NEXT`, `PRIOR`, `FIRST`, `LAST`, `ALL`, `FORWARD`, `BACKWARD`, `ABSOLUTE <n>`, `RELATIVE <n>`, and count-based chunking.
  - Enforced strict PostgreSQL transaction boundary semantics: standard (without hold) cursors are destroyed on `COMMIT`; `WITH HOLD` cursors persist across `COMMIT`; all cursors are immediately destroyed on `ROLLBACK`.
  - Implemented Extended Query Protocol portal batching in `pkg/wire`: parses `maxRows int32` from `Execute ('E')` payloads, streams up to `maxRows` tuples per batch, emits `MsgPortalSuspended ('s')` when rows remain, and emits standard `MsgCommandComplete ('C')` (`SELECT <total>` / `FETCH <count>`) upon completion.
  - Added comprehensive test suites in `pkg/engine/sqlexec_cursor_test.go` (`TestServerSideCursor_DeclareFetchMoveClose`, `TestServerSideCursor_TransactionHoldAndRollback`) and `pkg/wire/server_test.go` (`TestPGWire_ServerSideSQLCursor`, `TestPGWire_ExtendedQueryPortalBatching`).
- **Tolerant Virtual No-Op `USE <database>` Statement & Dynamic Session Database Synchronization (`pkg/engine`, `pkg/wire/tds`, `pkg/proc/runtime`)**:
  - Implemented tolerant virtual no-op acceptance for `USE <database>` statements (`USE master`, `USE [SalesDB]`, `USE "Analytics_DB"`, etc.) without syntax errors or multi-database catalog multiplexing overhead, preserving Instance-Level Isolation (Process per Database).
  - Added session database context tracking in `ClientSession.Database` and `ClientSession.Vars["current_database"]` / `["db_name"]`. Standard sessions default to `"postgres"`, while TDS sessions default to `"master"`.
  - Seamlessly synchronized scalar functions `DB_NAME()`, `CURRENT_DATABASE()`, `DB_ID()`, and `ORIGINAL_DB_NAME()` across table-less scalar SQL executions, VDBE virtual machine procedure runs (`OpCallBuiltin`), and `ClientSession` state.
  - Implemented official TDS `TokenEnvChange (0xE3)` (`EnvChangeDatabase`) token emission upon executing `USE <database>` over TDS connections, fully satisfying SSMS, DBeaver, and legacy MSSQL migration script requirements.
  - Added regression test suites in `pkg/engine/coordinator_test.go` (`TestTolerantUseDatabase`) and `pkg/wire/tds/server_test.go` (`TestTDS_TolerantUseDatabase`).
- **Always On Style Automatic Failover & Leader Election (`pkg/replication`, `cmd/server`, `pkg/config`, `pkg/ui`)**:
  - Implemented Always On style automated leader election and failover coordinator (`pkg/replication/failover.go`) with highest-LSN precedence, guaranteeing zero data loss.
  - Implemented monotonic term tracking (`term int64`) across nodes, leader announcements (`POST /api/replication/leader`), and peer voting (`POST /api/replication/vote`).
  - Added primary split-brain prevention (fencing): primary node immediately steps down to read-only replica upon detecting a higher term announcement or votes.
  - Added primary heartbeat timeout detection in secondary replicas (`ReplicationClient.LastHeartbeatTime()`) with automatic election triggering upon primary failure.
  - Added CLI flags and configuration support: `-auto-failover`, `-peers`, `-self-url`, `-heartbeat-timeout-ms`, and `-election-timeout-ms`.
  - Updated embedded Web Studio (`pkg/ui/dashboard.html`) to display cluster term and auto-failover topology state.
  - Added comprehensive unit and integration tests in `pkg/replication/failover_test.go` covering LSN precedence, split-brain prevention, quorum voting, and end-to-end auto-failover.
- **Declarative Schema Migration Engine & `lionsql` Unified CLI Tool (`cmd/lionsql`, `pkg/migrate`, `cmd/server`)**:
  - Implemented declarative database schema migration package `pkg/migrate` with automatic `_migrations` tracking table.
  - Implemented `lionsql` unified command-line executable (`cmd/lionsql`, `bin/lionsql`):
    - `lionsql migrate new <name>`: generates timestamped UTC migration pairs (`YYYYMMDDHHMMSS_<name>.up.sql` and `.down.sql`) with collision avoidance.
    - `lionsql migrate up`: executes pending migrations sequentially with atomic duration tracking and records applied versions into `_migrations`.
    - `lionsql migrate down`: rolls back applied migrations using `.down.sql` scripts and updates `_migrations`.
    - `lionsql migrate status`: displays a clean tabular view of migration versions, names, applied status, timestamps, and execution durations.
    - `lionsql sql "<query>"`: executes ad-hoc SQL statements headless directly against the embedded database engine and prints aligned tabular results.
    - `lionsql version` & `lionsql help`: displays database engine metadata, wire protocols, storage backends, and command syntax.
  - Added dual parity in `cmd/server/main.go` so `./bin/server migrate ...` and `./bin/lionsql migrate ...` operate with identical subcommands and flags.
  - Added unit and CLI lifecycle integration tests in `pkg/migrate/migrate_test.go` and `cmd/lionsql/main_test.go`.
- **Built-in Google & GitHub OAuth2 Social Login and Automatic User Provisioning (`pkg/api`, `pkg/auth`, `pkg/config`, `pkg/ui`)**:
  - Implemented standard OAuth2 authorization and token exchange for Google and GitHub identity providers with zero external dependencies (`pkg/api/oauth.go`, `handlers_oauth.go`).
  - Added REST endpoints: `GET /api/auth/oauth2/providers` (list active providers), `GET /api/auth/oauth2/url` (generate auth redirect URL with CSRF state), `POST /api/auth/oauth2/callback` (SPA / REST client exchange), and `GET /api/auth/oauth2/callback` (browser popup redirect with localStorage synchronization and `postMessage` event dispatching).
  - Implemented automatic superuser provisioning and account linking in `AuthService` (`ProvisionOAuthUser`): automatically provisions new accounts or links existing users by email or provider UID, issuing valid signed HS256 JWT tokens.
  - Added configuration support via `lionsql.json`, environment variables (`LIONSQL_OAUTH_GOOGLE_*`, `LIONSQL_OAUTH_GITHUB_*`), and administrative runtime management endpoints (`GET /api/settings/oauth2`, `PUT /api/settings/oauth2`) with automatic secret masking (`••••••••`).
  - Enhanced embedded Web Studio (`pkg/ui/dashboard.html`) login modal with Google and GitHub social login buttons and popup completion handlers.
  - Added comprehensive hermetic unit tests with mock OAuth2 servers in `pkg/api/oauth_test.go` and `pkg/auth/auth_test.go`.
- **Replica Node Zero-Allocation Read-Only Transaction Fast-Path (`pkg/engine`, `pkg/storage/memengine`)**:
  - Wired dynamic `IsReadOnlyFn` detection into `ClientSession`, automatically binding all sessions on secondary replicas to strict read-only transactions (`storage.TxOptions{ReadOnly: true}`).
  - Completely eliminated write-set buffers (`local`, `deleted`, `changes`, `savepoints`) and OCC base version tracking maps (`baseVers`) on read-only transactions, reducing memory allocations and GC overhead on high-frequency `SELECT` workloads.
  - Optimized `memengine` read operations (`Get`, `GetRow`, `Scan`, `IndexScan`, `ScanIndexOnly`, `ScanPartitions`) to bypass local change/delete map lookups and avoid cloning row data when `tx.opts.ReadOnly` is active.
  - Added test coverage in `pkg/engine/coordinator_test.go` (`TestReplicaSessionZeroAllocationFastPath`).
- **Embedded Web Studio HA Replication Monitoring & Promotion Dashboard (`pkg/ui`)**:
  - Implemented high-availability replication monitoring in embedded Web Studio (`:8090/_/`) with dedicated sidebar navigation and real-time status card (`view-replication`).
  - Added topology visualization displaying cluster role (`PRIMARY` / `REPLICA` / `STANDALONE`), active engine LSN offset, read/write transaction mode, and connected stream consumers.
  - Implemented connected secondary replica monitoring table detailing node ID, remote client address, streaming state (`STREAMING`, `CATCHING_UP`, `DISCONNECTED`), acked LSN, and physical replication lag.
  - Provided interactive failover promotion interface with confirmation modal dispatching `POST /api/replication/promote` to instantly promote secondary replicas to authoritative read-write primary.
  - Added 3-second auto-refresh polling loop with active view lifecycle management and graceful fallback for standalone instances.
  - Added unit test coverage in `pkg/ui/embed_test.go` (`TestReplicationMonitoringElements`).
- **MCV (Most Common Values) Skew List Statistics & Dual-Distribution Modeling (`C-7`) (`pkg/planner`)**:
  - Implemented `MCVItem` model and automatic top-frequent values extraction (`MaxMCVCount = 20`, frequency $\ge 1\%$ or $> 1.2\times$ average uniform frequency) in `BuildColumnStats` (`pkg/planner/stats.go`).
  - Decoupled selectivity estimation into an exact-match MCV phase and an equi-depth histogram interpolation phase on the non-MCV tail for `=`, `!=`, `IN`, `BETWEEN`, and range inequalities (`<`, `<=`, `>`, `>=`), resolving up to 10~100x cardinality estimation errors on non-uniformly distributed columns.
  - Ensured seamless persistence and deserialization of `MCVList` in `cbo_stats.json`.
  - Added comprehensive test coverage in `pkg/planner/stats_test.go` covering categorical skew, numerical skew with range queries, uniform distributions, single-value columns, and JSON roundtrip serialization.
- **Multi-Column Extended Statistics & Functional Dependency Modeling (`C-5`) (`pkg/planner`, `pkg/catalog`, `pkg/engine`)**:
  - Implemented `MultiColumnStats` and multi-column NDV collection in `pkg/planner/stats.go`, capturing joint column distributions to eliminate the Attribute Value Independence (AVI) cardinality underestimation on correlated predicates.
  - Implemented `ComputeFunctionalDependency` calculating dependency degree ($dep \in [0.0, 1.0]$) from multi-column NDV and single-column NDVs, bounding estimation between joint dependency and independent multiplication.
  - Integrated multi-column selectivity calculation in `EstimateCompoundSelectivity` and `EstimateExprSelectivity` (`flattenAndExpr`, `estimateAndConjunctsSelectivity`).
  - Added T-SQL DDL syntax support for `CREATE STATISTICS stat_name ON table_name (col1, col2, ...)` and `DROP STATISTICS` (`pkg/engine`, `pkg/catalog`).
  - Automatically analyzes and collects multi-column statistics for composite secondary indexes and registered statistic definitions during `ANALYZE TABLE`.
  - Added unit and integration tests in `pkg/planner/stats_test.go`, `pkg/catalog/catalog_test.go`, and `pkg/api/sqlexec_test.go`.
- **Selinger Dynamic Programming Join Order Optimization for $N > 4$ Tables (`B-4`) (`pkg/planner`)**:
  - Implemented `optimizeJoinOrderDP` using Selinger dynamic programming with subset bitmask state spaces (`1 << n`) and $O(1)$ flat-slice memoization, replacing exponential $O(N!)$ permutation generation.
  - Implemented primary connected pass pruning Cartesian cross products by validating join equality predicates against accumulated relation sets, with secondary fallback pass for queries with disconnected components.
  - Enforced bounded state space ($n \le 12$, Golden Rules 21 & 23) ensuring constant sub-millisecond CBO planning times on complex multi-table queries.
  - Added unit test coverage for 6-table and 8-table chain joins in `TestCBOJoinOrderOptimization_SelingerDP_LargeChain` and `TestCBOJoinOrderOptimization_SelingerDP_EightTables` (`pkg/planner/cbo_join_test.go`).
- **SSMS (SQL Server Management Studio) Object Explorer Virtual Catalogs & DMVs (`pkg/engine`)**:
  - Implemented SQL Server management catalog and DMV views required for SSMS Object Explorer navigation: `sys.configurations`, `sys.dm_exec_sessions`, `sys.dm_exec_connections`, `sys.database_principals`, `sys.server_principals`, `sys.dm_os_sys_info`, `sys.endpoints`, `sys.database_files`, and `sys.master_files`.
  - Added support for `sys.all_objects`, `sys.all_columns`, and `sys.all_views` with routine metadata integration.
  - Enriched `sys.databases` with database properties (`compatibility_level`, `collation_name`, `snapshot_isolation_state`, `recovery_model`, `page_verify_option`).
  - Added test coverage in `TestCoordinator_SSMS_VirtualCatalogQueries` (`pkg/engine/coordinator_test.go`).
- **Decoupled CDC (Change Data Capture) Event Streaming Framework (`pkg/cdc`, `pkg/api`, `cmd/server`)**:
  - Implemented decoupled CDC event model (`ChangeEvent`) and real-time streaming coordinator (`Streamer`) with bounded ring-buffer historical replay (Golden Rule 23) and non-blocking backpressure fan-out (Golden Rule 29).
  - Added HTTP streaming endpoint `GET /api/cdc/stream` supporting real-time Newline-Delimited JSON (NDJSON) and Server-Sent Events (SSE) with keep-alive heartbeat pings and table filtering (`?table=<name>&from_lsn=<lsn>`).
  - Added `AddWALHook` multiplexing across both In-Memory OCC (`memengine`) and WiredTiger (`wt_engine`, `wt_stub`) backends to synchronously hook storage commit boundaries.
  - Authored comprehensive integration guide and Python DuckDB micro-batch streaming recipe in `doc/CDC_DUCKDB_INTEGRATION.md`.
  - Added unit test coverage in `pkg/cdc/streamer_test.go` covering event conversion, ring-buffer replay, table filtering, and HTTP NDJSON streaming.
- **Asynchronous Auto-Analyze Background Statistics Daemon (`D-8`) (`pkg/engine`, `pkg/catalog`, `pkg/storage`)**:
  - Implemented `AutoAnalyzer` (`pkg/engine/auto_analyze.go`) tracking per-table mutation volumes via `AddWALHook` commit listeners.
  - Automatically triggers background parallel statistics analysis (`coordinator.AnalyzeTable`) when dirty row count crosses dynamic threshold (`min_threshold + base_rows * scale_factor`), keeping CBO column histograms fresh.
  - Ensured lock hierarchy immunity (Golden Rule 10) by keeping the transaction commit hot-path non-blocking and executing all catalog and storage inspections asynchronously in debounced background goroutines.
  - Added unit tests in `pkg/engine/auto_analyze_test.go` verifying threshold triggering, WAL hook listener, and atomic dirty counter resets.
- **Storage ➔ Wire Zero-Copy Direct Serialization (`P-3`) (`pkg/wire`, `pkg/wire/tds`)**:
  - Implemented `WriteNBCRowDirect` in TDS wire protocol emitting `TokenNBCRow` (0xD2) and null bitmaps directly into the network serialization buffer, eliminating per-row intermediate `[]any` slice allocations and buffer cloning.
  - Implemented single `scratchVals []any` allocation per result set outside row iteration in `executeRPCAndRespond` and `executeQueryAndRespond` (`pkg/wire/tds/server.go`).
  - Pre-allocated `scratchRowBytes [][]byte` outside the streaming loop in PostgreSQL Wire protocol `writeExecutionResult` and `runAndWriteQueryWithFormats` (`pkg/wire/server.go`), eliminating per-row heap allocations on the critical network streaming path.
- **T-SQL Core System Built-in Functions & Identity Tracking (`pkg/proc`, `pkg/engine`)**:
  - Implemented T-SQL system functions: `ISNUMERIC(expr)`, `CHARINDEX(pattern, str [, start])`, `PATINDEX(pattern, str)`, `STUFF(expr, start, len, replace)`, `IDENT_CURRENT('tableName')`, `COLUMNPROPERTY(id, col, prop)` (supporting `IsIdentity`, `AllowsNull`, `Precision`, `Scale`, `IsComputed`), and `SCOPE_IDENTITY()`.
  - Added per-table identity state tracking (`SetTableLastIdentity`, `GetTableLastIdentity`) in `Coordinator`.
  - Fixed session variable parameter substitution in `sqlexec.go` and `sqlexec_procs.go` to prevent single-at user variables from colliding with double-at system variables (`@@IDENTITY`).
  - Added tests across Go driver integration tests (`TestDriverIntegration_TSQLFunctions`), Python `pymssql` driver tests, and session identity tests (`TestSQLExecutor_ErrorAndIdentityInsert`).
- **TDS PLP (Partially Length-Prefixed) LOB Chunk Streaming (`pkg/wire/tds`)**:
  - Implemented [MS-TDS] 2.2.5.2 Partially Length-Prefixed (PLP) LOB stream encoding for `VARCHAR(MAX)`, `NVARCHAR(MAX)`, and `VARBINARY(MAX)` (> 8,000 bytes) payloads.
  - Configured `ColMetaData` to signal `0xFFFF` (65535) max length for unbounded LOB types.
  - Implemented `writePLPValue` streaming 8-byte Little-Endian total payload length, chunk headers (up to 8,000 bytes per chunk with 4-byte LE lengths), and 4-byte zero terminal chunk (`0x00000000`).
  - Added PLP 8-byte `0xFFFFFFFFFFFFFFFF` NULL value serialization across `TypeVarChar`, `TypeNVarChar`, and `TypeBigVarBin`.
  - Added unit test `TestTypePLP_LOBEncoding` (`token_test.go`), official Go driver integration test `TestDriverIntegration_PLP_LOBStreaming` (12,000 bytes), and Python `pymssql` driver verification (10,000 bytes).
- **TDS 7.3 DATE, TIME, DATETIME2, DATETIMEOFFSET, and UNIQUEIDENTIFIER Binary Serialization (`pkg/wire/tds`)**:
  - Implemented complete SQL Server 2008 / TDS 7.3 wire compatibility for `DATE` (`0x28` / `TypeDateN`), `TIME` (`0x29` / `TypeTimeN`), `DATETIME2` (`0x2A` / `TypeDateTime2N`), `DATETIMEOFFSET` (`0x2B` / `TypeDateTimeOffsetN`), and `UNIQUEIDENTIFIER` (`0x24` / `TypeGuid`).
  - Serialized `DATE` values as 3-byte unsigned integers (Little-Endian days since `0001-01-01`) compliant with [MS-TDS] 2.2.5.5.1.2 without trailing metadata.
  - Serialized `TIME` values with scale specifier (0..7) and 3 to 5 bytes fractional seconds ticks since midnight according to [MS-TDS] 2.2.5.5.1.4.
  - Serialized `DATETIME2` values with scale specifier (0..7) and combined fractional seconds ticks since midnight followed by 3-byte Gregorian date in Little-Endian according to [MS-TDS] 2.2.5.5.1.5.
  - Serialized `DATETIMEOFFSET` values with scale specifier (0..7), UTC `DATETIME2` payload, and 2-byte signed Little-Endian timezone offset in minutes according to [MS-TDS] 2.2.5.5.1.6.
  - Implemented Windows GUID Mixed-Endian byte-swapping for `UNIQUEIDENTIFIER` (Little-Endian for Data1, Data2, and Data3, Big-Endian for Data4) ensuring zero data corruption when communicating with standard ADO.NET and Go MSSQL drivers.
  - Enhanced column inference in `inferColumnInfos` to accurately detect DATE, TIME, DATETIME2, DATETIMEOFFSET, and UUID columns from result sets while preserving standard sys table DATETIME semantics (`create_date`, `modify_date`).
  - Added unit tests in `pkg/wire/tds/token_test.go` and official driver integration tests in `pkg/wire/tds/driver_integration_test.go` verifying binary decoding using `github.com/microsoft/go-mssqldb` (`mssql.UniqueIdentifier` and `time.Time`).
- **External Multi-Language Client Driver E2E Integration Test Harness (`pkg/wire`, `pkg/wire/tds`)**:
  - Implemented hermetic, automated integration test suites validating external ecosystem client drivers: Python `psycopg3` (PostgreSQL Wire Protocol :5433) in `pkg/wire/driver_external_test.go` and Python `pymssql` (TDS Protocol :1433 / FreeTDS dblib) in `pkg/wire/tds/driver_external_test.go`.
  - Verified DDL table creation, CRUD operations, NULL value semantics, explicit transaction atomicity (`COMMIT` and `ROLLBACK`), and binary serialization of `DATE`, `TIME`, and `UNIQUEIDENTIFIER` into native Python types (`datetime.date`, `datetime.time`, `uuid.UUID`).
  - Fixed unsolicited `TokenInfo` emission on regular DDL queries in `pkg/wire/tds/server.go`, ensuring FreeTDS dblib and `pymssql` do not treat informational tokens as database errors.
  - Employed `uv run` isolated ephemeral sandboxing with automatic fallback/skipping when `uv` is unavailable (`exec.LookPath`), preserving deterministic, flakeless test execution (Golden Rule 17).

### Removed
- **Redundant In-Memory MVCC Vacuum & Shared-Memory Arrow Snapshot Backlog Pruning**:
  - Removed in-memory OCC background vacuum worker proposal from engineering backlogs. LionSQL's in-memory OCC engine commits mutations atomically via version swaps and discards aborted workspaces without accumulating multi-version dead tuple chains, rendering background vacuum worker threads redundant (YAGNI, Golden Rule 15).
  - Removed POSIX shared-memory (`/dev/shm`, `mmap`) Apache Arrow IPC table snapshot proposal. Serializing entire tables into Arrow IPC files incurs high CPU/memory scan overhead and OS portability friction; unified analytical ingestion (DuckDB, external brokers) behind the transaction-atomic CDC / WAL streaming pipeline.
  - Documented architectural rationale and spec-out criteria in `notes/ENGINEERING_CONTEXT.md` (Invariants 7 and 8).

---

## [0.19.0]

### Changed
- **Documentation Architecture Streamlining & Single Source of Truth (SSOT) Consolidation**:
  - Consolidated macro release roadmap into single source of truth at `ROADMAP.md` and removed duplicate `ROADMAP.ko.md`.
  - Consolidated engineering backlog into `TODO.ko.md` and deleted redundant `notes/REFACTORING_AND_ROADMAP.md`.
  - Synchronized verified Phase 5 achievements across all roadmaps and updated documentation index references in `GEMINI.md`, `GEMINI.ko.md`, `notes/README.md`, `README.md`, and `doc/REFERENCE_MANUAL.ko.md`.
### Fixed
- **Table-Qualified Wildcard Projections in Volcano Execution Engine (`pkg/execution`)**:
  - Fixed an issue where GUI database managers (such as Beekeeper Studio and DbGate) received null column values when browsing table contents.
  - GUI clients frequently generate table-qualified wildcard projections, such as `SELECT "basetbl".* FROM "public"."users" "basetbl" LIMIT 50 OFFSET 0` (PostgreSQL) or `SELECT TOP 50 [dbo].[users].* FROM [dbo].[users]` / `SELECT TOP 50 [t].* FROM [dbo].[users] [t]` (SQL Server TDS).
  - Enhanced `ProjectionIterator` in `pkg/execution/project.go` to recognize both unqualified (`*`) and table-qualified wildcards (`.*`, `alias.*`, `schema.table.*`).
  - Switched column alias extraction from `strings.Index` to `strings.LastIndex` to cleanly strip multi-part database and schema prefixes (e.g. `[dbo].[users].[col]`).
  - Added comprehensive regression tests across `pkg/engine/coordinator_test.go`, `pkg/wire/server_test.go`, and `pkg/wire/tds/driver_integration_test.go`.
- **Graceful Shutdown Active Connection Teardown & Bounded Teardown (`cmd/server`, `pkg/wire`, `pkg/wire/tds`)**:
  - Fixed an issue where graceful shutdown hung or took a long time when GUI clients (such as DbGate, Beekeeper) held idle TCP connections open.
  - TDS (`pkg/wire/tds/server.go`) was waiting indefinitely on `sync.WaitGroup` because listener closure alone did not unblock clients blocked in read loops.
  - Implemented active connection tracking across both TDS and PGWire listeners, closing active client sockets upon server teardown so reading goroutines unblock immediately.
  - Enforced a strict 1.5-second bounded shutdown deadline in `cmd/server/main.go` adhering to Golden Rule 4.
  - Added regression test `TestTDS_GracefulCloseWithActiveConnections` in `pkg/wire/tds/server_test.go`.
- **WiredTiger Cursor EOF Wrap-Around Prevention & Scan Latches (`pkg/storage/wiredtiger`, `pkg/execution`)**:
  - Fixed an infinite loop / loading hang when browsing tables in GUI database clients (Beekeeper Studio, DbGate) across both PostgreSQL and SQL Server wire protocols.
  - In WiredTiger C API, calling `cursor->next()` after reaching EOF (`WT_NOTFOUND`) wraps around and repositions the cursor back to the first row.
  - In vectorized chunk iteration (`NextChunk`), tables with fewer than 1024 rows returned the first batch successfully, but subsequent chunk pulls invoked `cursor.Next()`, re-scanning the table indefinitely and locking up `SortIterator`, `AggregateIterator`, and query execution.
  - Added an explicit `eof` boolean latch to `WTCursor` (`pkg/storage/wiredtiger/wt_engine.go`) as well as `SeqScanIterator` and `IndexScanIterator` (`pkg/execution/scan.go`), ensuring cursors permanently return `false` / `io.EOF` once depleted.
  - Added unit test `TestWiredTiger_CursorNextEOFNoWrapAround` and coordinator test `TestWiredTiger_Coordinator_DbGateTableQuery` in `pkg/storage/wiredtiger/wt_engine_test.go`, plus DbGate query regression tests in `pkg/engine/coordinator_test.go` and `pkg/wire/tds/driver_integration_test.go`.

### Added
- **Vectorized Chunk Iterator & Batch Volcano Execution (`P-4`) (`pkg/execution`, `pkg/engine`)**:
  - Implemented `Chunk` (preallocated slice of `Tuple`, `DefaultChunkSize = 1024`, `MinChunkSize = 64`) and `ChunkedIterator` interface with `NextChunk(ctx context.Context, dest *Chunk) error` in `pkg/execution/chunk.go`.
  - Implemented `PullChunk(ctx, it, dest, maxChunkSize)` providing fast-path zero-virtual-dispatch chunk pulling when child implements `ChunkedIterator`, with fallback buffering loop when child implements standard `Iterator`.
  - Upgraded core relational operators to vectorized chunk streaming:
    - `SeqScanIterator`: Ingests tuples directly into chunk buffers (`bufChunk`), eliminating per-tuple interface dispatch and supporting raw lazy tuple batching.
    - `IndexScanIterator`: Buffers index traversal hits into chunks.
    - `FilterIterator`: Evaluates WHERE/HAVING predicates in a vectorized inner loop over input chunks (`inChunk`), filtering batches directly into output chunks (`outChunk`).
    - `ProjectionIterator`: Projects expressions in a vectorized loop over input chunks (`inChunk`) into destination chunks (`outChunk`).
    - `LimitIterator`: Employs cursor index tracking (`inIdx`) over child chunks to guarantee precise LIMIT and OFFSET evaluation while strictly preserving Volcano short-circuiting.
    - `AggregateIterator`: Drains child relations in 1,024-tuple chunks into group accumulators (`groupAccumulator`) during `Open`, and emits materialized groups in chunks.
    - `SortIterator`: Materializes child records in batches during `Open`, spills runs, and emits sorted tuples (both in-memory quicksort and external merge min-heap) in chunks.
    - `HashJoinIterator`: Vectorizes right-side build phase ingestion and outer probe iteration via `pullLeft` and `NextChunk`.
    - `IndexNestedLoopJoinIterator`: Vectorizes outer relation pulling via `pullOuter` and streams joined tuples in chunks.
    - `pkg/engine/sqlexec_select.go`: Drains execution plan in 1,024-tuple batches via `execution.PullChunk`, reducing CPU loop overhead and context cancellation checking by over 99%.
  - Maintained 100% transparent backward compatibility: all operators retain standard `Next(ctx context.Context) (Tuple, error)` serving transparently from internal chunk buffers.
  - Added comprehensive unit tests and benchmarks in `pkg/execution/execution_test.go` (`TestVectorizedChunk_PipelineStreaming`, `TestVectorizedChunk_Aggregation`, `BenchmarkVectorizedChunkVsRowByRow`).
- **Binary Tuple Lazy Decoding & Covering Index Non-Key Column Support (`P-2`) (`pkg/storage`, `pkg/execution`, `pkg/planner`, `pkg/proc`, `pkg/engine`)**:
  - Implemented `SkipTupleColumn` in `pkg/storage/tuple.go` enabling zero-allocation forward navigation through binary tuple columns without allocating string or heap buffers.
  - Implemented `DecodeTupleSelected(schema, data, selectedCols)` and `LazyTuple` on-demand column decoding in `pkg/storage/tuple.go`, caching column offsets on forward scans to support out-of-order random column access in $O(1)$ time.
  - Added `storage.RawTupleCursor` interface and wired `SeqScanIterator` and `IndexScanIterator` to construct `Tuple` with `LazyTuple`, allowing `FilterIterator` (WHERE predicate) to decode only predicate columns while completely bypassing decoding and heap allocations for rejected rows.
  - Implemented covering index syntax `CREATE INDEX ... INCLUDE (col1, col2, ...)` across `pkg/proc/parser.go`, `pkg/proc/ast.go`, and `pkg/engine/sqlexec_ddl.go`.
  - Added `IncludeCols` to `storage.IndexSchema` and extended `SkipList` / `IndexData` in `pkg/storage/memengine` to store non-key covering values (`IndexItem` / `SkipListEntry.IncludeValues`).
  - Extended CBO index-covering detection in `pkg/planner/planner.go` (`isCovering`) and `memengine.IndexOnlyScan` to resolve included non-key columns directly from the index payload without touching table heap storage.
  - Added comprehensive test suites verifying selective decoding, random access, out-of-order resolution, and covering index execution across `pkg/storage/tuple_test.go`, `pkg/planner/planner_test.go`, `pkg/execution/execution_test.go`, `pkg/proc/sqlparser_test.go`, and `pkg/engine/coordinator_test.go`.
- **TDS NBCROW Row Compression Token (`0xD2`) (`pkg/wire/tds`)**:
  - Implemented `BuildNBCRow(cols []ColumnInfo, values []any)` in `pkg/wire/tds/token.go` compliant with [MS-TDS] 2.2.7.13 NBCROW specification.
  - Added null bitmap header (`ceil(N / 8)` bytes) preceding row column data, setting bit $k$ ($k/8, k\%8$) to 1 for NULL columns and eliminating all payload bytes (0-byte encoding) for NULL fields.
  - Refactored `writeColumnValue` helper in `token.go` to unify non-NULL value serialization across `BuildRow` and `BuildNBCRow` with zero duplication.
  - Integrated dynamic row format negotiation in `pkg/wire/tds/server.go`: tracking negotiated TDS version (`sess.TDSVersion >= 0x73000000`) and automatically emitting `TokenNBCRow` (`0xD2`) when rows contain NULL values (`sess.buildRow`), retaining `TokenRow` (`0xD1`) for all-non-NULL rows.
  - Added comprehensive unit tests in `pkg/wire/tds/token_test.go` and `server_test.go` verifying single/multi-column null bitmaps, multi-byte bitmaps (10+ columns), and raw packet emission.
  - Added official client integration test in `pkg/wire/tds/driver_integration_test.go` verifying `go-mssqldb` scanning NULL values into `sql.NullString` and `sql.NullInt64`.
- **Fast-Path SQL Fingerprinting & Simple PK Lookup Storage Bypass (`P-5`) (`pkg/engine`, `pkg/storage`)**:
  - Implemented ultra-fast SQL template recognition and 64-bit FNV-1a fingerprint hashing in `pkg/engine/pk_bypass.go`.
  - Added zero-overhead bypass path routing simple single-PK point lookups (`SELECT ... FROM tbl WHERE id = ?`) directly to storage engine index lookup (`tx.Get`), bypassing regular Pratt parser, AST allocations, CBO planner, and VDBE bytecode compilation.
  - Added bounded plan cache `pkBypassCache` capped at 2,048 entries with automatic schema version tracking and invalidation on DDL mutations (`InvalidatePKBypassCache`).
  - Added Prometheus metric `lionsql_pk_bypass_hits_total` to track bypass execution hits.
  - Comprehensive support for composite qualifiers (`[db]..[tbl]`), implicit and explicit table aliases, bracketed/quoted identifiers, reverse operands (`WHERE 1 = id`), and `LIMIT 1` / `TOP 1` clauses.
  - Added comprehensive test suite `pkg/engine/pk_bypass_test.go` verifying integer PK, string PK, transaction isolation, non-PK fallback, complex query fallback, and DDL cache invalidation.
- **Sort-Merge Join (SMJ) Operator & CBO Cost Model (`B-3`) (`pkg/execution`, `pkg/planner`, `pkg/engine`)**:
  - Implemented `MergeJoinIterator` in `pkg/execution/merge_join.go` providing $O(M+N)$ single-pass streaming joins with zero in-memory hash table overhead.
  - Implemented Mark & Restore buffer windowing on the right-side relation to handle N:M duplicate join keys and duplicate Cartesian products.
  - Full join type support: `INNER`, `LEFT`, `RIGHT`, `FULL`, `SEMI`, and `ANTI` joins with streaming NULL extension and SQL-compliant NULL key handling.
  - Added `NodeMergeJoin` (`"Merge Join"`) plan node, `MergeCond` AST modeling, and plan text formatting in `pkg/planner/planner.go`.
  - Added sort property (Interesting Orders) detection and cost formulas (zero sort cost for pre-sorted inputs, $N \log N$ for unsorted inputs) competing against Hash Join and Index Nested Loop Join.
  - Automatic `NewSortIterator` wrapping in `pkg/execution/builder.go` for child inputs when relations are not pre-sorted.
  - Added unit test suite in `pkg/execution/merge_join_test.go`, planner test suite in `pkg/planner/cbo_join_test.go`, and E2E query tests in `pkg/engine/coordinator_test.go`.
- **CBO Optimizer Hints Override for Index and Join Strategies (`D-9`) (`pkg/planner`, `pkg/proc`, `pkg/engine`)**:
  - Implemented T-SQL table hints parsing and enforcement: `WITH (INDEX(<name>))` for forcing specific index scan, `WITH (INDEX(0))` / `WITH (INDEX())` for forcing full table scan, and comma-separated hints (e.g. `WITH (NOLOCK, INDEX(...))`).
  - Implemented query hints: `OPTION (HASH JOIN)`, `OPTION (LOOP JOIN)`, and `OPTION (FORCE ORDER)` in `pkg/proc/parser.go` and `pkg/planner/planner.go`.
  - Implemented inline join hints: `INNER HASH JOIN`, `INNER LOOP JOIN`, `LEFT HASH JOIN`, `LEFT LOOP JOIN`, etc.
  - Added join permutation bypass in CBO planner when `FORCE ORDER` is specified to evaluate joins in the written query order.
  - Added direct routing in execution coordinator for queries containing table or query hints.
  - Added unit and integration test coverage in `pkg/planner/cbo_join_test.go` and `pkg/engine/coordinator_test.go`, and marked `D-9` complete in `TODO.ko.md` and `ROADMAP.md` / `ROADMAP.ko.md`.
- **CBO Boolean Tree & OR Selectivity Estimation (`pkg/planner`)**:
  - Implemented `TableStats.EstimateExprSelectivity()` to recursively evaluate AST expression trees for complex boolean filters.
  - Added same-column mutually exclusive equality OR summation ($P(A \cup B) = P(A) + P(B)$) and general independent OR union ($P(A \cup B) = P(A) + P(B) - P(A) \cdot P(B)$).
  - Added exact selectivity estimation for `NOT` expressions ($1.0 - P(A)$), `IN (...)` predicates based on NDV, and `BETWEEN` range quantile bucket interpolation.
  - Enhanced `TableStats.EstimateCompoundSelectivity()` to parse incoming filter strings into AST expressions with fallback to regex and heuristic estimators.
  - Added unit test suite `TestTableStats_BooleanTreeAndORSelectivity` in `pkg/planner/stats_test.go` and marked `C-6` as complete in `notes/REFACTORING_AND_ROADMAP.md`.
- **`FULL OUTER JOIN` & `RIGHT OUTER JOIN`, `COALESCE` / `ISNULL` Short-Circuiting, and Syntax Backlog Completion (`pkg/engine`, `pkg/proc`, `pkg/planner`, `pkg/execution`)**:
  - Implemented `FULL [OUTER] JOIN` and `RIGHT [OUTER] JOIN` in Volcano `HashJoinIterator`, tracking inner/build side matches and draining unmatched right-side tuples with `mergeNullsWithTuple()`.
  - Extended Pratt parser `parseGeneralSelect()` with `TokenFull` and `TokenRight` keywords, supporting optional `OUTER` and required `JOIN`.
  - Updated CBO planner to select `HashJoin` for `FULL` and `RIGHT` outer joins and enriched `EXPLAIN` plan output with `(Right)` and `(Full)`.
  - Added short-circuit lazy evaluation for `COALESCE` and `ISNULL` in `evalRowFunction()`, and fixed column name fallback to preserve NULL column values.
  - Prioritized parsed expression evaluation in `ProjectionIterator` to ensure aliased calculated expressions take precedence over input column shadowing.
  - Added comprehensive unit and integration tests in `pkg/proc/sqlparser_test.go` and `pkg/engine/coordinator_test.go`.
  - Marked all 7 items (`S-1` through `S-7`) in Section 4 of `notes/REFACTORING_AND_ROADMAP.md` as 100% complete.
- **`CROSS APPLY` / `OUTER APPLY` Joins, Local `#temp` Session Isolation, Table/Query Hints, and DML `OUTPUT` (`pkg/engine`, `pkg/proc`, `pkg/planner`)**:
  - Implemented `CROSS APPLY` and `OUTER APPLY` join execution engine in `Coordinator.execApplySelect()` (`pkg/engine/sqlexec_apply.go`), supporting correlated subquery lateral joins and table-valued functions (TVFs) with outer row parameter binding.
  - Added enterprise-grade session isolation for local temporary tables (`#temp_table`) via automatic name mangling (`__temp_<sessionID>_<tableName>`), multi-session collision prevention, identifier rewriting in `RewriteSessionTempTables()`, and safe lifecycle teardown hooks on connection close.
  - Implemented T-SQL table hints parsing and execution (`WITH (NOLOCK)` as a non-blocking OCC no-op) and query hints (`OPTION (RECOMPILE, MAXDOP n)`) with plan cache bypass.
  - Fully wired DML `OUTPUT` clauses (`INSERT ... OUTPUT INSERTED.*`, `UPDATE ... OUTPUT DELETED.*, INSERTED.*`, `DELETE ... OUTPUT DELETED.*`) through Pratt AST (`OutputCols`) and execution coordinator.
  - Added comprehensive test suites in `pkg/proc/sqlparser_test.go` and `pkg/engine/coordinator_test.go`.
- **`FROM` Derived Table Subqueries & `WHERE EXISTS` Correlated Predicates (`pkg/engine`, `pkg/proc`, `pkg/planner`, `pkg/execution`)**:
  - Implemented `FROM (SELECT ...) AS t` and `JOIN (SELECT ...) AS o ON ...` inline derived table subqueries in `Coordinator.resolveDerivedTables()`.
  - Added recursive derived table resolution, dynamic schema and data type inference, automatic materialization into isolated ephemeral tables (`#__dt_*`), and clean transaction lifecycle teardown.
  - Extended Pratt parser `TableRef` with `Subquery *GeneralSelectStmt` to model derived tables as first-class AST nodes in `parseGeneralSelect()`.
  - Verified `WHERE [NOT] EXISTS` correlated subqueries converting to SEMI and ANTI joins via `DecorrelateSubqueries` and Volcano `HashJoinIterator` / `IndexNestedLoopJoinIterator`, and uncorrelated EXISTS via `resolveSubqueries()`.
  - Added comprehensive test suites in `pkg/proc/sqlparser_test.go` and `pkg/engine/coordinator_test.go` covering nested derived tables, aggregations, joins, EXPLAIN, and correlated/uncorrelated EXISTS predicates.
- **`INSERT INTO ... SELECT` Batch DML Loading & Expression Evaluation Hardening (`pkg/engine`, `pkg/proc`, `pkg/execution`)**:
  - Implemented `INSERT INTO <table> [(cols...)] [OUTPUT ...] SELECT ...` batch DML loading in `Coordinator.execInsertSelect()`.
  - Added schema projection, explicit target column mapping, dynamic data type coercion via `ConvertValue()`, and automatic column count validation.
  - Implemented identity column auto-increment generation and `SET IDENTITY_INSERT <table> ON/OFF` enforcement on batch insert operations.
  - Fully integrated `ON CONFLICT (...) DO NOTHING / DO UPDATE` (with `EXCLUDED.<col>` evaluation) and `OUTPUT INSERTED.*` delta projection with `INSERT INTO ... SELECT`.
  - Supported inter-table batch copies across persistent tables, self-inserts, and session-scoped temporary tables (`#temp`).
  - Extended Pratt parser `GeneralInsertStmt` to represent `Select` query branches and updated parser methods `parseInsert` and `parseGeneralInsert` to consume `SELECT` cleanly.
  - Fixed expression evaluation in `pkg/execution/project.go` `ProjectionIterator` to parse arithmetic and general expressions (`+-*/%()><=!|&,`) rather than skipping them, enabling full evaluation of computed columns in Volcano select queries.
  - Added comprehensive unit tests in `pkg/proc/sqlparser_test.go` and `pkg/engine/coordinator_test.go` covering full table copies, filtered inserts, identity management, empty result sets, conflict updates, and output clauses.
- **Full Architecture Layering: SQL Execution Coordinator Separation (`pkg/engine`, `pkg/api`, `pkg/wire`, `pkg/wire/tds`)**:
  - Migrated the entire SQL execution orchestration subsystem (13 `sqlexec_*.go` files, ~14,150 lines) from `pkg/api` to `pkg/engine`: `sqlexec.go`, `sqlexec_auth.go`, `sqlexec_dbcc.go`, `sqlexec_ddl.go`, `sqlexec_dml.go`, `sqlexec_eval.go`, `sqlexec_explain.go`, `sqlexec_merge.go`, `sqlexec_pgcatalog.go`, `sqlexec_pivot.go`, `sqlexec_prepare.go`, `sqlexec_procs.go`, and `sqlexec_select.go`.
  - Converted execution receivers to `(s *Coordinator)` and deleted transitional `exec_stub.go`.
  - Added `ConvertValue` helper in `pkg/engine/query_utils.go` and deduplicated conversion logic across `handlers_procs.go` and `sqlexec_select.go`.
  - Completely eliminated `lionsql/pkg/api` imports from `pkg/wire/server.go` and `pkg/wire/tds/server.go`, establishing a strict unidirectional dependency graph (`wire` -> `engine`, `api` -> `engine`).
  - Added `pkg/engine/coordinator_test.go` verifying standalone DDL, DML, DQL, transaction commit/rollback, and cancellation with zero HTTP dependencies.
  - `engine.Coordinator` now solely owns sessions, session pool, metrics, slow/general query loggers, work_mem, and global temp table tracking; `api.Server` delegates to it and maintains 100% backward compatibility for HTTP/studio endpoints and tests.

---

## [0.18.0]

### Added
- **Leader/Follower Group Commit & Concurrency Hardening for memengine WAL (`pkg/storage/memengine`)**:
  - Under `FsyncAlways`, `WALWriter.Append` builds a single contiguous `[4-byte length | payload]` frame outside the lock, performs a single `write(2)` syscall under `mu`, and releases `mu` before syncing; the first waiter on `syncMu` becomes the sync leader and one `fsync` makes every frame written so far durable while followers return once covered. Lock order is `syncMu` -> `mu`.
  - Enforced strict monotonic LSN and causal row-version ordering (`appendWALFrameLocked` + `finishWALCommitLocked`): `Engine.walOrderMu` atomically pairs `nextLSN.Add(1)`, `WALWriter.writeFrame`, and `walHook` invocation while shard locks are still held, and releases shard/table locks (`unlockAll()`) before waiting on group commit `fsync` (`syncForPolicy`) and AOF compaction.
  - Fixed `WALWriter.Truncate()` to preserve `os.O_APPEND` when reopening the truncated WAL file, and changed `WALWriter.policy` to `atomic.Int32` (`SetPolicy` / `Policy`) to prevent data races when `Append` reads `policy` outside `mu`.
  - Propagated `WALWriter.Append` and `rewriteAOFLocked` errors through `recordWALLocked` to `Transaction.Commit` and DDL methods (Rule 7 compliance).
  - Guarded concurrent AOF compaction under `Engine.mu.RLock()` with `compacting` atomic CAS, `diskMu` serialization, and canonical table/partition lock ordering (`td.mu` -> `td.partMu`) in `saveDiskLocked()` and `syncShardsToMapsLocked()` to eliminate map read/write data races during concurrent commits and snapshot rewrites.
  - Added `SyncCount()`, `TestMemEngine_GroupCommit_ConcurrentAOFCompaction`, `TestMemEngine_GroupCommit_StrictLSNOrdering`, and group commit unit/benchmark tests (`wal_groupcommit_test.go`), plus `-fsync` (`off`, `none`, `everysec`, `always`) flag support in `cmd/tpcc_vdbe` defaulting to `everysec` across all storage engines. Measured on Apple M1 (`FsyncAlways`): 16 workers 3.72ms -> 0.062ms/op, 64 workers 3.81ms -> 0.038ms/op; TPC-C VDBE reached 1,863 TPS (49,922 tpmC) under `-fsync always` and 16,015 TPS (430,321 tpmC) under `-fsync everysec`.
  - **WiredTiger Group Commit & Commit Fast-Path (`pkg/storage/wiredtiger`)**: Implemented `SetFsyncPolicy`, `FsyncPolicy`, `SyncCount`, and leader/follower group commit via `WT_SESSION::log_flush("sync=on")` in `wiredtiger.Engine`, eliminated global `engine.mu.Lock()` contention in `WTTx.Commit()`, and skipped redundant `walOps`/`undoLog` slice allocations when `walHook` or savepoints are not active. Decoupled `FsyncEverySec` periodic syncing into a dedicated background worker goroutine (`startPeriodicSync`) running on a 1-second ticker, completely offloading journal flush latency from client transaction commit hot paths. Defaulted WiredTiger engine fsync policy to `FsyncEverySec`, matching production durability standards while achieving 14,400~14,800 TPS (420,000+ tpmC) in TPC-C VDBE benchmarks, and 2,823 TPS (77,481 tpmC) under `-fsync always`.
- **Core Architecture: SQL Execution Coordinator Interface & Engine Foundation (`pkg/engine`, `pkg/wire`, `pkg/wire/tds`)**:
  - Introduced `engine.SQLCoordinator` interface contract and `engine.QueryResult` / `engine.ActiveQueryInfo` in `pkg/engine/coordinator.go` to eliminate layer inversion where wire protocol handlers depended directly on HTTP API server internals.
  - Implemented `engine.Coordinator` struct (`pkg/engine/coordinator_impl.go`) and interactive session management primitives (`engine.ClientSession`, `engine.PreparedStatement` in `pkg/engine/session.go`), managing connection pooling, query timeouts, cancellation contexts, SPID allocation, and session variables in the core database layer.
  - Implemented `engine.SQLCoordinator` on `api.Server`, aliasing `api.QueryResult` and `api.ActiveQueryInfo` to `engine` for 100% backward compatibility across tests and handlers, and added `Server.Coordinator()` accessor.
  - Decoupled PostgreSQL Wire Protocol (`pkg/wire/server.go`) and TDS 7.x/8.0 Protocol (`pkg/wire/tds/server.go`) listeners to depend strictly on `engine.SQLCoordinator`, adding `NewServerWithCoordinator` and `SetCoordinator` to allow clean standalone wire execution without HTTP coupling.

---

## [0.17.0]

### Added
- **Native T-SQL CAST, CONVERT, TRY_CAST, TRY_CONVERT & PostgreSQL `::` Operator (`pkg/proc`, `pkg/proc/runtime`)**:
  - **Syntax & Lexer**: Added keywords `CAST`, `TRY_CAST`, `CONVERT`, `TRY_CONVERT` and token `TokenDoubleColon` (`::`) with Pratt parser support for `CAST(expr AS target_type)`, `TRY_CAST(expr AS target_type)`, `CONVERT(target_type, expr [, style])`, `TRY_CONVERT(target_type, expr [, style])`, and PostgreSQL-compatible `expr::target_type`.
  - **AST & Compiler**: Added `CastExpr` node and VDBE opcode `OpCast` with `CastData` auxiliary payload (`TargetType`, `Precision`, `Scale`, `Style`, `Try`).
  - **Runtime & Evaluation**: Implemented `EvalCast()` supporting standard SQL and T-SQL conversion semantics across `INT`, `FLOAT`, `VARCHAR` (with style formatting and precision truncation), `BOOL`, `DATETIME`, `DATE`, `TIME`, `DECIMAL`, `UUID`, and `BINARY`.
  - **Safe Casting**: Supported fail-safe casting in `TRY_CAST` and `TRY_CONVERT` returning `NULL` on parsing failure without runtime panic or procedure abort, while `CAST` and `CONVERT` trigger standard execution errors.
  - **Testing**: Added unit test suite `TestParseSQL_CastAndConvert` in `pkg/proc/sqlparser_test.go` and VM integration test `TestVM_CastAndConvert` in `pkg/proc/runtime/builtins_vm_test.go`.
- **Advanced T-SQL Built-in Functions & Bitwise Operators (`pkg/proc`, `pkg/proc/runtime`)**:
  - **Logical Extremes**: Added `GREATEST(expr1, ...)` and `LEAST(expr1, ...)` supporting numeric and string lexical comparisons across arbitrary argument counts with NULL skipping.
  - **Message Formatting**: Added `FORMATMESSAGE(msg, params...)` supporting `%s`, `%d`, `%i`, `%u`, and `%%` escapes.
  - **Bit Manipulation (T-SQL 2022)**: Added `BIT_COUNT()`, `GET_BIT()`, `SET_BIT()`, `LEFT_SHIFT()`, and `RIGHT_SHIFT()`.
  - **Timezone Offsets**: Added `SWITCHOFFSET()` and `TODATETIMEOFFSET()` with ISO fixed offset calculations and timezone-aware layout parsing in `commonDateFormats`.
  - **Metadata & Properties**: Added `DATABASEPROPERTYEX()`, `OBJECTPROPERTY()`, `COLUMNPROPERTY()`, `INDEXPROPERTY()`, `OBJECT_SCHEMA_NAME()`, `TYPE_ID()`, and `TYPE_NAME()`.
  - **Security & Roles**: Added `IS_SRVROLEMEMBER()`, `IS_MEMBER()`, `HAS_PERMS_BY_NAME()`, `PWDENCRYPT()`, and `PWDCOMPARE()`.
  - **Global Session State**: Added `@@TRANCOUNT`, `@@LOCK_TIMEOUT`, `@@OPTIONS`, `@@NESTLEVEL`, `@@CPU_BUSY`, `@@IO_BUSY`, and `@@IDLE`.
  - Registered all new functions in `IsBuiltinFunction` and added comprehensive unit test suite `TestBuiltin_AdvancedTSQLFunctions` in `pkg/proc/builtins_test.go`.
- **Expanded T-SQL and System Built-in Scalar Functions (`pkg/proc`, `pkg/proc/runtime`)**:
  - **Date & Time**: Added `DATENAME()`, `CURRENT_TIMESTAMP`, `SYSUTCDATETIME()`, `SYSDATETIMEOFFSET()`, `SMALLDATETIMEFROMPARTS()`, and `DATEDIFF_BIG()`. Enhanced `normalizeDatePart` and `evalDatePart` with `weekday` (1=Sunday) and `dayofyear`.
  - **String Manipulation**: Added `DATALENGTH()` (raw byte counting), `PARSENAME()` (4-part object piece splitting with bracket preservation), `STRING_ESCAPE()` (JSON control characters escape), and enhanced `TRIM()` with custom cutset support.
  - **Math & Numeric**: Added `SQUARE()` for float and integer square computations.
  - **JSON Processing**: Added `ISJSON()` with optional type constraints (`VALUE`, `ARRAY`, `OBJECT`, `SCALAR`) and `JSON_MODIFY()` for dot-path property updates and key deletions.
  - **System & Security Context**: Added `HOST_NAME()`, `HOST_ID()`, `CURRENT_USER`, `USER_NAME()`, `SUSER_NAME()`, `SUSER_SNAME()`, `USER_ID()`, `SUSER_ID()`, `@@VERSION`, `@@SERVERNAME`, `@@SPID`, `@@MAX_CONNECTIONS`, `@@LANGUAGE`, and `COL_NAME()`.
  - Registered all new functions in `IsBuiltinFunction` and added comprehensive unit test suite `TestBuiltin_TSQLExpansions` in `pkg/proc/builtins_test.go`.

### Documentation
- **Temporary Tables & Table Variables Implementation Roadmap (`TODO.ko.md`, `ROADMAP.md`, `ROADMAP.ko.md`)**:
  - Structured 3-phase engineering roadmap for session-isolated local temporary tables (`#temp_table`) and execution-frame-scoped table variables (`DECLARE @tbl TABLE`).
  - Outlined name mangling isolation, Pratt parser grammar extensions, VDBE frame lifecycle integration, non-transactional rollback mechanics, and multi-protocol concurrency verification.

---

## [0.16.0]

### Added
- **Complete T-SQL Official Built-in Scalar Function Suite (Groups A~F) (`pkg/proc`, `pkg/proc/runtime`)**:
  - **Group A (Execution Context & Error Introspection)**: Added `ERROR_NUMBER()`, `ERROR_MESSAGE()`, `ERROR_LINE()`, `ERROR_SEVERITY()`, `ERROR_STATE()`, `ERROR_PROCEDURE()`, and `@@ERROR`. Wired error state tracking into `VMFrame` (`lastErrorMsg`, `lastErrorLine`) and `OpCallBuiltin` dispatcher inside `TRY...CATCH` blocks.
  - **Group B (String Manipulation & Search)**: Added `PATINDEX(pattern, string)` supporting T-SQL wildcards (`%`, `_`, `[a-z]`), `UNICODE()`, `NCHAR()`, `SOUNDEX()` and `DIFFERENCE()` phonetics, `TRANSLATE()`, and `FORMAT()` supporting date layouts and number/currency patterns.
  - **Group C (Math & Trigonometric Functions)**: Added `EXP()`, `LOG()`, `LOG10()`, `SIN()`, `COS()`, `TAN()`, `COT()`, `ASIN()`, `ACOS()`, `ATAN()`, `ATN2()`, `DEGREES()`, `RADIANS()`, and `RAND([seed])`.
  - **Group D (Metadata & Schema Introspection)**: Added `OBJECT_ID()`, `OBJECT_NAME()`, `COL_LENGTH()`, `SCHEMA_NAME()`, `SCHEMA_ID()`, `DB_NAME()`, `DB_ID()`, `APP_NAME()`, and `IDENT_CURRENT()`.
  - **Group E (Cryptography & Checksums)**: Added `HASHBYTES(algo, string)` (MD5, SHA, SHA1, SHA2_256, SHA2_512), `CHECKSUM()`, and `BINARY_CHECKSUM()`.
  - **Group F (Date Constructors)**: Added `DATEFROMPARTS()`, `TIMEFROMPARTS()`, and `DATETIMEFROMPARTS()`.
  - Added unit test suite `TestBuiltin_GroupsA_Through_F` in `pkg/proc/builtins_test.go` and regression tests `TestRegression_TryCatchErrorBuiltins` and `TestRegression_TSQLBuiltinsGroupsAThroughF` in `pkg/proc/runtime/regression_test.go`.
- **VDBE Instruction 16-Byte Compaction & AuxData Pool (`pkg/proc`, `pkg/proc/runtime`)**:
  - Re-architected `proc.Instruction` into a dense 16-byte fixed-size record (`Op OpCode, Flags uint8, Aux uint16, A int32, B int32, C int32`) with zero struct padding, fitting exactly 4 instructions per 64-byte CPU L1 Data Cache line.
  - Eliminated the `Data any` 16-byte interface header from `Instruction`, externalizing variable-sized metadata and complex structures (`DMLData`, `CallData`, `SelectIntoData`, `RelQueryData`, `IndexScanData`, `ResultRowData`) to `Program.AuxData []any` indexed via `inst.Aux` (`uint16`).
  - Added dedicated bitflag representations in `inst.Flags` for `OpLike` and `OpBetween` negation, eliminating heap allocations for between expressions during compilation.
  - Added strict unit test `TestInstruction_Size16Bytes` in `pkg/proc/compiler_test.go` enforcing `unsafe.Sizeof(proc.Instruction{}) == 16`.
- **Bounded LRU PlanCache with Memory Limits (`pkg/proc/runtime`, Golden Rule 29)**:
  - Replaced unbounded `PlanCache` map storage with a bounded Least Recently Used (`container/list`) cache (`DefaultPlanCacheCapacity = 1024`).
  - Added deterministic LRU eviction when cache capacity is exceeded, thread-safe cache lookup promotion, `Len()`, `Capacity()`, and `Clear()` methods.
  - Normalized procedure and function lookup keys to lowercase for robust case-insensitive `GetByName` resolution.
  - Added unit test suite `TestPlanCache_BoundedLRU` and `TestPlanCache_PutAndGetByName` in `pkg/proc/runtime/plancache_test.go`.
- **Expanded T-SQL Built-in Scalar Functions (`pkg/proc`)**:
  - Implemented `CONCAT_WS(separator, expr1, expr2, ...)` supporting arbitrary string formatting with NULL-skipping semantics.
  - Implemented `QUOTENAME(string [, quote_char])` supporting standard delimiters (`[]`, `'`, `"`, `()`, `{}`, `<>`) and escape doubling.
  - Implemented `ASCII(character_expression)` and `CHAR(integer_expression)` for byte/ASCII character conversions.
  - Implemented `NULLIF(expression1, expression2)` returning NULL on equality or expression1 otherwise.
  - Implemented `ISNUMERIC(expression)` checking valid numeric data types or string parseability without NaN/Inf leaks.
  - Implemented `EOMONTH(start_date [, month_to_add])` calculating the end of month date.
  - Implemented `ISDATE(expression)` validating date string format conformance.
  - Registered all new functions in `IsBuiltinFunction` and added comprehensive unit tests in `pkg/proc/builtins_test.go`.
- **Table-Driven T-SQL Expressions & Built-in Functions Test Suite (`pkg/proc/runtime`)**:
  - Implemented 116+ granular table-driven test cases covering arithmetic precedence, math builtins, string manipulation, date/time functions, boolean logic truth tables, predicates (LIKE, BETWEEN, IN, IS NULL), and searched CASE WHEN expressions.
- **Standard ANSI SQL:2008 & T-SQL Paging and TOP Syntax (`pkg/proc`, `pkg/planner`, `pkg/api`)**:
  - Implemented standard `OFFSET <n> [ROW|ROWS] FETCH {FIRST|NEXT} <m> [ROW|ROWS] ONLY` clauses in the native Pratt parser (`parseGeneralSelect`) and CBO clause splitter (`splitSelectClauses`).
  - Added support for `SELECT [DISTINCT] TOP (<n>|<n>) [PERCENT] [WITH TIES]` clause in the native parser and query planner, setting `LimitCount` and `TopPercent` / `TopWithTies` metadata.
  - Corrected `GeneralSelectStmt.String()` to emit `OFFSET` when `s.Offset > 0`.
  - Added comprehensive unit and execution test suites in `pkg/proc/sqlparser_test.go`, `pkg/planner/planner_test.go`, and `pkg/api/sqlexec_test.go`.
- **AdventureWorks, WideWorldImporters & nopCommerce E2E Stored Procedure Test Suite (`pkg/proc/runtime`)**:
  - Implemented end-to-end stored procedure test suites modeled directly after Microsoft AdventureWorks (`dbo.uspProcessWorkOrder`, `dbo.uspUpdateEmployeeRateAndVacation`), WideWorldImporters (`dbo.uspProcessCustomerInvoice`), and nopCommerce (`dbo.RewardPointsHistory_Add`, `dbo.CustomerBatchMaintenance`, `dbo.uspApplyPromotionalDiscounts`).
  - Validated complex control flow including nested transactions, `SAVE TRANSACTION` savepoints with partial rollbacks, `TRY...CATCH`, `THROW`, audit error logging tables, VIP tier promotions, customer invoicing ledger updates, and cursor traversal with `@@FETCH_STATUS`.

### Fixed
- **Post-Rollback & Post-Commit Transaction Continuity in VDBE Procedures (`pkg/proc/runtime`)**:
  - Bound active `storage.Session` to `VMFrame` and enabled seamless new transaction initialization following in-procedure `ROLLBACK TRANSACTION` or `COMMIT TRANSACTION`.
  - Fixed `ErrTxClosed` failure when running audit and error logging statements inside `BEGIN CATCH` blocks after rolling back failed business transactions.
- **VDBE Function Call Register Allocation & Projection Clobbering (`pkg/proc`, `pkg/api`)**:
  - Fixed register clobbering in multi-expression scalar queries where argument deallocation in `FunctionCallExpr` caused the register allocator to decrement `regCounter` below the returned result register, overwriting preceding projection registers in subsequent expressions.
  - Preserved catalog table introspection in table-less `OBJECT_ID` and `OBJECT_NAME` scalar queries by routing catalog introspection calls to `execScalarSelect`.

### Documentation
- **Multi-Protocol Emulation Boundaries & Scope Architecture Guidelines (`doc/PROTOCOL_EMULATION_GUIDELINES.md`)**:
  - Established Four-Layer Protocol Emulation Boundary Model (Wire Framing 100%, Virtual Catalog Handshake 90%, Common DML 80%, Dialect Quirks 10~20%).
  - Defined explicit scope stop criteria for PostgreSQL emulation, future MySQL (:3306) protocol implementation boundaries, and permanent single-kernel T-SQL VDBE procedural invariance.
- **Canonical FSF GPL v3 LICENSE Alignment & Commercial Dual Licensing (`LICENSE`, `README.md`)**:
  - Restored `LICENSE` file to canonical verbatim GNU General Public License v3 text for seamless automated open-source compliance scanning.
  - Relocated and structured commercial dual-licensing and proprietary embedding terms in `README.md`.

---

## [0.15.0]

### Added
- **VDBE Local Variable Slot Indexing (`pkg/proc`, `pkg/proc/runtime`)**:
  - Implemented compile-time variable slot allocation (`Program.VarSlots map[string]int32`, `Program.SlotCount int32`) and runtime $O(1)$ direct slice indexing (`VMFrame.slots[inst.B]`) for procedure parameters and local variables (`DECLARE`, `SET`, `SELECT INTO`), eliminating string hashing, case folding, and map lookup overhead on hot execution paths.
  - Added dedicated unit tests for variable slot indexing and expression evaluation in `pkg/proc/runtime/vm_slots_test.go`.
- **VDBE Integer Opcode Specialization & Dedicated Logical Operators (`pkg/proc`, `pkg/proc/runtime`)**:
  - Implemented specialized integer arithmetic and comparison opcodes (`OpAddInt`, `OpSubInt`, `OpMulInt`, `OpEqInt`, `OpNeqInt`, `OpLtInt`, `OpLteInt`, `OpGtInt`, `OpGteInt`) with compile-time type detection and direct ALU execution, bypassing `storage.Value` float conversion and `math.Trunc` truncation on hot execution paths.
  - Separated `OpAnd` and `OpOr` as first-class virtual machine opcodes, eliminating runtime dynamic interface string comparisons (`inst.Data == "AND"` / `"OR"`) within `OpEq`.
  - Added unit test suite verifying opcode emission, logical branching, and execution accuracy in `pkg/proc/runtime/vm_specialization_test.go`.
- **VDBE Fused Compare-and-Branch & Peephole Jump Optimization (`pkg/proc`, `pkg/proc/runtime`)**:
  - Implemented fused compare-and-branch instructions (`OpJumpIfEq`, `OpJumpIfNeq`, `OpJumpIfLt`, `OpJumpIfLte`, `OpJumpIfGt`, `OpJumpIfGte`, and integer variants `OpJumpIfEqInt` ~ `OpJumpIfGteInt`), fusing relational comparison and conditional branching into a single instruction and eliminating intermediate boolean register materialization and VM dispatch cycles.
  - Implemented compiler peephole optimizer (`optimizePeephole`) featuring fall-through jump elimination (converting `OpJump i+1` into `OpNop`) and recursive jump threading/chaining (eliminating intermediate trampoline jumps).
  - Added comprehensive verification test suite in `pkg/proc/runtime/vm_jump_opt_test.go`.

### Refactored
- **VDBE Opcode Dispatcher Modularization (`pkg/proc/runtime/vm.go`, `pkg/proc/runtime/vm_dispatcher.go`)**:
  - Modularized the 800+ line monolithic `switch inst.Op` in `VMFrame.Execute` into domain-specific execution helpers (`execFlowOp`, `execComputeOp`, `execTxOp`, `execStorageOp`, `execCursorAndCallOp`, `execRelOp`).
  - Unified repetitive error catch-stack unwinding logic into a centralized `handleCatch` helper, reducing cyclomatic complexity and improving profiling trace clarity.

### Performance & Benchmarks
- **Post-Optimization TPC-C & VDBE Benchmark Verification (`cmd/tpcc`, `cmd/tpcc_vdbe`, `doc/BENCHMARK.md`)**:
  - Re-benchmarked native Go driver and T-SQL VDBE bytecode engine on standard TPC-C workload (2 Warehouses, 20 Workers, 15s) across variable slot indexing, opcode specialization, and fused compare-and-branch optimizations.
  - **Go Native API Driver**: Achieved **28,299.66 TPS (763,495.89 tpmC)** across 425,002 transactions (New-Order Avg 0.82ms / P95 3.01ms, Payment Avg 0.53ms / P95 2.12ms).
  - **T-SQL VDBE Bytecode VM Engine**: Peak throughput reached **20,478.6 TPS (554,835 tpmC)**, overall sustained **17,563.10 TPS (471,372.34 tpmC)** (63% native parity) with significant tail latency reductions (Payment P95 dropped to 2.96ms, P99 to 11.64ms).

---

## [0.14.0]

### Fixed
- **Deterministic Object ID Assignment & Table Row Count Calculation in Catalog (`pkg/storage/wiredtiger`, `pkg/api`)**:
  - Sorted `ListTables` deterministically by name in WiredTiger storage engine (`wt_engine.go`), eliminating random Go map iteration order that caused table and column object IDs (`objectId`) to shuffle between queries in DbGate.
  - Added deterministic `getSortedTables()`, `getSortedViews()`, and `getSortedProcedures()` in `pkg/api/sqlexec_pgcatalog.go` ensuring 100% stable object IDs across all MSSQL virtual catalog handlers.
  - Added accurate dynamic row counting in `execDbGateMSSQLRowCountSelect` by scanning table rows via engine cursors.
  - Implemented scalar SQL expressions `OBJECT_ID(...)`, `OBJECT_NAME(...)`, `SCHEMA_NAME(...)`, `SCHEMA_ID(...)`, and `QUOTENAME(...)` in `pkg/api/sqlexec_select.go` for DbGate single-table introspection queries.
- **DbGate SQL Server GUI Introspection & Column Listing Parity (`pkg/api`, `pkg/wire/tds`)**:
  - Implemented specialized virtual catalog join handlers for DbGate's full MSSQL introspection pipeline:
    - Object modifications query (`sys.objects` + `sys.schemas` returning `objectId`, `modifyDate`, `type`, `pureName`, `schemaName`).
    - Tables catalog query (`sys.tables` + `sys.schemas` returning `pureName`, `schemaName`, `objectId`, `createDate`, `modifyDate`, `objectComment`).
    - Views query (`sys.objects` + `sys.schemas` WHERE `type = 'V'`).
    - Columns catalog query (`sys.columns` + `sys.types` returning `columnName`, `dataType`, `objectId`, `isIdentity`, `maxLength`, `precision`, `scale`, `isNullable`, `charMaxLength`, `columnId`, etc.).
    - Primary keys (`sys.indexes` + `sys.index_columns` + `sys.columns` WHERE `is_primary_key = 1`).
    - Non-primary indexes and index columns (`sys.indexes`, `sys.index_columns`).
    - Foreign keys (`INFORMATION_SCHEMA.REFERENTIAL_CONSTRAINTS` joined with `TABLE_CONSTRAINTS`).
    - Table row count (`sys.tables` + `sys.indexes` + `sys.partitions`).
    - Extended property column comments (`MS_Description`).
    - Stored procedures / programmables and SQL code definitions (`sys.syscomments`).
  - Generalized `inferColumnInfos` in TDS server (`pkg/wire/tds/server.go`) to infer `TypeDateTimeN` for column names ending in `date` or `time` (including camelCase `modifyDate`, `createDate`), resolving driver error `r.toISOString is not a function` in DbGate.
- **DbGate & GUI Tool SQL Server Version & Edition Detection (`pkg/wire/tds`, `pkg/proc`, `pkg/api`)**:
  - Implemented multi-column version & edition detection interceptor (`matchVersionQuery`) in TDS server handling queries combining `@@VERSION`, `SERVERPROPERTY('productversion')`, `SERVERPROPERTY('EngineEdition')`, and `CASE ... END AS versionText`.
  - Added support for `SERVERPROPERTY` in T-SQL procedural built-in function dispatcher (`pkg/proc/builtins.go`) and scalar SQL executor (`pkg/api/sqlexec_select.go`).
  - Fixed TDS metadata serialization for integer columns to use `TypeIntN` (`0x26`), preventing driver error `Invalid type 0` on scalar expressions.
- **Beekeeper Studio & GUI Tool Column Introspection & Pagination Parity (`pkg/wire/tds`, `pkg/proc`, `pkg/api`, `pkg/planner`)**:
  - Implemented double-quoted identifier (`"col"`) parsing in native Pratt parser lexer (`pkg/proc/lexer.go`), preventing syntax errors on ANSI/MSSQL quoted column aliases (`AS "column_name"`).
  - Added specialized virtual catalog interceptor for Beekeeper Studio's SQL Server column query (`FROM INFORMATION_SCHEMA.COLUMNS ic LEFT JOIN sys.computed_columns sc ON ...`), extracting target tables/schemas and formatting data types to native MSSQL representations (`int`, `varchar(255)`, `decimal(p,s)`, `bit`, `datetime`).
  - Added MSSQL pagination normalization (`normalizeMSSQLPagination`) converting `OFFSET <O> ROWS FETCH NEXT <N> ROWS ONLY` and `SELECT TOP <N>` queries to canonical `LIMIT <N> OFFSET <O>`.
  - Added `OffsetCount` support to `pkg/planner.QueryInfo` and `pkg/planner.PlanNode`, hooked into `pkg/execution.NewLimitIterator(child, limit, offset)`.
  - Added bracket and quote stripping in `ColumnIndexMap.Index` (`pkg/execution/iterator.go`) and `cleanIdent` (`pkg/planner/planner.go`) for zero-friction resolution of `[dbo].[table]` and `[column]` references.
  - Added virtual catalog stubs for `sys.computed_columns`, `sys.triggers`, `sys.foreign_keys`, and `sys.foreign_key_columns` in `pkg/api/sqlexec_dbcc.go`.

### Added
- **Technical Documentation & Architecture Decision Records (`doc/`, `notes/`)**:
  - Authored `doc/CLIENT_TOOL_INTEGRATION.md`: Comprehensive connection and integration guide for Beekeeper Studio, DBeaver, SSMS, `psql`, `sqlcmd`, and programming language drivers (Go, Python, Node.js, C#, Rust, Java).
  - Authored `doc/internal/TRANSACTION_CONCURRENCY.md`: Complete specification for non-blocking snapshot reads, In-Memory OCC vs WiredTiger MVCC concurrency models, private workspace isolation, and VDBE transaction coupling (`exec.RunInTx`).
  - Authored `doc/internal/RECORD_BINARY_FORMAT.md`: Schema-aware compact binary tuple storage format specification.
  - Added ADR-019 (Schema-Aware Compact Binary Tuple Storage Codec), ADR-020 (Multi-Protocol Virtual Catalog Interceptor Strategy), and ADR-021 (Open Source Licensing Strategy: GPL-3.0-or-later) to `doc/ADR.md`.
  - Documented Go map iteration non-determinism landmine and mitigation strategies in `notes/PITFALLS_AND_TRICKS.md` (Section 10) and `doc/CLIENT_TOOL_INTEGRATION.md`.
  - Adopted GNU General Public License v3 (`LICENSE`).
  - Updated `doc/README.md` indexing map and section listings with all new documents.

---

## [0.13.0]

### Added
- **PostgreSQL Modern Driver Compatibility: `pgx/v5` & Pipelining (`pkg/wire`)**:
  - Integrated official `github.com/jackc/pgx/v5` modern Go driver test suite (`pkg/wire/pgx_integration_test.go`) covering direct connection, stdlib `sql.Open("pgx", ...)`, CRUD, parameters, transactions, pipelined batch execution, and data types.
  - Implemented binary parameter decoding (`decodeBinaryParam`) supporting `int4`, `int8`, `int2`, `bool`, `float4`, `float8`, `timestamp`, `timestamptz`, `date`, and string types.
  - Extended binary column value serialization (`formatColumnValue`) supporting `BOOL` (1 byte), `FLOAT4` (4 bytes IEEE-754), `FLOAT8` (8 bytes IEEE-754), `TIMESTAMP`/`TIMESTAMPTZ` (microseconds since PG epoch), `DATE` (days since PG epoch), and text/varchar.
  - Enhanced `writeSchemaDescription` with `buildPreviewSQL` to accurately infer and describe column OIDs for non-table scalar expressions (`SELECT 40 + 2`, `SELECT $1 + $2`, aggregates like `COUNT(*)`) in response to Extended Query `Describe` ('D').
  - Implemented SQL comment stripping (`stripSQLComments`) and proper `EmptyQueryResponse` ('I') handling for comment-only queries (`-- ping`) sent by driver health-check probes.
  - Verified 100% pass across direct `pgx.Connect`, parameterized queries, table CRUD, atomic transaction commit/rollback, `pgx.Batch` pipelining, and `database/sql` stdlib.
- **Real-Time Wire Protocol Developer Query Tracing (`-dev` CLI flag for PGWire & TDS)**:
  - Added `-dev` command-line flag enabling real-time query logging with parameters, query execution timing, and error traces across both PostgreSQL Wire Protocol and Microsoft SQL Server TDS protocol.
- **Microsoft SQL Server Virtual Metadata Catalog Enhancements (`sys.databases`, `information_schema.parameters`, `NOT LIKE`)**:
  - Supported `sys.databases` returning `master` and active database catalogs, and default `dbo` schema in `information_schema.schemata`.
  - Supported `NOT LIKE` pattern matching in catalog expression evaluator.
  - Supported `information_schema.parameters` and procedural metadata introspection for client tools.

### Fixed
- **HeidiSQL PostgreSQL Virtual Catalog JOIN & Metadata Queries (`pkg/wire`, `pkg/api`)**:
  - Intercepted HeidiSQL foreign key catalog query and escaped string literals properly in `SplitProjections`.
  - Corrected `RowDescription` `DataTypeSize` and `atttypmod` for PostgreSQL table column metadata queries.
  - Supported HeidiSQL virtual catalog queries joining `pg_class`, `pg_namespace`, `pg_attribute`, and `pg_constraint`.
- **Beekeeper Studio PostgreSQL `pg_class` Table List Catalog Query (`pkg/api`)**:
  - Supported Beekeeper Studio's `pg_class` query filtering with `relkind` and namespace joins.
- **Sample Data Seeding Transaction Isolation per Table (`cmd/server`)**:
  - Isolated sample data seeding transactions per table to prevent long-running OCC workspaces and commit lock contention during startup.

---

## [0.12.0]

### Added
- **PostgreSQL Official Client Driver Compatibility (`pkg/wire`)**:
  - Integrated official client driver verification suite (`pkg/wire/driver_integration_test.go`) utilizing `github.com/lib/pq v1.12.3`.
  - Added parameter count inference in `handleParse` for client queries utilizing `$1`, `$2` parameter placeholders when client passes 0 explicit parameter types.
  - Implemented projected column resolution in `writeSchemaDescription` to return accurate `RowDescription` column counts matching queries instead of raw table definitions.
  - Added support for PostgreSQL Extended Query `Bind` result format codes with `WriteDataRowBytes` and big-endian binary encoding for `int4`, `int8`, `int2`, `bytea`, and null value handling (`0xFFFFFFFF`).
  - Added flexible interactive transaction syntax support (`BEGIN READ WRITE`, `BEGIN ISOLATION LEVEL ...`, `COMMIT WORK`) and standard PostgreSQL `CommandComplete` tag formatting (`BEGIN`, `COMMIT`, `ROLLBACK`, `SET`, `CREATE <type>`, `DROP <type>`).
  - Verified 100% pass across official driver integration tests: connection ping, query evaluation, CRUD, prepared statements, parameterized queries, session SET options, transactions (commit/rollback), and sys metadata catalog views.
- **Microsoft SQL Server Official Client Driver Compatibility (`pkg/wire/tds`)**:
  - Integrated official client driver verification suite (`pkg/wire/tds/driver_integration_test.go`) utilizing `github.com/microsoft/go-mssqldb v1.11.2`.
  - Added full support for `PacketTransactionManager` (0x0E) handling `tmBeginXact` (5), `tmCommitXact` (7), and `tmRollbackXact` (8) with transaction descriptors.
  - Implemented `ENVCHANGE` token builders for SQL collation (`BuildEnvChangeCollation`, Type 7), transaction initiation (`BuildEnvChangeBeginTransaction`, Type 8), commit (`BuildEnvChangeCommitTransaction`, Type 9), and rollback (`BuildEnvChangeRollbackTransaction`, Type 10).
  - Added connection session transaction state tracking (`inTx`, `txDescriptor`, `DoneInXact` status flag propagation) across SQL batches, RPC requests, and transaction manager packets.
  - Verified 100% pass across official driver integration tests: connection ping, query evaluation, CRUD, prepared statements via `sp_prepare`, parameterized filters, session SET options, transactions (commit/rollback), and sys metadata catalog views.
- **CBO Table Statistics Disk Persistence (`pkg/catalog`, `pkg/storage`, `cmd/server`)**:
  - Implemented `SetPersistenceDir`, `PersistenceDir`, `SaveTableStatsToFile`, and `LoadTableStatsFromFile` on `catalog.Catalog`.
  - Added atomic disk persistence (`*.tmp` write followed by atomic rename, Golden Rule 1 & 5) of `cbo_stats.json` triggered automatically on `SetTableStats` and `InvalidateTableStats`.
  - Added `MarshalJSON` and `UnmarshalJSON` support to `storage.Decimal` for lossless JSON serialization of decimal histogram buckets.
  - Connected `cat.SetPersistenceDir(cfg.Server.DataDir)` in standalone server startup (`cmd/server/main.go`), ensuring CBO stats and optimized execution plans survive server restarts.
  - Added unit test `TestCatalog_TableStatsPersistence` in `pkg/catalog/catalog_test.go`.
- **In-Process Go Native Scalar UDF Registration SPI (`pkg/proc`, `pkg/api`)**:
  - Implemented thread-safe `ScalarFunction` callback type with `RegisterScalarFunction`, `UnregisterScalarFunction`, and `HasScalarFunction` using `sync.Map` in `pkg/proc/builtins.go`.
  - Added zero-overhead fast-path lookup in `EvalBuiltin` executing registered custom Go callbacks ahead of standard built-in dispatch at sub-microsecond in-process speed.
  - Added unit test `TestCustomScalarFunctionSPI` in `pkg/proc/builtins_test.go` and integration test `TestCustomScalarFunction_SQLExec` in `pkg/api/sqlexec_test.go`.
- **System Diagnostic Health Verification Engine Probes (`cmd/server`)**:
  - Integrated dynamic probe 5.4 into `--doctor` CLI utility in `cmd/server/doctor.go` verifying dynamic Go scalar UDF registration, invocation, and unregistration lifecycle.
  - Validated all 17 diagnostic probes across host environment, filesystem write/read integrity, network port availability, storage engine MVCC/hazard pointers, dual-parser execution, and cryptographic subsystems.
- **VDBE Physical Execution PlanNode Caching (`pkg/planner`, `pkg/proc`, `pkg/proc/runtime`)**:
  - Added `PlanNode.Clone()` deep copy method in `pkg/planner/planner.go` to clone Volcano physical execution plan trees including projections, group keys, window definitions, and child plan nodes.
  - Implemented immutable `CachedPlan` caching on `RelQueryData` within `VMFrame.execRelQuery`, bypassing full CBO join planning and stats estimation on repeated invariant queries without where clauses.
  - Added thread-safe `mu sync.RWMutex` with `GetCachedQueryInfo`, `SetCachedQueryInfo`, `GetCachedPlan`, and `SetCachedPlan` accessors on `proc.RelQueryData` to ensure race-free concurrent execution across parallel worker threads.
- **Wire Protocol Zero-Allocation Buffer Pooling (`pkg/wire`, `pkg/wire/tds`)**:
  - Integrated `packetBufferPool = sync.Pool` with 4KB preallocated buffers for PostgreSQL Wire Protocol (`WriteDataRow`), eliminating per-row heap allocations during high-concurrency result streaming.
  - Added `tdsRowBufferPool = sync.Pool` for TDS token row serialization (`BuildRow`), reusing `bytes.Buffer` instances and passing buffer pointers directly to `binary.Write`.
- **Storage Value Integer Fast-Path Optimization (`pkg/storage`)**:
  - Implemented non-null integer fast-paths in `storage.Value.Equal` and `storage.Value.Compare` (`TypeInt`), bypassing type dispatch, null checks, and decimal conversions for high-frequency point lookups and SkipList index operations.
  - Optimized `storage.Value.String()` to use `strconv.FormatInt` and `strconv.FormatBool`, replacing `fmt.Sprintf` reflection overhead on hot formatting paths.

### Changed
- **Monolithic File Decomposition & Dead Code Elimination (`pkg/api`, `pkg/storage/memengine`)**:
  - Pruned 540 lines of dead legacy join execution code (`execJoin`, `execNestedLoopJoin`, `execHashJoin`) from `pkg/api/sqlexec_dml.go`.
  - Decomposed `pkg/api/sqlexec_dml.go` into domain files: `sqlexec_select.go` (SELECT & aggregation), `sqlexec_pivot.go` (PIVOT, UNPIVOT, FOR JSON), `sqlexec_explain.go` (EXPLAIN, ANALYZE, CTE), and `sqlexec_eval.go` (expression & condition evaluation), keeping pure INSERT/UPDATE/DELETE in `sqlexec_dml.go`.
  - Decomposed `pkg/storage/memengine/memengine.go` into `table_data.go` (striped locks & shards), `persistence.go` (WAL/AOF compaction & recovery), `ddl.go` (table/index DDL), `tx.go` (transactions & workspace mutations), and `memengine.go` (lifecycle & options).
  - Decomposed `pkg/api/server.go` into dedicated handler modules: `handlers_auth.go`, `handlers_admin.go`, `handlers_tables.go`, `handlers_records.go`, `handlers_import_export.go`, and `handlers_procs.go`.

### Documentation
- **Developer & AI Handover Context Knowledge Base (`notes/`)**:
  - Established persistent `notes/` directory as an engineering context handover mechanism across development machines and AI pair programming sessions.
  - Authored `notes/README.md`, `notes/ENGINEERING_CONTEXT.md` (core architectural invariants, spec-out rationales, collaboration principles), `notes/PITFALLS_AND_TRICKS.md` (circular imports, build tags, sandbox networking, Decimal JSON roundtrips, transaction coupling), and `notes/REFACTORING_AND_ROADMAP.md` (decomposition history, next week priorities, CBO status).
  - Linked `notes/` reference in `GEMINI.md` and `README.md`.
- **Architecture & Operational Documentation Audit (`README.md`, `doc/*`)**:
  - Added ADR-017 (1-Writer Multi-Reader High-Availability Replication Topology) and ADR-018 (Dual-Track UDF Architecture: Native Go In-Process SPI & WebAssembly Sandbox) in `doc/ADR.md`.
  - Added Section 12 for WAL replication endpoints (`/api/replication/stream`, `/api/replication/status`, `/api/replication/ack`, `/api/replication/promote`, `/api/replication/demote`) in `doc/API_REFERENCE.md`.
  - Added Section 7 for 1-Writer Multi-Reader High-Availability Cluster Operations and Failover Runbook in `doc/OPERATIONS.md`.
  - Updated root `README.md` and `doc/README.md` with replication CLI flags (`--replica-of`, `--node-id`, `--ephemeral`), endpoint reference tables, and links to `TODO.md` and `PERCENTILE_ANALYTICS.md`.
  - Updated system architecture diagram and module directory layout in `doc/ARCHITECTURE.md`.
- **Web SDK & HTML Embedding Guide (`doc/WEB_SDK.md`)**:
  - Renamed `doc/SDK.md` to `doc/WEB_SDK.md` to explicitly represent the web frontend and browser embedding capabilities.
  - Added Section 9 (Web & HTML Embedding Recipes) providing zero-dependency single-file HTML templates (`fetch()`), real-time SSE live synchronization, declarative HTMX embedding, and T-SQL `FOR JSON PATH` client interpolation.
  - Synchronized documentation references across `README.md` and `doc/README.md`.

---

## [0.11.0]

### Added
- **1-Writer Multi-Reader WAL Replication & High-Availability Server Integration (`cmd/server`, `pkg/replication`, `pkg/api`, `pkg/config`)**:
  - Integrated the availability group replication manager into the LionSQL standalone server, supporting 1-writer primary nodes and multi-reader secondary replicas.
  - Added CLI flags `--replica-of <primary_url>` and `--node-id <id>` with corresponding configuration hierarchy mappings in `lionsql.json`.
  - Exposed HTTP endpoints `/api/replication/stream`, `/api/replication/status`, `/api/replication/ack`, `/api/replication/promote`, and `/api/replication/demote`.
  - Enforced strict read-only invariants across all wire protocols and REST endpoints for secondary replicas (`IsReadOnly()` write rejection with `ErrReadOnlyReplica`), guarding DDL (`CREATE/ALTER/DROP/TRUNCATE`), DML (`INSERT/UPDATE/DELETE/MERGE`), and interactive `BEGIN TRANSACTION READ WRITE`.
  - Implemented seamless failover promotion (`Promote()`), instantly transitioning a replica into an active primary node capable of accepting writes.
  - Added end-to-end integration test `TestReplication_ServerIntegration` in `pkg/api/replication_integration_test.go`.

- **VDBE `OpRelQuery` Plan Caching & 0-Allocation Row Streaming (`pkg/proc`, `pkg/proc/runtime`, `pkg/execution`)**:
  - Implemented AST and QueryInfo plan caching directly in `proc.RelQueryData`, allowing repeated relational queries in stored procedures and loops to execute with zero SQL re-parsing overhead.
  - Added `QueryInfo.Clone()` to safely reuse cached relational parse structures while permitting parameter and session variable binding.
  - Added `Tuple.ToRow(schema)` to convert Volcano execution tuples into ordered `storage.Row` structs without allocating intermediate `map[string]any` per row.
  - Added unit test coverage in `pkg/proc/runtime/runtime_test.go` and `pkg/execution/execution_test.go`.

- **Parameterized Plan Cache & SQL Prepared Statements (`pkg/api`, `pkg/proc/runtime`)**:
  - Implemented SQL-level prepared statements: `PREPARE <name> [ (types) ] AS <stmt>`, `PREPARE <name> FROM '<stmt>'` (with string literals or session variables), `EXECUTE <name> [ (args) | USING @vars ]`, and `DEALLOCATE [PREPARE] <name>` / `DEALLOCATE ALL`.
  - Added quote- and comment-aware placeholder normalizer rewriting `$1, $2, ...` and `?` positional parameters into internal VDBE bytecode variables (`@p1, @p2, ...`) without corrupting string literals or comments.
  - Integrated `runtime.PlanCache` in `execVBDEDML` (for recurring `INSERT`, `UPDATE`, `DELETE`) and `execVDBESelect` (for recurring queries), avoiding repeated lexing, parsing, and compilation overhead.
  - Hardened `VMFrame.bindWhereVariables` against substring prefix collisions (e.g. `@p1` vs `@p10`) using word boundary regular expressions and descending key length sorting.
  - Added comprehensive test suite in `pkg/api/prepare_test.go` verifying basic SELECTs, MySQL-style FROM/USING, batch INSERT/UPDATE/DELETE, explicit transaction rollback atomicity, and plan cache throughput.

- **In-Memory Ephemeral Engine Mode & Zero-Disk Persistence (`cmd/server`, `pkg/config`, `pkg/storage/memengine`, `pkg/api`)**:
  - Added `--ephemeral` CLI flag and `ephemeral` configuration property for `memory` engine backend, completely disabling WAL/AOF logging, RDB snapshot generation, and disk directory creation for pure in-memory operation.
  - Implemented `IsEphemeral()` and `PersistenceSummary()` on `memengine.Engine`.
  - Added `DBCC PERSISTENCE` / `DBCC ENGINE` console commands and exposed active persistence state in `DBCC USEROPTIONS`.
  - Added unit test `TestEphemeralEngine` in `pkg/storage/memengine/ephemeral_test.go` and `TestDBCC_PersistenceAndEphemeral` in `pkg/api/ephemeral_test.go`.

- **CBO Compound Selectivity & Dynamic Live Row Count Estimation (`pkg/planner`, `pkg/catalog`, `pkg/storage/memengine`, `pkg/api`)**:
  - Implemented `EstimateCompoundSelectivity` on `TableStats` to accurately compute combined selectivity for multi-predicate filter clauses using statistical independence instead of falling back to static constants.
  - Added $O(1)$ `TableRowCount()` method to `memengine.Engine` across concurrent shards.
  - Enhanced `catalog.GetTableStats` with dynamic live row count fallback, giving the query planner instant cardinality awareness even before explicit `ANALYZE` commands are executed.
  - Added unit tests in `pkg/planner/stats_test.go`, `pkg/catalog/catalog_test.go`, and end-to-end integration test in `pkg/api/cbo_test.go`.

- **PostgreSQL-Style `INSERT ... ON CONFLICT` & CockroachDB-Style `UPSERT INTO` Syntax (`pkg/api`)**:
  - Implemented PostgreSQL-compatible `INSERT ... ON CONFLICT (target_col) DO NOTHING` and `ON CONFLICT DO NOTHING` to gracefully ignore unique/primary key conflicts.
  - Implemented `INSERT ... ON CONFLICT (target_col) DO UPDATE SET col = expr, ... [WHERE condition]` with full support for proposed values via `EXCLUDED.<col>` (and `excluded.<col>`) and existing row values via `<table_name>.<col>` or `<col>`.
  - Implemented `ON CONFLICT ON CONSTRAINT <constraint_name> DO ...` constraint target support.
  - Added native CockroachDB-style `UPSERT INTO <table_name> (...) VALUES (...)` shorthand updating non-primary-key columns on key conflicts.
  - Enhanced value tuple parser (`parseValueTuples`) with depth and quote tracking to reliably handle nested parentheses and functions in value expressions.
  - Added comprehensive test suite in `pkg/api/upsert_test.go` covering `DO NOTHING`, `DO UPDATE`, conditional updates via `WHERE`, multi-row batch inserts with intra-batch conflicts, and `UPSERT` shorthand.

- **In-Engine Exact & Streaming Quantile Analytics: `PERCENTILE_CONT`, `PERCENTILE_DISC`, `APPROX_PERCENTILE`, and `MEDIAN` (`pkg/execution`, `pkg/proc`, `pkg/planner`, `pkg/api`)**:
  - Implemented continuous percentile `PERCENTILE_CONT` (linear interpolation) and discrete percentile `PERCENTILE_DISC` supporting both ANSI `WITHIN GROUP (ORDER BY ...)` and 2-argument standard syntax.
  - Introduced streaming approximate percentile operator `APPROX_PERCENTILE` powered by the T-Digest clustering algorithm, achieving high tail accuracy (P90, P95, P99) with bounded $O(1)$ memory ($< 4\text{ KB}$ per group).
  - Added dedicated `MEDIAN` aggregate and window operator.
  - Seamlessly enabled all quantile functions in global aggregations, `GROUP BY` grouping dimensions, and `OVER (PARTITION BY ...)` analytic window partitions.
  - Added unit test suites in `pkg/execution/tdigest_test.go` and full E2E SQL tests in `pkg/api/percentile_test.go`.

- **In-Engine Log Extraction & Filtering Operators: `GREP` / `REGEXP_LIKE` and `AWK` (`pkg/proc`, `pkg/execution`, `pkg/api`)**:
  - Implemented high-performance scalar functions `GREP(text, pattern)` (with ANSI SQL standard alias `REGEXP_LIKE`) and `AWK(text, [delim], field_index)` (also aliased as `SPLIT_PART`).
  - Enables zero-copy, in-database text filtering and structured field extraction from unstructured raw logs and delimited strings without dumping to external terminal pipelines.
  - Supported `GREP`, `REGEXP_LIKE`, and `AWK` seamlessly in `SELECT` projections, `WHERE` predicate filters, and `GROUP BY` aggregation dimensions.
  - Added comprehensive test suites in `pkg/proc/builtins_test.go` and `pkg/api/sqlexec_test.go`.

- **Default Data Directory Resolution Relative to Executable Location (`cmd/server`)**:
  - Enhanced default `-dir` flag and server initialization to automatically resolve adjacent data directory (`<binary_dir>/../data`) when the server executable is located inside a `bin/` directory.
  - Prevents unintended database creation in disparate current working directories when executing `./bin/server` from arbitrary shell locations.
  - Added unit test `TestResolveDefaultDataDirFromExe` in `cmd/server/server_test.go`.

- **TPC-C VDBE Stored Procedure Single Atomic Transaction Encapsulation (`cmd/tpcc_vdbe`)**:
  - Refactored `runVDBENewOrder`, `runVDBEDelivery`, and `runVDBEStockLevel` in `cmd/tpcc_vdbe` to execute within explicit, atomic ACID transactions (`sess.BeginTx` and `exec.RunInTx`) rather than multi-statement ambient autocommit transactions.
  - Aligns VDBE TPC-C benchmark execution strictly with official TPC-C specification invariants (all order lines and district header mutations committed atomically in a single transaction).
  - Eliminates redundant multi-transaction Cgo begin/commit overhead across New-Order loops.

### Removed
- **Legacy Text JSON & Fallback Storage Codecs (`pkg/storage/wiredtiger`, `pkg/storage/memengine`)**:
  - Removed JSON and MessagePack fallback parsing from WiredTiger record decoding (`decodeRecord` and `decodeRow`), standardizing 100% on native binary tuple format (`0x01`).
  - Purged legacy `tables.json` disk loading, JSON-to-MessagePack auto-migration logic, and `legacyTableData` map conversion structures from the in-memory engine.
  - Removed legacy JSON-lines probing and scanning from `ReplayWAL`, standardizing AOF/WAL recovery exclusively on framed MessagePack payloads.
  - Standardized In-Memory OCC engine snapshot persistence strictly on `tables.mpk` (MessagePack metadata container) and OLTP row records on schema-ordered contiguous `Row` representations.

### Added
- **Foreign Key Dependency Validation on WiredTiger TruncateTable (`pkg/storage/wiredtiger`)**:
  - Enforced strict foreign key constraint checks in `TruncateTable` on the WiredTiger engine, matching the In-Memory engine's `ErrDependentObjectsExist` behavior when child tables reference the target.
  - Ensured atomic LSN progression on WiredTiger DDL truncations.

- **Direct Row Mutation Transaction APIs (`pkg/storage`, `pkg/storage/memengine`, `pkg/storage/wiredtiger`)**:
  - Added `InsertRow` and `UpdateRow` methods to the `storage.Transaction` interface contract across all storage backends.
  - Allows the VDBE bytecode VM and query executors to write contiguous `storage.Row` directly without allocating intermediate `map[string]Value` records.

- **Zero-Allocation UndoLog Optimization & Purge of Legacy Record Cloning (`pkg/storage/wiredtiger`)**:
  - Refactored `wtUndoOp` in `pkg/storage/wiredtiger/wt_engine.go` to store raw binary tuple bytes (`oldData []byte`) instead of cloned `map[string]Value` records.
  - Implemented `getRawBytesLocked` and `putRawBytesLocked` to achieve zero-copy savepoint rollbacks (`RollbackTo`) directly at the WiredTiger cursor level.
  - Purged redundant `cloneRecord` allocation helper to eliminate GC overhead on high-frequency `UPDATE` and `DELETE` paths.

- **Wire Protocol Session Read-Only Transaction Option Binding (`pkg/api`)**:
  - Bound session-scoped `transaction_read_only` variable and `SET TRANSACTION READ ONLY` directly into interactive and autocommit `BeginTx` transaction options.
  - Added `IsReadOnly()` and `TxOptions()` helper methods to `ClientSession` to ensure read-only transactions are strictly enforced down to the storage engine level.

- **Atomic Batched DML WAL Replay Optimization (`pkg/backup`)**:
  - Refactored `ApplyWALRecordWithOptions` in `pkg/backup/pitr.go` to batch contiguous DML mutations (`INSERT`, `UPDATE`, `DELETE`) within a single atomic transaction rather than allocating and committing per-row sessions.
  - Eliminates redundant begin/commit cycles and Cgo roundtrips across WAL replay loops, improving recovery and replication replay throughput.

- **Storage/Session Read-Only Defense in Depth & DDL Catalog Synchronization (`pkg/storage`, `pkg/catalog`, `pkg/backup`)**:
  - Enforced strict `ErrReadOnlyTransaction` and `ErrReadOnlyReplica` (SQLSTATE `25006`) errors across all storage mutations (`Insert`, `Update`, `Delete`) in In-Memory OCC and WiredTiger engines.
  - Propagated read-only error semantics cleanly to VDBE virtual machine and higher-layer SQL execution engines to prevent secondary replica data contamination.
  - Implemented `ApplyWALRecordWithOptions` in `pkg/backup/pitr.go` with `ddlHook` support and `OpDropPartition` replay handling.
  - Added `InvalidateTableStats` to `catalog.Catalog` for instantaneous CBO cache invalidation upon replicated DDL operations.

- **Transaction Lifecycle & MVCC Commit Timestamp / LSN Snapshot Binding (`pkg/storage`, `pkg/storage/memengine`, `pkg/storage/wiredtiger`)**:
  - Extended `storage.TxOptions` with `SnapshotLSN` and `SnapshotTimestamp` to enable deterministic consistent snapshot bounds across replication replicas.
  - Added `SnapshotLSN()`, `SnapshotTimestamp()`, `CommitLSN()`, and `CommitTimestamp()` to the `storage.Transaction` interface contract.
  - Implemented monotonic `CurrentLSN()` on `storage.Engine` across both In-Memory OCC and WiredTiger storage engines.
  - Ensured atomic assignment and exposure of committed LSN and unix nano timestamps upon transaction commit.

- **Zero-Allocation Compact Binary Tuple WAL & Replication Pipeline (`pkg/storage`, `pkg/storage/memengine`, `pkg/backup`)**:
  - Implemented `EncodeRow` and `EncodeRowToBuffer` in `pkg/storage/tuple.go` for schema-aware compact binary tuple encoding directly from contiguous `storage.Row` without `map[string]Value` conversions, achieving 29.75ns/op throughput (5x faster than map encoding).
  - Extended `WALOp` with `Data []byte`, allowing transaction commit (`tx.Commit`) to write raw binary tuples directly into WAL records with zero intermediate map allocations (`op.Record = nil`).
  - Optimized AOF replay (`ApplyWALRecord`) to decode binary tuples directly into `storage.Row` using `DecodeTupleToRow`, eliminating reflection and map allocations during crash recovery and replication log application.
  - Reduced WAL record serialization footprint by 60~70% and enabled zero-copy streaming for replication followers.

- **TPC-C VDBE Atomic Transaction Invariant Suite & Architecture Guidelines (`cmd/tpcc_vdbe`, `GEMINI.md`)**:
  - Added automated atomicity test suite `cmd/tpcc_vdbe/atomicity_test.go` verifying that TPC-C New-Order commits and rolls back atomically across both In-Memory and WiredTiger engines with zero state leakage.
  - Formalized Core Architectural Invariant Section 7 in `GEMINI.md` mandating strict All-or-Nothing atomic ACID transaction modeling across all benchmarks and multi-statement workloads.

- **Fine-Grained Sharded Locking Architecture for In-Memory OCC Engine (`pkg/storage/memengine`)**:
  - Replaced table-level exclusive locking during `Commit()` with 64-shard striped row locks (`[64]tableShard`), eliminating global table contention and serial blocking across concurrent write transactions.
  - Implemented hierarchical intent-shared locking (`td.mu.RLock()` for intent share vs `td.mu.Lock()` for DDL) and strictly ordered canonical lock acquisition (`tableNames` ascending, followed by `shardIdx` ascending) to mathematically eliminate transaction deadlocks (Rule 10).
  - Transitioned `GetRow`, `Get`, `hasKey`, and `memCursor.Next` to lightweight per-shard read locks, allowing concurrent point lookups and scans to proceed unblocked while other transactions commit on non-overlapping shards.
  - Accelerated transaction commit by unlocking memory shard locks immediately upon state mutation and prior to atomic WAL appending, minimizing critical sections and eliminating self-deadlocks during AOF rewrite compactions.

- **Tuple Serialization Buffer & VM Execution Frame Pooling via `sync.Pool` (`pkg/storage`, `pkg/proc/runtime`, `pkg/storage/wiredtiger`)**:
  - Implemented `tupleBufferPool` in `pkg/storage/tuple.go` (`GetTupleBuffer`, `PutTupleBuffer`, and `EncodeTupleToBuffer`) to eliminate heap allocations during high-frequency binary tuple encoding.
  - Integrated pooled byte buffers into WiredTiger's record serialization pipeline (`serializeRecordToBuffer`), avoiding byte slice allocations on every `putLocked` and `Update` operation.
  - Added `framePool` to T-SQL VDBE `Executor` in `pkg/proc/runtime/vm.go`, pooling and recycling `VMFrame` execution contexts across stored procedure invocations with comprehensive register and state cleanup.

- **Direct Row Passthrough Architecture for Query Execution & Storage Cursors (`pkg/storage`, `pkg/execution`)**:
  - Extended `storage.Cursor` interface with `Row() (storage.Row, error)` and `storage.Transaction` with `GetRow(tableName string, pk storage.Value) (storage.Row, error)` to pass raw slice-backed rows directly to execution engines without `map[string]Value` conversions.
  - Implemented `DecodeTupleToRow` in `pkg/storage/tuple.go` to unpack binary tuples directly into contiguous `Row` values, eliminating intermediate record allocations in WiredTiger cursor reads.
  - Added `FormatRow` in `pkg/execution/iterator.go` and updated `SeqScanIterator` and `IndexScanIterator` to format volcano execution tuples directly from `storage.Row` via O(1) column index projections.

- **In-Memory OCC Engine Contiguous Row Storage Transition (`pkg/storage/memengine`, `pkg/storage`)**:
  - Replaced map-based row storage (`map[string]storage.Record`) with contiguous slice-backed `Row` structures (`map[string]storage.Row`), drastically cutting Go pointer indirection, map hash computation, and GC tracing pressure across high-volume OLTP workloads.
  - Converted internal transaction mutation buffers (`local map[string]map[string]storage.Row`) and `rowChange` journals to operate on schema-ordered `Row` objects.
  - Optimized foreign key validation (`rowMatchesFK`) and secondary index key extraction (`extractIndexKeyFromRow`) to evaluate directly against ordered column slice indices without intermediate record map allocations.
  - Preserved transparent backward compatibility with legacy snapshots and WAL logs via automatic format detection and `legacyTableData` migration.

- **In-Memory OCC Zero-Copy Read-Only Optimization & Prefix Key Acceleration (`pkg/storage/memengine`, `pkg/api`)**:
  - Eliminated unnecessary map cloning in `Transaction.Get` for read-only transactions (`tx.opts.ReadOnly`), reducing heap allocations and GC pressure on high-frequency read paths.
  - Optimized `buildCompositePrefixKey` in `pkg/api/sqlexec_dml.go` using pre-allocated `strings.Builder` with capacity reservation to eliminate temporary slice and string allocations during composite index scans.

- **WiredTiger Engine Native Binary Tuple Codec Integration (`pkg/storage/wiredtiger`)**:
  - Connected `EncodeTuple` and `DecodeTuple` directly into WiredTiger's record serialization pipeline (`serializeRecord` and `decodeRecord` in `pkg/storage/wiredtiger/wt_engine.go`).
  - Records inserted and updated into WiredTiger B+Tree tables are now stored as ultra-compact binary tuples with zero column name repetition, halving the raw Cgo payload size transferred across the engine boundary.
  - Implemented multi-tier decoding fallback: checks version tag `0x01` to parse binary tuples first, gracefully falling back to MessagePack or JSON for 100% backward compatibility with preexisting tables.
  - Enhanced `WTCursor` with table schema context to allow direct zero-alloc tuple unpacking during sequential and index scans.

- **Schema-Aware Compact Binary Tuple Codec & Row Architecture (`pkg/storage`)**:
  - Implemented schema-aware binary tuple serialization (`EncodeTuple` and `DecodeTuple` in `pkg/storage/tuple.go`): features a 1-byte version tag, compact bit-packed null bitmap, and sequentially packed typed payloads (varint integers, IEEE-754 floats, unix nano timestamps, and length-prefixed strings).
  - Achieved a further 50% storage footprint reduction over compact MessagePack (103 bytes vs 204 bytes, and 92.7% reduction vs JSON 1413 bytes) with sub-100ns encoding throughput (76.6ns/op).
  - Introduced the ordered `Row` struct (`type Row struct { Values []Value }`) with bidirectional zero-loss conversion helpers `TableSchema.RecordToRow` and `TableSchema.RowToRecord`.
  - Added comprehensive round-trip tests and benchmarks in `pkg/storage/tuple_test.go`.

- **High-Performance Compact MessagePack Codec & Index Key Encoding Acceleration (`pkg/storage`, `pkg/storage/memengine`)**:
  - Implemented custom MessagePack `CustomEncoder` and `CustomDecoder` for `storage.Value` (`pkg/storage/value_codec.go`): encodes values into a compact 2-element array `[DataType, Payload]`, slashing serialized `Value` footprint from 89 bytes down to 3 bytes (96.6% reduction) and 3-column record footprint from 279 bytes to 35 bytes (87.5% reduction).
  - Maintained 100% backward compatibility with legacy map-based `tables.mpk` snapshots and WAL logs via automatic `msgpcode` format detection.
  - Accelerated composite index key encoding (`EncodeIndexKeyPart`) by replacing reflection-based `fmt.Sprintf("%016x")` with unrolled bit-shift hex formatting, boosting throughput by 5.1x (72ns -> 14ns per op).
  - Optimized composite index extraction (`extractIndexKey`) in `memengine` using `strings.Builder` to eliminate intermediate string allocations.
  - Added comprehensive round-trip tests and benchmarks across all data types in `pkg/storage/codec_test.go`.

- **ClickHouse-Style Auto Rolling Range Partitioning & O(1) Fast Drop Partition (`pkg/storage`, `pkg/planner`, `pkg/execution`, `pkg/api`)**:
  - Implemented intuitive ClickHouse-style range table partitioning via `CREATE TABLE ... PARTITION BY { toYYYYMM(col) | MONTH(col) | toYYYYMMDD(col) | DAY(col) | toYYYY(col) | YEAR(col) | col }`.
  - Added Auto Rolling partition management: partitions are created and tracked dynamically upon row insertion without requiring cumbersome manual partition scheme pre-creation.
  - Implemented $O(1)$ fast partition dropping via `ALTER TABLE <table_name> DROP PARTITION '<partition_id>'` (e.g. `ALTER TABLE logs DROP PARTITION 'p_archive'`), instantly purging rows and cleaning secondary indexes.
  - Added Cost-Based Optimizer partition pruning (`PrunePartitions` in `pkg/planner/pruning.go`) that evaluates equality, range (`<`, `<=`, `>`, `>=`), `BETWEEN`, and `IN` predicates on partition columns, skipping non-matching partitions with zero row comparisons.
  - Integrated partition metrics and pruning feedback into `EXPLAIN` text and PostgreSQL `EXPLAIN (FORMAT JSON)` for graphical GUI tools.
  - Added partition introspection via `SHOW PARTITIONS [FROM] <table_name>` and virtual system catalog views `system.partitions` / `sys.partitions`.
  - Supported persistence across disk snapshots (`tables.mpk`) and atomic crash recovery via WAL/AOF (`OpDropPartition`).
  - Added comprehensive test suites in `pkg/api/partition_test.go` and `pkg/planner/pruning_test.go`.

- **Comprehensive `pg_catalog` & `information_schema` Virtual Views for PostgreSQL GUI Tools and ORM Compatibility (`pkg/api/sqlexec_pgcatalog.go`, `pkg/api/sqlexec_dbcc.go`, `pkg/wire`)**:
  - Implemented virtual system views in `pg_catalog` (`pg_database`, `pg_namespace`, `pg_class`, `pg_type`, `pg_attribute`, `pg_constraint`, `pg_index`, `pg_roles`, `pg_user`, `pg_am`, `pg_settings`, `pg_stat_user_tables`, `pg_stat_user_indexes`, `pg_statio_user_tables`, `pg_locks`, `pg_stat_activity`, `pg_proc`, `pg_views`, and related stubs) with deterministic OIDs and canonical PostgreSQL data type mappings.
  - Implemented virtual views in `information_schema` (`tables`, `columns`, `schemata`, `routines`, `table_constraints`, `key_column_usage`, `referential_constraints`, `constraint_column_usage`, `views`, and role grants).
  - Accurately generates PRIMARY KEY (`contype='p'`), UNIQUE (`contype='u'`), and FOREIGN KEY (`contype='f'`) constraints to render schema relationship diagrams in GUI tools.
  - Enables out-of-the-box metadata introspection, schema navigation, and query execution for GUI tools (DBeaver, DataGrip, psql, pgAdmin) and ORM reflection engines (SQLAlchemy, Hibernate, GORM).
  - Extracted shared `buildVirtualCatalogResult` helper for unified projection, WHERE filtering, ORDER BY sorting, and LIMIT trimming.
  - Added end-to-end integration tests in `pkg/api/pgcatalog_test.go` and `pkg/wire/server_test.go`.

- **PGWire Transaction Status ('I'/'T'/'E') & Standard SQLSTATE Error Protocol (`pkg/wire`, `pkg/api`)**:
  - Implemented dynamic `ReadyForQuery` transaction status synchronization: emits `'I'` (Idle outside transaction), `'T'` (In active transaction block), and `'E'` (In aborted transaction block).
  - Enforced PostgreSQL transaction abort semantics on PGWire sessions: commands within an aborted transaction are rejected with `25P02` until explicit `ROLLBACK` is issued.
  - Enhanced `WriteErrorWithCode` with standard PostgreSQL SQLSTATE codes (`42P01`, `42601`, `42501`, `25P02`, `23505`, `57014`, `XX000`).
  - Added runtime column data type OID inference (`inferPgOID`) for Simple Query and Extended Query `RowDescription` packets.
  - Added full test coverage in `pkg/wire/server_test.go` (`TestWire_TransactionStatusAndSQLState`).

- **PostgreSQL Wire Protocol Password Authentication Handshake (`pkg/wire`, `pkg/auth`, `pkg/api`)**:
  - Implemented PostgreSQL v3 StartupMessage parameter parsing (`parseStartupParams`) for `user`, `database`, and `application_name`.
  - Added `AuthenticationCleartextPassword` (`'R'` code 3) and `AuthenticationMD5Password` (`'R'` code 5) protocol messages.
  - Integrated with `pkg/auth` RBAC server login verification (`AuthenticateLogin`), automatically challenging passwords for secured users and rejecting invalid credentials with SQLSTATE `28P01`.
  - Seamlessly bound authenticated username directly to `ClientSession.User` (`SetSessionUser`) for downstream RBAC table permission enforcement.
  - Added comprehensive integration tests in `pkg/wire/server_test.go` (`TestWire_PasswordAuthentication`).

- **Query Plan Visualizer & PostgreSQL Standard `EXPLAIN (FORMAT JSON)` Support (`pkg/planner/explain.go`, `pkg/api/sqlexec_dml.go`)**:
  - Implemented standard PostgreSQL `EXPLAIN [ ( option [, ...] ) ]` parser (`ParseExplainOptions`) supporting `ANALYZE`, `VERBOSE`, `COSTS`, `BUFFERS`, and `FORMAT {TEXT | JSON | YAML | XML}`.
  - Implemented canonical PostgreSQL `EXPLAIN (FORMAT JSON)` serializer (`FormatPostgresPlanJSON`) enabling full graphical visual plan tree rendering in GUI tools (DBeaver, DataGrip, pgAdmin).
  - Added DML statement EXPLAIN support (`EXPLAIN INSERT`, `EXPLAIN UPDATE`, `EXPLAIN DELETE`) with `NodeModifyTable` plan trees and primary key index scan resolution.
  - Added unit and regression tests in `pkg/api/explain_test.go`.

## [0.10.0]

### Changed
- **Open Source Licensing: GNU General Public License v3 (GPL-3.0-or-later)**:
  - Formally consolidated project license under the GNU General Public License v3 (`GPL-3.0-or-later`) across `LICENSE` and `README.md`.
  - Maintained commercial dual-licensing path for enterprise deployments requiring custom proprietary embedding terms.

- **Architectural Invariant: Database Isolation Strategy (Instance-Based Isolation)**:
  - Formally codified instance-level isolation (Process / Container per Database) in `GEMINI.md` as a permanent core architectural invariant.
  - Specified out `USE <dbname>` catalog multiplexing in favor of physical process/container separation, guaranteeing zero-shared blast radius, independent CPU/RAM/descriptor limits, crash resilience, and eliminating cross-database catalog lock contention.

- **Architectural Invariant: Transaction Isolation & Concurrency Model**:
  - Formally codified canonical Non-Blocking Snapshot Isolation / Read Committed with Optimistic/Hazard Concurrency Control in `GEMINI.md`.
  - Readers never block writers and writers never block readers, eliminating traditional 2PL shared read locks.
  - Formally specified out/deferred complex SSI dependency graphs and `READ UNCOMMITTED` levels in favor of high-throughput non-blocking OLTP execution.

- **Architectural Invariant: Self-Contained Single Binary (Zero-External-Dependency)**:
  - Formally codified full-stack self-containment in `GEMINI.md`: core DB, PGWire/TDS wire protocols, REST API, embedded Web Studio, pooler, cron, mailer run entirely from a single static Go binary.
  - Explicitly specified out external distributed orchestrators/brokers (ZooKeeper, etcd, Consul, Kafka, RabbitMQ) from the database kernel.

- **Architectural Invariant: Scale-Up Primacy & WAL Replication Topology**:
  - Formally codified vertical scale-up hardware saturation and 1-Writer Multi-Reader (Primary-Replica) WAL streaming topology in `GEMINI.md`.
  - Eliminated distributed 2PC write penalties to preserve sub-microsecond single-node transaction speed (16,000+ TPS).
  - Explicitly specified out distributed multi-master sharding in favor of high-availability WAL replication and failover promotion.

### Performance
- **VDBE Bytecode Engine Primary Key O(1) Fast-Path Optimization (`pkg/proc/runtime/vm.go`, `pkg/proc/parser.go`, `cmd/tpcc_vdbe`)**:
  - Replaced hardcoded `"id"` column checks in `execSelectInto`, `OpUpdate`, and `OpDelete` with dynamic primary key metadata resolution via `isPKCol` and `extractSimpleEq`.
  - Generalized single-column equality predicate parsing in `parseUpdate` and `parseDelete` so any column equality emits targeted `UpdateStmt` and `DeleteStmt` ASTs.
  - Implemented an O(1) point lookup fast-path using `f.tx.Get(table, pkVal)` in `execSelectInto`, `execUpdateWhere`, and `execDeleteWhere`, eliminating table-wide full scans on non-`id` primary key lookups (`w_id`, `d_key`, `c_key`, `s_key`, `no_key`).
### Refactored
- **Codebase Simplification & Deletion-First Cleanups (Rules 15, 16, 30)**:
  - **Daemon CLI Aliasing (`cmd/server/main.go`)**: Bound both `-d` and `-daemon` flags directly to a single `var daemon bool` variable via `flag.BoolVar`, removing duplicate flag pointers and compound boolean checks.
  - **Transaction & Savepoint Slicing Consolidation (`pkg/api/sqlexec.go`)**: Introduced `trimAnyPrefix` helper to unify prefix matching and slicing across `SAVEPOINT`, `RELEASE`, and `ROLLBACK`, eliminating redundant substring slicing loops.
  - **Query Log Configuration Alignment (`pkg/config/config.go`, `cmd/server/main.go`)**: Removed redundant `Enabled` boolean flags from `SlowQueryLogConfig` and `GeneralQueryLogConfig`, standardizing on empty path `""` as canonical disabled state. Deduplicated CLI resolution with `resolveLogFilePath`.
  - **Doctor Health Check Socket Safety (`cmd/server/doctor.go`)**: Checked for empty listener addresses before probing TCP ports, preventing unintended ephemeral socket allocations for disabled services.
  - **Zero-Allocation Hot Path Precompilation (`pkg/api/sqlexec_auth.go`)**: Hoisted function-level `regexp.MustCompile` invocations into static package-level variables for authentication DDL/DCL execution.

### Added
- **Subtotal & Grand Total Aggregation Engine (`GROUP BY ROLLUP`, `CUBE`, `GROUPING()`) (`pkg/proc`, `pkg/planner`, `pkg/execution`, `pkg/api`)**:
  - Implemented ANSI SQL / T-SQL `GROUP BY ROLLUP(...)` and `GROUP BY CUBE(...)` single-pass multi-grouping aggregation engine.
  - Supported T-SQL syntax forms: `GROUP BY ROLLUP(...)` / `GROUP BY CUBE(...)` and trailing `GROUP BY ... WITH ROLLUP` / `GROUP BY ... WITH CUBE`.
  - Added bitmask-driven single-pass accumulator mapping: generates $N+1$ hierarchical levels for `ROLLUP` and $2^N$ combinatorial grouping sets for `CUBE` without redundant table rescans.
  - Implemented standard `GROUPING(col)` aggregate function returning `1` for rolled-up/subtotal NULL dimensions and `0` for regular groupings.
  - Implemented deterministic hierarchical subtotal sorting so subtotals appear naturally grouped under parent dimensions followed by grand totals.
  - Integrated `HAVING` filters across all subtotals and grand totals.
  - Added dedicated integration test suite in `pkg/api/rollup_cube_test.go` covering single-column and multi-column ROLLUP, CUBE cross-tabulation, WITH ROLLUP syntax, and HAVING filters.
- **Window Frame Specification (`ROWS BETWEEN ... PRECEDING / FOLLOWING`) (`pkg/planner`, `pkg/execution`, `pkg/api`)**:
  - Implemented ANSI SQL / T-SQL window frame specifications: `ROWS BETWEEN <start> AND <end>` and shorthand forms (`ROWS <bound> PRECEDING`).
  - Supported frame bounds: `UNBOUNDED PRECEDING`, `N PRECEDING`, `CURRENT ROW`, `N FOLLOWING`, and `UNBOUNDED FOLLOWING`.
  - Added sliding window frame aggregation for `COUNT`, `SUM`, `AVG`, `MIN`, and `MAX` in the window execution engine.
  - Defaults to cumulative running total (`ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW`) when `ORDER BY` is specified without an explicit frame clause.
  - Added dedicated test suite in `pkg/api/window_test.go` (`TestWindow_Frames_RunningTotalAndMovingAvg`) covering running totals, centered moving averages, and moving sums.
- **Real-Time Time-Bucket Analytics Engine (`DATETRUNC`, `DATE_BUCKET`) (`pkg/proc`, `pkg/execution`, `pkg/api`)**:
  - Implemented T-SQL 2022 and ANSI SQL `DATETRUNC(datepart, date)` and `DATE_TRUNC(datepart, date)` for date truncation (`year`, `quarter`, `month`, `week`, `day`, `hour`, `minute`, `second`, `millisecond`).
  - Implemented T-SQL `DATE_BUCKET(datepart, width, date [, origin])` for custom time-bucket aggregations (e.g. 5-minute, 15-minute, 2-hour intervals) aligned to clock boundaries.
  - Enabled pushdown time-bucket streaming aggregation in `GROUP BY DATE_BUCKET(minute, 5, timestamp)` with zero unnecessary string allocations.
  - Added unit test coverage in `pkg/proc/builtins_test.go` and query integration tests in `pkg/api/sqlexec_test.go` (`TestSQLExecutor_TimeBucketGrouping`).
- **Multi-Protocol Listener Granular Opt-Out (`pkg/config`, `cmd/server`)**:
  - Implemented clean, zero-redundancy listener opt-out for PostgreSQL (`:5433`), TDS (`:1433`), and HTTP (`:8090`) following the Deletion-First / KISS rule.
  - Eliminated ad-hoc boolean flags by establishing a single universal convention: providing an empty address string (`""`) disables that listener across both CLI flags (`-pg=""`, `-tds=""`, `-http=""`) and JSON configuration (`"pg_addr": ""`).
  - Allowed running in specialized modes: pure REST/Web-only (both wire protocols disabled), headless DB-only (HTTP disabled), or single-protocol standalone with zero port conflicts.
  - Added unit test coverage in `pkg/config/config_test.go` (`TestNetworkConfig_OptOut`).

- **T-SQL `FOR JSON` Clause Engine (`FOR JSON PATH`, `AUTO`) (`pkg/api`)**:
  - Implemented native Microsoft T-SQL `FOR JSON PATH` and `FOR JSON AUTO` query clauses returning query results formatted directly as standard JSON strings.
  - Supported standard T-SQL JSON options:
    - `WITHOUT_ARRAY_WRAPPER`: Emits single un-enclosed JSON objects without square bracket array wrappers.
    - `ROOT('root_name')`: Wraps top-level JSON elements in a named parent object.
    - `INCLUDE_NULL_VALUES`: Preserves null keys in serialized JSON outputs instead of omitting them.
    - Dot notation nesting: `col AS [parent.child]` automatically creates nested JSON object hierarchies (`{"parent": {"child": ...}}`).
  - Standard column header identifier: Emits MSSQL standard `JSON_F52E2B61-18A1-11d1-B105-00805F49916B` single-row JSON string output.
  - Added dedicated test suite in `pkg/api/for_json_test.go` covering basic path arrays, without array wrapper, root elements, and dot-notation nested objects.

- **REST API Raw JSON Array Output Format (`POST /api/sql?format=array`) (`pkg/api`)**:
  - Implemented configurable JSON output formatting on `POST /api/sql` supporting both query parameter (`?format=array|records|raw`) and request body (`{"format": "array"}`).
  - Preserved the production-standard metadata envelope (`{ "success": true, "columns": [...], "rows": [...], "rows_affected": ... }`) as the default representation to guarantee robust error handling and DML observability.
  - Enabled clients to directly receive a pure JSON record array (`[ { ... }, { ... } ]`) bypassing outer wrappers for effortless frontend (`res.map()`) and microservice pipeline integration.
  - Added unit test coverage in `pkg/api/server_test.go` (`TestAPI_ExecuteSQL_FormatArray`) and updated `doc/API_REFERENCE.md`.

- **Composite Index Multi-Column Range Search & Descending Scan (`pkg/storage`, `pkg/execution`, `pkg/api`)**:
  - Implemented order-preserving key encoding `storage.EncodeIndexKeyPart` ensuring strict byte-level monotonic ordering for numeric (`int64`, `float64`), temporal (`date`, `time`, `datetime`), and textual composite index columns.
  - Implemented multi-column composite index range scanning (`findIndexAndBounds`, `parseWhereConditions`) combining leading equality predicates (`a = ?`) with range bounds (`b >= ?`, `b > ?`, `b <= ?`, `b < ?`, `b BETWEEN ? AND ?`) on the subsequent indexed column.
  - Added `IndexScanDesc` method to `storage.Transaction`, `memengine.Transaction`, and `wiredtiger.WTTx` for reverse cursor iteration.
  - Added `Desc` option to `IndexScanIterator` and optimized `execSelect` to bypass in-memory sorting passes when `ORDER BY ... DESC` matches index order.
  - Added comprehensive unit tests in `pkg/api/composite_index_test.go` verifying prefix equality, range bounds, and descending scans.

- **T-SQL PIVOT Clause Engine (`pkg/api`)**:
  - Implemented native Microsoft T-SQL `PIVOT` operator parser (`hasPivot`, `parsePivotQuery`) supporting direct table sources and derived subqueries (`(SELECT ...) AS src PIVOT (...) AS pvt`).
  - Implemented cross-tabulation and aggregation execution pipeline (`execPivotSelect`) supporting `SUM`, `COUNT`, `AVG`, `MIN`, and `MAX` aggregate functions across dynamic column value targets (`FOR col IN ([val1], [val2], ...)`).
  - Supported bracket column identifiers (`[Q1]`, `[Junior]`), outer projection aliases (`[Q1] AS FirstQuarter`), outer `WHERE` predicate filtering on pivoted columns, and outer `ORDER BY` sorting.
  - Added dedicated test suite in `pkg/api/pivot_test.go` covering `SUM`, `COUNT`, `AVG`, `MIN`, `MAX`, derived subqueries, table sources, aliases, and filtering.

- **T-SQL UNPIVOT Clause Engine (`pkg/api`)**:
  - Implemented native Microsoft T-SQL `UNPIVOT` operator parser (`hasUnpivot`, `parseUnpivotQuery`) supporting direct table sources and derived subqueries (`(SELECT ...) AS src UNPIVOT (...) AS unpvt`).
  - Implemented reverse-pivoting execution pipeline (`execUnpivotSelect`) transforming wide column structures into normalized name-value row pairs (`<val_col> FOR <name_col> IN (<col1>, <col2>, ...)`).
  - Preserved non-unpivoted columns per row, skipped NULL values according to T-SQL relational semantics, and handled bracket escapes (`[Math]`, `[English]`).
  - Supported outer projection expressions/aliases, outer `WHERE` filtering on unpivoted columns, and outer `ORDER BY` sorting.
  - Added comprehensive test coverage in `pkg/api/pivot_test.go` (`TestUnpivot_Basic`, `TestUnpivot_WithSubqueryAndBracketSyntax`).

- **Native VDBE Bytecode Direct Execution for Scalar & Point Queries (`pkg/proc`, `pkg/api`)**:
  - Implemented `OpResultRow` opcode in `pkg/proc/bytecode.go` and `pkg/proc/runtime/vm.go` to directly evaluate and emit rows for table-less scalar / constant SELECT queries (`SELECT 1 + 1`, `SELECT GETDATE()`, etc.) bypassing Volcano relational planner and execution trees.
  - Implemented `OpPointSelect` opcode for single-table Primary Key point lookups (`WHERE pk = ?`) executing directly via O(1) `tx.Get()` storage lookups and register projection.
  - Added primary key constraint verification (`isPKCol`) to ensure non-PK equality predicates safely delegate to relational execution (`OpRelQuery`) preserving multi-row correctness.
  - Routed table-less scalar queries from `api.execSelect` directly to VDBE bytecode execution (`execVDBESelect`), maintaining session variable isolation (`@@SPID`, `@@IDENTITY`).
  - Added comprehensive test suite in `pkg/api/vdbe_select_test.go` verifying scalar expressions, functions, aliases, session variable bindings, and bytecode disassemblies.

- **Dynamic SQL Execution & `sp_executesql` Engine (`pkg/api`)**:
  - Implemented dynamic SQL statement execution supporting direct string literals (`EXEC ('SELECT ...')`), session variable references (`EXEC (@sql)`, `EXEC @sql`), and string concatenation expressions with `+` (`EXEC ('SELECT ' + @col + ' FROM ' + @tbl)`).
  - Implemented full Microsoft T-SQL `sp_executesql` parameterization engine with support for positional and named parameters (`@stmt = N'...', @params = N'...', @id = 1`), `OUTPUT` parameter syntax, and safe session variable binding.
  - Hardened parameter and session variable substitution with word boundary detection (`\b`), quotation insulation, and length-descending sorting to prevent partial-token collisions.
  - Added comprehensive test suite in `pkg/api/dynamic_sql_test.go` covering literal execution, variable binding, `sp_executesql` parameterization, quote protection, string concatenation, and dynamic DDL/DML.
- **Extended Data Types Support (UUID, VARBINARY, DATE, TIME) (`pkg/storage`, `pkg/api`, `pkg/proc`, `pkg/wire`)**:
  - Extended core storage engine type system (`pkg/storage/engine.go`) with `TypeUUID`, `TypeBinary`, `TypeDate`, and `TypeTime`.
  - Maintained Go map key comparability invariant on `storage.Value` by storing binary representations in `BinVal string` and exposing bytes via `.Bytes() []byte`.
  - Added dedicated type parsing, serialization, and normalized comparisons in `pkg/storage/types_extended.go`.
  - Updated DDL/DML parsers (`pkg/api/sqlexec_ddl.go`, `pkg/api/sqlexec_dml.go`) and procedure parsers (`pkg/proc/parser.go`, `pkg/proc/parser/antlr/ast_builder.go`) for `UUID`/`UNIQUEIDENTIFIER`, `VARBINARY`/`BYTEA`/`BLOB`, `DATE`, and `TIME`.
  - Configured PostgreSQL wire protocol type OID mappings (`pkg/wire/server.go`) for `DATE` (1082), `TIME` (1083), `UUID` (2950), and `BYTEA` (17).
  - Added full test coverage in `pkg/storage/types_extended_test.go` and end-to-end DDL/DML verification in `pkg/api/extended_types_test.go`.
- **Continuous WAL Archiving & Point-In-Time Recovery (PITR) (`pkg/backup`, `cmd/server`)**:
  - Implemented continuous WAL archiver (`pkg/backup/wal_archive.go`) managing rotation, boundary detection (`MinLSN`, `MaxLSN`, timestamps), and atomic persistence to `wal_archive/` repository.
  - Implemented Point-In-Time Recovery engine (`pkg/backup/pitr.go`) restoring baseline snapshot archives and incrementally replaying committed transactions up to specific target timestamps or LSNs.
  - Exported thread-safe `ApplyWALRecord` and `ParsePKValue` in `pkg/storage/memengine` with cross-engine fallback supporting both In-Memory OCC and WiredTiger storage engines.
  - Added CLI flags `--wal-archive`, `--restore-time`, `--restore-lsn`, and `--archive-wal` in `cmd/server/main.go` for automated DR operations and disaster recovery pipelines.
  - Added comprehensive test suite in `pkg/backup/pitr_test.go` covering WAL segment rotation, manifest tracking, timestamp-based recovery, and LSN-targeted recovery.
- **Self-Diagnostic Health Verification CLI (`--doctor`) (`cmd/server`)**:
  - Implemented standalone system health diagnostic command `--doctor` complying with Rule 28.
  - Verifies host environment (OS, Arch, Go version, logical CPUs, memory footprint), filesystem permissions (atomic R/W probe, path normalization, latency), and network port bindings (HTTP, PostgreSQL, TDS).
  - Validates storage engines integrity across In-Memory OCC (DDL, transaction commit/rollback) and WiredTiger B+Tree (CGo build tag, ACID write/read).
  - Validates dual-parser architecture (Primary Pratt fast-path & Secondary ANTLR fallback) and VDBE bytecode compiler/VM execution.
  - Verifies TLS cryptography (dynamic self-signed certificate generation / keypair validity) and authentication hashing subsystem.
  - Added unit test suite in `cmd/server/doctor_test.go` verifying 100% test pass rate with 0 failures.

## [0.9.0]

### Performance
- **Zero-Copy Streaming Cursor (`pkg/storage/memengine`)**:
  - Eliminated full-table row materialization bottlenecks in `Scan`, `IndexScan`, and `IndexOnlyScan`.
  - Replaced intermediate `merged := make(map[string]storage.Record)` map and `records := make([]storage.Record, len(keys))` slice allocations with a streaming cursor (`memCursor`) that retains sorted primary keys and resolves records lazily on demand during `Next()`.
  - Added on-demand record synthesis via `resolver` closure for `IndexOnlyScan` to eliminate pre-allocation of covering index records.
  - Achieved ~80% reduction in memory allocations (from 79,216 B/op down to 16,480 B/op) and 75% fewer allocations (from 8 down to 2 allocs/op) in full-scan benchmarks (`BenchmarkMemCursor_Scan`).

### Added
- **Prometheus `/metrics` Observability & Plan Cache Statistics (`pkg/api`, `pkg/proc`)**:
  - Enhanced Prometheus `/metrics` endpoint with runtime Go metrics: `lionsql_memory_alloc_bytes`, `lionsql_memory_sys_bytes`, `lionsql_memory_heap_alloc_bytes`, and `lionsql_goroutines`.
  - Added atomic execution plan cache hit/miss tracking (`lionsql_plan_cache_hits_total`, `lionsql_plan_cache_misses_total`) in `PlanCache` (`pkg/proc/cache.go`).
  - Added test coverage in `pkg/api/metrics_test.go` verifying the exposition of all system and plan cache metrics.
- **Transaction Savepoints & Partial Rollback (`pkg/storage`, `pkg/api`)**:
  - Implemented multi-transaction savepoint support via `SAVE TRANSACTION <name>`, `SAVE TRAN <name>`, and `SAVEPOINT <name>`.
  - Implemented partial rollback to savepoints via `ROLLBACK TRANSACTION <name>`, `ROLLBACK TRAN <name>`, and `ROLLBACK TO [SAVEPOINT] <name>`.
  - Implemented ANSI SQL / PostgreSQL standard `RELEASE SAVEPOINT <name>` (and `RELEASE <name>`) across In-Memory OCC (`memengine`) and WiredTiger (`wt_engine`) storage engines.
  - Added `ReleaseSavepoint` contract to `storage.Transaction` interface.
  - Expanded test suite in `pkg/api/savepoint_test.go` covering basic, nested, error cases, stored procedures, and savepoint releases with 100% pass rate.
- **DML OUTPUT Clause Support (`pkg/proc`, `pkg/api`)**:
  - Implemented T-SQL `OUTPUT` clause for `INSERT`, `UPDATE`, and `DELETE` statements (`OUTPUT INSERTED.*`, `OUTPUT DELETED.*`, explicit column projections, and aliases).
  - Added `TokenOutput` token and AST extensions (`OutputCols []string` in `InsertStmt`, `UpdateStmt`, `DeleteStmt`).
  - Implemented `parseOutputClause()` and `evaluateOutputRow()` to project before/after row states into client query result sets (`QueryResult.Columns` and `QueryResult.Rows`).
  - Added arithmetic expression evaluation (`evalUpdateExpr`) in `UPDATE` statements (e.g., `SET price = price + 10`).
  - Added comprehensive integration test suite in `pkg/api/output_clause_test.go` covering single-row, multi-row, DELETED/INSERTED aliases, and wildcard projections across INSERT, UPDATE, and DELETE.
- **Native T-SQL VDBE Bytecode TPC-C Benchmark Driver (`cmd/tpcc_vdbe`)**:
  - Implemented standalone TPC-C benchmark binary (`cmd/tpcc_vdbe/main.go`) modeling all 9 TPC-C relational tables and transactions as precompiled Microsoft T-SQL stored procedures (`TPCC_NewOrderHeader`, `TPCC_NewOrderLine`, `TPCC_Payment`, `TPCC_OrderStatus`, `TPCC_Delivery`, `TPCC_StockLevel`).
  - Precompiles all T-SQL procedures into VDBE bytecode (`*proc.Program`), registers them into `runtime.PlanCache`, and executes concurrent client worker transactions strictly through the virtual machine runtime (`executor.Run`) with zero AST/graph scan overhead.
  - Supports both In-Memory OCC and WiredTiger storage engines, producing real-time tpmC, TPS, P50/P95/P99 latency distribution, and serialization conflict statistics.
- **RBAC Authorization & Permission Engine (`pkg/auth`, `pkg/api`)**:
  - Implemented SQL Server / ANSI SQL role-based access control with `Login`, `User`, `Privilege` (`SELECT`, `INSERT`, `UPDATE`, `DELETE`, `ALL`), and `GrantType` (`GRANT`, `DENY`).
  - Added support for `CREATE LOGIN <name> WITH PASSWORD = '...'`, `ALTER LOGIN <name> WITH PASSWORD = '...'`, and `DROP LOGIN [IF EXISTS] <name>`.
  - Added support for `CREATE USER <name> [FOR LOGIN <login>]` and `DROP USER [IF EXISTS] <name>`.
  - Added support for `GRANT <privilege> ON [TABLE] <tbl> TO <user>`, `REVOKE <privilege> ON [TABLE] <tbl> FROM <user>`, and `DENY <privilege> ON [TABLE] <tbl> TO <user>` with explicit DENY taking precedence.
  - Implemented execution context switching via `SETUSER '<user>'` / `SETUSER` (revert) and `EXECUTE AS USER = '<user>'` / `REVERT`.
  - Integrated `checkTableAccess()` across all DML operations (`SELECT`, `INSERT`, `UPDATE`, `DELETE`), ensuring unprivileged principals are prevented from accessing unauthorized relations.
  - Built-in administrator bypass for `sa`, `admin`, and `dbo` principals.
  - Added unit test suite in `pkg/auth/rbac_test.go` and full end-to-end integration test suite in `pkg/api/rbac_test.go`.
- **Session Query Timeout & Automatic Timeout Interrupt (`pkg/api`)**:
  - Implemented automatic query timeout enforcement in `ExecuteSessionSQLContext` (`pkg/api/sqlexec.go`) supporting session configuration variables `SET QUERY_TIMEOUT = <ms>` (and `SET statement_timeout = '<duration>'`).
  - Added HTTP REST API timeout support in `POST /api/sql`: accepts JSON field `timeout_ms`, HTTP request header `X-Query-Timeout`, and query parameter `?timeout_ms=<ms>`.
  - Propagates `context.WithTimeout` automatically across Volcano execution operators and VDBE VM instruction loops, terminating long-running queries gracefully with `canceling statement due to statement timeout` (Rule 34).
  - Added unit test suite in `pkg/api/query_cancel_test.go` covering session timeouts, timeout disabling via 0, statement_timeout aliases, and HTTP payload/header timeouts.
- **Multi-Table Chained Joins & CBO Join Tree Optimization (`pkg/planner`, `pkg/api`)**:
  - Implemented Cost-Based Join Reordering in `BuildMultiJoinPlanWithStats` (`pkg/planner/planner.go`) for chained multi-table queries (3+ tables).
  - Evaluates all valid permutations of contiguous INNER joins, filtering out disconnected cartesian products via `checkAndOrientJoinKeys` and automatic left/right key orientation.
  - Computes TotalCost for each candidate left-deep join tree (Hash Join vs Index Nested Loop Join) to select the execution order that minimizes intermediate cardinality and probe costs.
  - Added unit test suite in `pkg/planner/cbo_join_test.go` verifying that smaller tables and indexed relations are prioritized in join ordering.
  - Added end-to-end integration test suite in `pkg/api/cbo_join_test.go` verifying 3-table and 4-table chained joins (`customers` -> `orders` -> `order_items` -> `products`) with projection, WHERE filters, and EXPLAIN validation.
- **Composite Index Multi-Column Prefix Scan**: Added FindBestCompositeIndex, execIndexSelect, parseEqualityConditions, buildCompositePrefixKey for AND-predicate composite index prefix scans in pkg/storage, pkg/planner, pkg/api. Fires before VDBE for equality-only WHERE clauses. Tested with 7 sub-tests in composite_index_test.go.
- **Unified JSON Configuration & Deterministic Precedence Hierarchy (`pkg/config`, `cmd/server`)**:
  - Implemented `pkg/config` defining structured, hierarchical configuration schema (`Server`, `Network`, `Auth`, `Resources`, `Logging`) with production-ready zero-config defaults (`DefaultConfig()`).
  - Added atomic config persistence via swap files and atomic rename (`WriteToFileAtomic`) complying with Rule 1 and Rule 89.
  - Implemented auto-discovery mechanism (`AutoDiscoverConfig`): explicit path > `./lionsql.json` > `<dir>/lionsql.json` > Built-in Defaults (Rule 82, 87).
  - Enforced deterministic configuration precedence hierarchy (`flag.Visit`): CLI Arguments > JSON Config File > Built-in Defaults (Rule 88).
  - Added CLI flags `--config <path>` to specify custom config files and `--init-config [path]` to generate formatted `lionsql.json` template.
  - Added comprehensive unit tests in `pkg/config/config_test.go` covering defaults, partial overlays, atomic writes, and discovery paths.
- **Slow Query JSON Log File Persistence & General Query Log Engine (`pkg/api`, `cmd/server`)**:
  - Implemented `RotatingLogWriter` (`pkg/api/rotating_logger.go`) providing thread-safe append-only file persistence with bounded size caps (default 5MB) and automatic log rotation (`.1` backup) complying with Rule 40 and Rule 5.
  - Enhanced `SlowQueryLogger` (`pkg/api/slow_query.go`) with JSON Lines file output (`SetLogFile`), supporting structured JSON logging (`id`, `query`, `duration_ms`, `rows_affected`, `session_id`, `error`, `timestamp`).
  - Added new `GeneralLogger` (`pkg/api/general_log.go`) component capturing all executed queries in a bounded in-memory circular history buffer and optional rotating JSON Lines disk file output.
  - Integrated both loggers with `ExecuteSessionSQLContext` in `pkg/api/sqlexec.go` for zero-overhead, deferred query diagnostics.
  - Added RESTful management endpoints: `POST /api/slow-queries/logfile`, `GET /api/general-queries`, `POST /api/general-queries/toggle`, `POST /api/general-queries/logfile`, and `DELETE /api/general-queries`.
  - Added CLI flags to `cmd/server/main.go`: `--slow-log`, `--slow-threshold-ms`, and `--general-log`.
  - Added unit test suite in `pkg/api/log_test.go` verifying file output, size-based rotation, endpoint handling, and race-free concurrent recording.
- **T-SQL & ANSI SQL `MERGE INTO` Execution Engine (`pkg/api/sqlexec_merge.go`, `pkg/api/sqlexec.go`)**:
  - Implemented full-spec `MERGE INTO <target> USING <source> ON <condition>` query engine supporting table sources, inline `(VALUES ...)` sources, and `(SELECT ...)` subqueries.
  - Added support for multiple ordered `WHEN MATCHED [AND <cond>] THEN UPDATE / DELETE` clauses.
  - Added support for `WHEN NOT MATCHED [BY TARGET] [AND <cond>] THEN INSERT` and `WHEN NOT MATCHED BY SOURCE [AND <cond>] THEN UPDATE / DELETE` clauses.
  - Integrated with transaction context for atomic execution, `@@ROWCOUNT` reflection, and storage abstraction across In-Memory OCC and WiredTiger.
  - Added comprehensive verification test suite in `pkg/api/merge_test.go`.
- **`CREATE VIEW` / `DROP VIEW` DDL Support (`pkg/catalog`, `pkg/api`)**:
  - Added `catalog.View` struct (`Name`, `Query`, `CreatedAt`, `UpdatedAt`) with sentinel errors `ErrViewExists` / `ErrViewNotFound` in `pkg/catalog/catalog.go`.
  - Implemented `CreateView`, `CreateOrReplaceView`, `GetView`, `DropView`, `ListViews` CRUD methods with mutex-safe access.
  - Added `execCreateView` supporting `CREATE VIEW`, `CREATE OR REPLACE VIEW`, and `CREATE VIEW IF NOT EXISTS` syntaxes.
  - Added `execDropView` supporting `DROP VIEW` and `DROP VIEW IF EXISTS` syntaxes.
  - Added dispatcher routes in `pkg/api/sqlexec.go` for `CREATE VIEW` / `CREATE OR REPLACE VIEW` / `DROP VIEW`.
  - Implemented transparent view expansion via `rewriteViewsAsCTE()`: any `SELECT` referencing a registered view is automatically prepended with a `WITH <viewname> AS (<view body>)` CTE clause before execution. This leverages the existing CTE engine for full query pushdown (WHERE, ORDER BY, GROUP BY, aggregations).
  - Added `pkg/api/view_test.go` with 7 sub-test cases: basic select, additional WHERE, CREATE OR REPLACE, DROP, IF NOT EXISTS variants, and aggregation views.
- **`SELECT DISTINCT` Deduplication (`pkg/proc`, `pkg/planner`, `pkg/api`)**:
  - Added `TokenDistinct` keyword token and registered `"DISTINCT"` in the primary Pratt parser's keyword map (`pkg/proc/token.go`).
  - Extended `GeneralSelectStmt` AST node with `Distinct bool` field; `parseGeneralSelect()` detects and sets the flag on `TokenDistinct` (`pkg/proc/ast.go`, `pkg/proc/parser.go`).
  - Propagated `Distinct bool` through `planner.QueryInfo`; `FromAST()` and `ParseSelect()` both carry the flag (`pkg/planner/planner.go`).
  - Implemented `deduplicateRows()` helper using sorted-key serialization with `\x00` separators and `storage.Value.IsNull` aware NULL normalization (`pkg/api/sqlexec_dml.go`).
  - Applied deduplication at three execution paths: Volcano engine (post row-collection), VDBE fast-path result (pre-return in `execSelect`).
  - Added `pkg/api/distinct_test.go` with 5 sub-test cases: single-column, multi-column, WHERE filter, non-distinct baseline, and NULL deduplication.
- **Transaction Savepoints & Partial Rollback (`pkg/storage`, `pkg/api`, `pkg/proc`)**:
  - Added `Savepoint(name string) error` and `RollbackTo(name string) error` to core `storage.Transaction` interface.
  - Implemented copy-on-write snapshot delta savepoints in `pkg/storage/memengine` with full stack invalidation and state restoration.
  - Implemented reverse undo-log record unwinding in `pkg/storage/wiredtiger` for precise partial rollback without aborting the parent transaction.
  - Added text dispatchers in `pkg/api/sqlexec.go` for `SAVE TRANSACTION <name>`, `SAVE TRAN <name>`, `SAVEPOINT <name>`, and `ROLLBACK TRANSACTION <name>`, `ROLLBACK TRAN <name>`, `ROLLBACK TO SAVEPOINT <name>`.
  - Extended procedural lexer, parser, AST, compiler, and VDBE virtual machine with `OpTxSavepoint` and `OpTxRollbackTo` to support nested savepoints inside T-SQL stored procedures.
  - Added comprehensive verification test suite in `pkg/api/savepoint_test.go`.
## [0.8.0]

### Refactored
- **Monolithic SQL Execution Engine Decomposition (`pkg/api`)**:
  - Decomposed the 6,379-line monolith `pkg/api/sqlexec.go` into 5 high-cohesion, domain-specific modules without altering public interfaces or runtime semantics:
    - `pkg/api/sqlexec.go` (848 lines): Core session orchestrator, transaction lifecycle management, and statement dispatchers.
    - `pkg/api/sqlexec_ddl.go` (618 lines): Schema management (`CREATE`/`DROP`/`TRUNCATE TABLE`, `CREATE`/`DROP INDEX`, `CREATE PROCEDURE`/`FUNCTION`/`TRIGGER`) and DDL definition parsers.
    - `pkg/api/sqlexec_dml.go` (3,706 lines): Query execution engine (`INSERT`, `EXPLAIN [ANALYZE]`, CTEs, Volcano execution, scalar evaluation, VDBE fast-path, set operations, joins, aggregations, `UPDATE`, `DELETE`, and where predicate evaluation).
    - `pkg/api/sqlexec_procs.go` (573 lines): T-SQL procedure invocation, parameter binding, and built-in system stored procedures (`sp_who`, `sp_help`, `sp_spaceused`, `sp_tables`, `sp_columns`, etc.).
    - `pkg/api/sqlexec_dbcc.go` (685 lines): Database console commands (`DBCC CHECKDB`, `DBCC DROPCLEANBUFFERS`, `DBCC USEROPTIONS`) and virtual system catalog engine (`INFORMATION_SCHEMA`, `sys.*`).

### Added
- **Dynamic SQL Execution Engine & `sp_executesql` Text Dispatcher (`pkg/api`, `pkg/proc`)**:
  - Implemented T-SQL dynamic query execution supporting `EXEC ('...')`, `EXEC (N'...')`, and session variable evaluations `EXEC (@sqlVar)`.
  - Added native `sp_executesql` text dispatcher in `pkg/api/sqlexec_procs.go` supporting Unicode literals (`N'...'`), parameter declarations (`@params`), and named (`@id = 1`) or positional parameter bindings.
  - Extended Pratt parser (`pkg/proc/parser.go`), AST (`pkg/proc/ast.go`), bytecode compiler (`pkg/proc/compiler.go`), and VDBE runtime VM (`pkg/proc/runtime/vm.go`) with `OpExecDynamic` to execute dynamic SQL inside stored procedure bodies.
  - Added comprehensive test suite in `pkg/api/dynamic_sql_test.go`.
- **Official Universal JavaScript & TypeScript Client SDK (`sdk/lionsql.js`, `sdk/lionsql.d.ts`, `pkg/api/sdk.go`)**:
  - Implemented zero-dependency, PocketBase-compatible client library for Web Browsers, Node.js (v18+), Bun, Deno, and Edge environments.
  - Provided `client.collection(table)` services with full CRUD methods (`getList`, `getFullList`, `getOne`, `create`, `update`, `replace`, `delete`) and automatic URL query filter building.
  - Implemented real-time Server-Sent Events (SSE) subscriptions via `client.collection(table).subscribe(callback)` with automatic reconnection and topic dispatching.
  - Added native T-SQL stored procedure execution (`client.exec(proc, params)`) and arbitrary SQL querying (`client.query(sql)`).
  - Included full TypeScript definitions (`sdk/lionsql.d.ts`) supporting generic record typing (`client.collection<Customer>('customers')`).
  - Embedded static distribution into standalone binary and exposed via `GET /sdk/lionsql.js` and `GET /sdk/lionsql.d.ts`.
- **Embedded Cron Jobs Scheduler (`pkg/api/cron.go`, `pkg/api/cron_handlers.go`, `pkg/ui`)**:
  - Implemented embedded, non-blocking `CronScheduler` supporting standard 5-field cron syntax (`min hour dom month dow`, step syntax `*/N`, ranges, and lists).
  - Automated recurring background execution of arbitrary SQL queries and T-SQL stored procedures inside isolated ambient database sessions.
  - Tracked execution audit history, including last run timestamp, execution latency in milliseconds, success/error status, and error diagnostics.
  - Exposed RESTful management APIs: `GET /api/crons`, `POST /api/crons`, `PUT /api/crons/:id`, `DELETE /api/crons/:id`, and `POST /api/crons/:id/run` (manual trigger).
  - Added dedicated Web Studio dashboard tab for registering cron jobs, executing one-click manual test runs, and inspecting live job status.
  - Added comprehensive test suite in `pkg/api/cron_test.go`.
- **Embedded SMTP Mailer & Transactional Email Templates (`pkg/api/mailer.go`, `pkg/api/mailer_handlers.go`, `pkg/ui`)**:
  - Implemented lightweight SMTP client using Go standard library `net/smtp` with TLS/STARTTLS support and password masking.
  - Built-in customizable HTML transactional email templates for `welcome`, `password_reset`, and `verification` workflows.
  - Implemented thread-safe in-memory email delivery audit ring buffer (capped at 100 entries).
  - Exposed RESTful management APIs: `GET /api/settings/mail`, `PUT /api/settings/mail`, `POST /api/settings/mail/test`, `GET /api/mail/logs`, `DELETE /api/mail/logs`, and `POST /api/auth/request-password-reset`.
  - Added Web Studio dashboard view for SMTP credential configuration, test email dispatches, and delivery audit log inspection.
  - Added comprehensive test suite in `pkg/api/mailer_test.go`.
- **Asynchronous Webhook Dispatch Engine (`pkg/api`, `pkg/ui`)**:
  - Implemented asynchronous, non-blocking `WebhookDispatcher` (`pkg/api/webhook.go`) with dedicated goroutine worker pool (4 workers), bounded event channel queue (capacity 1024), and exponential backoff retry policy (up to 3 retries: 1s, 2s, 4s).
  - Added cryptographic payload integrity verification via HMAC-SHA256 signatures transmitted in the `X-LionSQL-Signature: sha256=<hex>` request header.
  - Implemented thread-safe, in-memory delivery audit ring buffer (capped at 200 entries) recording delivery attempt count, HTTP response status code, round-trip latency in milliseconds, and execution timestamps.
  - Integrated with `RealtimeBroker`, automatically fanning out database mutation events (`create`, `update`, `delete`, `import`) to matching webhooks across all database tables or specific table scopes.
  - Exposed RESTful management endpoints (`pkg/api/webhook_handlers.go`): `GET /api/webhooks`, `POST /api/webhooks`, `DELETE /api/webhooks/:id`, `POST /api/webhooks/:id/test` (instant test ping delivery), `GET /api/webhooks/deliveries`, and `DELETE /api/webhooks/deliveries`.
  - Added Web Studio UI dashboard tab for managing webhooks, triggering interactive test pings, inspecting live delivery status logs, and clearing delivery history.
  - Added comprehensive test suite in `pkg/api/webhook_test.go` covering CRUD, HMAC-SHA256 signature verification, exponential backoff retries, and automatic triggers on REST mutations.
- **Declarative Row-Level Security (RLS) Engine (`pkg/api`, `pkg/ui`)**:
  - Implemented declarative, PocketBase-style Row-Level Security engine (`pkg/api/rls.go`) configuring granular access control rules per table for `list`, `view`, `create`, `update`, and `delete` operations.
  - Added dynamic authentication context token substitution supporting `@auth.id`, `@auth.role`, `@auth.email`, and `@auth.tenant_id` resolved from JWT claims, API keys, or security request headers (`X-User-ID`, `X-Tenant-ID`).
  - Integrated `list_rule` filtering into `handleGetRecords` (`GET /api/records/:table` and `/api/tables/:table/records`) via forced conjunctive query rewriting: `(list_rule) && (client_filter)`, preventing unauthorized client bypasses.
  - Enforced strict authorization checks on single record fetches (`view_rule`), record insertions (`create_rule`), record updates (`update_rule`), and deletions (`delete_rule`), returning HTTP 403 Forbidden with clear error diagnostics upon authorization failure.
  - Exposed RESTful table security management endpoints (`pkg/api/rls_handlers.go`): `GET /api/tables/:name/rules`, `PUT /api/tables/:name/rules`, and `DELETE /api/tables/:name/rules`.
  - Added Web Studio UI subview in Tables & Records Studio for interactive RLS rule editing, including one-click presets for *Owner Only*, *Admin Only*, *Public Read / Auth Write*, and *Multi-Tenant Isolation*.
  - Added comprehensive test suite in `pkg/api/rls_test.go` verifying token substitution, multi-user row isolation, spoofing prevention, ownership enforcement, and rule management APIs.
- **Global Bytecode PlanCache Integration for PGWire & TDS Extended Query Protocols (`pkg/wire`, `pkg/wire/tds`, `pkg/api`, `cmd/server`)**:
  - Integrated PostgreSQL Wire Protocol (`pkg/wire/server.go`) Extended Query Protocol (`Parse`, `Bind`, `Execute`) with `*runtime.PlanCache`, converting parameter placeholders (`$1`, `$2` -> `@p1`, `@p2`) and executing compiled VDBE bytecode programs via thread-safe plan cache lookup (`GetOrCompile`) instead of recompiling per request.
  - Connected Microsoft SQL Server TDS 7.x/8.0 Protocol (`pkg/wire/tds/server.go`) RPC Prepare routines (`sp_prepare`, `sp_prepexec`) to `*runtime.PlanCache` for instant zero-recompile reuse of precompiled bytecode across sessions and client connections.
  - Unified bytecode plan caching across server boundaries by exposing `BytecodePlanCache()` on `api.Server` and injecting the shared plan cache into `wire.Server` and `tds.Server` in `cmd/server/main.go` via `NewServerWithCache` and `SetBytecodePlanCache`.
  - Added unit test suites verifying sub-microsecond PlanCache hits for identical queries and cross-server PlanCache sharing in `pkg/wire/server_test.go` (`TestWire_CompileQueryToProgram`, `TestWire_PlanCacheSharing`) and `pkg/wire/tds/server_test.go` (`TestTDS_PlanCacheSharing`).
- **Auto-Generated RESTful Records CRUD API (`pkg/api`, `pkg/ui`)**:
  - Implemented automatic, zero-code RESTful endpoints for database tables: `GET /api/records/:table` (list/filter/sort/pagination), `GET /api/records/:table/:id` (single record lookup), `POST /api/records/:table` (create record), `PATCH /api/records/:table/:id` and `PUT /api/records/:table/:id` (update record), and `DELETE /api/records/:table/:id` (delete record).
  - Implemented comprehensive URL query filter engine (`pkg/api/records_filter.go`) supporting comparison operators (`>`, `<`, `>=`, `<=`, `=`, `!=`, `<>`), string containment (`~`, `!~`), SQL pattern matching (`LIKE`), null checks (`IS NULL`, `IS NOT NULL`), logical combinators (`&&`, `||`, `,`, `AND`, `OR`), and nested parentheses `(...)`.
  - Added support for multi-column sorting (`sort=-id,balance` or `sort=-balance`), pagination (`page=1&limit=20` and `perPage`), and query parameter shorthand filters.
  - Formatted JSON responses with native data types (numbers, booleans, strings, nulls) matching table schemas and providing both `records`/`items` and `perPage`/`limit` for out-of-the-box frontend compatibility (React, Vue, Flutter, iOS, Android).
  - Integrated table-level API key role authentication (`read_only`, `read_write`, `admin`) and real-time SSE broadcast triggers across create, update, and delete actions.
  - Updated Web Studio developer API modal code snippets (cURL, JavaScript, Python, Go) to directly showcase the `/api/records/:table` endpoints.
  - Added test suites in `pkg/api/records_filter_test.go` and `pkg/api/records_api_test.go`.
- **Stored Procedure Duplicate Name Verification & `ALTER / CREATE OR ALTER` Support (`pkg/catalog`, `pkg/proc`, `pkg/api`)**:
  - Implemented strict duplicate object verification in `catalog.Catalog` (`CreateProcedure`, `CreateFunction`, `CreateTrigger`) returning `catalog.ErrProcExists` / HTTP 409 Conflict when a procedure with the same name already exists.
  - Added case-insensitive identifier normalization and indexing (`cleanCatalogIdent` and lowercase keying) in `catalog.Catalog`, eliminating accidental duplicate registrations caused by casing variations (e.g. `TransferFunds` vs `transferfunds`).
  - Extended T-SQL parser and AST (`pkg/proc/token.go`, `pkg/proc/ast.go`, `pkg/proc/parser.go`) to support `ALTER PROCEDURE` and `CREATE OR ALTER PROCEDURE` (SQL Server 2016+ standard).
  - Updated Web Studio / REST API (`POST /api/procs`) and SQL executor (`execCreateProcedure` in `pkg/api/sqlexec.go`) to reject duplicate `CREATE PROCEDURE` calls with HTTP 409 Conflict and clear user guidance to use `CREATE OR ALTER PROCEDURE` or `ALTER PROCEDURE`.
  - Added comprehensive test suites across `pkg/catalog/catalog_test.go`, `pkg/api/server_test.go`, and `pkg/api/sqlexec_test.go`.
- **Query Optimizer Predicate Pushdown (`pkg/planner`, `pkg/execution`, `pkg/api`)**:
  - Implemented conjunct extraction and table attribution analysis (`pkg/planner/pushdown.go`), partitioning complex `WHERE` conditions by table and join eligibility while distinguishing qualified and unqualified column identifiers.
  - Pushed down single-table filter predicates to primary and joined table scan iterators before join operations, reducing the number of candidate tuples streamed into `HashJoinIterator` and `IndexNestedLoopJoinIterator`.
  - Enabled secondary index matching (`NodeIndexScan` and `NodeIndexOnlyScan`) for primary tables within multi-table JOIN queries whenever pushed-down predicates reference an indexed column, eliminating full table scans.
  - Maintained SQL standards-compliant outer join semantics by safely evaluating non-null-rejecting outer table predicates post-join rather than pushing them down into nullable join branches.
  - Enhanced `pkg/execution/builder.go` to evaluate attached `FilterCond` conditions on `NodeIndexScan` and `NodeIndexOnlyScan` via `FilterIterator`.
  - Added unit test suite in `pkg/planner/pushdown_test.go` and integration test suite in `pkg/api/pushdown_test.go`.
- **Query Optimizer Constant Folding & Boolean Simplification (`pkg/proc`, `pkg/planner`, `pkg/execution`, `pkg/api`)**:
  - Implemented AST constant folding engine (`pkg/proc/fold.go`) evaluating compile-time literal arithmetic (`3000 * 12` -> `36000`), string operations, comparisons (`10 > 5` -> `true`), null checks (`IS NULL` / `IS NOT NULL`), and deterministic built-in scalar functions (`UPPER`, `LOWER`, `LEN`, `ABS`, `CONCAT`, etc.) ahead of execution.
  - Implemented logical boolean simplifications (`true AND X` -> `X`, `false AND X` -> `false`, `false OR X` -> `X`, `true OR X` -> `true`, double negation `NOT (NOT X)` -> `X`), eliminating redundant evaluation branches.
  - Preserved non-deterministic functions (`GETDATE()`, `NOW()`, `RAND()`, `NEWID()`, `UUID()`) from compile-time folding.
  - Integrated constant folding into Cost-Based Optimizer (`pkg/planner/planner.go`) in `FromAST` and `ParseSelect`, exposing folded literal predicates to secondary index scanning and CBO selectivity estimation.
  - Integrated constant folding into Volcano `FilterIterator` (`pkg/execution/filter.go`), short-circuiting tautological conditions (`1=1`, `true`) and unsatisfiable conditions (`1=0`, `false`) in \(O(1)\).
  - Added unit test suite in `pkg/proc/fold_test.go` and end-to-end integration test suite in `pkg/api/constant_folding_test.go`.

## [0.7.0]

### Added
- **Prometheus Metrics (`/metrics`) & Slow Query Logging (`pkg/api`)**:
  - Implemented lock-free atomic `MetricsCollector` (`pkg/api/metrics.go`) tracking high-frequency server diagnostics, including uptime, active connections, query counts by command type (`SELECT`, `INSERT`, `UPDATE`, `DELETE`, `CREATE TABLE`, etc.), query error counts, cumulative query duration, slow query counts, transaction commit/rollback counts, and total table counts.
  - Implemented standard Prometheus text exposition format (version 0.0.4) on `GET /metrics`.
  - Implemented bounded circular in-memory `SlowQueryLogger` (`pkg/api/slow_query.go`) with configurable threshold (`DefaultSlowQueryThreshold = 50ms`, capped at 200 entries) capturing query text, execution duration (microsecond & millisecond precision), timestamp, rows affected, session ID, and error messages.
  - Added REST management endpoints: `GET /api/slow-queries` (retrieving recent slow queries with limit support), `POST /api/slow-queries/threshold` (dynamically adjusting the slow query threshold), and `DELETE /api/slow-queries` (clearing recorded entries).
  - Added comprehensive unit, integration, and race-free concurrency test suite (`pkg/api/metrics_test.go`).
- **Correlated Subquery Decorrelation & Semi/Anti-Join Optimization (`pkg/planner`, `pkg/execution`, `pkg/proc`, `pkg/api`)**:
  - Implemented automatic query decorrelation in `pkg/planner/decorrelate.go` converting correlated `WHERE EXISTS (SELECT ...)`, `WHERE NOT EXISTS (SELECT ...)`, `WHERE col IN (SELECT ...)`, and `WHERE col NOT IN (SELECT ...)` subqueries into relational `SEMI` and `ANTI` joins.
  - Implemented paren-aware, string-literal-safe SQL clause splitter (`splitSelectClauses`), preventing subquery `FROM` and `WHERE` clauses from polluting outer query planning.
  - Extended Volcano `HashJoinIterator` (`pkg/execution/join.go`) to support `SEMI` join (emitting outer tuple on first inner hash match and skipping duplicates) and `ANTI` join (emitting outer tuple only when no inner match exists), projecting only the outer schema.
  - Extended Volcano `IndexNestedLoopJoinIterator` (`pkg/execution/join.go`) to support `SEMI` and `ANTI` joins with inner index scans and attached filter predicates (`FilterCond`).
  - Extended Cost-Based Optimizer (`BuildMultiJoinPlanWithStats` in `pkg/planner/planner.go`) with cost modeling and row estimation for `SEMI` and `ANTI` joins.
  - Extended Pratt parser (`pkg/proc/parser.go`) and AST (`pkg/proc/ast.go`) to parse full `GeneralSelectStmt` for scalar subqueries and `IN (SELECT ...)`.
  - Added type-aware scalar and IN-list value formatting (`formatSubqueryVal` in `pkg/api/sqlexec.go`), preventing quoted numeric literals from breaking type comparisons.
  - Added comprehensive test suites across `pkg/planner/decorrelate_test.go` and `pkg/api/subquery_test.go` verifying correlated `EXISTS`, `NOT EXISTS`, `IN`, `NOT IN`, scalar subqueries, and `EXPLAIN` verification of `SEMI` join plans.
- **Cooperative Query Cancellation & Execution Interruption (`pkg/proc/runtime`, `pkg/api`, `pkg/wire`)**:
  - Implemented cooperative cancellation via `context.Context` (`QueryCtx` and `CancelFunc`) tracked on `ClientSession`, returning standard `"canceling statement due to user request"` error on cancel.
  - Added non-blocking cancellation check (`f.ctx.Done()`) in VDBE virtual machine instruction loop (`VMFrame.Execute`), instantly aborting long-running procedural loops, and added `ExecuteInTxContext` and `RunContext` on `proc.Executor`.
  - Integrated `QueryCtx` into Volcano execution engine (`execVolcanoSelect`, `execSetOpSelect`, and `execVDBESelect`), terminating active iterators without data corruption.
  - Implemented T-SQL `KILL <spid> [WITH STATUSONLY]` statement execution, terminating target session queries by SPID.
  - Implemented PostgreSQL cancellation functions `SELECT pg_cancel_backend(<pid>)` and `SELECT pg_terminate_backend(<pid>)`, with dynamic PID resolution via `pg_backend_pid()` and `@@SPID`.
  - Extended PostgreSQL wire protocol server to handle `CancelRequest` (code 80877102) gracefully, canceling in-flight statement execution while keeping the client TCP connection alive.
  - Added REST HTTP management endpoints: `POST /api/query/cancel` (canceling by `session_id` or `spid`) and `GET /api/queries/active` (listing running queries with SPID, start time, and cancel status).
  - Added hermetic, race-free integration test suite (`pkg/api/query_cancel_test.go`) verifying query cancellation across context, KILL, PostgreSQL functions, and HTTP endpoints deterministically.
- **Relational Set Operations Planning & Execution: `UNION`, `UNION ALL`, `INTERSECT`, `EXCEPT` / `MINUS` (`pkg/execution`, `pkg/planner`, `pkg/api`)**:
  - Implemented Volcano-style `SetOpIterator` (`pkg/execution/setop.go`) supporting ANSI SQL set operations: `UNION`, `UNION ALL`, `INTERSECT`, and `EXCEPT` (including Oracle/PostgreSQL `MINUS` alias).
  - Implemented zero-allocation streaming pipeline for `UNION ALL`, pulling tuples sequentially from left and right iterators without buffering.
  - Implemented type-safe row encoding and deduplication hash set for `UNION`, `INTERSECT`, and `EXCEPT`, ensuring distinct set semantics.
  - Added `SliceIterator` in `pkg/execution/setop.go` for seamless integration of subqueries, scalar selects, and materialized results into Volcano execution pipelines.
  - Added `NodeSetOp` (`"SetOp"`) to `planner.NodeType` and `SetOp` field to `planner.PlanNode`.
  - Implemented robust top-level set operation scanner `FindTopLevelSetOps` (`pkg/planner/setop.go`), ignoring keywords inside parentheses or string literals, and isolating trailing `ORDER BY` and `LIMIT` clauses.
  - Implemented `BuildSetOpPlan` in `pkg/planner/setop.go`, creating left-deep SetOp plan trees with cost estimation and outer sort/limit wrapping.
  - Integrated `NodeSetOp` into Volcano physical plan compiler `BuildExecutorWithOptions` (`pkg/execution/builder.go`).
  - Extended `execSelect` and `execExplain` (`pkg/api/sqlexec.go`) to execute set queries via Volcano iterators and format set operation EXPLAIN plan trees.
  - Added comprehensive test suites across `pkg/execution/setop_test.go`, `pkg/planner/setop_test.go`, and `pkg/api/sqlexec_test.go`.
- **Exact Fixed-Point `DECIMAL`, `NUMERIC`, `MONEY` Data Types (`pkg/storage`, `pkg/api`, `pkg/execution`, `pkg/wire`)**:
  - Implemented exact fixed-point `storage.Decimal` struct backed by arbitrary-precision `math/big.Int` with integer scale, providing zero-drift arithmetic (`Add`, `Sub`, `Mul`, `Div` with half-up rounding), scale alignment, and exact comparisons (`Cmp`, `Equal`).
  - Added `storage.TypeDecimal` (`DataType = 7`) to storage engine and value system, with `Precision` and `Scale` metadata in `storage.Column`.
  - Added `DecimalValue`, `DecimalValueFromDecimal`, and `(v Value) Decimal()` to `storage.Value`, updating value comparisons and equality to operate directly on `storage.Decimal`.
  - Added `DECIMAL(precision, scale)`, `NUMERIC(precision, scale)`, and `MONEY` (default precision 19, scale 4) data type parsing to `execCreateTable` in `pkg/api/sqlexec.go`.
  - Extended in-memory OCC storage engine (`memengine`) insert and update record validation to convert and rescale fixed-point values defensively, and updated primary key parsing for decimal PK columns.
  - Extended Volcano execution engine (`AggregateIterator`, `formatStorageVal`, `CompareValues`, `tryDecimal`) to accumulate exact decimal sums and averages (`SUM(decimal_col)`, `AVG(decimal_col)`), eliminating IEEE-754 binary floating-point round-off errors (`0.10 + 0.20 + 100.55 = 100.85`).
  - Extended fallback query aggregation in `pkg/api/sqlexec.go:execAggregate` to preserve exact decimal precision.
  - Mapped `storage.TypeDecimal` to PostgreSQL wire protocol OID 1700 (`NUMERIC`).
  - Added comprehensive unit and end-to-end tests in `pkg/storage/decimal_test.go` and `pkg/api/sqlexec_test.go` (`TestSQLExecutor_DecimalAndFixedPoint`).
- **Multi-Table Chained Joins Planning & Execution (`pkg/planner`, `pkg/execution`, `pkg/api`, `pkg/proc/runtime`)**:
  - Extended `planner.QueryInfo` with `Joins []*JoinInfo` and implemented chained join extraction in AST walker (`FromAST`) and SQL parser fallback (`parseFromAndJoins`), parsing arbitrary sequences of chained `JOIN ... ON ...` clauses with aliases.
  - Implemented left-deep join tree generator `BuildMultiJoinPlanWithStats` in `pkg/planner/planner.go`, evaluating Cost-Based Optimization (CBO) decisions (Hash Join vs Index Nested Loop Join) at each join stage based on table cardinality and secondary index availability.
  - Maintained 100% backward compatibility with `BuildJoinPlanWithStats` and `BuildJoinPlan` delegating to `BuildMultiJoinPlanWithStats`.
  - Added key orientation defensive normalization in Volcano `HashJoinIterator.Open()` (`pkg/execution/join.go`), automatically swapping join keys if the right child schema contains `leftKey` and not `rightKey`.
  - Extended `execVolcanoSelect` and `buildPlanForQuery` (`pkg/api/sqlexec.go`) to resolve schemas and catalog statistics for all joined relations in multi-join queries.
  - Extended VDBE execution VM `execRelQuery` (`pkg/proc/runtime/vm.go`) to resolve all joined table schemas and execute multi-join queries via Volcano execution iterators.
  - Added comprehensive unit and end-to-end tests across `planner_test.go`, `execution_test.go`, `sqlexec_test.go`, and `runtime_test.go` verifying 3-table and 4-table chained joins (INNER, LEFT, and mixed).
- **Microsoft SQL Server TDS 7.x/8.0 Wire Protocol SSL/TLS Encryption (`pkg/wire/tds`, `cmd/server`)**:
  - Implemented PRELOGIN encryption negotiation supporting `EncryptOff (0x00)`, `EncryptOn (0x01)`, `EncryptNotSup (0x02)`, and `EncryptReq (0x03)`.
  - Added `ParsePrelogin` parsing option headers and payloads defensively to extract client encryption requirements.
  - Implemented `TDSHandshakeConn` adapter encapsulating and decapsulating TLS handshake records within TDS `PacketPrelogin` (`0x12`) frames during TDS 7.x negotiation.
  - Implemented TDS 8.0 direct TLS handshake detection by inspecting the initial TLS record header byte (`0x16`).
  - Added `SetTLSConfig`, `SetRequireSSL`, `TLSConfig`, and `RequireSSL` methods to TDS `Server`.
  - Extended `cmd/server/main.go` to configure TLS encryption and `-require-ssl` enforcement symmetrically across both PostgreSQL and TDS wire protocols.
  - Added hermetic in-memory integration test suite (`pkg/wire/tds/tls_test.go`) covering TDS 7.x TLS handshake, TDS 8.0 direct TLS, `requireSSL` plaintext rejection, and concurrent encrypted connections under `-race`.
- **Covering Index Scan (Index-Only Scan) Optimization (`pkg/planner`, `pkg/execution`, `pkg/storage`, `pkg/proc/runtime`)**:
  - Implemented `NodeIndexOnlyScan` in Cost-Based Optimizer (`pkg/planner/planner.go`), detecting when all projected and filtered columns are covered by secondary index keys and table primary keys.
  - Adjusted CBO cost model for index-only scans, eliminating table heap page I/O (`RandomPageCost`) and tuple CPU evaluation overhead.
  - Added `IndexOnlyScan` to `storage.Transaction` interface, `memengine`, and `wiredtiger`.
  - Implemented zero-heap-read `IndexOnlyScan` in `memengine` using `SkipList.ScanRangeEntries()`, building projection records directly from index keys and primary keys without touching main table rows or acquiring table read locks.
  - Updated Volcano `IndexScanIterator` and `BuildExecutor` to execute index-only scans.
  - Dispatched `IndexOnlyScan` in VDBE `OpIndexScan` when `IndexScanData.IndexOnly` is set.
  - Added comprehensive unit and end-to-end tests across `planner_test.go`, `index_test.go`, and `execution_test.go`.
- **Dynamic Storage Engine Detection & Display in Web Studio (`pkg/storage`, `pkg/api`, `pkg/ui`)**:
  - Added `Type() string` contract to `storage.Engine` interface, returning the active storage engine backend name (`WiredTiger` or `In-Memory OCC`).
  - Implemented `Type()` across `memengine` and `wiredtiger` (including build stubs).
  - Extended `/api/health` HTTP endpoint to report the active storage engine backend type in JSON.
  - Updated Web Management Studio (`pkg/ui/dashboard.html`) to dynamically fetch and display the active storage engine in the sidebar footer.
- **Single-Instance Server Guard & Duplicate Process Prevention (`cmd/server`)**:
  - Implemented pre-flight PID verification preventing duplicate server instances from launching on the same data directory.
  - Automatically registered and cleaned up PID file for foreground processes, preventing lock contention with background daemons.
  - Intercepted storage lock collisions (`Resource busy`, `code 16`) to display a clear, user-friendly diagnostic message rather than dumping raw Cgo fcntl lock errors.
- **VDBE Secondary Index Opcode `OpIndexScan` & Search Optimization (`pkg/proc`, `pkg/proc/runtime`)**:
  - Introduced `OpIndexScan` opcode in `pkg/proc/bytecode.go` with `IndexScanData` metadata struct for secondary index point and range scans.
  - Implemented `OpIndexScan` in `pkg/proc/runtime/vm.go` leveraging `storage.Transaction.IndexScan` to scan records within bounds.
  - Implemented dynamic secondary index matching (`findMatchingIndex`) optimizing `scanCursorRows`, `execUpdateWhere`, and `execDeleteWhere` to automatically scan via secondary index when filter conditions match, avoiding full table scans.
  - Added unit test coverage in `pkg/proc/runtime/runtime_test.go` (`TestVM_OpIndexScan`).
- **Web Management Studio: Visual VDBE Bytecode Disassembler Viewer (`pkg/ui`)**:
  - Added dedicated "Explain Bytecode" toolbar action and quick template in SQL Query Studio (:8090).
  - Implemented rich visual VDBE assembly viewer with colorized syntax highlighting for opcodes, control flow jumps, registers, and operands.
  - Added program metadata badge and one-click clipboard copying for bytecode disassembly listings.
- **VDBE Engine Unification for Standalone DML (`pkg/proc`, `pkg/proc/runtime`, `pkg/api`, `pkg/wire`)**:
  - Unified standalone interactive `INSERT`, `UPDATE`, and `DELETE` queries to execute directly on the VDBE Virtual Machine (`proc.CompileStatement` ➔ `s.executor.ExecuteInTx`), achieving 100% single-engine execution parity across all DQL, DML, stored procedures, and triggers.
  - Added `CompileStatement` in `pkg/proc/compiler.go` and `GeneralInsertStmt` compiler support for single and multi-tuple `VALUES` clauses.
  - Enhanced `OpInsert`, `OpUpdate`, and `OpDelete` execution in `pkg/proc/runtime/vm.go` with schema-aware column resolution, dynamic primary key discovery, `IDENTITY_INSERT` validation, and accurate `RowsAffected` / `LastIdentity` tracking.
  - Updated `ExecutionResult` to report `RowsAffected` and `LastIdentity`, accurately synchronizing session `@@ROWCOUNT` and `@@IDENTITY` variables.
  - Extended PGWire and TDS wire protocol command completions to report true DML affected row counts from bytecode execution.
  - Added full `EXPLAIN BYTECODE` support for standalone `INSERT`, `UPDATE`, and `DELETE` statements.
  - Added comprehensive test coverage in `pkg/api/sqlexec_test.go` (`TestSQLExecutor_VBDEDML`).
- **VDBE Engine Unification for Interactive Queries (`pkg/api`, `pkg/proc/runtime`)**:
  - Unified the interactive SELECT query execution path (`ExecuteSQL`) to compile and dispatch directly through the VDBE Virtual Machine (`proc.CompileQuery` ➔ `s.executor.ExecuteInTx`), achieving 100% single-engine execution parity across stored procedures and relational queries.
  - Added `ExecuteInTx` method to `runtime.Executor` to execute precompiled bytecode programs within existing session transactions while returning relational `Rows` and `Columns`.
  - Retained multi-tier fallback ensuring zero regressions across all edge cases.
- **Wire Protocols: Prepared Statement VDBE Bytecode Caching across PGWire & TDS (`pkg/wire`, `pkg/wire/tds`)**:
  - Implemented zero-parse query execution fast-path for prepared statements across PostgreSQL Wire Protocol v3 (`pkg/wire`) and Microsoft SQL Server TDS 7.x/8.0 (`pkg/wire/tds`).
  - Precompiled parameterized queries (`$1`, `$2` and `@p1`, `@p2`) into VDBE `*proc.Program` bytecode during `Parse` (PGWire) and `sp_prepare` / `sp_prepexec` (TDS).
  - Executed cached bytecode programs directly via `runtime.Executor.Run` during `Execute` (PGWire) and `sp_execute` (TDS), completely bypassing runtime SQL re-parsing and string substitutions.
  - Added unit and protocol test coverage in `pkg/wire/server_test.go` (`TestWire_CompileQueryToProgram`) and `pkg/wire/tds/server_test.go` (`TestTDS_PreparedStatement_BytecodeProgram`).
- **VDBE Relational Query Opcode `OpRelQuery` & Volcano Engine Integration (`pkg/proc`, `pkg/proc/runtime`, `pkg/api`, `pkg/wire`)**:
  - Introduced `OpRelQuery` opcode in `pkg/proc/bytecode.go` with `RelQueryData` metadata struct and `Program.QuerySQL` field.
  - Extended bytecode compiler (`pkg/proc/compiler.go`) to compile interactive SELECT statements into VDBE bytecode programs via `CompileQuery` and `compileStatement`.
  - Implemented `OpRelQuery` execution in `pkg/proc/runtime/vm.go` connecting VDBE with the Volcano pipelined iterator engine (`pkg/execution`) for relational queries and joins.
  - Added parameter and variable binding (`bindWhereVariables`) for relational query execution inside stored procedures and ambient transactions.
  - Wired `TableGetter` schema resolution across `api.Server`, PostgreSQL Wire Protocol v3 (`pkg/wire`), and Microsoft TDS (`pkg/wire/tds`) executors.
  - Implemented `EXPLAIN BYTECODE <sql>` syntax in `pkg/api/sqlexec.go` returning disassembled VDBE instruction listings.
  - Added comprehensive unit and integration test coverage across `compiler_test.go`, `runtime_test.go`, and `sqlexec_test.go`.
- **T-SQL Built-in Functions Expansion (`pkg/proc`, `pkg/api`)**:
  - Implemented `STUFF(string, start, length, new_string)` string manipulation function adhering to Microsoft T-SQL 1-based indexing and boundary rules.
  - Expanded `CHARINDEX(sub, target [, start])`, `REPLACE(str, old, new)`, and `REVERSE(str)` with multi-byte rune awareness.
  - Enhanced `DATEADD(part, n, date)` and `DATEDIFF(part, start, end)` to support unquoted datepart identifiers (`day`, `month`, `year`, `hour`, etc.) matching native SQL Server syntax.
  - Added unit and SQL integration test coverage in `pkg/proc/builtins_test.go` and `pkg/api/sqlexec_test.go` (`TestSQLExecutor_BuiltinFunctions`).
- **Storage & DDL: `TRUNCATE TABLE <table>` Engine (`pkg/storage`, `pkg/storage/memengine`, `pkg/storage/wiredtiger`, `pkg/api`)**:
  - Added `TruncateTable(tableName string) error` method across `storage.Engine` interface, `memengine`, and `wiredtiger`.
  - Implemented instant O(1) in-memory record, version, and index resets in `memengine` with foreign key dependency safeguards.
  - Added WAL logging and recovery replay for `OpTruncateTable` guaranteeing durability across server restarts.
  - Implemented native `WT_SESSION::truncate` in WiredTiger with automatic drop & recreate fallback for tables and secondary indexes.
  - Added comprehensive test coverage in `pkg/storage/memengine/memengine_test.go` and `pkg/api/sqlexec_test.go` (`TestSQLExecutor_TruncateTable`).
- **T-SQL `SELECT ... INTO #temp_table / table` Engine (`pkg/api`)**:
  - Implemented dynamic table creation and population via `SELECT <projections> INTO <target_table> FROM <source> [WHERE ...]`.
  - Added intelligent column type and primary key inference from source schemas and evaluated expression result sets.
  - Supported local temporary tables (`#table`), global temporary tables (`##table`), and permanent tables.
  - Integrated session-scoped lifecycle tracking for `#temp` tables with automatic teardown on `CloseSession`.
  - Added comprehensive test coverage in `pkg/api/sqlexec_test.go` (`TestSQLExecutor_SelectInto`).
- **T-SQL Table Variables `DECLARE @table TABLE (...)` Engine (`pkg/api`)**:
  - Implemented session-scoped table variable declaration syntax `DECLARE @var TABLE (colDef, ...)`.
  - Added physical storage binding via isolated session-namespaced tables (`__tv_<sessionID>_<var>`).
  - Integrated dynamic query rewriter substituting `@var` references across `INSERT`, `SELECT`, `UPDATE`, `DELETE`, and `JOIN` clauses.
  - Implemented automatic lifecycle cleanup on `CloseSession`, dropping all associated physical tables from the storage engine.
  - Added comprehensive multi-session isolation unit tests in `pkg/api/sqlexec_test.go` (`TestSQLExecutor_TableVariables`).
- **Wire Protocols: `TCP_NODELAY` & Socket Keep-Alive Optimization (`pkg/wire`, `pkg/wire/tds`)**:
  - Explicitly enabled `SetNoDelay(true)` across PostgreSQL Wire Protocol v3 and Microsoft SQL Server TDS 7.x/8.0 listeners, disabling Nagle's algorithm and eliminating up to 40ms delayed-ACK packet latency.
  - Enabled active TCP keep-alive with 30-second interval probe lifecycle preventing stale socket accumulation.
- **In-Memory OCC Engine: Fine-Grained Table-Level Striped Locking (`pkg/storage/memengine`)**:
  - Replaced single coarse-grained engine mutex in `Commit()` with per-table read/write mutexes (`TableData.mu`).
  - Implemented deadlock-free canonical lock acquisition (sorted table names) allowing concurrent transactions modifying disjoint tables to commit in parallel.
  - Slashed read blocking during commit phases across `getRecordAndVerUnderLock`, `Scan`, and `IndexScan`.
  - Skyrocketed In-Memory TPC-C performance from 892k to **1,251,489 tpmC (+40.1%)** and **43,832 TPS (+30.9%)**, with New-Order commit success rate reaching **99.8%** and average latency plummeting to **0.20ms**.
- **In-Memory OCC Engine: `cloneRecord` & Heap Allocation Optimization (`pkg/storage/memengine`)**:
  - Eliminated redundant double map cloning on row updates by retrieving unallocated snapshots in `getRecordAndVerUnderLock(tableName, pk, false)` and sizing updated maps in a single allocation.
  - Eliminated map cloning on `deleteLocked` for foreign key cascade checks.
  - Reused transaction-local staged records directly without defensive copies when re-read in the same transaction.
  - Elevated In-Memory TPC-C performance from 802k to **892,975 tpmC (+11.3%)** and **33,480 TPS (+11.0%)** while slashing sub-millisecond row latency (0.93ms New-Order, 0.36ms Payment).
- **WiredTiger Engine: High-Performance Binary Record Codec (`pkg/storage/wiredtiger`)**:
  - Replaced reflection-based `json.Marshal` and `json.Unmarshal` with MessagePack binary serialization and direct CGO raw pointer passing (`WT_ITEM`, `value_format=u`).
  - Implemented zero-allocation `C.go_wt_cursor_set_val_raw` and `C.go_wt_cursor_get_val_raw`, eliminating string conversion and libc `malloc`/`free` on record writes.
  - Added seamless JSON fallback in `decodeRecord` ensuring backwards compatibility with existing table data.
  - Boosted TPC-C tpmC from 386k to **507,456 tpmC (+31.2%)** and overall TPS to **17,294 TPS (+33.0%)** while dropping p95 latency.
- **WiredTiger Engine: Cursor Caching & Reuse Optimization (`pkg/storage/wiredtiger`)**:
  - Implemented per-session table cursor caching (`s.cursors map[string]*C.WT_CURSOR`) in `WTSession`.
  - Replaced repetitive per-operation `open_cursor` and `cursor_close` allocations with `cursor->reset` recycling.
  - Added deterministic cursor resetting on transaction `Commit` and `Rollback`, and batch teardown on `WTSession.Close`.
  - Slashed CGO allocation overhead, improving TPC-C tpmC from 370k to 386k+ and reducing average row mutation latency.
- **Database Consistency & Diagnostics Engine: `DBCC` (`pkg/api`)**:
  - Implemented `DBCC USEROPTIONS`: inspects and returns active session settings (isolation level, textsize, lock_timeout, quoted_identifier, ansi_nulls).
  - Implemented `DBCC CHECKTABLE ('table_name')`: scans table records, validates primary key uniqueness, secondary index point-lookup consistency, and reports allocation/data integrity findings.
  - Implemented `DBCC CHECKDB`: runs consistency verification across all user tables and indexes in the catalog.
  - Implemented `DBCC SHRINKDATABASE ('db_name')`: reports database file allocation, current page counts, and estimated pages.
  - Added comprehensive test coverage in `pkg/api/sqlexec_test.go` (`TestSQLExecutor_DBCCCommands`).
- **T-SQL Control Flow: `GOTO` & Labels Engine (`pkg/proc`, `pkg/proc/runtime`)**:
  - Added lexical tokens `TokenGoto` and `TokenColon` (`:`) with AST node definitions `GotoStmt` and `LabelStmt`.
  - Implemented 2-pass jump resolution in `Compiler` supporting forward and backward jumps with `OpJump`.
  - Added compile-time validation detecting undefined target labels and rejecting duplicate label definitions.
  - Added comprehensive bytecode compilation and VM execution regression tests in `pkg/proc/compiler_test.go` and `pkg/proc/runtime/regression_test.go`.
- **T-SQL Global Temporary Tables `##` Engine (`pkg/api`)**:
  - Implemented cross-session global temporary tables prefixed with `##` (`CREATE TABLE ##table (...)`).
  - Added shared table access, mutations, and query planning across multiple concurrent client sessions with case-insensitive naming parity.
  - Implemented session lifecycle garbage collection in `CloseSession`, automatically dropping global temporary tables when their creator session disconnects.
  - Supported explicit `DROP TABLE ##table` and integration with `sp_help` and catalog introspection.
  - Added comprehensive multi-session concurrency tests in `pkg/api/sqlexec_test.go`.
- **T-SQL `@@ERROR` Status Tracking & `SET IDENTITY_INSERT` Engine (`pkg/storage`, `pkg/api`, `pkg/proc/runtime`)**:
  - Added session-level `@@ERROR` tracking that resets to 0 on successful statements and sets to 50000 on execution or DML errors.
  - Implemented `Identity` column metadata in `storage.Column` and support for `IDENTITY(seed, incr)` and `AUTO_INCREMENT` in `CREATE TABLE`.
  - Implemented `SET IDENTITY_INSERT [schema.]table ON|OFF` session controls with validation against non-identity tables and single-table session mutual exclusion.
  - Added identity insertion enforcement in `INSERT INTO`, auto-generating monotonic IDs and updating watermark on explicit inserts.
  - Added evaluation support for `@@IDENTITY`, `SCOPE_IDENTITY()`, and `ERROR_NUMBER()`.
  - Added comprehensive unit and regression tests in `pkg/api/sqlexec_test.go`.
- **Built-in System Stored Procedures (`pkg/api`)**:
  - Implemented core administrative stored procedures: `sp_help`, `sp_spaceused`, `sp_who`, `sp_who2`, `sp_lock`, and `sp_rename`.
  - Added object and column detail introspection in `sp_help [object_name]`.
  - Added database and table row count/storage space usage reporting in `sp_spaceused [object_name]`.
  - Added active connection and transaction monitor in `sp_who` / `sp_who2`, and lock status inspection in `sp_lock`.
  - Added atomic table and column renaming utility with schema and data migration in `sp_rename 'old_name', 'new_name' [, 'COLUMN']`.
  - Direct execution support with or without `EXEC` prefix (`EXEC sp_help` and `sp_help`).
- **DBeaver & Beekeeper Studio GUI Client Introspection Compatibility (`pkg/api`)**:
  - Implemented table-less scalar `SELECT` evaluation for session functions and literal expressions (`SELECT 1`, `current_database()`, `current_schema()`, `version()`, `now()`, `pg_backend_pid()`, `@@VERSION`, `@@SPID`, `@@TRANCOUNT`, `@@ROWCOUNT`).
  - Added support for comprehensive T-SQL and PostgreSQL session configuration options in `SET` (`SET NOCOUNT ON`, `SET ANSI_NULLS ON`, `SET QUOTED_IDENTIFIER ON`, `SET TRANSACTION ISOLATION LEVEL ...`, `SET TIME ZONE ...`, `SET NAMES ...`, `SET extra_float_digits ...`).
  - Added multi-word and system parameters to `SHOW` (`SHOW search_path`, `SHOW transaction_isolation`, `SHOW timezone`, `SHOW server_version`, `SHOW max_connections`).
  - Added connection pool lifecycle commands (`DISCARD ALL`, `RESET ALL`, `DEALLOCATE ALL`, `UNLISTEN *`).
  - Added virtual catalog views for PostgreSQL inspection (`pg_catalog.pg_database`, `pg_catalog.pg_namespace`, `pg_catalog.pg_tables`, `pg_catalog.pg_class`, `pg_catalog.pg_type`, `pg_catalog.pg_attribute`, `pg_catalog.pg_roles`, `pg_catalog.pg_am`, `pg_catalog.pg_settings`).
  - Added virtual catalog views for SQL Server inspection (`sys.schemas`, `sys.objects`, `sys.views`, `sys.types`), with enhanced column aliases and bracketed/quoted schema normalization (`[dbo].[accounts]`, `[sys].[tables]`, `"pg_catalog"."pg_tables"`).
---

## [0.6.0]

### Added
- **TPC-C Standard OLTP Benchmark Driver (`cmd/tpcc`, `pkg/storage/memengine`)**:
  - Implemented in-tree TPC-C benchmark suite modeling the full 9 standard relational tables (`warehouse`, `district`, `customer`, `history`, `new_order`, `orders`, `order_line`, `item`, `stock`).
  - Implemented standard TPC-C workload mix (45% New-Order, 43% Payment, 4% Order-Status, 4% Delivery, 4% Stock-Level).
  - Added configurable retry policy with exponential backoff and jitter (`-max-retries=3`) recovering from serialization and MVCC write-write lock contention.
  - High-precision metric measurement: official **tpmC** (New-Order Transactions Per Minute), overall **TPS** (Transactions Per Second), retry recovery statistics, and latency distribution percentiles (Min, Avg, p50, p90, p95, p99, Max).
  - Multi-engine verification with retries: achieves **802,542 tpmC (30,168 TPS)** on In-Memory OCC and **370,641 tpmC (12,460 TPS)** on WiredTiger B+Tree MVCC with 91.5% New-Order commit rate.
  - Hardened OCC record isolation in `memengine` to return cloned records on `tx.Get()` preventing concurrent map iteration/mutation data races.
- **PostgreSQL Wire Protocol SSL/TLS Encryption & Handshake (`pkg/wire`, `cmd/server`)**:
  - Implemented full PostgreSQL Wire v3 SSL/TLS encryption handshake (`SSLRequest` code `80877103` and `GSSENCRequest` code `80877104`).
  - Added support for both loaded X.509 certificate pairs (`--tls-cert`, `--tls-key`) and zero-config self-signed certificate generation (`pkg/wire/tls.go`).
  - Configurable strict encryption enforcement (`--require-ssl`) returning standard PostgreSQL FATAL ErrorResponse (`28000`) for unencrypted connections.
  - Seamless socket upgrade from plaintext to TLS stream with full protocol support (AuthenticationOk, ParameterStatuses, simple queries, extended queries, COPY).
  - Comprehensive unit and integration test suite (`pkg/wire/tls_test.go`).
- **JSON & JSONB Data Types with Extraction Operators (`pkg/storage`, `pkg/proc`, `pkg/execution`, `pkg/planner`, `pkg/api`)**:
  - Full ANSI/PostgreSQL/MSSQL compatible `JSON` and `JSONB` data type support (`storage.TypeJSON = 6`) with schema validation and syntax enforcement.
  - PostgreSQL extraction operators `->` (extract element as JSON string) and `->>` (extract element as unquoted text) with multi-level path chaining (e.g. `data -> 'user' ->> 'name'`).
  - Standard scalar and document extraction functions: `JSON_VALUE(doc, path)` (scalar extraction) and `JSON_QUERY(doc, path)` (object/array extraction) with support for standard dot-notation and array index paths (`$.user.scores[0]`).
  - Native Pratt parser and AST integration (`TokenJSONExtract`, `TokenJSONExtractText`) with tight operator precedence, enabling expressions in `SELECT` projections, `WHERE` / `HAVING` filters, `ORDER BY`, and stored procedures.
  - Pre-parsed AST caching in Volcano `ProjectionIterator` and `FilterIterator` for high-throughput zero-reparsing query evaluation.
  - Dedicated storage and API integration test suites (`pkg/storage/json_test.go`, `pkg/api/json_test.go`).
- **ANSI/ISO SQL & T-SQL Window Functions Engine (`pkg/planner`, `pkg/execution`, `pkg/api`)**:
  - Full relational window functions support integrated into Volcano execution pipeline: `ROW_NUMBER()`, `RANK()`, `DENSE_RANK()`, `LEAD()`, `LAG()`, and partition-level window aggregates (`SUM`, `AVG`, `MIN`, `MAX`, `COUNT`).
  - Full syntax compatibility with `OVER ([PARTITION BY col1, col2, ...] [ORDER BY col [ASC|DESC], ...])` and projection aliases (`AS rn`).
  - Physical `WindowIterator` operator with partition grouping, multi-key in-partition sorting, tie-aware ranking, forward/backward offset peeking, and zero-allocation $O(1)$ `ColumnIndexMap` expansion.
  - Seamless execution inside Common Table Expressions (CTEs) and subqueries.
  - Comprehensive unit and integration test suite (`pkg/api/window_test.go`).
- **Foreign Key Constraints & Referential Integrity Cascading Engine (`pkg/storage`, `pkg/storage/memengine`, `pkg/api`)**:
  - Full relational referential integrity support with table-level, named, and column-inline `FOREIGN KEY ... REFERENCES ... [ON DELETE <action>] [ON UPDATE <action>]` syntax in `CREATE TABLE`.
  - Referential actions supported: `CASCADE`, `SET NULL`, `RESTRICT`, and `NO ACTION` across parent deletions and updates.
  - ANSI SQL MATCH SIMPLE compliant NULL-handling for composite and single foreign keys.
  - Dependency protection in `DROP TABLE` preventing accidental dropping of tables referenced by active foreign key constraints with `ErrDependentObjectsExist`.
  - Re-keying OCC mutations on parent primary key updates with bounded recursion depth (<= 16) preventing cyclic deadlock or stack overflow.
  - Comprehensive unit and integration test coverage (`pkg/api/foreign_key_test.go`).
- **Zero-Allocation Volcano Relational Execution Engine & Slice-Backed Tuple Pipeline (`pkg/execution`)**:
  - Refactored `execution.Tuple` from dynamic `map[string]any` to contiguous slice-backed struct (`Values []any`, `Index *ColumnIndexMap`), eliminating map bucket allocation on query execution hot paths.
  - Implemented precomputed `ColumnIndexMap` with $O(1)$ column offset lookups supporting case-insensitive table/alias prefixes and raw aggregate expressions (`COUNT(*)`, `AVG(col)`).
  - Extended `Iterator` interface with `ColIndexMap() *ColumnIndexMap` and introduced `MergeColumnIndexMaps` for seamless, zero-allocation schema and prefix propagation across join trees (`HashJoin`, `IndexNestedLoopJoin`) and upstream projection/sort/filter/aggregate operators.
  - Integrated `sync.Pool` buffer pooling (`AcquireValuesSlice` / `ReleaseValuesSlice`) to mitigate GC pressure during high-throughput query iteration.
  - Added `ToEvalMap()` for AST boolean expression evaluation and lossless JSON serialization for external merge sort spill runs.
- **Pure-Go Concurrent SkipList Secondary Index (`pkg/storage/memengine`)**:
  - High-concurrency, lock-aware SkipList indexing replacing $O(N)$ slice copy element shifting with $O(\log N)$ probabilistic skip links.
  - Sub-microsecond point lookup (~177ns/op) and bulk insertion (~584ns/op, 2.8M ops/sec).
  - Unbounded and bounded range scans (`ScanRange`) via Level-0 forward pointer iteration.
  - Seamless snapshot checkpoint serialization (`ToEntries` / `FromEntries`) preserving MessagePack and JSON backward compatibility.
- **Zero-Copy Cursor Tuple Iterator (`pkg/storage/memengine/memengine.go`)**:
  - Eliminated eager full-table clone allocations (`cloneRecord`) during `Scan()` and `IndexScan()`, switching to direct immutable record memory views.
  - Reduced per-row memory allocations to zero on table scan hot paths, cutting GC pressure and query latency.
- **T-SQL Built-in Function Library & VDBE System Variables (`pkg/proc/builtins.go`)**:
  - Centralized single-source-of-truth scalar function evaluator shared identically across VDBE Bytecode VM and Volcano relational expressions.
  - Date & Time functions: `DATEDIFF`, `DATEADD`, `DATEPART`, `YEAR`, `MONTH`, `DAY`, `GETDATE`, `NOW`, `GETUTCDATE`, `SYSDATETIME`.
  - String manipulation functions: `CONCAT`, `LEFT`, `RIGHT`, `CHARINDEX`, `LTRIM`, `RTRIM`, `REVERSE`, `SPACE`, `REPLICATE`.
  - Mathematical & logical functions: `POWER`, `SQRT`, `SIGN`, `PI`, `IIF`, `CHOOSE`.
  - System functions & global metadata: `NEWID()` (RFC 4122 UUID v4), `SCOPE_IDENTITY()`, `@@TRANCOUNT`, `@@SPID`, `@@ERROR`, `@@SERVERNAME`, `@@VERSION`.
  - Native parser support for keyword-colliding function calls (`LEFT`, `RIGHT`) and bare datepart identifiers (`day`, `month`, `year`).
- **Microsoft SQL Server TDS RPC Prepared Statement Pipeline (`pkg/wire/tds`)**:
  - Full RPC routing and lifecycle for `sp_prepare` (ProcID 11), `sp_execute` (ProcID 12), `sp_prepexec` (ProcID 13), `sp_unprepare` (ProcID 15), and parameterized `sp_executesql` (ProcID 10).
  - Accurate token framing: `TokenReturnValue` (0xAC) for statement `@handle`, `TokenReturnStatus` (0x79), and `TokenDoneProc` (0xFE).
  - Robust parameter deserializer supporting `INT`, `BIGINT`, `SMALLINT`, `TINYINT`, `BIT`, `FLOAT`, `REAL`, `VARCHAR`, `NVARCHAR`, `VARBINARY`, and Partially Length-Prefixed (`VARCHAR(MAX)` / `NVARCHAR(MAX)` PLP).
  - Out-of-quotes lexical parameter binding and `?` ODBC/JDBC placeholder replacement.
- **PostgreSQL Driver Protocol Hardening & Cancellation (`pkg/wire`)**:
  - `BackendKeyData` ('K') handshake message emitting backend process ID and secret key.
  - Complete `ParameterStatus` response suite (`server_version`, `server_encoding`, `client_encoding`, `application_name`, `is_superuser`, `session_authorization`, `integer_datetimes`, `DateStyle`, `IntervalStyle`, `standard_conforming_strings`, `TimeZone`).
  - Safe, non-blocking `CancelRequest` (code `80877102`) handling to abort executing client sessions.
- **T-SQL Variable Declaration Extension (`pkg/api/sqlexec.go`)**:
  - Multi-variable `DECLARE @var [type] [= expr]` statement support in script and session execution.

---

## [0.5.0]

### Added
- **Comprehensive Technical Documentation & Architecture Specification Suite**:
  - `doc/DATA_DICTIONARY.md`: Virtual system catalog views (`sys.tables`, `sys.columns`, `sys.indexes`, `sys.databases`, `sys.procedures`, `information_schema.*`) and CBO optimizer statistics views (`sys.table_stats`, `sys.column_stats`).
  - `doc/HIGH_AVAILABILITY.md`: Multi-node replication topology, Raft consensus clustering, automatic leader election, and disaster recovery SLAs.
  - `doc/EXTENSIONS.md`: Pluggable storage engine SPI (`storage.Engine`), secondary procedure fallback parser registration, and wire protocol drivers.
  - `doc/METRICS.md`: Prometheus OpenMetrics time-series telemetry dictionary, `/api/pool/stats`, `/api/health` probes, and Grafana alerting templates.
  - `CODE_OF_CONDUCT.md`: Contributor Covenant v2.1 code of conduct.
  - `LICENSE`: Official GNU General Public License v2 / v3 dual licensing terms.

### Changed
- Standardized project workspace paths and module references to `LionSQL` across all architectural documentation.

---

## [0.4.0]

### Added
- **Microsoft SQL Server TDS 7.x/8.0 Wire Protocol**:
  - Native TDS listener on port `1433` handling PRELOGIN, LOGIN7, SQLBatch UTF-16LE, and RPC token stream decoding.
  - Native compatibility with SQL Server Management Studio (SSMS), `sqlcmd`, and Microsoft ODBC/JDBC drivers.
- **PostgreSQL High-Speed Bulk Copy Protocol (`COPY`)**:
  - Wire-level framing for `COPY <table> FROM STDIN` and `COPY <table> TO STDOUT` (`MsgCopyInResponse`, `MsgCopyOutResponse`, `MsgCopyData`, `MsgCopyDone`, `MsgCopyFail`).
  - Full compatibility with `psql \copy` and `pg_dump` for high-throughput batch ingestion.
- **Volcano Iterator Relational Execution Engine**:
  - Composable iterator pipeline (`Init`, `Next`, `Close`): `SeqScanIterator`, `IndexScanIterator`, `FilterIterator`, `ProjectIterator`, `HashJoinIterator`, `IndexNestedLoopJoinIterator`, `GroupByIterator`, `LimitIterator`.
- **Cost-Based Optimizer (CBO) & Statistics Catalog**:
  - `ANALYZE TABLE <name>` statistics engine computing row counts, page counts, distinct values (`NDV`), null fractions, and 64-bucket equi-depth histograms.
  - Cost model evaluating sequential disk I/O vs. random B+Tree traversal and CPU tuple processing.
  - Plan visualizer via `EXPLAIN` and `EXPLAIN ANALYZE`.
- **Query Memory Limit Governor & Spill-to-Disk External Sort**:
  - Operator-level memory budget tracking (`EstimateTupleSize`) governed by `work_mem` (default `64MB`).
  - Automated spilling of sorted chunks to temporary run files (`lionsql-sort-run-*.tmp`).
  - Streaming N-way Min-Heap merge sort (`tupleMergeHeap`) inside `SortIterator.Next()`.
- **Online Non-Blocking Snapshot Hot Backup & Restore**:
  - Live point-in-time snapshot isolation captured under read-only transactions without locking tables or pausing concurrent OLTP writes.
  - Self-contained `.tar.gz` archive containing `manifest.json`, `schemas.json`, catalog routines, and compressed data rows.
  - CLI utilities: `lionsql -dir data -backup <path>` and `-restore <path>`.
  - HTTP REST endpoints: `GET/POST /api/backup` and `POST /api/restore`.
- **Built-in Goroutine Connection Pooler (PgBouncer Replacement)**:
  - Go goroutine multiplexing supporting 10,000+ client connections with minimal RAM overhead.
  - Bounded worker execution pool (`MaxWorkers = NumCPU * 4`) and cached storage session pool (`MaxIdleSessions = 64`).
  - Monitoring via `GET /api/pool/stats`.
- **Virtual System Catalog Views (`sys.*` and `information_schema.*`)**:
  - Dynamic virtual catalog projection enabling schema inspection by external database tools (DBeaver, DataGrip, Navicat).
- **Embedded Web Management Studio**:
  - PocketBase-style single-file dashboard on `/_/` with spreadsheet inline editing, table builder, and SQL Query Studio.
  - Realtime Server-Sent Events (SSE) data change stream (`/api/realtime`) with live web UI synchronization.
  - Superuser authentication, JWT revocation, and granular API key management.
- **Core Architecture & Operational Documentation Suite**:
  - `doc/ARCHITECTURE.md`, `doc/ADR.md` (ADR-001 ~ ADR-014), `doc/TSQL_REFERENCE.md`, `doc/API_REFERENCE.md`, `doc/OPERATIONS.md`, `doc/BENCHMARK.md`, `doc/INTERNALS_*.md`, `doc/SECURITY.md`, `doc/DATABASE_MIGRATION_GUIDE.md`, `doc/ROADMAP.md`, `doc/TROUBLESHOOTING.md`.

---

## [0.3.0]

### Added
- **Native VDBE Bytecode Virtual Machine**:
  - SQLite-style register-based execution engine with `sync.Pool` register slice reuse, replacing the prototype JavaScript runtime.
  - Procedural control flow: `IF...ELSE`, `WHILE`, `TRY...CATCH`, `PRINT`, `RAISERROR`, `RETURN`, and cursors.
- **Secondary Index Engine & Query Optimizations**:
  - Unique and non-unique secondary indexes with range scan support.
  - In-memory Hash Join and Index Nested Loop Join execution engines.
  - `GROUP BY` aggregation engine and `HAVING` clause filtering.
  - Common Table Expressions (`WITH` CTE) and nested subqueries.
  - Temporary tables (`#temp`) and Table-Valued Functions (TVFs).
  - T-SQL User-Defined Functions (UDFs) and trigger engine with virtual delta tables (`INSERTED` / `DELETED`).
- **PostgreSQL Extended Query Protocol**:
  - Prepared statements and binary parameter binding (`Parse`, `Bind`, `Describe`, `Execute`, `Sync`) for ORM and GUI client compatibility.
- **In-Memory OCC Persistence & Durability**:
  - Write-Ahead Logging (WAL) and Append-Only File (AOF) crash recovery.
  - MessagePack binary serialization for fast snapshot checkpoints.
  - Interactive session transactions and session variables.

---

## [0.2.0]

### Added
- **Official ANTLR4 T-SQL Parser Integration**:
  - Microsoft T-SQL ANTLR4 grammar (`TSqlParser.g4`) integration for full-spec syntax parsing.
- **Language Extensions & Runtime Robustness**:
  - Expanded T-SQL grammar: `TRY...CATCH`, `CASE...WHEN`, built-in scalar functions, and multi-row DML.
  - Cursor execution loops and ambient transaction context.
- **Storage & Engine Enhancements**:
  - WiredTiger set as the default production storage engine backend.
  - Atomic file-backed disk persistence and crash recovery across restarts.
  - Background daemon lifecycle controls (`-d`, `-status`, `-restart`, `-stop`).
- **High-Concurrency Benchmarking**:
  - OLTP banking benchmark harness measuring transactions per second (TPS) and verifying serializability under contention.
  - WiredTiger session tuning and disk I/O optimization.

### Changed
- Project, Go module, and repository rebranded and standardized to `LionSQL`.

---

## [0.1.0]

### Added
- **Initial OLTP Database Engine**:
  - Standalone Go server executable delivering high-concurrency embedded transaction processing.
  - PostgreSQL Wire Protocol v3 listener on port `5433`.
  - Prototype T-SQL stored procedure execution engine via Goja JavaScript runtime transpilation.
  - Initial WiredTiger Cgo storage engine implementation.
  - Basic HTTP REST API for table schemas, records, and stored procedure execution.
