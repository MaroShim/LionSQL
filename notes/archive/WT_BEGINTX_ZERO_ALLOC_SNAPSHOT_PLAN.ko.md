# WiredTiger `BeginTx` 제로 할당(Zero-Alloc) 카탈로그 스냅샷 최적화 계획서 (`WT_BEGINTX_ZERO_ALLOC_SNAPSHOT_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **상태**: 구현 완료 및 검증됨 (Completed & Verified)  
> **과제 식별 코드**: `PERF-WT-BEGINTX-SNAPTABLES-1`  
> **관련 규칙**: `[RULE:ZeroAllocation]`, `[RULE:LatencyBudget]`, `[RULE:ConcurrencySafety]`, `[RULE:PlanPersistence]`, `[Invariant 3: Non-Blocking Read Committed & Snapshot Isolation]`

---

## 1. 문제 진단 (`/tmp/perf.txt` & `pkg/storage/wiredtiger/wt_engine.go`)

### 1.1 `pgbench_allocs.pprof` 프로파일 요약 (총 7억 4,752만 객체)
- 앞선 `PERF-POINTLOOKUP-SINGLEPASS-1`로 2위 원인(`ParsePointLookupCandidate`, 23.19%)을 제거한 데 이어, **1위 최대 할당 병목(전체 할당 객체의 43.53%, 3억 2,541만 개)**이 `WTSession.BeginTx`에 남아 있음.
- **발생 위치** ([`wt_engine.go:2849-2852`](../../pkg/storage/wiredtiger/wt_engine.go#L2849-L2852)):
  ```go
  var snapTables []*storage.TableSchema
  if opts.ReadOnly {
      snapTables, _ = s.engine.ListTables()
  }
  ```
- **원인**:
  - 모든 `ReadOnly` 트랜잭션(즉, 모든 `SELECT` 및 Point Lookup)이 시작될 때마다 `s.engine.ListTables()`를 호출함.
  - `Engine.ListTables()`는 `e.mu.RLock()`을 잡고 DB 내 **모든 테이블의 `TableSchema`를 깊은 복사(`TableSchema.Clone()`)**하여 새 슬라이스로 반환함.
  - 반면 `WTTx.snapTables`는 오직 `WTTx.ListTables()`([`wt_engine.go:3142`](../../pkg/storage/wiredtiger/wt_engine.go#L3142))에서만 참조되며, 일반 `SELECT` / Point Lookup 실행 경로에서는 **단 한 번도 사용되지 않음**.
  - 결과적으로 초당 10만 회 이상의 `SELECT`마다 불필요한 `RLock` 경합과 전체 스키마 딥 클론 힙 할당이 발생함.

---

## 2. 최적화 설계 (Copy-on-Write `atomic.Pointer` 카탈로그 스냅샷)

`memengine`([`pkg/storage/memengine/tx.go:77`](../../pkg/storage/memengine/tx.go#L77))에서 이미 검증된 불변 스냅샷 패턴을 WiredTiger `Engine`에도 동일하게 적용합니다.

### Phase 1: `wiredtiger.Engine`에 불변 CoW `tablesSnap` 도입
- **대상 파일**: `pkg/storage/wiredtiger/wt_engine.go`
- **구현 내용**:
  1. `Engine` 구조체에 `tablesSnap atomic.Pointer[[]*storage.TableSchema]` 필드 추가.
  2. 헬퍼 `refreshTablesSnapLocked()` 구현 (`e.mu.Lock()` 보유 상태에서 호출):
     - 현재 `e.tables`의 모든 스키마를 `Clone()`하여 불변 슬라이스 `snap`을 생성하고 `e.tablesSnap.Store(&snap)`으로 원자적 교체.
  3. 호출 지점 (모든 카탈로그 초기화 및 DDL 변경 지점):
     - `Engine.Open()` 카탈로그 복구 완료 직후
     - `CreateTable`, `DropTable`, `AlterTable` (Add/Drop/Alter/Rename Column), `RenameTable`, `CreateIndex`, `DropIndex` 등 `e.tables`를 변경하는 모든 DDL 지점 (이미 `e.schemaEpoch.Add(1)`을 호출하는 지점 전수 포함)

### Phase 2: `WTSession.BeginTx` 0-Alloc 스냅샷 바인딩 & `WTTx.ListTables` 유지
- **`WTSession.BeginTx(opts)`**:
  ```go
  var snapTables []*storage.TableSchema
  if opts.ReadOnly && s.engine != nil {
      if p := s.engine.tablesSnap.Load(); p != nil {
          snapTables = *p
      }
  }
  ```
  - **효과**: `BeginTx` 진입 시 **`e.mu.RLock()` 제거, 슬라이스 할당 0건, `TableSchema.Clone()` 0건** (단일 `atomic.Pointer.Load()`, ~1ns).
- **`WTTx.ListTables()`**:
  - `tx.snapTables`가 가리키는 슬라이스는 불변 CoW 스냅샷이므로, 실제로 `WTTx.ListTables()`가 호출될 때만 방어적 복사본(`Clone()` 또는 슬라이스 복사)을 생성해 반환함.
  - 스냅샷 격리 의미론(트랜잭션 시작 시점의 테이블 목록 고정)은 **100% 동일하게 보존**.

### Phase 3: 할당 가드, 동시성 테스트 & 벤치마크 검증
1. **스냅샷 격리 및 DDL 동시성 회귀 테스트** (`pkg/storage/wiredtiger/wt_engine_test.go`):
   - `ReadOnly` 트랜잭션 시작 후 백그라운드에서 `CreateTable` / `DropTable`을 수행해도 기존 `ReadOnly` 트랜잭션의 `ListTables()` 결과가 변하지 않음을 검증.
   - `TestWT_BeginTx_ReadOnly_ZeroAlloc`: `testing.AllocsPerRun`으로 `WTSession.BeginTx(ReadOnly: true)` ➔ `Rollback()` 경로에서 카탈로그 클론 할당이 0임을 검증.
2. **벤치마크 비교**:
   - `BenchmarkWiredTiger_PointGet` 및 `BenchmarkPKLookupBypass` (`wiredtiger` 백엔드 포함) 전후 `allocs/op`, `B/op`, `ns/op` 비교.
3. **3-Stage Pipeline 검증**:
   - `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -race -tags wiredtiger ./pkg/storage/wiredtiger/...`
   - `TestWiredTiger_PerfGate` 통과 확인 후 커밋 및 푸시.

---

## 3. 예상 리스크 및 완화 방안
- **DDL 경로 누락 위험**: `e.tables`를 수정하는 지점이 하나라도 `refreshTablesSnapLocked()`를 빠뜨리면 `ListTables()`에 오래된 스냅샷이 남을 수 있음 ➔ `pkg/storage/wiredtiger/` 내 `e.tables` 쓰기 지점을 전수 grep하여 100% 반영하고 DDL 테스트로 검증.
- **반환값 변이 위험**: 호출자가 `WTTx.ListTables()`로 받은 `*storage.TableSchema`를 수정하더라도 공유 `tablesSnap`이 오염되지 않도록 `WTTx.ListTables()` 호출 시점에만 `Clone()` 수행.
