# 표현식 평가 경로 단일화 계획 (`notes/EXPR_EVAL_CONSOLIDATION_PLAN.ko.md`)

> - **작성일**: 2026-12-15
> - **대상 범위**: `pkg/proc`, `pkg/proc/runtime`
> - **목표**: 표현식 평가 경로 3원화(`evaluator.go` / `eval.go` / `vm_dispatcher.go`)를 2개의 실행 엔진 + 단일 의미론(SSOT) 구조로 단순화하고, Row-Eval ↔ VDBE 패리티 회귀 테스트로 향후 누락을 원천 차단

---

## 1. 현황 및 문제점

1. **구형 AST 인터프리터 잔존 (`pkg/proc/evaluator.go`, 570줄)**:
   - `proc.Run()` / `NewExecutionContext()`는 프로덕션 코드 호출부가 0건이며 `pkg/proc/proc_test.go`의 3개 테스트에서만 사용 중입니다.
2. **행 평가기(`pkg/proc/eval.go`) ↔ VDBE VM(`pkg/proc/runtime/vm_dispatcher.go`) 간 의미론 분기 중복**:
   - `CastExpr` / `OpCast`에서 `IsRegNamespace`, `IsRegType`, `EvalCast` 분기를 각자 유지하고 있어 한쪽만 수정 시 동작 불일치 위험이 존재합니다.

---

## 2. 실행 단계

### 0단계: 사전 회귀 테스트 및 패리티 안전망 구축
- `pkg/proc/runtime/eval_vdbe_parity_test.go` 신규 작성:
  - **Row-Eval (`proc.EvalRowExpr`) ↔ VDBE (`runtime.Executor`) 패리티 테스트**:
    - `CAST`, `TRY_CAST`, `::` 타입 캐스팅(기본 타입, 실패 에러 vs `TRY_CAST` NULL, `NULL` 보존, `::regnamespace` 양방향, `::regtype` 주요 OID 및 미등록 OID)
    - 사칙연산(`+`, `-`, `*`, `/`, `%`), `NULL` 전파, `CASE WHEN`, `COALESCE`, `NULLIF`
    - 주요 스칼라 내장 함수(`UPPER`, `LOWER`, `SUBSTRING`, `ABS`, `PG_GET_EXPR`, `PG_DATABASE_SIZE`)
  - **`proc_test.go` 3개 시나리오의 VDBE 이관 검증**:
    - `TransferFunds` 성공(`PRINT` + 잔액 반영), `TransferFunds` 잔액 부족 롤백(`RAISERROR`), `ComputeFactorial`(`WHILE` 루프 + `PlanCache` + `RETURN 120`)

### 1단계: 3원화 -> 2원화 (Deletion-First, `[RULE:RadicalKISS]`)
- `pkg/proc/proc_test.go`에서 구형 `Run(...)` 의존 테스트 3건 및 `setupBank` 제거 (`TestRegression_AUDIT_093_017_CompilerFreesTempRegisters`는 유지).
- 프로덕션 미사용 파일 `pkg/proc/evaluator.go` 삭제.

### 2단계: 캐스팅 의미론 단일화 (SSOT, `[RULE:ModularAbstraction]`)
- `pkg/proc/eval.go`에 공용 단일 진입점 `EvalCastData(v storage.Value, d *CastData) (storage.Value, error)` 추가.
- `pkg/proc/eval.go`(`case *CastExpr:`)와 `pkg/proc/runtime/vm_dispatcher.go`(`case proc.OpCast:`) 모두 `EvalCastData`를 호출하도록 통합.

---

## 3. 검증 기준 (`[RULE:PipelineVerification]`)
1. `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. `go test -race ./pkg/proc/... ./pkg/catalog/virtual/...`
3. `go test -tags wiredtiger -race -run "TestORMMatrix|TestCoordinator_SSMS" ./pkg/engine`
