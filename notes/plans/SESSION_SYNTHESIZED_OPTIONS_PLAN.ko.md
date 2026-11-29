# 세션 시스템 옵션 및 레지스터의 1급 필드 단일화 및 cs.Vars 합성 프로젝션 뷰 전환 계획 (`SESSION_SYNTHESIZED_OPTIONS_PLAN.ko.md`)

- **작성일**: 2026-11-29
- **상태**: PENDING (v0.96.0 최우선 과제)
- **태스크 ID**: `REFAC-SESSION-SYNTHESIZED-OPTIONS-1`
- **소속 도메인**: `Engine`
- **우선순위**: P1 (Top Priority)
- **목표 마일스톤**: `v0.96.0`

> **규칙 및 불변식 준수 (Rule Primacy)**:
> - `[RULE:PlanPersistence]`: 계획 수립 즉시 `notes/*_PLAN.ko.md` 물리 파일로 영구 보존.
> - `[RULE:ContinuousBacklog]`: `.sprint.db` 및 `TASKS.md` 1:1 듀얼 동기화.
> - `[RULE:RadicalKISS]`: 중복 상태(Dual-State)와 수동 동기화 경로를 완전 제거하고, 단일 진실 공급원(SSOT)에 기반한 온디맨드 프로젝션으로 단순화.
> - `[RULE:ZeroAllocation]`: 쿼리 실행/에러 전파/식 평가 핫패스에서 맵 할당 및 불필요한 동기화 오버헤드 100% 제거.
> - `[RULE:PipelineVerification]`: 3단계 검증 파이프라인(Build ➔ Test -race ➔ Commit) 엄수.

---

## 1. 개요 및 배경 (Background & Motivation)

v0.95.0에서 `ClientSession`의 핵심 트랜잭션 옵션(`XACT_ABORT`, `READ ONLY`, `ISOLATION`)과 산술 플래그(`ARITHABORT`), T-SQL 시스템 레지스터(`@@ROWCOUNT`, `@@IDENTITY`, `@@ERROR`, `@@FETCH_STATUS`)를 강타입 1급 필드(`First-Class Citizen`)로 승격하는 리팩토링(`d541652e`, `8c5d9216`)이 성공적으로 완료되었습니다.

그러나 레거시 코드 및 단위 테스트 하위 호환성을 위해 1급 필드의 값을 내부 맵(`cs.Vars`)에 이중으로 기록(Dual-Write)하는 과도기적 미러 구조를 유지했습니다. 이로 인해 다음과 같은 구조적 결함이 드러났습니다:

1. **상태 중복(Duplicate State)에 따른 동기화 누락 위험 (실제 발생 결함)**:
   - v0.95.0 릴리스 드라이런(Gate 3 SQLLogicTest)에서 `Coordinator.SetSessionVar()`가 `cs.Vars["arithabort"]`만 갱신하고 1급 필드인 `cs.arithAbort`를 동기화하지 않아 0으로 나누기 쿼리들이 실패하는 버그가 발생했습니다.
   - 새 세션 옵션 추가 또는 수정 시, 모든 쓰기 경로(SQL 파서, `Coordinator` API, 세션 풀 리셋, 내부 서브쿼리 등)마다 양방향 동기화 코드를 매번 수동으로 누락 없이 작성해야 하는 치명적인 유지보수 취약점이 존재합니다.
2. **`cs.Vars` 맵의 책임 혼선 (SRP 위반)**:
   - 본래 사용자가 선언한 동적 세션 변수(`DECLARE @my_var INT`)를 담아야 하는 `cs.Vars` 맵에 고정 시스템 레지스터와 엔진 내부 설정이 함께 뒤섞여 직렬화, 세션 복제, 덤프 시 불필요한 메모리 및 복잡도를 유발합니다.

본 과제는 시스템 옵션과 레지스터를 `cs.Vars` 맵에서 **완전히 제거(Purge)**하고, 외부 조회 시에만 1급 필드를 읽어 동적으로 가상 합성해 주는 **합성 프로젝션 뷰(Synthesized Projection View)**로 전환하여 SSOT를 100% 확립하는 것을 목표로 합니다.

---

## 2. To-Be 아키텍처 사양 (Target Architecture Specification)

```
[클라이언트 / 툴 / 쿼리 요청]
         │
         ├───► 쓰기 경로 (Unified Setter):
         │       ├─ 시스템 옵션 (SET ARITHABORT OFF / SetSessionVar("arithabort", ...))
         │       │     └──► cs.SetArithAbort(false) (오직 1급 필드만 갱신, 맵 쓰기 제거)
         │       │
         │       ├─ 트랜잭션 옵션 (SET TRANSACTION ...)
         │       │     └──► cs.TxMgr.SetOptions(...) (1급 매니저만 갱신)
         │       │
         │       └─ 사용자 동적 변수 (@user_id = 10 / search_path 등)
         │             └──► cs.Vars["@user_id"] = 10 (순수 사용자 변수 전용)
         │
         └───► 읽기 경로 (Synthesized Projection):
                 ├─ 엔진 핫 패스 (플래너 / VDBE / 수식 평가)
                 │     └──► cs.IsArithAbortOff() / cs.RowCount() (0ns 즉시 읽기)
                 │
                 ├─ 변수 단건 조회 (cs.GetVar(name) / @@var)
                 │     ├── [시스템 옵션/레지스터] ──► 1급 필드 값 동적 반환
                 │     └── [사용자 변수]          ──► cs.Vars[name] 반환
                 │
                 └─ 전체 옵션 덤프 (DBCC USEROPTIONS / sys.dm_exec_sessions / SHOW ALL)
                       └──► cs.SystemOptions() (1급 필드들을 읽어 맵으로 실시간 합성)
```

---

## 3. 핵심 변경 상세 (Implementation Details)

### 3.1. `cs.Vars`에서 시스템 키 완전 제거
- `cs.setArithAbortLocked()`, `cs.SetRowCount()`, `cs.SetLastIdentity()`, `cs.SetFetchStatus()` 등 내부 세터에서 `cs.Vars[...] = ...` 이중 쓰기 구문을 전면 삭제합니다.
- `cs.Vars`에는 오직 `@`로 시작하는 사용자 변수 및 `search_path`, `timezone`, `work_mem` 등 비-1급 일반 환경설정만 남깁니다.

### 3.2. 단건 조회 합성 인터페이스: `cs.GetVar(name string) (any, bool)`
```go
// GetVar retrieves a session variable or system option by name,
// synthesizing first-class registers dynamically without duplicate map storage.
func (cs *ClientSession) GetVar(name string) (any, bool) {
    if cs == nil {
        return nil, false
    }
    cs.Mu.Lock()
    defer cs.Mu.Unlock()

    norm := strings.ToLower(strings.TrimSpace(name))
    clean := strings.TrimPrefix(norm, "@")

    switch clean {
    case "arithabort":
        return cs.arithAbort, true
    case "xact_abort":
        if cs.TxMgr != nil {
            return cs.TxMgr.IsXactAbort(), true
        }
        return false, true
    case "identity":
        return cs.sysRegs.Identity, true
    case "scope_identity":
        return cs.sysRegs.ScopeIdentity, true
    case "rowcount":
        return cs.sysRegs.RowCount, true
    case "fetch_status":
        return cs.sysRegs.FetchStatus, true
    case "error":
        return cs.sysRegs.Error, true
    case "transaction_isolation":
        if cs.TxMgr != nil {
            return cs.TxMgr.Isolation().String(), true
        }
        return "read committed", true
    case "transaction_read_only":
        if cs.TxMgr != nil {
            return cs.TxMgr.IsReadOnly(), true
        }
        return false, true
    }

    if cs.Vars == nil {
        return nil, false
    }
    v, ok := cs.Vars[norm]
    if !ok && clean != norm {
        v, ok = cs.Vars[clean]
    }
    return v, ok
}
```

### 3.3. 다건 조회 합성 인터페이스: `cs.SystemOptions() map[string]any`
`DBCC USEROPTIONS`나 `SHOW ALL` 등 전체 설정 목록이 필요한 경우에만 1급 필드들을 수집하여 `map[string]any`를 인스턴스화합니다:
```go
// SystemOptions returns an on-demand synthesized map of active session system options.
func (cs *ClientSession) SystemOptions() map[string]any {
    cs.Mu.Lock()
    defer cs.Mu.Unlock()

    opts := make(map[string]any, 16)
    opts["arithabort"] = cs.arithAbort
    if cs.TxMgr != nil {
        opts["xact_abort"] = cs.TxMgr.IsXactAbort()
        opts["transaction_isolation"] = cs.TxMgr.Isolation().String()
        opts["transaction_read_only"] = cs.TxMgr.IsReadOnly()
    }
    opts["identity"] = cs.sysRegs.Identity
    opts["rowcount"] = cs.sysRegs.RowCount
    opts["fetch_status"] = cs.sysRegs.FetchStatus
    // 필요한 일반 사용자 설정 병합
    for k, v := range cs.Vars {
        opts[k] = v
    }
    return opts
}
```

### 3.4. 단일 진입점 세터: `Coordinator.SetSessionVar()`
`Coordinator.SetSessionVar(id, name, val)`는 대상 이름이 1급 시스템 옵션인 경우 전용 세터 메서드를 호출하고, 그 외의 경우에만 `cs.Vars`에 저장하도록 명확히 분기합니다.

---

## 4. 검증 계획 (Verification & Golden Gates)

1. **단위 테스트 정합성**:
   - `pkg/engine/first_class_session_registers_test.go` 확장: `cs.Vars`에 시스템 키가 물리적으로 존재하지 않음을 단언(`assert cs.Vars["arithabort"] == nil`).
   - `cs.GetVar("arithabort")` 및 `cs.SystemOptions()`를 통한 정상 조회 단언.
2. **기능 및 프로토콜 호환성**:
   - `DBCC USEROPTIONS` 및 `@@OPTIONS` 쿼리 결과 일치 확인.
   - `sys.dm_exec_sessions` 등 가상 카탈로그 뷰 조회 정합성 검증.
3. **6대 골든 릴리스 게이트 전수 통과**:
   - SQLLogicTest 380k 쿼리 100% PASS (무결점 확인)
   - 1,289개 T-SQL 절차적 오라클 스위트 100% PASS
   - 13대 도메인 스모크 및 카오스 크래시 복구 100% PASS
