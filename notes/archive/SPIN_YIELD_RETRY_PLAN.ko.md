# LionSQL 락-프리 스핀/마이크로-일드 트랜잭션 재시도 아키텍처 계획서 (`SPIN_YIELD_RETRY_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **개정 일자**: 2026-12-01 (Rev 2.1: 구현 및 2-Tier 실측 검증 완료 — 레거시 `time.Sleep` 루프 2곳 제거, 단일 계층 `runtime.Gosched()` 재시도, 컴파일 타임 `RetrySafe` 가드, 메트릭 3종 반영)  
> **상태**: 구현 및 실측 검증 완료 (Completed & Verified)  
> **과제 식별 코드**: `TX-SPIN-YIELD-RETRY-1`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:LatencyBudget]`, `[RULE:RadicalKISS]`, `[RULE:PlatformPrimitives]`, `[RULE:CooperativeAbort]`, `[RULE:AtomicFlags]`, `[RULE:DeterministicTesting]`

---

## 1. 추진 배경 및 코드베이스 감사 결과

### 1.1 과거 실패 교훈 (`PERF-REGRESSION-RECOVERY-1`, 2026-11-02)
- 단일 행 재고 핫스팟 충돌을 완화하려 도입했던 `KeyLatchManager`(2,048-스트라이프 뮤텍스)와 `time.After` / `time.Sleep` 백오프 루프로 인해 다중 행 트랜잭션에서 AB-BA 데드락 및 OS 스케줄러 타이머 퀀텀(1~2ms) 기반 **Convoy Stall**이 발생하여 송금 처리량이 120k TPS에서 4.4k TPS로 96% 폭락.
- 당시 `KeyLatchManager`와 `Executor.RunContext`/`Coordinator.ExecuteSessionSQLContext`의 슬립 재시도를 제거하여 120k~180k TPS 베이스라인을 복원하고 `perf_regression_gate_test.go` 회귀 게이트를 구축 완료.

### 1.2 Rev 2.0 코드베이스 감사에서 발견된 숨은 결함 (필수 선행 정리 대상)
초안 리뷰 과정에서 실제 엔진 소스코드를 전수 감사한 결과, **과거에 제거되지 않고 잔존한 `time.Sleep` 재시도 루프 2곳**이 확인됨:
1. [`pkg/engine/sqlexec_select.go:1875-1885`](../../pkg/engine/sqlexec_select.go) (`execVBDEDML`):
   - `maxAttempts = 32` + `time.Sleep(time.Duration(attempt*500+storage.FastRandN(1500)) * time.Microsecond)`
   - 컨텍스트 취소(`ctx.Done()`) 검사조차 없이 최악의 경우 수백 ms 이상 블로킹.
2. [`pkg/engine/sqlexec_dml.go:1703-1713`](../../pkg/engine/sqlexec_dml.go) (`execUpdate`):
   - `maxAttempts = 5` + `time.Sleep(time.Duration(attempt*5) * time.Millisecond)` (5ms ➔ 10ms ➔ 15ms ➔ 20ms 누적 슬립).

**핵심 결론**: 이 레거시 루프들을 그대로 둔 채 상위 계층(`sqlexec.go`, `vm.go`)에 재시도를 추가하면 `3 × 32 = 96회` 또는 `3 × 5 = 15회`의 **중첩 재시도 곱연산(Nested Retry Multiplication)**과 대규모 슬립 정체가 발생함. 따라서 **레거시 `time.Sleep` 루프 완전 제거 및 단일 계층(Single-Layer) 일원화**가 최우선 선행 과제임.

### 1.3 방향 A의 본질적 범위와 한계 명시 (`/tmp/retry.txt`)
- **방향 A (1.0 이전 단기 해법 — Zero-Sleep Spin/Micro-yield Retry)**:
  - 목적: 2~8 워커 수준의 순간적 우연 충돌(transient micro-contention)을 밀리초 수면 없이 수~수십 µs 내에 투명하게 흡수.
  - 한계: 30~100 워커가 단일 행 1개에 동시에 몰리는 극단적 핫스팟(Thundering Herd)에서 에러 0건을 보장하는 기술이 아님(그것은 1.0 이후 **방향 B: TxMgr 비관적 Row Lock Wait Queue + Deadlock Detector**의 영역). 방향 A는 극한 핫스팟에서 **CPU Livelock이나 수면 정체 없이 빠르게 Fail-Fast하고 ACID를 100% 보존**하는 것이 올바른 동작임.

---

## 2. 핵심 설계 원칙 및 6대 불변 제약

```
┌──────────────────────────────────────────────────────────────────────────────┐
│            방향 A (Rev 2.0): Single-Layer Zero-Sleep Spin/Yield 원칙          │
├──────────────────────────────────────────────────────────────────────────────┤
│ 1. [Zero-Sleep Invariant]     프로덕션 재시도 경로 내 time.Sleep/After 0건    │
│ 2. [Single-Layer Invariant]   중첩 재시도 금지 — 모든 경로 최대 1개 층만 실행  │
│ 3. [Bounded & Configurable]   기본 예산 max=3 (총 4회), Config/옵션 제어 가능 │
│ 4. [Purity & Side-Effect Guard] 명시적 TX, 내부 BEGIN/COMMIT, 비멱등 SP 제외  │
│ 5. [Cooperative Abort]        매 재시도 전 ctx.Err() 최우선 검사 후 즉각 탈출 │
│ 6. [Atomic Observability]     재시도/복구/소진 카운터 Prometheus 메트릭 노출  │
└──────────────────────────────────────────────────────────────────────────────┘
```

1. **[Zero-Sleep Invariant]**:
   - `pkg/engine/` 및 `pkg/proc/runtime/` 프로덕션 실행 경로에서 `time.Sleep`, `time.After`, `time.Tick`을 전면 제거하고, 오직 `runtime.Gosched()`만 허용.
2. **[Single-Layer Invariant] (중첩 곱연산 원천 차단)**:
   - 하위 실행기(`execVBDEDML`, `execUpdate`)는 **단일 시도(1 attempt)**만 수행하고 충돌 시 롤백 후 에러를 그대로 반환.
   - 재시도는 호출 진입점별로 **서로 겹치지 않는 정확히 1개 계층**에서만 수행:
     - **단일 Autocommit DML (`INSERT`/`UPDATE`/`DELETE`/`MERGE`)**: `Coordinator.ExecuteSessionSQLContext`에서 1회 관리 (`execSingleStatement` 직전).
     - **독립 앰비언트 저장 프로시저 (`EXEC`/`CALL` 및 직접 `Executor.Run*`)**: `Executor.RunContextWithOptions`에서 1회 관리 (`Coordinator`는 `EXEC`/`CALL`에 중복 재시도를 걸지 않음).
3. **[Bounded & Configurable Budget]**:
   - 멀티코어(Apple M1 8코어 등)에서 `runtime.Gosched()`가 수백 나노초 만에 재스케줄링되는 "Too-Fast Retry" 현상을 감안하여, 기본 예산을 `DefaultMaxConflictSpinRetries = 3` (초기 1회 + 재시도 3회 = 최대 4회)으로 설정하고 벤치마크에서 `2` vs `3` 실측 비교 후 확정.
   - `engine.Config.MaxConflictSpinRetries` (0=기본값 3, 음수=비활성화) 및 `Executor.SetMaxConflictSpinRetries(n int)` 제공으로 호출자/벤치마크 하네스가 중복 재시도를 끌 수 있도록 제어권 부여.
4. **[Purity & Side-Effect Safety Guard]**:
   - **SQL 문장 레벨 (`pkg/engine/sqlexec.go`)**:
     - 재시도 허용: `cs.Tx() == nil` (명시적 트랜잭션 외부) + 단일 Autocommit DML(`INSERT`, `UPDATE`, `DELETE`, `MERGE`)에 한정.
     - 재시도 금지: 명시적 트랜잭션 내부(`cs.Tx() != nil`), `EXEC`/`CALL` (VM 전담), DDL(`CREATE`/`ALTER`/`DROP`/`TRUNCATE`), 세션 제어(`SET`/`USE`/`BEGIN`/`COMMIT`/`ROLLBACK`), 세미콜론 다중문 배치 중간에 이미 선행 상태 변경이 발생한 경우.
   - **VDBE 바이트코드 레벨 (`pkg/proc/bytecode.go`, `pkg/proc/runtime/vm.go`)**:
     - `Program.CanAutoRetry() bool` 순수성 판별기 도입 (컴파일 시 1회 계산하여 `Program.RetrySafe bool` 캐싱 ➔ 런타임 비용 0ns).
     - 아래 Opcode 중 하나라도 포함되면 `RetrySafe = false`로 즉시 Fail-Fast:
       - `OpTxBegin`, `OpTxCommit`, `OpTxRollback`, `OpTxSavepoint`, `OpTxRollbackTo` (내부 중간 커밋 후 전체 재실행 시 이중 반영 위험)
       - `OpExecDynamic`, `OpCallProc` (`sp_send_dbmail`, `xp_cmdshell` 등 외부 비멱등 부수 효과 및 중첩 TX 위험)
       - `OpPrint` (재시도 시 클라이언트 메시지 중복 출력 방지)
     - 재시도 시 `frame.tx.Rollback()`으로 이전 트랜잭션을 즉시 반납하고, `e.releaseFrame(frame)` / `e.newFrame(prog, newTx)`로 로컬 변수·결과셋·로그·임시 상태를 100% 깨끗한 초기 상태로 복원.
5. **[Cooperative Abort (`[RULE:CooperativeAbort]`)]**:
   - 모든 재시도 진입 전 `if ctx.Err() != nil { return ..., ctx.Err() }` 체크를 수행하여 `statement_timeout`이나 클라이언트 취소를 즉각 존중.
6. **[Atomic Observability (`[RULE:AtomicFlags]`)]**:
   - `pkg/engine/metrics.go` (`MetricsCollector`)에 Lock-Free 원자적 카운터 3종 추가:
     - `conflictRetriesTotal` (`lionsql_conflict_retries_total`)
     - `conflictRetriesRecovered` (`lionsql_conflict_retries_recovered_total`)
     - `conflictRetriesExhausted` (`lionsql_conflict_retries_exhausted_total`)
   - Prometheus `/metrics` 엔드포인트 및 테스트 헬퍼 메서드로 노출하여 실제 충돌 복구율(`Recovered / (Recovered + Exhausted)`)을 정량 추적.

---

## 3. 세부 구현 설계

### 3.1 레거시 `time.Sleep` 루프 제거 (Deletion-First, `[RULE:RadicalKISS]`)
- [`pkg/engine/sqlexec_select.go`](../../pkg/engine/sqlexec_select.go) `execVBDEDML`:
  - `maxAttempts = 32` 및 `time.Sleep(...)` 반복문 완전 삭제 ➔ 단일 트랜잭션 생성/실행/커밋(실패 시 즉시 롤백 및 에러 반환) 구조로 단순화.
- [`pkg/engine/sqlexec_dml.go`](../../pkg/engine/sqlexec_dml.go) `execUpdate`:
  - `maxAttempts = 5` 및 `time.Sleep(attempt*5 ms)` 반복문 완전 삭제 ➔ 단일 실행 구조로 단순화.

### 3.2 `Program` 컴파일 타임 순수성 플래그 (`pkg/proc/bytecode.go`, `pkg/proc/compiler.go`)
```go
// Program struct 확장 (컴파일 완료 시 1회 계산, 런타임 오버헤드 0)
type Program struct {
    ...
    RetrySafe bool // true if bytecode has no internal tx control, dynamic SQL, proc calls, or PRINT
}

// ComputeRetrySafety evaluates whether an ambient execution of this program
// can be safely retried from scratch on a transient write conflict.
func (p *Program) ComputeRetrySafety() bool {
    if p == nil {
        return false
    }
    for i := range p.Instructions {
        switch p.Instructions[i].Op {
        case OpTxBegin, OpTxCommit, OpTxRollback, OpTxSavepoint, OpTxRollbackTo,
            OpExecDynamic, OpCallProc, OpPrint:
            return false
        }
    }
    return true
}
```

### 3.3 단일 계층 Autocommit DML 재시도 (`pkg/engine/sqlexec.go`)
```go
// isAutocommitRetryableDML: 명시적 트랜잭션 외부의 단일 DML 문장만 허용
// (EXEC/CALL은 VDBE Executor.RunContextWithOptions에 전담 위임하여 중첩 재시도 원천 차단)
func isAutocommitRetryableDML(stmt string) bool {
    return sqlutil.HasPrefixKeyword(stmt, "INSERT") ||
        sqlutil.HasPrefixKeyword(stmt, "UPDATE") ||
        sqlutil.HasPrefixKeyword(stmt, "DELETE") ||
        sqlutil.HasPrefixKeyword(stmt, "MERGE")
}

// ExecuteSessionSQLContext 내 실행부:
canRetry := (cs == nil || cs.Tx() == nil) &&
    len(stmts) == 1 &&
    s.maxConflictSpinRetries > 0 &&
    isAutocommitRetryableDML(stmt)

maxRetries := 0
if canRetry {
    maxRetries = s.maxConflictSpinRetries
}

var res *QueryResult
var err error
for attempt := 0; attempt <= maxRetries; attempt++ {
    if attempt > 0 {
        if queryCtx.Err() != nil {
            err = queryCtx.Err()
            break
        }
        if s.Metrics() != nil {
            s.Metrics().RecordConflictRetry()
        }
        runtime.Gosched()
    }
    res, err = s.execSingleStatement(cs, stmt)
    if err == nil {
        if attempt > 0 && s.Metrics() != nil {
            s.Metrics().RecordConflictRetryRecovered()
        }
        break
    }
    if !storage.IsWriteConflict(err) {
        break
    }
    if attempt == maxRetries && maxRetries > 0 && s.Metrics() != nil {
        s.Metrics().RecordConflictRetryExhausted()
    }
}
```

### 3.4 단일 계층 VDBE 앰비언트 SP 재시도 (`pkg/proc/runtime/vm.go`)
```go
// RunContextWithOptions: 외부 트랜잭션이 없는 순수 앰비언트 SP(prog.RetrySafe == true)에만 적용
func (e *Executor) RunContextWithOptions(ctx context.Context, prog *proc.Program, procName string, params map[string]any, session storage.Session, opts storage.TxOptions) (*ExecutionResult, error) {
    maxRetries := 0
    if prog != nil && prog.RetrySafe && e.maxConflictSpinRetries > 0 {
        maxRetries = e.maxConflictSpinRetries
    }

    for attempt := 0; attempt <= maxRetries; attempt++ {
        if attempt > 0 {
            if ctx.Err() != nil {
                return nil, ctx.Err()
            }
            if e.onRetryHook != nil {
                e.onRetryHook(RetryEventAttempt)
            }
            runtime.Gosched()
        }

        res, err := e.runAmbientOnce(ctx, prog, params, session, opts)
        if err == nil {
            if attempt > 0 && e.onRetryHook != nil {
                e.onRetryHook(RetryEventRecovered)
            }
            return res, nil
        }
        if !storage.IsWriteConflict(err) || attempt == maxRetries {
            if maxRetries > 0 && storage.IsWriteConflict(err) && e.onRetryHook != nil {
                e.onRetryHook(RetryEventExhausted)
            }
            return nil, err
        }
    }
    return nil, storage.ErrSerializationFailure
}
```
> **설계 포인트**: `runAmbientOnce`를 별도 헬퍼로 분리하여 매 시도마다 `defer e.releaseFrame(frame)`과 `tx.Rollback()`이 누수 없이 확정 실행되도록 보장 (`[RULE:HandleHygiene]`, `[RULE:ZeroOrphan]`).

---

## 4. 5단계 실행 로드맵

```
┌──────────────────────────────────────────────────────────────────────────────┐
│                  TX-SPIN-YIELD-RETRY-1 (Rev 2.0) 추진 로드맵                  │
├──────────────────────────────────────────────────────────────────────────────┤
│  Phase 1. [레거시 슬립 제거] sqlexec_select.go(32회) & sqlexec_dml.go(5회)   │
│           내 time.Sleep 재시도 루프 완전 삭제 (CLEAN-LEGACY-SLEEP-RETRY-1)   │
│                                    │                                         │
│  Phase 2. [안전 가드 & 메트릭] Program.RetrySafe 컴파일 플래그,               │
│           Engine Config 예산 설정, MetricsCollector 카운터 3종 추가          │
│                                    │                                         │
│  Phase 3. [단일 계층 코어 구현] sqlexec.go (단일 DML) & vm.go (순수 SP)      │
│           Zero-Sleep Gosched() 재시도 구현 (중첩 0 보장)                     │
│                                    │                                         │
│  Phase 4. [2-Tier 동시성 & 회귀 검증] 4~8워커 복구율 실측, 30워커 ACID/속도, │
│           안전 가드 단위 테스트, perf_regression_gate & TransferFunds 실측   │
│                                    │                                         │
│  Phase 5. [파이프라인 검증 & 반영] Build ➔ Test(-race) ➔ Commit & Push      │
└──────────────────────────────────────────────────────────────────────────────┘
```

---

## 5. 정량적 검증 기준 (Realistic 2-Tier Acceptance Criteria)

### Tier 1: 경합 완화 효과 실측 (4~8 워커, 소규모 핫스팟)
- 4~8 워커가 소규모 행(4~8개 계좌)에 동시 `UPDATE` 및 `EXEC sp_AddBalance` 수행 시:
  - 재시도 비활성화(`MaxConflictSpinRetries = -1`) 대비 활성화(`Default = 3`) 시 **최종 충돌 에러율이 유의미하게 감소**하고 `ConflictRetriesRecovered > 0`이 메트릭으로 증명되어야 함.
  - **ACID 총합 100% 일치** (초기 잔액 + 성공 건수 == 최종 잔액).

### Tier 2: 극한 핫스팟 안정성 검증 (30 워커, 단일 행 `id=1`)
- 30 워커 × 10회 = 300 ops 동시 단일 행 갱신 시, 억지 "에러 0건" 대신 방향 A의 핵심 불변식 3가지를 엄격 검증:
  1. **ACID 100% 보존**: `최종 balance == 성공한 UPDATE 건수` (Lost Update 0건, 이중 반영 0건).
  2. **Zero Convoy Stall**: 전체 300 ops 완주 시간이 수면 정체 없이 즉각 종료 (밀리초 슬립 없음).
  3. **명확한 Fail-Fast**: 예산 소진으로 실패한 요청은 예외 없이 `storage.IsWriteConflict(err) == true`를 반환하고 세션 트랜잭션 누수 0건.

### Tier 3: 안전 가드·중첩 방지·성능 무회귀 검증
1. **Zero-Sleep 정적 검증**: `pkg/engine/sqlexec*.go` 및 `pkg/proc/runtime/vm.go`에 `time.Sleep`/`time.After` 호출 **0건**.
2. **명시적 TX 보호 테스트**: `BEGIN TRAN` 내부 충돌 시 재시도 카운터 증가 **0회**.
3. **비순수 SP 보호 테스트**: `OpTxBegin`/`OpPrint`/`OpCallProc` 포함 SP 충돌 시 재시도 카운터 증가 **0회**.
4. **성능 회귀 게이트**:
   - `TestRegression_TransferFundsPerfGate` (`-race`): **>= 6,000 TPS 통과**.
   - `BenchmarkTransferFunds` (`-cpu=1`): **<= 20,000 ns/op** 유지 (직전 베이스라인 `14,137 ~ 18,819 ns/op` 대비 회귀 0%).
5. **3단계 파이프라인 (`[RULE:PipelineVerification]`)**:
   - `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -race ./pkg/storage/... ./pkg/proc/... ./pkg/engine/...` (100% PASS, 0 Data Race)

---

## 6. 구현 및 실측 검증 결과 (2026-12-01)

### 6.1 주요 구현 파일
- **Phase 1 (레거시 `time.Sleep` 루프 제거)**:
  - `pkg/engine/sqlexec_select.go`: `execVBDEDML` 내 32회 `time.Sleep` 재시도 루프 완전 삭제
  - `pkg/engine/sqlexec_dml.go`: `execUpdate` 내 5회 `time.Sleep` 재시도 루프 완전 삭제
  - 정적 감사 결과 `pkg/engine/sqlexec*.go` 및 `pkg/proc/runtime/vm.go` 내 `time.Sleep`/`time.After`/`time.Tick` 호출 **0건**
- **Phase 2 (안전 가드·설정·메트릭)**:
  - `pkg/proc/bytecode.go`, `pkg/proc/compiler.go`: `Program.RetrySafe` 및 `ComputeRetrySafety()` 추가
  - `pkg/engine/metrics.go`: `lionsql_conflict_retries_total`, `lionsql_conflict_retries_recovered_total`, `lionsql_conflict_retries_exhausted_total` 원자적 카운터 추가
  - `pkg/engine/coordinator_impl.go`: `Config.MaxConflictSpinRetries` (기본값 `3`, 음수 시 비활성화) 및 `SetMaxConflictSpinRetries` 추가
- **Phase 3 (단일 계층 Zero-Sleep `runtime.Gosched()` 코어)**:
  - `pkg/engine/sqlexec.go`: 단일 Autocommit DML 전용 재시도 (`EXEC`/`CALL`/DDL/명시적 TX 제외)
  - `pkg/proc/runtime/vm.go`: `RunContextWithOptions` + `runAmbientOnce` 순수 앰비언트 SP 전용 재시도 (`RetrySafe == true` 한정)
- **Phase 4 (검증 테스트)**:
  - `pkg/engine/write_conflict_retry_test.go`: `TestProgramRetrySafetyFlag`, `TestSpinYieldRetry_SafetyGuardsAndSingleLayerBudget`, `TestSpinYieldRetry_Tier1_ModerateContentionRecovery`, `TestSpinYieldRetry_Tier2_ExtremeHotspotACIDAndZeroStall`

### 6.2 실측 벤치마크 및 동시성 지표 (Apple M1)

| 검증 항목 | 설정 | 결과 | 비고 |
| :--- | :--- | :--- | :--- |
| **Tier 1: Autocommit DML** (8w × 50i, 4 rows) | Retries=OFF ➔ **Retries=3** | 실패 51건(12.8%) ➔ **0건(0.0%)**, 복구 42건, 소요 11.13ms ➔ **10.18ms** | 충돌 **100% 흡수**, 지연 오히려 단축 |
| **Tier 1: Pure Ambient SP** (8w × 50i, 4 rows) | Retries=OFF ➔ **Retries=3** | 실패 76건(19.0%) ➔ **20건(5.0%)**, 복구 72건, 소요 4.06ms ➔ **4.33ms** | 충돌 **73.7% 감소** (복구율 78.3%) |
| **Tier 2: 극한 단일 행 DML** (30w × 10i, 1 row) | Retries=3 | 성공 200 / 실패 100, 복구 94건, 소요 **11.97ms** | **ACID 100% 보존**, Convoy Stall 0 |
| **Tier 2: 극한 단일 행 SP** (30w × 10i, 1 row) | Retries=3 | 성공 143 / 실패 157, 복구 62건, 소요 **4.18ms** | **ACID 100% 보존**, Convoy Stall 0 |
| **단일 계층·가드 테스트** | Explicit TX / Impure SP / Pure DML & SP | Explicit TX 0회, Impure SP 0회, Pure DML/SP 각 **정확히 3회** | 중첩 곱연산 **0건** 검증 |
| **성능 회귀 게이트 (`-race`)** | `TestRegression_TransferFundsPerfGate` | **28,960 TPS** (1,000/1,000 성공, 34.5ms) | 하한(6,000 TPS) 대비 **4.8배** |
| **VDBE 송금 벤치마크 (`-cpu=1`)** | `BenchmarkTransferFunds` | **19,029 ns/op \| 18,531 B/op \| 81 allocs/op** | 추가 힙 할당 **0 allocs/op** |

