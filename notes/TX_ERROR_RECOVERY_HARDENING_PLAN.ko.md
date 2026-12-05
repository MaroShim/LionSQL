# 트랜잭션 종료 및 다중 실행 경로 오류 복구 강화 계획 (`TX_ERROR_RECOVERY_HARDENING_PLAN`)

- **작성일**: 2026-12-05
- **대상 범위**: `pkg/tx/`, `pkg/engine/`, `pkg/proc/runtime/`, `pkg/wire/`
- **관련 원칙**: `[RULE:ExplicitError]`, `[RULE:AtomicSaves]`, `[RULE:BoundedBuffers]`, `[RULE:ZeroOrphan]`, `[RULE:PipelineVerification]`
- **현재 구현 상태**:
  - **Phase 1**: 구현 및 단위/`-race` 검증 완료 (`Manager.Rollback()` 취소/nil 컨텍스트 독립 정리)
  - **Phase 2 (경량안 채택·구현 완료)**: 재시도 큐 없이 물리 커밋 성공 시 즉시 `StateCommitted` + `nil` 반환 확정, `ExecuteDeferredActions()` 전체 순회 및 실패 시 `[TX-POST-COMMIT-WARN]` 경고 로그 출력, `sqlexec_ddl.go` `DropTable` `ErrTableNotFound` 멱등 처리 (재시도 큐/Drain API는 복잡도 대비 실익이 낮아 보류)
  - **Phase 3 (회귀 테스트 매트릭스 추가 완료)**: [`pkg/engine/tx_error_recovery_parity_test.go`](file:///Users/maro/Projects/SQLion/pkg/engine/tx_error_recovery_parity_test.go)에 6대 실행 경로(일반 SQL, VDBE, SP, 동적 SQL, 중첩 `TRY...CATCH`, Savepoint) × (`PG 25P02`, `T-SQL XACT_ABORT OFF/ON`) 매트릭스를 추가해 검증 완료. (관찰 결과: VDBE `handleCatch`는 기존 `xact_state_test.go` 계약대로 트랜잭션 내부 `CATCH` 진입 시 `XACT_STATE() = -1`로 전환하므로, 커널 동작 변경 없이 현행 계약을 회귀 테스트로 고정함.)

---

## 1. 배경 및 현황 점검

코드 리뷰에서 지적된 3가지 항목을 실제 구현과 대조한 결과는 다음과 같다.

| 우선순위 | 항목 | 현재 코드 위치 및 상태 | 핵심 리스크 |
| :--- | :--- | :--- | :--- |
| **P1** | `Manager.Rollback()` 취소 컨텍스트 처리 | [`pkg/tx/manager.go#L330-L361`](file:///Users/maro/Projects/SQLion/pkg/tx/manager.go#L330-L361): 초반 `if ctx != nil && ctx.Err() != nil { return ctx.Err() }`로 즉시 반환. 350행에서도 `ctx.Err() == nil`일 때만 `ExecuteRollbackActions()` 실행. | 요청 취소/타임아웃 상태에서 `Rollback()`(또는 `Commit()` 내 `StateInError` 폴백 `_ = m.Rollback(ctx)`) 호출 시 물리 TX 롤백, `RollbackActions` 실행, `m.current = nil` 정리가 전부 생략되어 활성 TX 및 DDL 리소스 고아화 발생. |
| **P1** | `Manager.Commit()` 이후 Deferred Actions 실패 | [`pkg/tx/manager.go#L316-L326`](file:///Users/maro/Projects/SQLion/pkg/tx/manager.go#L316-L326), [`pkg/tx/context.go#L201-L213`](file:///Users/maro/Projects/SQLion/pkg/tx/context.go#L201-L213), [`pkg/engine/sqlexec_ddl.go#L56-L77`](file:///Users/maro/Projects/SQLion/pkg/engine/sqlexec_ddl.go#L56-L77): 물리 커밋과 `ClearRollbackActions()` 이후 `ExecuteDeferredActions()`가 실패하면 `Commit()`이 에러를 반환함. | 이미 WAL/WiredTiger에 영속 커밋된 트랜잭션에 대해 호출자가 `COMMIT` 실패로 오인하고 재시도할 위험 존재. 또한 `ExecuteDeferredActions()`가 첫 실패 시 나머지 action을 중단함. |
| **P2** | T-SQL / PostgreSQL 오류 복구 실행 경로 일치 | [`pkg/engine/sqlexec.go#L922-L928`](file:///Users/maro/Projects/SQLion/pkg/engine/sqlexec.go#L922-L928), `pkg/proc/runtime/vm_dispatcher.go`: 일반 SQL, VDBE, SP, 동적 SQL, 중첩 `TRY/CATCH`, Savepoint 경로가 분산되어 있음. | 일부 실행 경로에서 PG `25P02` 상태 전이 누락 또는 T-SQL `XACT_ABORT OFF` 문장 단위 롤백과 배치/SP 오류 격리 불일치 가능성. |

---

## 2. 상세 설계 및 수정 계획

### Phase 1 (P1): `Manager.Rollback()` 독립 정리 컨텍스트 보장

1. **조기 반환 제거 (`pkg/tx/manager.go`)**
   - `Manager.Rollback(ctx context.Context)` 초반의 `if ctx != nil && ctx.Err() != nil { return ctx.Err() }` 분기를 제거한다.
   - 물리 스토리지 롤백(`StorageTx.Rollback()`), `ClearDeferredActions()`, `ExecuteRollbackActions()`, `txCtx.SetState(StateAborted)`, `m.current = nil`은 호출자 `ctx`의 취소/만료 여부와 무관하게 **항상 끝까지 동기 실행**한다.
2. **`nil` 컨텍스트 방어 및 고아 고루틴 금지**
   - Go 표준 `context.WithoutCancel(ctx)`는 `ctx == nil`일 때 패닉이 발생하므로, 컨텍스트 정규화 시 반드시 `if ctx == nil { ctx = context.Background() }` 가드를 선행한다.
   - `StorageTx.Rollback()`과 `ExecuteRollbackActions()`는 현재 `context.Context`를 인자로 받지 않으므로, 타임아웃을 강제하기 위해 백그라운드 고루틴으로 탈출하는 방식(`ZeroOrphan` 위반 및 레이스 유발)은 금지하고 동기 정리 완료를 보장한다.
   - `ExecuteRollbackActions()`가 `ctx.Err()` 조건으로 건너뛰어지지 않도록 `L350` 가드를 제거한다.
3. **진단 및 테스트 검증**
   - 이미 취소된 `ctx` 및 `nil` `ctx`로 `Rollback(ctx)` 및 `Commit(ctx)`(under `StateInError`) 호출 시 물리 롤백 + `RollbackActions` 실행 + `m.current == nil` + `StateAborted` 전이가 100% 완료됨을 `pkg/tx/tx_test.go`에 단위 테스트로 추가한다.

---

### Phase 2 (P1): `Commit` 성공과 Post-Commit Deferred Action 분리

1. **물리 커밋과 후처리의 계약 분리 (`pkg/tx/manager.go`, `pkg/tx/context.go`)**
   - `StorageTx.Commit()`이 성공하고 `ClearRollbackActions()`가 완료된 시점에서 트랜잭션의 ACID 커밋은 확정된 것이므로 `txCtx.SetState(StateCommitted)`와 `m.current = nil`을 즉시 확정한다.
   - `ExecuteDeferredActions()`는 첫 실패에서 즉시 루프를 탈출하지 않고 등록된 모든 deferred action을 끝까지 실행하며, 실패한 action들과 에러를 수집한다(`errors.Join`).
   - 후처리 실패 시 `Commit()` 자체는 **트랜잭션 커밋 성공(`nil`)**을 반환하여 클라이언트의 중복 커밋 재시도를 방지한다.
2. **유한 동기 재시도 큐 및 엔진 종료 안전성 (`pkg/tx/manager.go`)**
   - 실패한 deferred action은 유한 용량(`[RULE:BoundedBuffers]`, 예: 최대 256건)의 재시도 큐에 적재하되, 별도 상주 백그라운드 고루틴을 두지 않고 다음 트랜잭션 커밋 후처리 또는 명시적 `DrainDeferredRetries()` 시 동기적으로 재시도한다(엔진 `Close()` 이후 use-after-close 방지).
   - 실패 발생 시 `[RULE:ExplicitError]`에 따라 명시적 진단 로그/카운터를 기록하고 관측 API(예: `Manager.PostCommitErrors()`)로 노출한다.
3. **`sqlexec_ddl.go` 멱등성(Idempotency) 보장**
   - [`pkg/engine/sqlexec_ddl.go#L56-L77`](file:///Users/maro/Projects/SQLion/pkg/engine/sqlexec_ddl.go#L56-L77) 및 `L513-L517`의 `_ = s.engine.DropTable(...)`가 에러를 무시하지 않고 반환하도록 정리하되, `storage.ErrTableNotFound` 계열은 이미 삭제 완료된 상태로 간주해 `nil`을 반환하는 **멱등 처리**를 적용한다. 이를 통해 재시도 큐 무한 적재 및 거짓 경고를 방지한다.

---

### Phase 3 (P2): T-SQL / PostgreSQL 오류 복구 6대 실행 경로 일치 및 회귀 매트릭스

1. **선(先) 매트릭스 검증 후(後) 최소 보정 원칙**
   - `EXEC` / 중첩 `TRY...CATCH` 내부 오류는 VM `handleCatch`가 우선 포착해야 하므로, 바깥 `sqlexec.go`의 `MarkTxFailed()` 로직을 성급히 변경하지 않고 **6대 실행 경로 회귀 테스트 매트릭스를 먼저 작성·실행**해 실제 불일치가 확인된 경로만 핀포인트로 보정한다.
2. **검증 대상 6개 실행 경로**
   1. **일반 SQL 실행**: `Coordinator.ExecuteSessionSQL` (DML/DDL/DQL)
   2. **VDBE 실행**: 단일/배치 VDBE 바이트코드 실행 (`execVDBE`)
   3. **Stored Procedure 내부 오류**: `EXEC` / `CALL` 내부 제약조건·0나누기·런타임 오류
   4. **동적 SQL 오류**: `EXEC(@sql)` / `sp_executesql` / `EXECUTE` 오류 전파
   5. **중첩 `TRY...CATCH`**: 외부 `TRY...CATCH` + 내부 `TRY...CATCH`에서 `THROW`/`RAISERROR` 및 `XACT_STATE()`(`1` vs `-1`) 전이
   6. **Savepoint Rollback**: `SAVEPOINT sp1` 이후 오류 발생 시 `ROLLBACK TO sp1`로 `25P02` 해제(PG) 및 문장 단위 롤백(T-SQL `XACT_ABORT OFF`)
3. **핵심 불변식 및 테스트 자동화**
   - **PostgreSQL 모드**: `BEGIN` 블록 내 6개 경로 어디서든 오류가 발생하면 트랜잭션은 즉시 `StateInError`(`25P02`)로 전이되며, `ROLLBACK` 또는 `ROLLBACK TO SAVEPOINT` 외의 모든 후속 쿼리는 `25P02`로 거부된다.
   - **T-SQL `XACT_ABORT OFF` 모드**: 비치명적 문장 오류(예: PK 중복, CHECK 위반)는 해당 문장만 Savepoint로 원자적 롤백하고 트랜잭션을 `StateActive`로 유지한다. `TRY...CATCH` 내부에서는 `XACT_STATE() = 1`로 복구 가능해야 하며, 중첩 `CATCH`에서도 상태가 오염되지 않는다.
   - **T-SQL `XACT_ABORT ON` 모드**: 문장 오류 발생 시 `XACT_STATE() = -1` / 배치 중단 및 전체 롤백 동작이 SP·동적 SQL·중첩 `TRY/CATCH` 전반에서 일관되어야 한다.
   - `pkg/engine/tx_error_recovery_parity_test.go`를 신설하여 6개 실행 경로 × (`PG 25P02`, `T-SQL XACT_ABORT OFF`, `T-SQL XACT_ABORT ON`) 매트릭스를 자동화한다.

---

## 3. 검증 계획 (`[RULE:PipelineVerification]`)

1. **빌드**: `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. **단위 및 레이스 테스트**:
   - `go test -tags wiredtiger -race -count=1 ./pkg/tx/... ./pkg/proc/... ./pkg/engine/... ./pkg/wire/...`
   - 신규 `TestTx_*` (취소 컨텍스트 롤백, Post-Commit Deferred 재시도) 및 `TestTxErrorRecoveryParity_*` (6대 경로 매트릭스) 100% PASS
3. **커밋 및 문서 동기화**:
   - 단계별 검증 통과 후 Conventional Commits로 커밋하고 `CHANGELOG.md` 갱신.
