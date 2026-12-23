# v1.10.0 Plan: `SELECT` / `execIndexSelect` `Values`/`Rows` 이중 할당 제거 및 `RowToRecord` 우회 (`PERF-OPT-SELECT-VALUES-ROWS-DEDUPE-1`)

- **상태**: Pending (`v1.10.0`)
- **도메인**: Engine (`pkg/engine`), Wire (`pkg/wire`, `pkg/wire/tds`)
- **우선순위**: P2
- **연계 과제**: `ARCH-WT-INT-PK-BINARY-KEY-1`, `ARCH-WT-INDEX-BINARY-KEY-1` (`v1.10.0` 스토리지-엔진-Wire 종단간 다건 `SELECT` 성능 시너지)

---

## 1. 배경 및 프로파일 근거

2026-12-16 WiredTiger 기준 `pprof` (`alloc_space`, 총 `4.85 GB`) 측정 결과, `SELECT` 및 인덱스 스캔 경로에서 불필요한 `map[string]any` / `map[string]storage.Value` 할당이 상위 병목으로 확인되었다:

- **`execIndexSelect` (`pkg/engine/sqlexec_eval.go`)**: 누적 할당 `1.15 GB` (`23.77%`), `Case 2 (IndexScan + Residual)` 기준 쿼리당 `2.25 ms/op`, `1.87 MB/op`, `18,894 allocs/op`
- **`(*TableSchema).RowToRecord`**: `0.81 GB` (`16.74%`)
- **`DecodeTupleToRowWithArena`**: `0.41 GB` (`8.55%`)

한편 Wire 프로토콜 계층은 이미 Positional `Values [][]any` 직결 인코딩을 지원한다:
- **PGWire** (`pkg/wire/row_encode.go`): `writePgDataRows` / `appendDataRowFromRow`가 `rowValsSlice [][]any` 직접 인코딩 지원
- **TDS** (`pkg/wire/tds/row_stream.go`): `streamQueryRows` / `WriteRowDirectValues` / `WriteNBCRowDirectValues`가 `values [][]any` 직접 인코딩 지원

따라서 Wire 측 재구현 없이 **엔진 측에서 `Rows` 맵 중복 생성과 `RowToRecord`만 제거**해도 다건 `SELECT` 응답 지연과 GC 압력을 크게 줄일 수 있다.

---

## 2. 작업 범위 및 단계적 설계

### 2.1 Wire / 내부 호출자 분리 (`Rows` 지연 물질화 또는 `ValuesOnly` 모드)
- 기존 Go 단위 테스트 및 REST API(`/api/sql` JSON 응답) 등 수천 곳에서 `QueryResult.Rows`를 참조하므로, 한 번에 `Rows` 필드를 제거하지 않고 **안전한 점진 전환**을 적용한다:
  1. `QueryResult` 또는 `ClientSession` 실행 옵션에 `ValuesOnly` (Wire 세션 `pg-*`, `tds-*` 기본 활성) 또는 `EnsureRows()` 지연 변환 헬퍼 도입.
  2. Wire 소비 경로(`PGWire`, `TDS`)는 `res.Values` + `res.Columns`만 읽어 전송하고 `res.Rows` 맵 할당을 생략한다.
  3. `res.Rows`를 직접 읽는 내부/REST 호출자는 `EnsureRows()`(또는 기존 `Rows` 생성 경로)를 통해 호환성을 100% 유지한다.

### 2.2 `sqlexec_select.go` `Values`/`Rows` 이중 할당 제거
- `execSelect` / Volcano 결과 수집 루프에서 `ValuesOnly`일 때 `make(map[string]any, ...)` 생성 및 삽입을 건너뛰고 `[][]any` 슬라이스만 채운다.
- 결과 행 수가 큰 다건 `SELECT`일수록 `map` 해시/버킷 할당과 GC 스캔 대상 포인터 수가 크게 감소한다.

### 2.3 `execIndexSelect` (`pkg/engine/sqlexec_eval.go`) `RowToRecord` 및 `Rows` 맵 우회
- 현재 `execIndexSelect` 루프는 매 행마다 다음 3단계 비용을 치르고 있다:
  1. `cursor.Record()` 호출 -> 전체 컬럼 디코딩 + `RowToRecord` (`map[string]storage.Value`) 할당
  2. `evaluateWhereConditionWithSession(rec, whereClause, cs)` 평가
  3. 통과 행마다 `make(map[string]any, len(selectedCols))` 추가 생성 후 `QueryResult.Rows`에 적재
- 개선 방향:
  1. `cursor.Row()` 또는 `DecodeTupleSelectedInto`를 사용해 필요한 컬럼(투영 + 잔여 `WHERE`)만 슬라이스로 디코딩하고 `RowToRecord` 맵 생성을 우회한다.
  2. 잔여 `WHERE` 평가도 슬롯/컴파일된 표현식 기반으로 처리한다(미지원 복잡 조건은 기존 `Volcano` 경로로 폴백).
  3. 최종 결과는 다른 `sqlexec_select.go` 패스트패스처럼 `QueryResult.Values ([][]any)`로 직결한다(`ValuesOnly` 미사용 호출자에만 `Rows` 지연 생성).

---

## 3. TDD 및 벤치마크 검증 계획

1. **정확성 회귀 테스트**: `execIndexSelect`가 선택 컬럼/잔여 `WHERE`/`ORDER BY`/`LIMIT`/중복 컬럼명 조건에서 `Values`와 `EnsureRows()` 모두 기존과 동일한 결과를 반환하는지 검증.
2. **Wire 대칭성 검증**: PGWire Extended/Simple Query 및 TDS SQLBatch/RPC에서 `ValuesOnly` 모드 응답 바이트가 기존과 100% 일치하는지 E2E 테스트.
3. **벤치마크 재측정**: `BenchmarkProfile` (`IndexScan + Residual`) 전후 비교로 `ms/op`, `B/op`, `allocs/op` 감소 폭 정량 기록.
4. **파이프라인 검증**: `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql` 및 `go test -tags wiredtiger -race ./pkg/engine/... ./pkg/wire/...` 100% 통과.
