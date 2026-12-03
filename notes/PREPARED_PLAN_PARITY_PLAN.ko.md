# PGWire/TDS PreparedPlan 단일화 및 프로토콜 패리티 재발 방지 계획

> 작성일: 2026-12-03
> 관련 규칙: `[RULE:ModularAbstraction]`, `[RULE:RadicalKISS]`, `[RULE:PipelineVerification]`, `[RULE:PlanPersistence]`

## 1. 배경 및 문제 정의
- 커밋 `61a27a97` (`perf(engine,wire): add PreparedDMLPlan fast-path and coalesce PGWire DataRow flushes`)에서 `PreparedDMLPlan` 패스트패스가 `pkg/engine/prepared_dml.go`와 `pkg/wire/server.go`(PGWire)에만 연결되고 `pkg/wire/tds/server.go`(TDS)의 `populateTdsPreparedPlans`에는 누락되었다.
- 실측(50 동시 워커, 100개 키 `bench_item_000 ~ bench_item_099`, 2초, 공유 `Coordinator`) 결과:
  - PGWire (`UPDATE ... RETURNING`): `avg_latency=1.002 ms` (`ok=92,882`)
  - TDS (`UPDATE ... OUTPUT`): `avg_latency=2.691 ms` (`ok=37,017`) — 약 2.68배 지연
- 근본 원인: `CanCompileToVDBE`는 `pkg/engine/wire_routing.go`로 단일화되어 있었으나, 그 다음 단계인 **Prepared Fast-Path 판별 및 실행**(`PointLookupPlan` → `VDBE Program` → `SelectPlan` → `DMLPlan`)이 PGWire와 TDS에 각각 중복 구현되어 있었기 때문이다.

---

## 2. 재발 방지책 3가지 및 구현 설계

### 2.1 구조적 차단: `pkg/engine` 단일 `PreparedPlan` 통합 (`[RULE:ModularAbstraction]`)
- `pkg/engine/prepared_plan.go` 신설:
  - `PreparedPlanTier` 열거형: `PlanTierFallback`, `PlanTierPointLookup`, `PlanTierVDBE`, `PlanTierSelect`, `PlanTierDML`
  - `PreparedPlan` 구조체: `Query`, `SchemaVersion`, `Tier`, `PointLookup`, `Program`, `ProcParamNames`, `SelectPlan`, `DMLPlan` 보유
  - `Coordinator.PrepareQueryPlan(rawQuery string) *PreparedPlan`:
    1. `PointLookupCandidate` 판별 (단일 PK `WHERE pk = <param>`)
    2. `CanCompileToVDBEQuery` 또는 저장 프로시저(`ResolvePreparedProcedure`) 판별
    3. `PrepareSelectPlan` 판별
    4. `PrepareDMLPlan` 판별 (`UPDATE ... RETURNING / OUTPUT`, `DELETE ... RETURNING / OUTPUT` 포함)
  - `Coordinator.ExecutePreparedPlan(ctx context.Context, sessID string, plan *PreparedPlan, paramVals []storage.Value, paramStrs []string, paramMap map[string]any) (*QueryResult, bool, error)`:
    - PointLookup / SelectPlan / DMLPlan을 단일 경로로 실행하고, VDBE(`Program`) 실행은 `ClientSession.ExecuteProgram` 또는 프로토콜 어댑터와 일관되게 연동한다.
- PGWire(`pkg/wire/server.go`)와 TDS(`pkg/wire/tds/server.go`)는 각각 보유하던 중복 `PointLookupPlan`/`SelectPlan`/`DMLPlan` 조립 코드를 제거하고 `Coordinator.PrepareQueryPlan` + `ExecutePreparedPlan`을 호출하는 얇은 어댑터로 축소한다.

### 2.2 자동 검증 차단: 프로토콜 패리티 테스트 (`TestWire_PreparedPlanParity`)
- `test/e2e/prepared_plan_parity_test.go` (또는 `pkg/engine`/`test/e2e` 패키지) 추가:
  - PointLookup (`SELECT ... WHERE id = $1/@p1`)
  - VDBE DML (`UPDATE t SET ... WHERE id = $1/@p1`)
  - `SELECT` (`SELECT ... ORDER BY ...`)
  - Conditional `UPDATE` with `RETURNING` vs `OUTPUT`
  - 위 4가지 대표 쿼리에 대해 PGWire와 TDS가 **동일한 `PreparedPlanTier`**를 선택하고, 실제 양쪽 프로토콜 실행 결과도 일치함을 Gate 1(`go test`)에서 검증한다.

### 2.3 규칙/프로세스 차단: `GEMINI.md` 아키텍처 불변식 등록
- `GEMINI.md`에 **Invariant: Protocol Thinness & Prepared Plan Parity**를 추가하여:
  - 프로토콜 계층(`pkg/wire`, `pkg/wire/tds`)에 개별 실행 패스트패스 배선 금지 (`pkg/engine.PreparedPlan` 단일 사용 의무)
  - `perf(...)` 변경 시 PGWire/TDS 양 프로토콜 동시 비교 원칙 명문화

### 2.4 후속 고경합 실행 경로 보강: Writable CTE 간극 해소 (3단계)
단문 DML(`PreparedPlan`) 패리티 확보에 이어, 고경합 Writable CTE(`WITH ... UPDATE ...`)에서도 PGWire/TDS 간 격차 및 직렬화 실패를 해소한다:
1. **T-SQL `OUTPUT ... FROM <cte>` 절 파싱 보완**: `UPDATE tbl SET ... OUTPUT inserted.* FROM cte WHERE ...` 형태가 CTE 로워링(`cte_lowering.go`) 및 Volcano CTE 경로(`execCTE`)에서 `column "... FROM #__cte_..." does not exist` 오류 없이 정상 파싱·실행되도록 수정한다.
2. **Volcano `execCTE` 고경합 `RowLockQueue` 및 충돌 재시도 일관성 확보**: `tryExecuteLoweredLinearWritableCTE`가 Volcano `execCTE`로 폴백될 때도 단문 DML과 동일하게 `RowLockQueue` 직렬화 및 `ErrWriteConflict` 재시도 경로를 타도록 맞춰 고경합 시 `serialization failure` 다발(`11.065 ms`, `err=8895`)을 방지한다.

---

## 3. 실행 및 검증 단계
1. 대기 중인 Gate 3 수정분(5개 파일) 커밋
2. `pkg/engine/prepared_plan.go` 구현 및 단위 테스트
3. `pkg/wire/server.go` 및 `pkg/wire/tds/server.go`를 `engine.PreparedPlan`으로 통합 (TDS `PreparedDMLPlan` 자동 활성화)
4. `TestWire_PreparedPlanParity` 작성 및 `GEMINI.md` 불변식 추가
5. `go build -tags wiredtiger`, `go test -tags wiredtiger -race -count=1 ./pkg/engine ./pkg/wire/... ./test/e2e/...` 검증, 커밋 및 푸시
