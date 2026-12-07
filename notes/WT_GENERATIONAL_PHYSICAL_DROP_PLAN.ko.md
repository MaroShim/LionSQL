# WiredTiger 세대 기반 PhysicalName 분리 및 비동기 물리 드랍 계획 (`notes/WT_GENERATIONAL_PHYSICAL_DROP_PLAN.ko.md`)

> - **작성일**: 2026-12-07
> - **대상 패키지**: `pkg/storage/wiredtiger`
> - **배경**: 10분 동시 차등 오라클(`speckit-oracle`) 검증 중 다중 워커 `DROP TABLE IF EXISTS` + 즉시 `CREATE TABLE` 반복 시 `schemaEpochLock.Lock()` 점유와 WiredTiger `EBUSY (code 16)` 간 딜레마 해소

---

## 1. 문제 분석
1. 현재 `CreateTable`은 논리명과 동일한 물리명(`PhysicalName = schema.Name`)을 기본으로 사용하므로, `DropTable`이 `schemaEpochLock.Lock()` + `e.mu.Lock()`을 잡은 채 `go_wt_session_drop` 완료까지 대기해야 합니다.
2. WiredTiger 백그라운드 체크포인트/이빅션과 경합 시 `EBUSY (16)`가 발생하며:
   - 재시도를 짧게(`100ms`) 제한하면 `DDL_SchemaEvo_err`(`code 16`)가 발생하고,
   - 재시도를 길게(`1s+`) 늘리면 `schemaEpochLock` 대기로 동시 쿼리들이 5초 타임아웃에 걸립니다.

---

## 2. 설계 및 구현 항목

### 2.1. 세대 기반 `PhysicalName` 자동 분리 (`CreateTable`)
- `Engine`에 `nextPhysicalGen atomic.Uint64`, `pendingDrops map[string]struct{}`, `dropMu sync.Mutex` 추가.
- `CreateTable`에서 기본 `phys = schema.Name`을 우선 시도하되(기존 테스트 및 정규 파일명 호환성 100% 유지), `e.tables`에 존재하거나 `e.pendingDrops`에 남아 있거나 디스크에 `<phys>.wt` / `_idx_<phys>.wt`가 아직 존재하면 `fmt.Sprintf("%s__g%d", schema.Name, e.nextPhysicalGen.Add(1))`로 새 물리명을 즉시 할당합니다.

### 2.2. 락 분리 2단계 `DropTable` (논리 즉시 삭제 + 비동기 물리 회수)
1. **임계 구역 (`schemaEpochLock.Lock()` + `e.mu.Lock()`)**:
   - FK 종속성 검사 및 `evictAllCursors(tbl.PhysicalTableName())`
   - `e.pendingDrops[physBase] = struct{}{}` 등록 (후속 `CreateTable`과의 물리명 충돌 원천 차단)
   - `e.tables` / `e.rowCounts`에서 논리 테이블 즉시 제거, `schemaEpoch.Add(1)`, `catalog.json` 저장 및 WAL `OpDropTable` 기록
   - **즉시 `Unlock()`** (`< 1ms`)
2. **락 외부 1회 즉시 드랍 시도 + `EBUSY` 시 비동기 위임**:
   - 락 해제 후 `go_wt_session_drop`을 1회 시도해 비경합 시 즉시 삭제(`wt_index_file_layout_test.go` 등 즉시 검증 테스트 100% 호환).
   - `dropRet == 16 (EBUSY)`인 경우에만 `dropCh`를 통해 백그라운드 워커(`dropWorker`)로 위임하고 `DropTable`은 즉시 `nil` 반환.
3. **백그라운드 `dropWorker` (`bgWg` 관리, `[RULE:ZeroOrphan]`)**:
   - 어떤 엔진 락도 잡지 않고 `evictAllCursors(physBase)` + `go_wt_session_drop`을 충분한 백오프(최대 60회, 총 ~3s)로 재시도해 `EBUSY`를 0%로 해소.
   - 완료 시 `e.pendingDrops`에서 제거. `Engine.Close()` 시 잔여 큐를 드레인한 뒤 종료.

### 2.3. 비정상 종료 고아 파일 정리 (`Engine.Open()` Startup GC)
- `Engine.Open()`에서 카탈로그 복구 및 `migrateIndexFiles()` 완료 후, `e.homeDir` 내 `*.wt` 파일 중 WiredTiger 시스템 파일(`WiredTiger*`, `#__dt_*`) 및 활성 테이블(`PhysicalTableName()`, `_idx_<PhysicalTableName()>`)에 속하지 않는 고아 `.wt` 파일을 `go_wt_session_drop`으로 자동 정리합니다.

---

## 3. 검증 계획
1. **단위/동시성 테스트 (`pkg/storage/wiredtiger`)**:
   - `TestWiredTiger_DropRecreate_ConcurrentNoEBUSY`: 다중 워커에서 동일 테이블을 반복 `DROP`/`CREATE`/`INSERT`/`SELECT`할 때 `EBUSY` 0건 및 데이터 정합성 검증
   - Startup 고아 `.wt` 파일 GC 테스트
2. **전체 회귀 (`-race`)**: `go test -tags wiredtiger -race ./pkg/storage/wiredtiger ./pkg/engine ./pkg/wire`
3. **Gate 6 10분 오라클 재검증 (`PG16` & `MSSQL`)**: `DDL_SchemaEvo_err` 0건 및 `err_mismatch <= 0.50%` 달성 확인
