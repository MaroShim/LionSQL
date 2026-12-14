# LionSQL v0.97.0 Release Notes (`notes/release_notes/RELEASE_NOTES_v0.97.0.md`)

(한국어 릴리즈 노트: [RELEASE_NOTES_v0.97.0.ko.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.97.0.ko.md))

> - **Initial Date**: 2026-12-13
> - **Official Release Date**: 2026-12-14
> - **Release Version**: `v0.97.0` (Logical Multi-DB Isolation, Enterprise App Parity, Durability & Parallel Partial Aggregation)
> - **Milestone Theme**: **Model B Logical 3-Tier Namespace (`db.schema.table` & `USE <dbname>`), 10,000-Row `DROP COLUMN` & Per-Table Durability/TTL, Redmine/Metabase/n8n/Docmost Compatibility, Step 1-A Parallel Partial Aggregation, and Invariant 12 AST Guards**

---

## 1. Release Highlights

LionSQL `v0.97.0` consolidates 155 commits since `v0.96.0`, focusing on **logical multi-database isolation (Model B), storage evolution & durability controls, real-world OSS application compatibility, and deterministic parser/heuristic hardening**:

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

## 2. Detailed Changes

### 2.1. Dialect Parity, Namespace & Wire Protocols (PostgreSQL / T-SQL / Wire)
- **Logical Multi-DB Namespace**: Added 3-tier `db.schema.table` logical mapping, `USE <dbname>` session context sync across PGWire/TDS/VDBE, and `Msg 1763` cross-DB foreign key rejection.
- **PostgreSQL Compatibility**: Added `tsvector`/`tsquery`/`ts_rank`, `BEFORE` triggers, multi-array `UNNEST`, `ON CONFLICT` / `RETURNING`, `RANGE`/`LIST` partitioning (`ALTER TABLE ... PARTITION BY`), `#>`/`#>>` JSON path operators, `TIMESTAMPTZ` OID `1184`, and `32KB` PGWire `bufio` batch flushing (`2685f83b`).
- **T-SQL / TDS Compatibility**: Enforced `Msg 512` scalar subquery multi-row checks, `MERGE` whitespace preservation, and semicolon-less batch/date-format parity.

### 2.2. Query Planner, Execution & Heuristic Guards
- **Parallel Partial Aggregation & Hot Paths**: Added Step 1-A worker-local partial aggregation in `GatherIterator`, batch `GetRows` PK lookup in `IndexScanIterator`, compiled `LinearWritableCTE` caching in `PreparedPlan`, and error propagation for `EvalTupleBoolExprWithContextErr` in `GatherIterator` workers (`c7e05b7c`).
- **Deterministic Parsing & AST Guards**: Replaced SQL `strings.*` heuristics with `proc.ParseQualifiedIdent` and `pkg/sqlutil`, added `TestArchGuard_*` AST ratchet checks (`pkg/engine/heuristic_arch_guard_test.go`, `invariant12_arch_guard_test.go`), and excluded `storage.ErrTableNotFound` from `isRuntimeDMLError` for updatable view fallback (`f3ad827b`).

### 2.3. Storage, Replication & Verification
- **Storage & HA**: Added 3-tier per-table durability, `TTL_COLUMN` sweeper, 10,000-row `DROP COLUMN` threshold, active-tx `AlterTableInTx` re-encoding (`3e84af51`), replica LSN persistence (`091df71b`), and `-auto-failover` quorum/livelock fixes (`105c4e95`).
- **Verification**:
  - **Gate 0–5**: Dual-AI Audit (`AUDIT_v0.97.0_CONSOLIDATED.ko.md`, 0 P0s), full `-race` core & E2E suites, 13-Domain Smoke (`memory` & `wiredtiger`), SQLLogicTest (400k+ queries), `slt_proc` (1,289 suites), 32-Worker Chaos `-race`, `kill -9` crash recovery, and TPC-C OLTP PASS.
  - **Gate 6 & 10m Fuzz**: PG16 (`99.97%` 1m / `99.96%` 10m `-seed 0`, `val_mismatch=0`) and SQL Server (`99.97%` 1m / `99.77%` 10m `-seed 0`) PASS.

---

## 3. Upgrade & Release Notes
- Fully compatible with existing `v0.96.0` data directories and WiredTiger/OCC formats.
- `pkg/config/version.go` and `VERSION` bumped from `0.96.0` to `0.97.0` (`2026-12-14`, commit `3b4051f9`).

---

<details>
<summary><b>Detailed Changelog Delta</b></summary>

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

</details>
