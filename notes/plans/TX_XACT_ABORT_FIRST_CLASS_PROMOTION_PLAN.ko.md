# XACT_ABORT 세션 맵 참조 제거 및 pkg/tx 1급 시민 격상 계획 (`TX_XACT_ABORT_FIRST_CLASS_PROMOTION_PLAN.ko.md`)

- **작성일**: 2026-11-29
- **상태**: APPROVED & IN-PROGRESS (v0.95.0)
- **태스크 ID**: `REFAC-TX-XACT-ABORT-FIRST-CLASS-1` (Priority: P2)
- **소속 도메인**: `Transaction` / `Engine`

> **규칙 및 불변식 준수 (Rule Primacy)**:
> - `[RULE:PlanPersistence]`: 계획 수립 즉시 `notes/*_PLAN.ko.md` 물리 파일로 영구 보존.
> - `[RULE:ContinuousBacklog]`: `.sprint.db` 및 `TASKS.md` 1:1 듀얼 동기화.
> - `[RULE:RadicalKISS]`: 복잡한 T-SQL `TRY...CATCH` 재작성을 배제하고, 동적 맵 검색을 강타입 불리언 필드로 승격하는 순수 리팩토링.
> - `[RULE:ZeroAllocation]`: 쿼리 에러 처리 핫패스에서 문자열 해시맵 검색 및 인터페이스 타입 단언 오버헤드 100% 제거.
> - `[RULE:PipelineVerification]`: Build ➔ Test (-race 100% PASS) ➔ Commit (Zero Emoji) 엄수.

---

## 1. 개요 및 배경 (Background & Objectives)

현재 LionSQL은 `SET XACT_ABORT ON` 모드 시 트랜잭션 에러 발생 시 트랜잭션을 실패 상태로 전환(`cs.MarkTxFailed()`)하고 `XACT_STATE() = -1` (Doomed Tx)을 반환하는 기능을 제공하고 있습니다.

그러나 현재 구현은 다음과 같은 아키텍처적 결함을 지니고 있습니다:
1. **임의 세션 맵 의존**: `cs.Vars["xact_abort"]`라는 비정형 `map[string]any` 해시맵에 불리언 값을 저장하고, 매 쿼리 에러 발생 시마다 `cs.Vars["xact_abort"].(bool)`로 동적 맵 조회와 타입 단언을 수행합니다.
2. **트랜잭션 매니저 SSOT 결여**: 트랜잭션의 생사(Doomed Tx 여부)를 통제하는 총괄 지휘관인 `pkg/tx.Manager`가 정작 세션의 `XACT_ABORT` 설정 상태를 스스로 인지하지 못하고 있습니다.

본 계획은 Post-1.0의 거대 과제(`TX-XACT-ABORT-STRICT-1`) 중 **가장 무위험하고 즉각적인 품질 이득을 제공하는 (1)번 항목(1급 시민 격상)**을 분리하여 `v0.95.0`에 즉시 반영하는 것을 목표로 합니다.

---

## 2. 변경 대상 및 세부 설계 (Architecture Specification)

### 2.1 `pkg/tx` 모듈 확장 (`pkg/tx/manager.go`, `pkg/tx/context.go`)
1. **`tx.Options` 구조체 확장**:
   - `XactAbort bool` 필드 추가.
2. **`tx.Manager` 구조체 확장**:
   - `xactAbort bool` 필드 추가 (세션 기본 정책 보존).
   - `IsXactAbort() bool`: 활성 트랜잭션이 있으면 트랜잭션 옵션 반환, 없으면 세션 기본값 반환.
   - `SetXactAbort(enabled bool)`: 세션 기본값 및 현재 활성 트랜잭션의 `Opts.XactAbort`를 동시 갱신.
3. **`tx.Context` 불변성 동기화**:
   - `Begin()` / `BeginEphemeral()` 시 `m.xactAbort`를 `m.current.Opts.XactAbort`에 자동 주입.

### 2.2 `pkg/engine` 세션 연동 (`pkg/engine/session.go`, `pkg/engine/sqlexec.go`)
1. **`ClientSession` 강타입 메서드 신설**:
   - `cs.IsXactAbortOn() bool`: `cs.TxMgr.IsXactAbort()`를 호출하여 $O(1)$로 즉시 조회.
   - `cs.SetXactAbort(enabled bool)`: `cs.TxMgr.SetXactAbort()`를 호출함과 동시에, 하위 호환성을 위해 `cs.Vars["xact_abort"] = enabled`도 함께 동기화.
2. **`sqlexec.go` 맵 룩업 제거**:
   - `SET <option> ON/OFF` 파서에서 `optName == "xact_abort"` 시 `cs.SetXactAbort(bool)` 호출.
   - 쿼리 에러 핸들러(`sqlexec.go:641`)에서 `cs.Vars["xact_abort"].(bool)` 맵 조회를 `cs.IsXactAbortOn()` 호출로 대체.
3. **연결 리셋 연동 (`ResetSessionWithOptions`)**:
   - 세션 풀 반환 시 `sp_reset_connection` 등에서 `cs.SetXactAbort(false)`를 호출하여 SQL Server 기본값(`OFF`)으로 원자적 초기화.

---

## 3. 검증 계획 (Verification Matrix)

1. **단위 테스트**:
   - `pkg/tx/tx_test.go`: `TestTxManager_XactAbort_FirstClassPolicy` 신설 (플래그 갱신, Context 상속, Reset 검증).
2. **엔진 회귀 테스트**:
   - `pkg/engine/tx_stage4_error_isolation_reset_test.go`: `TestTxRigor_P4_2_ErrorIsolationAndXactAbortDoomedState` 실행.
3. **데이터 레이스 검증**:
   - `go test -v -race ./pkg/tx/... ./pkg/engine/...` 전수 통과 확인 (0 Data Races).
