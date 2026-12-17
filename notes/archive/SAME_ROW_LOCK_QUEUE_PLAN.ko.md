# 동일 행 충돌 시 Passive FIFO Lock Queue 아키텍처 명세 및 계획서 (`SAME_ROW_LOCK_QUEUE_PLAN.ko.md`)

> - **Status**: DONE (Archived)
> **작성 일자**: 2026-12-01  
> **상태**: 1.0 스펙 확정 및 계획 등록 (`1.0-GA`)  
> **과제 식별 코드**: `ARCH-SAME-ROW-LOCK-QUEUE-1`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:BoundedBuffers]`, `[RULE:CooperativeAbort]`, `[RULE:LockHierarchy]`, `[RULE:ZeroAllocation]`, `[Invariant 3: Non-Blocking Read Committed & Snapshot Isolation]`  
> **연계 기록**: `notes/ENGINEERING_CONTEXT.ko.md` (섹션 ⑱ Key-Striped Latch), `notes/release_notes/RELEASE_NOTES_v0.95.0.ko.md` (행 락 대기 한계)

---

## 1. 목적 및 아키텍처 경계 (MVCC/OCC-First + Passive Fallback)

LionSQL의 기본 동시성 제어는 **항상 비차단 MVCC / OCC가 최우선(First-Class)**입니다:
- **1차 실행 (Normal Path — 100% Lock-Free)**:
  - 읽기(`SELECT`, Point Lookup)는 물론, **모든 일반 쓰기(`UPDATE`, `DELETE`, `INSERT`)의 첫 시도 역시 락 큐를 잡지 않고 순수 MVCC / OCC로 즉시 실행**합니다. (비충돌 경로 오버헤드 0)
- **2차 방어 (Passive Mode — 실제 동일 행 충돌 시에만 발동)**:
  - 오직 **동일 테이블·동일 Primary Key(`(tableName, canonicalPK)`)에서 실제로 `WT_ROLLBACK` / `ErrWriteConflict` 충돌이 발생했을 때만** Passive하게 해당 `(table, pk)`의 **Fixed-Stripe FIFO Lock Queue**로 진입해 순서를 대기한 뒤 새 스냅샷으로 재실행합니다.
  - 이를 통해 평상시 낙관적 병렬성은 100% 보존하면서, 극한 핫스팟 충돌 폭풍(Retry Storm)과 Tail Latency 급증만 정밀하게 억제합니다.

*(무거운 사전 2PL 잠금, 전역 테이블 락, 동적 행별 힙 맵 할당은 `[RULE:BoundedBuffers]` 및 `[Invariant 3]`에 따라 영구 배제합니다.)*

---

## 2. 핵심 설계 (3대 불변식)

### 2.1. `(tableName, canonicalPK)` Fixed-Stripe Passive FIFO Lock Queue (0-Alloc)
- **고정 크기 스트라이프 테이블**: 예) `16,384` 또는 `65,536` 슬롯의 고정 배열(`type rowLockStripe struct { ... }`) 사용.
  - 동적 `sync.Map` 행별 객체 생성 제거 ➔ **힙 할당 0, GC 부담 0, 메모리 누수 0 (`[RULE:BoundedBuffers]`)**.
- **해시 키**: `FNV-1a(lower(tableName), 0x00, canonicalPKBytes)`로 스트라이프 인덱스 결정.
- **발동 조건 (Passive Only)**:
  - 1차 시도에서는 락 큐를 거치지 않음.
  - 1차 시도에서 `storage.IsWriteConflict(err)`가 반환되고, 대상 행의 `(tableName, pkBytes)`가 확정된 경우에만 해당 스트라이프 락 큐를 획득하여 재시도함.

### 2.2. Snapshot Isolation 정합성 규율 (Conflict ➔ Passive Lock ➔ Fresh `BeginTx`)
WiredTiger MVCC / OCC에서 **과거 스냅샷을 쥔 채 락 큐를 기다리면 앞 트랜잭션 커밋 후에도 `WT_ROLLBACK`이 재발**합니다. Passive Mode에서는 충돌 시 이미 이전 트랜잭션이 롤백되었으므로 다음 순서가 명확합니다:

1. **1차 시도 (Optimistic, Lock-Free)**:
   - `BeginTx()` ➔ `Update/Delete` ➔ `Commit()`.
   - 성공 시 락 큐 접근 0회로 즉시 종료.
2. **충돌 발생 시 Passive 재시도 (Autocommit 단일 DML)**:
   - `ErrWriteConflict` 감지 ➔ 기존 TX 롤백 완료 ➔ **`AcquireRowLock(ctx, table, pk)`** ➔ **새 `BeginTx()`(최신 스냅샷 획득)** ➔ `GetRow` + `Update/Delete` ➔ `Commit()` ➔ `ReleaseRowLock()`.
   - 앞선 충돌 승자가 커밋을 끝낸 뒤 락을 획득하고 새 `BeginTx()`를 열므로 **스냅샷 역전 없이 단 1회 재시도로 확정 커밋**됨.
3. **명시적 트랜잭션 (`BEGIN ... COMMIT`)**:
   - 명시적 트랜잭션 블록에서는 `40001`(`ErrSerializationFailure`) 규약에 따라 트랜잭션 전체를 롤백하며, 클라이언트가 동일 핫스팟 트랜잭션을 재시도할 때 세션/코디네이터 레벨 Passive 힌트(최근 충돌 키에 한해 다음 `BEGIN` 첫 쓰기 전 짧은 큐잉) 적용 여부를 선택적으로 지원함.

### 2.3. 데드락 및 무한 대기 방지 (`[RULE:CooperativeAbort]`)
- **Timeout & Context 취소**: `AcquireRowLock(ctx, ...)`는 `ctx.Done()` 및 `lock_timeout`(기본 예: `100ms`)을 초과하면 즉시 대기를 중단하고 `ErrWriteConflict` / `ErrLockTimeout`을 반환함.
- **확정 해제**: 락 큐를 잡은 재시도 블록은 `defer ReleaseRowLock()`으로 커밋/롤백/패닉 무관하게 반드시 해제함 (`[RULE:CleanTeardown]`).

---

## 3. 단계별 구현 계획 (`1.0-GA` 마일스톤)

1. **Phase 1: `pkg/storage` 공통 Passive `RowLockQueue` 모듈 구현**
   - 고정 스트라이프 기반 FIFO 대기 큐 (`Acquire(ctx, table, pk)`, `Release(token)`).
   - `AllocsPerRun == 0` 및 동시성 `-race` 단위 테스트.
2. **Phase 2: Autocommit `UPDATE`/`DELETE` 충돌 시 Passive Lock-Queue 재시도 연동**
   - `pkg/engine/sqlexec.go` / `sqlexec_dml.go`의 `TX-SPIN-YIELD-RETRY-1` 경로에서 1차 충돌 발생 시에만 Passive `AcquireRowLock` 후 새 스냅샷으로 재시도 (비충돌 시 오버헤드 0).
3. **Phase 3: `lock_timeout` / 메트릭 연동 및 회귀·카오스 검증**
   - 충돌 재시도 성공률, 대기 횟수 메트릭 노출 및 단일 행 핫스팟(64~100 워커) ACID 보존성(`sum == const`)·Tail Latency 실측.
