# LionSQL v0.96.0 Release Notes (`notes/release_notes/RELEASE_NOTES_v0.96.0.md`)

(한국어 릴리즈 노트: [RELEASE_NOTES_v0.96.0.ko.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.96.0.ko.md))

> - **Initial Date**: 2026-12-06
> - **Official Release Date**: 2026-12-07
> - **Release Version**: `v0.96.0` (Stability, Dialect Parity & Enterprise App Compatibility Release)
> - **Milestone Theme**: **External PG16 / MSSQL Differential Oracle Verification (Gate 6), PostgreSQL Case-Sensitive / `NO PAD` / 3VL / TLP Index Guards, WiredTiger Cursor & Snapshot Concurrency Hardening, and 10K+ Session Pooling & `O(1)` PK Lookup Acceleration**

---

## 1. Release Highlights

LionSQL `v0.96.0` focuses on **SQL dialect parity, storage/transaction concurrency stability, and enterprise application compatibility**, consolidating architectural improvements and external differential oracle verification accumulated since `v0.95.0`:

- **External PostgreSQL 16 / SQL Server (MSSQL) Differential Oracle Verification (Gate 6)**:
  - Established the Gate 6 external differential verification pipeline (`cmd/speckit_oracle`), aligning PG16 (`COLLATE "C"`) and MSSQL (CI) behavior to >99% pass rates with zero value mismatches.
  - Refined PostgreSQL dialect (`DialectPostgres`) semantics including case-sensitive string comparisons, `NO PAD` trailing space preservation, `INT32` arithmetic overflow, `25P02` transaction error recovery, and `^` exponentiation vs. `#` bitwise XOR.

- **Collation, 3VL & Planner Index Soundness (`spec_fuzz` TLP 0 Discrepancies)**:
  - Updated `SortIterator` to honor dialect-specific collation (CS vs. CI) and `NULLS FIRST` / `NULLS LAST`, and fixed 3VL folding for always-`UNKNOWN` predicates (`predicateCanBeTrue`).
  - Guarded PostgreSQL case-sensitive `VARCHAR` index scans in `pkg/planner/planner.go` (disallowing unsound CI range bounds and `IndexOnlyScan` on `VARCHAR` indexes while retaining `O(log N)` equality seeks with heap CS re-evaluation) and fixed the `>=`/`<=`/`!=` fallback bug in `pkg/planner/bounds.go`.
  - Verified 0 discrepancies across 193,940 queries and 5,577 tables in 15s 4-worker `spec_fuzz` TLP exploration.

- **WiredTiger Storage & Transaction Concurrency Hardening**:
  - Deferred cursor close in `evictCursors` during active transactions (`cb3f5bf2`).
  - Enforced WiredTiger `schemaEpoch` RWMutex commit latch (`WT-COMMIT-SCHEMA-TOCTOU-LATCH-1`), explicit `isolation=snapshot` on sessions (`0e631cef`), O(1) drop+create with `EBUSY` cursor fallback replacing `session->truncate` (`7b93f430`), and `cursor.Err()` checks across all scan loops (`499cd323`).
  - Completed Elle multi-writer temporal interval verification, 1,152-scenario 3-tier chaos matrix, and savepoint multi-DDL undo fail-closed verification.

- **High-Concurrency Session Pooling & Hot-Path Acceleration**:
  - Added bounded session pooling for 10k+ client multiplexing (`91517e2f`) and single-layer spin/yield conflict retry (`6f01a1f5`).
  - Added `O(1)` `__pk__` `GetRow` seek pushdown (`2e1b9e9b`), CoW `atomic.Pointer` catalog snapshots in `ReadOnly BeginTx` (`53b1e8fe`), and pre-resolved integer slot indices in `ProjectIterator` / `WindowIterator`.

---

## 2. Detailed Changes

### 2.1. Dialect Parity & Wire Protocols (PostgreSQL / T-SQL / Wire)
- **PostgreSQL Compatibility**:
  - Added `ILIKE`, `NOT ILIKE`, and POSIX regex operators (`~`, `!~`, `~*`, `!~*`).
  - Added `CREATE/ALTER/DROP SEQUENCE` DDL and `nextval`, `currval`, `setval`, `lastval`, plus `pg_catalog`/`information_schema` sequence metadata.
  - Enforced `INT32` arithmetic overflow, `COALESCE`/`NULLIF` type matching (`42883`), `^` exponentiation, and `PreparedPlan` dialect propagation across PGWire.
- **T-SQL / TDS Compatibility**:
  - Aligned recursive CTE delta, TVF, DCL, `UNION`/`ORDER BY`, fixed-length `CHAR(N)`/`BINARY(N)` padding, and `CONVERT` style preservation.
  - Fixed `DEFAULT VALUES`, `OUTPUT DELETED`, `SCOPE_IDENTITY`, `@@ROWCOUNT`, `COUNT_BIG`/`STDEV`/`VAR`, `TOP WITH TIES`, and `ERROR_NUMBER() = 8134`.
  - Refined TDS 7.x/8.0 `TypeBitN`/`TypeIntN` promotion and mixed `COALESCE` type precedence.

### 2.2. Query Planner & Execution
- `pkg/planner/planner.go`: Excluded CI secondary index range bounds for `VARCHAR` under `DialectPostgres`, disabled `IndexOnlyScan` on `VARCHAR` indexes under PG CS, and kept `FilterCond` CS validation.
- `pkg/planner/bounds.go`: Guarded `strings.LastIndex(cond, "=")` fallback against matching `>=`, `<=`, and `!=`.
- `pkg/execution/sort.go`, `eval.go`: Honored dialect collation / `NULLS LAST`, `NO PAD` string comparison, and `CastExpr` error propagation.

### 2.3. Storage, Transactions & Verification
- **WiredTiger**: Protected active-tx cursors in `evictCursors`, enforced `isolation=snapshot`, and vendored static WiredTiger 11.3.1 libraries for Linux amd64/arm64.
- **Verification**:
  - Full `go test -tags wiredtiger ./...` suite PASS (with PGWire/DualWire SLT dialect divergence skips).
  - Full `go test -tags wiredtiger -race ./pkg/... ./cmd/... ./tools/...` PASS (0 data races).
  - Added 12-hour WiredTiger soak test report and [`AUDIT_v0.96.0_CONSOLIDATED.ko.md`](file:///Users/maro/Projects/SQLion/notes/reports/AUDIT_v0.96.0_CONSOLIDATED.ko.md).

---

## 3. Upgrade & Release Notes
- Fully compatible with existing `v0.95.0` data directories and WiredTiger/OCC formats.
- `pkg/config/version.go` will be bumped from `0.95.0` to `0.96.0` on final release (`2026-12-07`).

---

<details>
<summary><b>Detailed Changelog Delta</b></summary>

### Added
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

</details>
