# LionSQL v0.96.0 릴리즈 노트 (`notes/release_notes/RELEASE_NOTES_v0.96.0.ko.md`)

(English Release Notes: [RELEASE_NOTES_v0.96.0.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.96.0.md))

> - **최초 작성일**: 2026-12-06
> - **공식 릴리즈일**: 2026-12-07
> - **릴리즈 버전**: `v0.96.0` (Stability, Dialect Parity & Enterprise App Compatibility Release)
> - **마일스톤 주제**: **외부 PG16 / MSSQL 오라클 차등 검증(Gate 6) 정합성 달성, PostgreSQL 대소문자 구분(CS) / `NO PAD` / 3VL / TLP 인덱스 가드 완비, WiredTiger 커서 및 스냅샷 동시성 안정화, 10K+ 세션 풀링 및 `O(1)` PK 룩업 가속**

---

## 1. 릴리즈 하이라이트 개요

LionSQL `v0.96.0`은 `v0.95.0` 이후 누적된 대규모 아키텍처 개선과 외부 DB 오라클 기반 차등 퍼징(SpecKit Differential Fuzzing) 결과를 집약하여 **프로토콜 방언 정합성, 트랜잭션/스토리지 안정성, 엔터프라이즈 앱 호환성**을 집중 강화한 릴리즈입니다:

- **외부 PostgreSQL 16 / SQL Server(MSSQL) 차등 오라클 검증 (Gate 6)**:
  - `cmd/speckit_oracle` 기반 Gate 6 차등 검증 파이프라인을 구축하고, PG16(`COLLATE "C"`) 및 MSSQL(CI) 기준에서 99% 후반대의 높은 일치율과 값 불일치 0건 수준으로 정합성을 끌어올렸습니다.
  - PostgreSQL 방언(`DialectPostgres`)에서의 대소문자 구분(CS) 비교, `NO PAD` 후행 공백 보존, `INT32` 산술 오버플로, `25P02` 트랜잭션 에러 복구, `^` 거듭제곱 연산자 의미 분리를 정교화했습니다.

- **Collation, 3VL 및 플래너 인덱스 정합성 완비 (`spec_fuzz` TLP 0 결함)**:
  - `SortIterator`가 세션 방언의 Collation(CS vs CI) 및 `NULLS FIRST` / `NULLS LAST`를 정확히 준수하도록 수정하고, `predicateCanBeTrue`에서 항상 `UNKNOWN`인 술어가 잘못 폴딩되던 3VL 결함을 해소했습니다.
  - `pkg/planner/planner.go`에서 PG CS 모드의 `VARCHAR` 범위 스캔 시 CI 세컨더리 인덱스 오용을 차단하고, `=` 포인트 룩업은 힙 행 기반 CS 재검증으로 정확성을 보장하며 `bounds.go`의 `>=` / `<=` / `!=` fallback 오인 매칭을 수정했습니다.
  - `spec_fuzz` TLP 오라클 15초 4-워커 검증(5,577 테이블, 193,940 쿼리)에서 **0 Discrepancies**를 달성했습니다.

- **WiredTiger 스토리지 & 트랜잭션 동시성/복구 안정화**:
  - 활성 트랜잭션 중 `evictCursors`가 커서를 조기 close하던 문제를 지연 해제로 수정했습니다(`cb3f5bf2`).
  - `schemaEpoch` RWMutex 커밋 래치(`WT-COMMIT-SCHEMA-TOCTOU-LATCH-1`), 명시적 `isolation=snapshot` 강제(`0e631cef`), `session->truncate`의 O(1) drop+create + `EBUSY` fallback 전환(`7b93f430`), 모든 스캔 루프의 `cursor.Err()` 전파(`499cd323`)를 적용했습니다.
  - Elle 다중 Writer 시간 간격 검증, 3-Tier 카오스 테스트 1,152 시나리오, Savepoint 다중 DDL Undo 롤백 검증을 완료했습니다.

- **고동시성 세션 풀링 및 실행기 핫패스 가속**:
  - 10k+ 클라이언트 멀티플렉싱을 위한 bounded session pooling(`91517e2f`)과 단일 계층 spin/yield 충돌 재시도(`6f01a1f5`)를 도입했습니다.
  - PK 동등 조건 `O(1)` `GetRow` 푸시다운(`2e1b9e9b`), `ReadOnly BeginTx`의 CoW `atomic.Pointer` 카탈로그 스냅샷(`53b1e8fe`), `ProjectIterator`/`WindowIterator` 정수 슬롯 사전 캐싱으로 핫패스 오버헤드를 절감했습니다.

---

## 2. 영역별 세부 변경 사항

### 2.1. 방언 정합성 및 프로토콜 (PostgreSQL / T-SQL / Wire)
- **PostgreSQL 호환성**:
  - `ILIKE`, `NOT ILIKE` 및 POSIX 정규식 연산자(`~`, `!~`, `~*`, `!~*`) 지원
  - `CREATE/ALTER/DROP SEQUENCE` 및 `nextval`, `currval`, `setval`, `lastval`, `pg_catalog`/`information_schema` 메타 반영
  - `~`, `#` 비트 XOR 및 `^` 거듭제곱 분리, `INT32` 오버플로 및 `COALESCE`/`NULLIF` 타입 검증(`42883`) 강화
  - `PGWire` Extended Query / `PreparedPlan` 방언 전파 및 `pgx` / `lib/pq` 호환성 보강
- **T-SQL / TDS 호환성**:
  - 재귀 CTE 델타, TVF, DCL, `UNION`/`ORDER BY`, `CHAR(N)`/`BINARY(N)` 패딩, `CONVERT` 스타일 유지
  - `DEFAULT VALUES`, `OUTPUT DELETED`, `SCOPE_IDENTITY`, `@@ROWCOUNT`, `COUNT_BIG`/`STDEV`/`VAR`, `TOP WITH TIES`, `ERROR_NUMBER() = 8134` 정합성 수정
  - `TDS` 7.x/8.0 혼합 `COALESCE` 타입 승격 및 `TypeBitN`/`TypeIntN` 메타데이터 정밀화

### 2.2. 쿼리 플래너 및 실행기
- `pkg/planner/planner.go`: PG CS 세션에서 `VARCHAR` 세컨더리 인덱스 range scan 제외, `IndexOnlyScan` 비활성화, `FilterCond` CS 재검증 유지
- `pkg/planner/bounds.go`: `strings.LastIndex(cond, "=")` fallback의 `>=`/`<=`/`!=` 오인 매칭 차단
- `pkg/execution/sort.go`, `eval.go`: 방언별 Collation 및 `NULLS LAST` 정렬, `NO PAD` 공백 비교, `CastExpr` 에러 전파 개선
- `pkg/execution`: `ProjectIterator` / `WindowIterator` 정수 슬롯 사전 바인딩

### 2.3. 스토리지, 트랜잭션 및 검증 체계
- **WiredTiger**: `evictCursors` 활성 트랜잭션 보호, `schemaEpoch` RWMutex, `isolation=snapshot` 일관성 강제, Linux amd64/arm64 정적 라이브러리 벤더링(`11.3.1`)
- **검증 및 회귀 테스트**:
  - `go test -tags wiredtiger ./...` 전체 패키지 통과(PGWire/DualWire SLT 방언 분기 처리 포함)
  - `go test -tags wiredtiger -race ./pkg/... ./cmd/... ./tools/...` 전체 통과 (0 data race)
  - 12시간 WiredTiger 소크 테스트 리포트 및 `v0.96.0` 통합 감사 리포트([`AUDIT_v0.96.0_CONSOLIDATED.ko.md`](file:///Users/maro/Projects/SQLion/notes/reports/AUDIT_v0.96.0_CONSOLIDATED.ko.md)) 반영

---

## 3. 업그레이드 및 참고 사항
- 본 릴리즈는 기존 `v0.95.0` 데이터 디렉터리 및 WiredTiger/OCC 포맷과 호환됩니다.
- 내일(`2026-12-07`) 최종 태깅 시 `pkg/config/version.go`의 `Version`이 `0.96.0`으로 확정됩니다.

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
