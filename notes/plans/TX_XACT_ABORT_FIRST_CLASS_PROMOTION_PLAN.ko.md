# 세션 내장 시스템 상태 및 트랜잭션 옵션 1급 시민 격상 계획 (`TX_XACT_ABORT_FIRST_CLASS_PROMOTION_PLAN.ko.md`)

- **작성일**: 2026-11-29
- **상태**: APPROVED & IN-PROGRESS (v0.95.0)
- **태스크 ID**: `REFAC-SESSION-SYSTEM-REGISTERS-AND-TX-OPTIONS-1` (Priority: P2)
- **소속 도메인**: `Transaction` / `Engine`

> **규칙 및 불변식 준수 (Rule Primacy)**:
> - `[RULE:PlanPersistence]`: 계획 수립 즉시 `notes/*_PLAN.ko.md` 물리 파일로 영구 보존.
> - `[RULE:ContinuousBacklog]`: `.sprint.db` 및 `TASKS.md` 1:1 듀얼 동기화.
> - `[RULE:RadicalKISS]`: 복잡한 런타임 맵 조회를 배제하고, 강타입 구조체 및 불리언 필드로 승격하는 순수 리팩토링.
> - `[RULE:ZeroAllocation]`: 쿼리 실행 및 종료 핫패스에서 문자열 해시맵 검색, 키 중복 할당, 인터페이스 타입 단언 오버헤드 100% 제거.
> - `[RULE:PipelineVerification]`: Build ➔ Test (-race 100% PASS) ➔ Commit (Zero Emoji) 엄수.

---

## 1. 개요 및 배경 (Background & Objectives)

현재 LionSQL의 `ClientSession.Vars`는 원래 사용자 세션 변수(`SET @my_val = 10`) 및 환경 설정(`search_path`)을 담기 위한 `map[string]any`입니다.
그러나 현재 엔진 내부에서는 다음과 같은 핵심 상태들이 비정형 문자열 맵에 혼재되어 있어 모듈 경계를 흐리고 매 쿼리마다 불필요한 힙 할당을 유발하고 있습니다:

1. **내장 시스템 레지스터 중복 할당**: 매 쿼리 종료 시마다 `identity`, `@@identity`, `scope_identity`, `rowcount`, `@@rowcount`, `error`, `fetch_status` 등 5~7개의 문자열 키를 맵에 반복 할당 및 조회.
2. **트랜잭션 핵심 제어 옵션 분산**: `transaction_read_only`와 `transaction_isolation`이 `pkg/tx`에 이미 구조체가 정의되어 있음에도 세션 맵에 문자열로 남아 동적 조회됨.
3. **산술 에러 제어 플래그(`ARITHABORT`)**: 수식 평가 루프에서 `cs.Vars["arithabort"]` 맵을 락 걸고 조회하는 오버헤드.

본 계획은 앞서 완료된 `XACT_ABORT` 1급 시민화에 이어, 위 3가지 핵심 영역을 모두 **강타입 1급 시민(First-Class Citizen)**으로 승격하여 모듈 경계를 완벽히 정리하고 Zero-Allocation을 달성하는 것을 목표로 합니다.

---

## 2. 세부 설계 (Architecture Specification)

### 2.1 [과제 1] `ClientSession.sysRegs` 시스템 레지스터 1급 구조체화
- **정의 (`pkg/engine/session.go`)**:
  ```go
  type SystemRegisters struct {
      LastIdentity  int64 // @@IDENTITY
      ScopeIdentity int64 // SCOPE_IDENTITY()
      RowsAffected  int64 // @@ROWCOUNT
      LastError     int64 // @@ERROR
      FetchStatus   int64 // @@FETCH_STATUS
  }
  ```
- **동작**:
  - `ClientSession` 구조체에 `sysRegs SystemRegisters` 필드 추가.
  - 전용 게터/세터 메서드 제공:
    - `LastIdentity() / ScopeIdentity() / SetIdentity(last, scope int64)`
    - `RowsAffected() / SetRowsAffected(n int64)`
    - `LastError() / SetLastError(errCode int64)`
    - `FetchStatus() / SetFetchStatus(status int64)`
  - 매 쿼리 종료 시 맵에 5번 쓰는 대신 단 1회의 구조체 필드 갱신으로 교체 (동시에 기존 `@identity` 등 하위 호환성은 세터 내부에서 일원화 처리).
  - `sqlexec_select.go`의 `@@ROWCOUNT`, `@@IDENTITY`, `SCOPE_IDENTITY()`, `@@ERROR`, `@@FETCH_STATUS`, `@@NESTLEVEL` 평가 시 맵 검색을 배제하고 $O(1)$ 즉시 반환.

### 2.2 [과제 2] `transaction_read_only` 및 `transaction_isolation`의 `pkg/tx` 일원화
- **정의 (`pkg/tx/manager.go`)**:
  - `Manager`에 `readOnly bool` 및 `isolation IsolationLevel` 필드 추가.
  - `IsReadOnly() bool`, `SetReadOnly(ro bool)`, `Isolation() IsolationLevel`, `SetIsolation(lvl IsolationLevel)` 메서드 신설.
  - `Begin()` / `BeginEphemeral()` 시 세션 레벨의 `readOnly`와 `isolation` 설정을 활성 트랜잭션 `Context.Opts`에 자동 주입.
- **동작 (`pkg/engine/session.go`)**:
  - `cs.isReadOnlyLocked()`가 `cs.Vars` 맵을 보지 않고 `cs.TxMgr.IsReadOnly()`를 $O(1)$로 직결 조회.
  - `SET TRANSACTION ISOLATION LEVEL` 및 `SET TRANSACTION READ ONLY` 파싱 시 `cs.TxMgr`의 강타입 메서드로 즉시 갱신.

### 2.3 [과제 3] `SET ARITHABORT` 플래그의 강타입 불리언화
- **정의 (`pkg/engine/session.go`)**:
  - `ClientSession`에 `arithAbort bool` (기본값 `true`) 필드 추가.
  - `cs.IsArithAbortOff()`는 맵 조회 없이 `!cs.arithAbort`를 $O(1)$ 즉시 반환.
  - `SET ARITHABORT ON/OFF` 시 `cs.SetArithAbort(bool)` 호출로 불리언 필드 갱신.

---

## 3. 검증 계획 (Verification Matrix)

1. **`pkg/tx` 단위 테스트**:
   - `TestTxManager_ReadOnlyAndIsolation_FirstClassPolicy` 신설 (플래그 상속, 전이 검증).
2. **`pkg/engine` 시스템 레지스터 테스트**:
   - `SELECT @@ROWCOUNT, @@IDENTITY, @@ERROR, @@FETCH_STATUS, SCOPE_IDENTITY()` 쿼리 검증.
3. **트랜잭션 6단계 회귀 검증**:
   - `TestTxRigor_P1` ~ `TestTxRigor_P6` 전수 통과 확인 (0 Data Races).
