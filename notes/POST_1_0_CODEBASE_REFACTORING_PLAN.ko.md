# Post-1.0 코드베이스 모듈화 및 리팩토링 계획서 (`POST_1_0_CODEBASE_REFACTORING_PLAN.ko.md`)

> - **작성일**: 2026-12-08
> - **최종 업데이트**: 2026-12-08
> - **타겟 마일스톤**: `Post-1.0` (`v1.0.x` / `v1.1.0` 초입)
> - **상태**: Proposed (1.0 GA 릴리스 직후 착수)
> - **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:RadicalKISS]`, `[RULE:ModularAbstraction]`, `[RULE:PipelineVerification]`, `[RULE:StyleIntegrity]`

---

## 1. 배경 및 1.0 이후 배치 원칙

### 1.1 왜 1.0 이전이 아니라 Post-1.0인가?
- `v1.0-GA` 이전 최우선 과제는 코어 ACID 무결성, T-SQL/PGWire/TDS 호환성, 릴리스 게이트 안정화입니다.
- 현재 `pkg/engine`(문장 커버리지 `66.3%`), `pkg/wire`(`71.6%`), `pkg/wire/tds`(`68.9%`) 등 기존 회귀 테스트가 정상 통과하고 있으며, 대형 파일 자체가 1.0 출시에 기능적·성능적 블로커는 아닙니다.
- 따라서 1.0 태그 확정 직후(Post-1.0 초입), 기능 개발 브랜치와의 머지 충돌이 없는 상태에서 안전하게 모듈화를 진행하고 그 위에 신규 Post-1.0 기능(`TTL_COLUMN`, `Atomic*`, `HTAP` 등)을 얹습니다.

### 1.2 핵심 실행 원칙 (성능 저하 0% · 최소 리스크)
1. **동일 패키지 내 무동작 파일 분리 우선**: Go 컴파일러는 같은 패키지의 `.go` 파일을 하나로 묶어 인라인·탈출 분석을 수행하므로, 동일 패키지 내 파일 분리는 런타임 성능/메모리 할당 변화가 **0%**입니다.
2. **이동 전용 커밋(Move-Only Commit) 분리**: 로직 수정과 파일 이동을 같은 커밋에 섞지 않아 `git log --follow` 추적성과 리뷰 명확성을 유지합니다.
3. **과잉 일반화 배제**: 5~10줄짜리 작은 헬퍼까지 억지로 별도 패키지로 빼지 않으며, `git blame`·패키지 점프 비용 대비 실익이 큰 덩어리만 분리합니다.

---

## 2. 5대 핵심 리팩토링 대상

### 대상 1. `pkg/storage/wiredtiger/wt_engine.go` (6,435줄) — 안정성 최우선
- **현황 및 문제**:
  - 단일 파일에 엔진 수명주기/동기화(`startPeriodicSync`), 카탈로그 로드/저장, 세대별 물리 Drop 워커(`runDropWorker`), DDL(`CreateTable`, `DropTable`, `TruncateTables`), 보조 인덱스, `WTTx` CRUD/커서(`*C.WT_SESSION`, `*C.WT_CURSOR`)가 모두 집중되어 있습니다.
  - CGo 포인터 수명과 다중 락 순서(`[RULE:LockHierarchy]`) 버그 발생 시 영향 범위 파악이 어렵습니다.
- **분리 계획 (`package wiredtiger` 내부 무동작 분할)**:
  - `wt_sync.go`: 주기적 동기화, `syncUpTo`, `flushOSTo`, WAL 훅
  - `wt_catalog.go`: `loadCatalog`, `saveCatalog`, 카탈로그/로우카운트 관리
  - `wt_ddl.go`: `CreateTable`, `DropTable`, `TruncateTables`, `DropPartition`, 세대별 물리 Drop 워커
  - `wt_index.go`: 보조 인덱스 생성/삭제/마이그레이션/스캔 헬퍼
  - `wt_tx.go` / `wt_cursor.go`: `WTTx` 트랜잭션 및 커서 연산

### 대상 2. `pkg/engine/sqlexec_select.go` (3,844줄) & 스칼라 평가기 3분산 해소 — 생산성 최우선
- **현황 및 문제**:
  - `sqlexec_select.go` 내부에 `evalScalarExprCore`(`#L427-L1502`, 약 1,075줄 단일 함수)가 포함되어 있고, 별도로 `pkg/engine/sqlexec_eval.go`(1,729줄)와 `pkg/engine/evaluator.go`(249줄)도 존재해 스칼라 표현식 평가 로직이 3곳에 분산되어 있습니다.
  - SELECT 디스패치, Volcano 실행, 레거시 `execAggregate`, `generate_series`/TVF, `@var` 대입까지 한 파일에 혼재해 표현식/쿼리 버그 수정 시 경로 누락 위험이 큽니다.
- **분리 및 통합 계획**:
  1. **1단계 (무동작 분할, `package engine`)**:
     - `evalScalarExprCore` / `evalScalarExpr` / `applyPgCast` -> `sqlexec_scalar.go`
     - `execAggregate` 및 정렬/힙 헬퍼 -> `sqlexec_aggregate.go`
     - `execGenerateSeries`, `execScalarFunctionFrom`, `tryExecSelectVarAssignment` -> `sqlexec_tvf_vars.go`
  2. **2단계 (로직 수렴)**:
     - 미커버 스칼라 함수/타입 캐스팅 에지 케이스 테스트 보강 후 `sqlexec_scalar.go`, `sqlexec_eval.go`, `evaluator.go`의 중복 평가 경로를 단일 진입점으로 정리.

### 대상 3. `pkg/wire` ↔ `pkg/wire/tds` ↔ `pkg/planner` 3중 타입 추론 통합 (SSOT)
- **현황 및 문제**:
  - `pkg/planner/validator.go#L1390`에 `TableScope.inferExprType`가 이미 있음에도, `pkg/wire/server.go`(4,055줄, `inferExprPgOID`, `buildQueryTableAliasMap`)와 `pkg/wire/tds/server.go`(4,500줄, `inferColumnInfosWithQuery`)가 각자 SQL을 파싱하고 AST를 순회해 컬럼 타입을 추론하고 있습니다.
  - 또한 `pkg/planner/planner.go`(3,670줄)와 `pkg/planner/validator.go`(3,205줄) 역시 다중 책임을 한 파일에 보유하고 있습니다.
- **분리 및 통합 계획**:
  1. **1단계 (무동작 파일 분리)**:
     - `pkg/wire/server.go` -> `extended_query.go`, `value_codec.go`, `type_oid.go`
     - `pkg/wire/tds/server.go` -> `rpc_codec.go`, `rpc_handler.go`, `ssms_compat.go`, `type_infer.go`, `error_map.go`
     - `pkg/planner/planner.go` -> `ast_convert.go`, `join_cbo.go`, `window_parse.go`, 기존 `explain.go`로 통합 이동
     - `pkg/planner/validator.go` -> `ast_walk.go`, `table_scope.go`, `clause_validate.go`, `expr_type.go`
  2. **2단계 (타입 추론 SSOT 이관)**:
     - `planner`/`engine`이 `PreparedPlan`과 `QueryResult`에 정밀도·스케일·길이·Nullable을 포함한 `ColumnMeta`를 항상 채워 내려주도록 확장하고, `wire/type_oid.go` 및 `tds/type_infer.go`의 중복 AST 추론 폴백을 점진 제거.

### 대상 4. `pkg/proc/runtime/vm.go` (4,848줄) & `vm_dispatcher.go` (3,082줄) 분리
- **현황 및 문제**:
  - `vm.go` 하나에 `PlanCache` LRU 캐시, `Executor` 설정/콜백/훅, 아이덴티티 할당, VM 실행 코어가 모두 섞여 있습니다.
- **분리 계획 (`package runtime` 내부 무동작 분할)**:
  - `plan_cache.go`: `PlanCache` 및 캐시 무효화
  - `executor_config.go`: `Executor` 생성자, 옵션/콜백 setter, `AllocIdentity*`
  - `vm_exec.go` / `vm.go`: VM 실행 코어만 유지

### 대상 5. `pkg/execution/aggregate.go` (3,363줄) 분리
- **현황 및 문제**:
  - 단일 메서드 `Open(ctx)`가 927줄(`#L1409-L2335`), `parseFields()`가 474줄(`#L425-L898`), `accumulateTuple()`이 403줄(`#L2595-L2997`)에 달합니다.
  - Scan/Join-Aggregate Fusion, Hash/Slot 집계, `ROLLUP`/`CUBE`/`GROUPING SETS`가 한 파일과 `Open` 안에 혼재해 있습니다.
- **분리 계획 (`package execution` 내부 무동작 분할)**:
  - `aggregate_parse.go`: `parseFields` 및 집계 함수 정의 해석
  - `aggregate_fusion.go`: `tryScanAggregateFusion`, `tryJoinAggregateFusion`, `accumulateFused`
  - `aggregate_hash.go`: `computeTupleGroupHash`, `accumulateTupleSlotHash`, `accumulateTuple`
  - `aggregate.go`: `AggregateIterator` 본체 및 `Open` 내 `ROLLUP`/`CUBE` 경로 헬퍼 분리

---

## 3. 단계별 로드맵 및 검증 기준

| 단계 | 작업 | 검증 기준 |
|---|---|---|
| **Stage 1** | `sqlexec_select.go` 및 `wt_engine.go` 무동작 파일 분리 | 이동 전용 커밋, `go test -race ./pkg/engine/... ./pkg/storage/wiredtiger/...` 100% 통과 |
| **Stage 2** | `wire/server.go`, `tds/server.go`, `planner.go`, `validator.go`, `vm.go`, `aggregate.go` 무동작 파일 분리 | `go test -race ./...` 100% 통과 |
| **Stage 3** | 스칼라 평가기 수렴 (`engine`) + `ColumnMeta` 기반 타입 추론 SSOT 이관 (`planner` -> `wire`/`tds`) | 미커버 구간 단위 테스트 선행 추가 + PGWire/TDS Parity 및 전체 테스트 통과 |
