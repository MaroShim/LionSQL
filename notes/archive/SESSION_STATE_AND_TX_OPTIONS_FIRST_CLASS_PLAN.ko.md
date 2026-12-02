# 세션 내장 상태 및 트랜잭션 옵션 1급 시민 격상 종합 계획 (`SESSION_STATE_AND_TX_OPTIONS_FIRST_CLASS_PLAN.ko.md`)

- **작성일**: 2026-11-29
- **상태**: COMPLETED (v0.95.0)
- **태스크 ID**:
  - `REFAC-TX-XACT-ABORT-FIRST-CLASS-1` (Priority: P2, Status: DONE)
  - `REFAC-SESSION-SYSTEM-REGISTERS-AND-TX-OPTIONS-1` (Priority: P2, Status: DONE)
- **소속 도메인**: `Transaction` / `Engine`
- **관련 커밋**:
  - `d541652e`: `refactor(tx,engine): promote XACT_ABORT to first-class citizen in pkg/tx and client session`
  - `8c5d9216`: `refactor(engine,tx): promote system registers, transaction options and arithabort to first-class fields`

> **규칙 및 불변식 준수 (Rule Primacy)**:
> - `[RULE:PlanPersistence]`: 계획 수립 및 완료 즉시 `notes/*_PLAN.ko.md` 물리 파일로 영구 보존.
> - `[RULE:ContinuousBacklog]`: `.sprint.db` 및 `TASKS.md` 1:1 듀얼 동기화.
> - `[RULE:RadicalKISS]`: 복잡한 동적 맵 조회와 형변환을 배제하고, 강타입 구조체 및 불리언 필드로 승격하는 순수 리팩토링.
> - `[RULE:ZeroAllocation]`: 쿼리 실행, 에러 처리, 수식 평가 핫패스에서 문자열 해시맵 검색, 키 중복 할당, 인터페이스 타입 단언 오버헤드 100% 제거.
> - `[RULE:PipelineVerification]`: Build ➔ Test (-race 100% PASS) ➔ Commit (Zero Emoji) 엄수.

---

## 1. 개요 및 배경 (Background & Objectives)

LionSQL의 `ClientSession.Vars`는 원래 사용자 세션 변수(`SET @my_val = 10`) 및 세션 환경 설정(`search_path`, `timezone`)을 관리하기 위한 `map[string]any` 자료구조입니다.
그러나 엔진의 진화 과정에서 내부 트랜잭션 제어 상태와 T-SQL 시스템 레지스터들이 편의상 `cs.Vars` 문자열 맵에 혼재되면서 다음과 같은 구조적 결함과 성능 저하가 발생했습니다:

1. **`XACT_ABORT`의 매니저 통제 부재**:
   - `SET XACT_ABORT ON` 상태에서 에러 발생 시 트랜잭션을 Doomed 상태(`XACT_STATE() = -1`)로 전환해야 하지만, 트랜잭션 수명주기 총괄자인 `pkg/tx.Manager`가 세션의 `XACT_ABORT` 설정 여부를 인지하지 못하고 매 쿼리마다 `cs.Vars["xact_abort"].(bool)`로 동적 조회함.
2. **내장 시스템 레지스터의 매 쿼리 힙 할당**:
   - DML 및 쿼리 종료 시마다 `identity`, `@@identity`, `scope_identity`, `rowcount`, `@@rowcount`, `error`, `fetch_status` 등 5~7개의 문자열 키를 `cs.Vars` 맵에 반복 할당 및 기록.
   - `SELECT @@ROWCOUNT`, `SELECT @@IDENTITY` 조회 시 매번 뮤텍스를 잡고 문자열 해시 탐색 및 `any -> int64` 인터페이스 타입 단언 수행.
3. **트랜잭션 격리수준 및 읽기전용 옵션의 분산**:
   - `pkg/tx.Options`에 이미 `ReadOnly`와 `Isolation`이 정의되어 있음에도, `SET TRANSACTION ISOLATION LEVEL`과 `SET TRANSACTION READ ONLY`가 `cs.Vars["transaction_isolation"]` 등의 문자열로 세션 맵에 기록되어 `pkg/tx`가 단일 진실 공급원(SSOT) 역할을 수행하지 못함.
4. **산술 제어 플래그(`ARITHABORT`)의 핫패스 오버헤드**:
   - 나눗셈과 산술 연산 시 fail-fast 여부를 판단하기 위해 `cs.Vars["arithabort"]` 해시 맵을 락 걸고 조회.

본 통합 계획은 위 4개 핵심 영역을 모두 **강타입 1급 시민(First-Class Citizen)**으로 승격하여 모듈 경계를 명확히 하고, 핫패스에서의 힙 할당을 100% 제거(Zero-Allocation)하며, 기존 레거시 파라미터 맵과의 하위 호환성을 완벽히 보장하는 것을 목표로 합니다.

---

## 2. 세부 아키텍처 설계 (Architecture Specification)

```
+-----------------------------------------------------------------------------------+
|                                  ClientSession                                    |
|                                                                                   |
|  [1급 강타입 필드]                                                                 |
|   - sysRegs    SystemRegisters  --> @@ROWCOUNT, @@IDENTITY, @@ERROR, @@FETCH_STATUS |
|   - arithAbort bool             --> SET ARITHABORT (default: true)                |
|                                                                                   |
|  [트랜잭션 관리자 (SSOT)]                                                           |
|   - TxMgr      *tx.Manager                                                        |
|      +-- xactAbort bool         --> SET XACT_ABORT (default: false)               |
|      +-- readOnly  bool         --> SET TRANSACTION READ ONLY                     |
|      +-- isolation IsolationLevel-> SET TRANSACTION ISOLATION LEVEL               |
|                                                                                   |
|  [하위 호환 및 사용자 변수 전용]                                                   |
|   - Vars       map[string]any   --> @user_vars, search_path, timezone 등          |
+-----------------------------------------------------------------------------------+
```

---

### 2.1 [영역 1] `XACT_ABORT` 1급 시민화 (`REFAC-TX-XACT-ABORT-FIRST-CLASS-1`)

1. **`pkg/tx` 모듈 확장 (`pkg/tx/options.go`, `pkg/tx/manager.go`, `pkg/tx/context.go`)**:
   - `tx.Options`: `XactAbort bool` 필드 추가.
   - `tx.Manager`: `xactAbort bool` 필드 추가.
     - `IsXactAbort() bool`: 활성 트랜잭션이 존재하면 `current.IsXactAbort()` 반환, 유휴 상태면 세션 기본값 반환.
     - `SetXactAbort(enabled bool)`: 세션 기본값 및 현재 활성 트랜잭션 컨텍스트의 `Opts.XactAbort`를 원자적으로 동시 갱신.
   - `Begin()` / `BeginEphemeral()`: 트랜잭션 시작 시 `!opts.XactAbort && m.xactAbort`인 경우 상속 주입.
2. **`ClientSession` 및 `sqlexec.go` 연동**:
   - `cs.IsXactAbortOn() bool`: `cs.TxMgr.IsXactAbort()`를 $O(1)$로 직결 호출.
   - `cs.SetXactAbort(enabled bool)`: `cs.TxMgr.SetXactAbort(enabled)`를 호출하고, 레거시 호환성을 위해 `cs.Vars["xact_abort"] = enabled` 동시 갱신.
   - 쿼리 에러 핸들러(`sqlexec.go`): 에러 발생 시 `cs.IsXactAbortOn()`을 조회하여 Doomed 트랜잭션(`cs.MarkTxFailed()`) 즉시 판정.
   - 세션 리셋(`ResetSessionWithOptions`): 세션 풀 반환 시 `cs.TxMgr.SetXactAbort(false)`로 원자적 초기화.

---

### 2.2 [영역 2] 내장 시스템 레지스터 1급 구조체화 (`ClientSession.sysRegs`)

1. **`SystemRegisters` 구조체 정의 (`pkg/engine/session.go`)**:
   ```go
   type SystemRegisters struct {
       LastIdentity  int64 // @@IDENTITY
       ScopeIdentity int64 // SCOPE_IDENTITY()
       RowsAffected  int64 // @@ROWCOUNT
       LastError     int64 // @@ERROR, ERROR_NUMBER()
       FetchStatus   int64 // @@FETCH_STATUS (-1: 초기/끝, 0: 성공)
   }
   ```
2. **전용 스레드 안전 접근자 및 내부 락 헬퍼**:
   - `LastIdentity() int64`, `ScopeIdentity() int64`, `SetIdentity(last, scope int64)` / `setIdentityLocked`
   - `RowsAffected() int64`, `SetRowsAffected(n int64)` / `setRowsAffectedLocked`
   - `LastError() int64`, `SetLastError(errCode int64)` / `setLastErrorLocked`
   - `FetchStatus() int64`, `SetFetchStatus(status int64)` / `setFetchStatusLocked`
   - *재진입 데드락 방지*: 세션 뮤텍스(`cs.Mu`)를 이미 소유한 쿼리/커서 실행 컨텍스트에서는 `set*Locked` 헬퍼를 호출하여 데드락을 원천 차단.
3. **호출부 직결 및 해시 탐색 제거**:
   - `sqlexec_select.go`: `@@ROWCOUNT`, `@@FETCH_STATUS`, `@@ERROR`, `@@IDENTITY`, `SCOPE_IDENTITY()`, `@@NESTLEVEL` 조회 시 맵 락/해시 탐색/타입 단언을 전면 배제하고 전용 접근자에서 즉시 반환.
   - `sqlexec_dml.go`, `sqlexec_merge.go`, `sqlexec_prepare.go`, `sqlexec_procs.go`: DML 결과 및 프로시저 반환 시 `cs.SetIdentity`, `cs.SetRowsAffected`로 일원화 갱신.
4. **완벽한 하위 호환성 (Dual-Write)**:
   - `Set*` 계열 메서드 내부에서 `cs.sysRegs`를 갱신함과 동시에 `cs.Vars["identity"]`, `cs.Vars["rowcount"]` 등에도 함께 동기화하여 서브쿼리 바인딩 및 외부 리플렉션 100% 정상 작동 보장.

---

### 2.3 [영역 3] 트랜잭션 옵션의 `pkg/tx` SSOT 일원화

1. **`tx.Manager` 필드 및 접근자 확장 (`pkg/tx/manager.go`)**:
   - `readOnly bool`, `isolation IsolationLevel`
   - `IsReadOnly() bool`, `SetReadOnly(ro bool)`
   - `Isolation() IsolationLevel`, `SetIsolation(lvl IsolationLevel)`
   - `Begin()` / `BeginEphemeral()`: 세션에 설정된 `readOnly` 및 `isolation`을 활성 트랜잭션 컨텍스트에 자동 주입.
2. **세션 및 DML 연동**:
   - `ClientSession.IsReadOnly()`: `cs.TxMgr.IsReadOnly()`를 우선 참조하도록 일원화.
   - `SET TRANSACTION ISOLATION LEVEL`: 파싱된 격리 수준(`ReadCommitted`, `RepeatableRead`, `Serializable`, `Snapshot`)을 `cs.TxMgr.SetIsolation()`으로 즉시 전달.
   - `SET TRANSACTION READ ONLY / READ WRITE`: `cs.TxMgr.SetReadOnly()`로 즉시 전달.
   - COMMIT, ROLLBACK 및 세션 풀 반환 시 `cs.TxMgr.SetReadOnly(false)` 및 격리수준 `ReadCommitted`로 원자적 리셋.

---

### 2.4 [영역 4] `SET ARITHABORT` 강타입 불리언화

1. **`ClientSession` 필드 및 접근자 (`pkg/engine/session.go`)**:
   - `arithAbort bool`: 기본값 `true` (T-SQL 표준 0-Division 및 산술 오버플로 Fail-Fast).
   - `IsArithAbortOff() bool`: `!cs.arithAbort` 반환.
   - `IsArithAbort() bool`: `cs.arithAbort` 반환.
   - `SetArithAbort(enabled bool)` / `setArithAbortLocked`: 불리언 필드 및 `cs.Vars["arithabort"]` 동시 갱신.
2. **핫패스 성능 개선**:
   - 표현식 및 수식 평가 루프에서 비정형 맵 조회 없이 불리언 플래그로 즉시 Fail-Fast 여부 판정.

---

## 3. 검증 매트릭스 및 완료 이력 (Verification Matrix & History)

### 3.1 단위 테스트 스위트
1. **`pkg/tx/tx_test.go`**:
   - `TestTxManager_XactAbort_FirstClassPolicy`: 기본값(`false`), 동적 전환, `Begin` 상속, 커밋 후 세션 유지 검증.
   - `TestTxManager_ReadOnlyAndIsolation_FirstClassPolicy`: 기본값(`ReadCommitted`, `false`), `SetReadOnly`/`SetIsolation`, 트랜잭션 컨텍스트 상속, 동적 전환 검증.
2. **`pkg/engine/first_class_session_registers_test.go`**:
   - `TestFirstClassSessionRegisters_AndTxOptions`: 세션 초기화 기본값, SQL SELECT 조회, `SetIdentity`/`SetRowsAffected`/`SetFetchStatus`, `SET ARITHABORT`, `SET TRANSACTION`, `ResetSession` 완전 초기화 검증.
   - `TestFirstClassSessionRegisters_DMLAndErrorPropagation`: DML 실행 시 `@@IDENTITY`, `SCOPE_IDENTITY()`, `@@ROWCOUNT` 갱신 및 에러 발생 시 `@@ERROR` 전파와 성공 쿼리 시 자동 복구(0) 검증.
3. **`pkg/engine/identity_ddl_test.go`**:
   - `TestTSQLIdentitySeedAndIncrement`: 프로시저 실행 및 세션 재진입 락 정합성 검증 (0 Deadlocks).

### 3.2 3-Stage 파이프라인 검증
1. **Build**: `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql` (컴파일 100% 무결)
2. **Test**:
   - `go test -count=1 -race ./pkg/tx/...` (PASS, 0 Data Races)
   - `go test -race ./pkg/engine/...` (PASS, 0 Data Races)
3. **Commit**:
   - `d541652e`: `refactor(tx,engine): promote XACT_ABORT to first-class citizen in pkg/tx and client session`
   - `8c5d9216`: `refactor(engine,tx): promote system registers, transaction options and arithabort to first-class fields`
