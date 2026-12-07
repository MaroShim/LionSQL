# `DROP COLUMN` 행 수 임계치(10,000행) 기반 정책 전환 플랜 (`DROP_COLUMN_ROW_THRESHOLD_PLAN`)

## 1. 정책 변경 요약
기존 `Tail-Only DROP COLUMN` (비어 있지 않은 테이블에서 중간 컬럼 삭제 금지) 규칙을 **테이블 행 수 기반 정책**으로 전환한다.

| 테이블 행 수 (`N`) | 동작 (컬럼 위치 무관: 첫/중간/마지막 동일) |
|---|---|
| `N == 0` (빈 테이블) | 즉시 스키마만 갱신해 컬럼 삭제 허용 |
| `1 <= N < 10,000` | 위치와 무관하게 허용 (기존 행을 새 스키마로 재인코딩) |
| `N >= 10,000` | 위치와 무관하게 컬럼 삭제 **금지** (명시적 에러 반환 + Copy-and-Switch 안내) |

## 2. 핵심 설계 및 엣지 케이스
1. **상수 및 공통 에러 (`pkg/storage`)**:
   - `MaxDropColumnReencodeRows = 10000` 상수 정의
   - `ErrDropColumnTooManyRows` 에러 정의 (예: `"cannot drop column %q on table %q with >= %d rows; use CREATE TABLE ... AS SELECT copy-and-switch"`)
2. **2단계 조기 차단 (`pkg/storage/wiredtiger/wt_engine.go`)**:
   - **1차 Fast-Fail (시작 시점 사전 차단)**: `AlterTable`에서 컬럼 삭제 감지 시 `e.getRowCountAtomicLocked(t.Name) >= storage.MaxDropColumnReencodeRows` (10,000행 이상)이면 **커서 오픈/스캔을 시작하기 전에 즉시 `ErrDropColumnTooManyRows`를 반환**한다.
   - **2차 방어선 (커서 스캔 중 가드)**: `AlterTable`의 기존 `!isTerminal` 차단 루프는 제거하고, 복구 직후 등으로 카운터와 실제 행 수에 차이가 있을 수 있는 예외에 대비해 `reencodeTableRowsLocked`에서도 `len(updates) >= storage.MaxDropColumnReencodeRows` 도달 시 즉시 중단하도록 유지한다.
   - `reencodeTableRowsLocked`는 이미 `decodeRecord(oldSchema)` → `EncodeTuple(newSchema, rec)` (컬럼명 매핑 기반)을 사용하므로 중간 컬럼 제거 시에도 나머지 컬럼 오프셋이 정확히 재정렬된다.
3. **In-Memory OCC 엔진 정합성 (`pkg/storage/memengine/ddl_alter.go`)**:
   - `applySchemaMigrationLocked`에서 `len(diff.droppedCols) > 0`이고 테이블 전체 행 수(`e.getRowCountLocked` 또는 샤드 합산)가 `>= storage.MaxDropColumnReencodeRows`이면 동일하게 `ErrDropColumnTooManyRows`를 반환해 두 엔진 간 DDL 동작 일관성을 유지한다.
4. **무결성·의존성 불변식 유지**:
   - PK 컬럼 삭제 금지, FK 참조 컬럼 / CHECK 제약 참조 컬럼 삭제 금지는 기존과 동일하게 유지한다.
   - 삭제된 컬럼을 포함하는 세컨더리 인덱스는 `sqlexec_ddl.go` 및 `vm_dispatcher.go` 양쪽 모두에서 일관되게 스키마에서 제거한다(WiredTiger 물리 인덱스 엔트리 정리/드롭 포함 여부 확인).
5. **문서 및 테스트 동기화**:
   - `GEMINI.md` Invariant 13 및 `doc/internal/PHYSICAL_TABLE_FORMAT.ko.md`의 Tail-Only 조항을 10,000행 임계치 정책으로 갱신한다.
   - 기존 non-terminal `DROP COLUMN` 실패를 기대하던 테스트를 점검하고, `0행` / `9,999행(중간·마지막 컬럼)` 성공 / `10,000행(중간·마지막 컬럼 모두)` 차단 경계값 단위 테스트를 `memengine` 및 `wiredtiger`에 추가한다.

## 3. 검증 계획 (`[RULE:PipelineVerification]`)
1. `go test -tags wiredtiger -race -count=1 ./pkg/storage/... ./pkg/engine/...`
2. `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
