# Prepared Statement AST/플랜 재사용 및 schemaEpoch 무효화 가드 아키텍처 계획서 (`PREPARED_STATEMENT_AST_PLAN_REUSE_PLAN.ko.md`)

> - **Status**: DONE (Archived)
> **작성 일자**: 2026-12-02  
> **상태**: 설계 확정 (`1.0-GA`)  
> **과제 식별 코드**: `PERF-PGWIRE-PREPARED-PLAN-REUSE-1`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:ConcurrencySafety]`, `[RULE:ZeroAllocation]`, `[RULE:ExplicitError]`, `[RULE:PipelineVerification]`  
> **연계 기록**: `notes/PGBENCH_PERFORMANCE_ACCELERATION_PLAN.ko.md`, `notes/AGG_JOIN_55K_70K_PLAN.ko.md`

---

## 1. 배경 및 병목 진단

실무 드라이버(`pgx`, `psycopg`, JDBC, ORM) 및 `pgbench -M prepared`는 **Extended Query Protocol(`Parse 'P'` ➔ `Bind 'B'` ➔ `Execute 'E'`)** 로 동작합니다.

현재 [pkg/wire/server.go](file:///Users/maro/Projects/SQLion/pkg/wire/server.go)의 구현 현황은 다음과 같습니다.
- `handleParse`: `PointLookupPlan`(단일 테이블 PK 단건 조회)과 `Program`(VDBE 컴파일 가능 단순 쿼리)만 사전 바인딩/컴파일합니다.
- `handleExecute`: `PointLookupPlan`과 `Program`이 모두 없는 모든 쿼리(`JOIN`, `GROUP BY` 집계, `ORDER BY`, `LIMIT`, 복합 `WHERE` 등)는 매 `Execute('E')`마다 `substituteParams(...)`로 **완성된 SQL 문자열을 다시 조립**한 뒤 `s.coordinator.ExecuteSessionSQL(sessID, substitutedSQL)`을 호출합니다.
- 결과적으로 `pgbench -M prepared` 환경에서도 조인·집계·범위 쿼리는 매 실행마다 **문자열 치환 ➔ Lexer/Parser 재파싱 ➔ `QueryInfo` 분석 ➔ `ValidateSelectScope` ➔ CBO `PlanNode` 생성** 전체 파이프라인을 반복 수행하고 있습니다.

---

## 2. 핵심 설계 및 불변식

### 2.1. Parse(`'P'`) 1회 분석, Execute(`'E'`) 파라미터 슬롯 바인딩
1. **`$1, $2` 정규화 및 1회 AST/플랜 생성**:
   - `Parse('P')` 시점에 `sqlutil.TranslatePgParamsToAtParams`로 `$1, $2, ...`를 `@p1, @p2, ...`로 1회 치환한 뒤 `ParseSelect` ➔ `DecorrelateSubqueries` ➔ `ValidateSelectScope` ➔ `BuildPlanWithStats` / `BuildMultiJoinPlanWithStats`를 1회만 수행합니다.
2. **`PreparedSelectPlan` 보관**:
   - `PreparedStatement`에 `SelectPlan *engine.PreparedSelectPlan` 필드를 추가해 `QueryInfo *planner.QueryInfo`, `Plan *planner.PlanNode`, `LeftSchema *storage.TableSchema`, `SchemaVersion uint64`, 파라미터 슬롯 메타데이터를 보관합니다.
3. **Zero-Re-Parse & Thread-Safe 실행 (`[RULE:ConcurrencySafety]`)**:
   - 캐시된 `QueryInfo` 및 `PlanNode` 트리는 **불변(immutable)** 으로 유지합니다.
   - `Execute('E')` 시점에는 바인딩된 파라미터 값(`portal.ParamValues` / `portal.Params`)을:
     - `ExecutorOptions.SessionVars` (`@p1`, `@p2`, ...)에 바인딩하여 `FilterIterator`, `ProjectionIterator`, `SeqScanIterator`, `IndexScanIterator`가 기존 `EvalTupleExprWithContext` 경로로 추가 파싱 없이 즉시 평가하도록 합니다.
     - `IndexSeek` / `IndexRange`의 경계값(`StartVal`, `EndVal`)이 파라미터(`@pN`)인 경우 `PlanNode` 경량 복사본(또는 실행 컨텍스트 바인딩 슬롯)에만 바인딩 값을 주입해 동시 실행 시 데이터 레이스(`-race`)를 원천 차단합니다.

### 2.2. `schemaEpoch` / `SchemaVersion` O(1) 무효화 가드
- `Coordinator.SchemaVersion()` (`c.schemaVersion.Load()`, `atomic.Uint64`)은 `CREATE/ALTER/DROP/TRUNCATE/RENAME/CREATE INDEX/DROP INDEX` 등 DDL 수행 시 단조 증가하며, WiredTiger 엔진의 `schemaEpoch`와 논리적으로 1:1 대응합니다.
- `PreparedStatement` 생성 시점의 `SchemaVersion`을 기록하고, `handleExecute` 진입 시 `portal.Statement.SchemaVersion != s.SchemaVersion()`인 경우에만:
  1. `ValidatePreparedStatementSchema`로 현재 카탈로그 정합성 검증
  2. `PointLookupPlan`, `Program`, `SelectPlan`을 무효화하고 현재 스키마 기준으로 재컴파일/재플래닝
  3. `portal.Statement.SchemaVersion` 갱신
- 스키마 변경이 없는 정상 구간에서는 단일 `atomic.Uint64.Load()` 비교만으로 O(1) 통과합니다.

### 2.3. 안전 폴백 경계 (Fail-Safe Fallback)
- 다음 유형의 쿼리는 `PrepareSelectPlan`에서 `(nil, nil)`을 반환해 기존 `substituteParams` + `ExecuteSessionSQL` 폴백 경로를 유지합니다:
  - Derived Table (`FROM (SELECT ...)`)
  - Table-Valued Function (`generate_series`, `STRING_SPLIT`, `OPENJSON`, `jsonb_array_elements` 등)
  - `WHERE` 절 내 상관/비상관 서브쿼리 재작성 대상
  - 가상 시스템 카탈로그 뷰(`sys.*`, `information_schema.*`)
  - 세션 임시 테이블(`#temp`) 참조 쿼리

---

## 3. 단계별 구현 계획

### Phase 1: `pkg/planner` & `pkg/execution` 파라미터 슬롯 바인딩 지원
1. **인덱스 스캔 경계 파라미터 바인딩**:
   - `planner.PlanNode`의 `IndexSeek` / `IndexRange` 노드에서 상수 대신 `@pN` 변수명이 들어온 경우 `StartParamName` / `EndParamName`을 기록하고, 실행 트리 빌드 시(`BuildVolcanoTree` 또는 바인딩 헬퍼) `SessionVars`에서 `storage.Value`로 O(1) 해석해 `StartVal` / `EndVal`에 주입합니다.
2. **표현식·필터 파라미터 평가 검증**:
   - `ProjectionIterator`, `FilterIterator`, `SeqScanIterator`, `IndexScanIterator`가 `SessionVars` 내 `@pN` (`storage.Value` / `int64` / `string` 등)을 타입 손실 없이 평가하는지 점검합니다.
   - `LIMIT $1` / `OFFSET $2` 등 정수 리터럴 외 파라미터 바인딩이 필요한 경우 `LimitCountParam` / `OffsetCountParam` 슬롯을 지원합니다.

### Phase 2: `Coordinator.PrepareSelectPlan` & `ExecutePreparedSelectPlan` 구현 (`pkg/engine`)
1. `pkg/engine/prepared_select.go` (또는 `sqlexec_select.go`)에 `PreparedSelectPlan` 구조체 및 메서드 추가:
   - `PrepareSelectPlan(rawQuery string) (*PreparedSelectPlan, error)`:
     - `sqlutil.TranslatePgParamsToAtParams` 정규화 ➔ `p.ParseSelect` ➔ `DecorrelateSubqueries` ➔ `ValidateSelectScope` ➔ `BuildPlanWithStats` / `BuildMultiJoinPlanWithStats` 1회 실행 후 `SchemaVersion` 스냅샷 저장.
   - `ExecutePreparedSelectPlan(sessID string, prep *PreparedSelectPlan, paramVals []storage.Value, paramStrs []string) (*QueryResult, error)`:
     - `cs.Tx() == nil && !cs.IsTxFailed() && !hasQT && !hasST && cs.activeQueries == 0 && len(cs.TempTableMap) == 0` 조건에서는 `AcquireWorker` / `TxMgr.Lock()`을 우회하는 Fast-Path로 실행하고, 명시적 트랜잭션(`cs.Tx() != nil`)에서는 세션 트랜잭션을 공유 실행합니다.
     - `opts.SessionVars`에 `@p1..@pN` 바인딩 후 `ExecuteVolcano` (또는 `execIndexSelect`) 직접 호출.

### Phase 3: `PGWire` & `TDS` 양쪽 동시 연동 (`pkg/wire/server.go`, `pkg/wire/tds/server.go`)
> **프로토콜 패리티 불변식 (`WIRE-PROTOCOL-PARITY-1`)**: 모든 Prepared Statement 캐싱·사전 바인딩·Fast-Path 최적화는 PGWire(`'P'`/`'B'`/`'E'`)와 TDS(`sp_prepare`/`sp_prepexec`/`sp_execute`) 양쪽에 반드시 대칭적으로 적용한다.

1. **`PGWire` (`pkg/wire/server.go`)**:
   - `PreparedStatement`에 `SelectPlan *engine.PreparedSelectPlan` 필드 추가.
   - `handleParse`: `PointLookupPlan == nil && Program == nil`이고 읽기 `SELECT`인 경우 `s.coordinator.PrepareSelectPlan(queryStr)`를 호출해 `prep.SelectPlan` 저장.
   - `handleExecute`: `SchemaVersion` 불일치 시 `portal.Statement.SelectPlan = nil`로 무효화 후 재준비; `portal.Statement.SelectPlan != nil`이면 `substituteParams` 및 `ExecuteSessionSQL`을 건너뛰고 `s.coordinator.ExecutePreparedSelectPlan(...)` 직접 호출.
2. **`TDS` (`pkg/wire/tds/server.go`)**:
   - `TdsPreparedStatement`에 `PointLookupPlan *engine.PointLookupPlan` 및 `SelectPlan *engine.PreparedSelectPlan` 필드 추가.
   - `handleRPCPrepare` / `handleRPCPrepExec`: PGWire와 동일하게 `@p1, @p2` / `?` 파라미터를 `engine.ParsePointLookupCandidate`로 사전 바인딩(`PointLookupPlan`)하고, VDBE `Program` 미대상 `SELECT`에 대해 `s.coordinator.PrepareSelectPlan`으로 `SelectPlan`을 생성·보관.
   - `handleRPCExecute` / `handleRPCPrepExec`: `SchemaVersion` 무효화 가드 통과 후 `PointLookupPlan` ➔ `Program` ➔ `SelectPlan` 순으로 Fast-Path 실행하고, 미해당 시에만 `buildBoundSQL` + `executeRPCAndRespond` 폴백.

### Phase 4: 검증 및 벤치마크
1. **단위·통합·동시성 테스트**:
   - `TestPGWire_PreparedSelectPlan_JoinAndAgg`: `pgx`/PGWire Extended Query로 파라미터화된 `JOIN` + `GROUP BY` 쿼리 반복 실행 시 결과 정확성 및 `SelectPlan` 재사용 검증.
   - `TestPGWire_PreparedSelectPlan_SchemaEpochInvalidation`: `Prepare` 후 `ALTER TABLE ADD COLUMN` / `CREATE INDEX` / `DROP INDEX` 실행 시 `SchemaVersion` 변화 감지 및 재플래닝 검증.
   - `TestPGWire_PreparedSelectPlan_ConcurrentRace`: 동일 `PreparedStatement`를 다수 고루틴에서 서로 다른 파라미터로 동시 실행(`-race`)하여 데이터 레이스 0건 확인.
2. **파이프라인 회귀 검증**:
   - `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -tags wiredtiger -race ./pkg/planner/... ./pkg/execution/... ./pkg/engine/... ./pkg/wire/...`
   - `go test -tags wiredtiger ./test/slt -run "TestSQLLogicTest_Duality_DualPath_PGWire|TestSQLLogicTest_Duality_DualWire/core"`
3. **`pgbench -M prepared` 비교 검증**:
   - PostgreSQL 16(`-M prepared`) 대비 LionSQL(`-M prepared`) 단건 조회·조인·집계 TPS 측정 및 비교.
