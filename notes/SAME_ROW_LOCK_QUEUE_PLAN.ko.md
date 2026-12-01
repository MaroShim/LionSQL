# 동일 행 수정 전용 Striped FIFO Lock Queue 아키텍처 명세 및 계획서 (`SAME_ROW_LOCK_QUEUE_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **상태**: 1.0 스펙 확정 및 계획 등록 (`1.0-GA`)  
> **과제 식별 코드**: `ARCH-SAME-ROW-LOCK-QUEUE-1`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:BoundedBuffers]`, `[RULE:CooperativeAbort]`, `[RULE:LockHierarchy]`, `[RULE:ZeroAllocation]`, `[Invariant 3: Non-Blocking Read Committed & Snapshot Isolation]`  
> **연계 기록**: `notes/ENGINEERING_CONTEXT.ko.md` (섹션 ⑱ Key-Striped Latch), `notes/release_notes/RELEASE_NOTES_v0.95.0.ko.md` (행 락 대기 한계)

---

## 1. 목적 및 아키텍처 경계

LionSQL의 비차단 Snapshot Isolation(WiredTiger MVCC / In-Memory OCC) 환경에서:
- **읽기(`SELECT`, `ExecutePointLookup`)는 100% Lock-Free**를 유지하고,
- **서로 다른 행의 쓰기는 100% 병렬**로 실행하면서,
- **오직 동일 테이블·동일 Primary Key(`(tableName, canonicalPK)`)를 동시에 수정하는 핫스팟 쓰기만** 명확히 FIFO Lock Queue로 직렬화하여 불필요한 충돌 롤백 폭풍(`WT_ROLLBACK` / `ErrWriteConflict`)을 제거합니다.

*(기존의 무거운 전역 2PL 테이블 락이나 행별 동적 힙 맵 할당 방식은 `[RULE:BoundedBuffers]` 및 `[Invariant 3]`에 따라 영구 배제합니다.)*

---

## 2. 핵심 설계 (3대 불변식)

### 2.1. `(tableName, canonicalPK)` Fixed-Stripe FIFO Lock Queue (0-Alloc)
- **고정 크기 스트라이프 테이블**: 예) `16,384` 또는 `65,536` 슬롯의 고정 배열(`type rowLockStripe struct { ... }`) 사용.
  - 동적 `sync.Map` 행별 객체 생성 제거 ➔ **힙 할당 0, GC 부담 0, 메모리 누수 0 (`[RULE:BoundedBuffers]`)**.
- **해시 키**: `FNV-1a(lower(tableName), 0x00, canonicalPKBytes)`로 스트라이프 인덱스 결정.
- **적용 대상**:
  - `UPDATE`, `DELETE`, `INSERT ... ON CONFLICT`에서 단일 PK 키가 확정되는 쓰기 경로만 락 큐 진입.
  - `SELECT` 및 비충돌 다른 행 쓰기는 락 큐를 전혀 거치지 않음.

### 2.2. Snapshot Isolation 정합성 규율 (`Lock-before-BeginTx`)
WiredTiger MVCC / OCC에서 **`BeginTx()`로 스냅샷을 먼저 뜬 뒤 락 큐에서 대기하면**, 앞 트랜잭션이 커밋해도 내 스냅샷이 과거에 머물러 결국 `WT_ROLLBACK`이 발생합니다. 이를 원천 차단하기 위해 실행 모드별 순서를 엄격히 구분합니다:

1. **Autocommit 단일 행 DML (`UPDATE ... WHERE pk = ...`, `DELETE ... WHERE pk = ...`)**:
   - **필수 순서**: `AcquireRowLock(table, pk)` ➔ `BeginTx()` ➔ `GetRow` + `Update/Delete` ➔ `Commit()` ➔ `ReleaseRowLock()`.
   - 앞선 트랜잭션이 커밋을 완료하고 락을 해제한 뒤에 다음 트랜잭션이 `BeginTx()`를 시작하므로 **스냅샷 역전 및 `WT_ROLLBACK` 0건**을 보장함.
2. **명시적 트랜잭션 (`BEGIN ... COMMIT`, `SELECT ... FOR UPDATE`)**:
   - `BeginTx()` 이후 도중 잡는 행 락은 과거 스냅샷 한계가 존재하므로, (a) 트랜잭션 첫 쓰기/잠금 시점까지 물리 `BeginTx()`를 지연(Lazy Snapshot)하거나, (b) 이미 다른 테이블을 수정해 스냅샷이 고정된 경우에는 `AcquireRowLock` + 스냅샷 충돌 시 `40001` 반환 후 애플리케이션/세션 재시도로 일관성을 보장함.
   - 트랜잭션 내에서 획득한 모든 행 락은 문장 종료 시점이 아니라 **`Commit()` / `Rollback()` 시점에 일괄 해제**함 (`[RULE:CleanTeardown]`).

### 2.3. 데드락 및 무한 대기 방지 (`[RULE:CooperativeAbort]`)
- **Timeout & Context 취소**: 다중 행 수정 순서 역전(`A->B` vs `B->A`)으로 인한 교착 상태를 방지하기 위해, `AcquireRowLock(ctx, ...)`는 `ctx.Done()` 및 `lock_timeout`(기본 예: `100ms`)을 초과하면 즉시 대기를 중단하고 `ErrLockTimeout` / `ErrWriteConflict`를 반환한 뒤 기존 보유 락을 롤백·해제함.
- **재진입 안전성**: 동일 트랜잭션이 이미 보유한 스트라이프 슬롯을 다시 요청하는 경우(`ownerTxID == currentTxID`) 카운트만 증가시키고 데드락 없이 즉시 통과.

---

## 3. 단계별 구현 계획 (`1.0-GA` 마일스톤)

1. **Phase 1: `pkg/storage` 공통 `RowLockQueue` 모듈 구현**
   - 고정 스트라이프 기반 FIFO 대기 큐 (`Acquire(ctx, txID, table, pk)`, `ReleaseAll(txID)`).
   - `AllocsPerRun == 0` 및 동시성 `-race` 단위 테스트.
2. **Phase 2: Autocommit `UPDATE`/`DELETE` Lock-before-BeginTx 연동**
   - `pkg/engine/sqlexec_dml.go` 및 VDBE 핫스팟 `UPDATE` 경로에서 단일 PK 확정 시 `AcquireRowLock` 후 `BeginTx` 진입.
3. **Phase 3: 명시적 TX / `Commit`·`Rollback` 일괄 해제 및 `lock_timeout` 연동**
   - `tx.Manager` 및 `WTTx` / `MemTx` 커밋·롤백 생명주기와 연동.
4. **Phase 4: 고경합 벤치마크 및 Elle/Chaos 검증**
   - 단일 행 핫스팟(64~100 워커)에서 충돌률, TPS, P99 지연시간 및 ACID 보존성(`sum == const`) 실측.
