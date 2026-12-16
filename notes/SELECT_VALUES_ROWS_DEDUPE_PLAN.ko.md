# Post-1.0 Plan: `SELECT` / `execIndexSelect` `Values`/`Rows` 이중 할당 제거 및 `RowToRecord` 우회 (`PERF-OPT-SELECT-VALUES-ROWS-DEDUPE-1`)

- **상태**: Pending (Post-1.0)
- **도메인**: Engine (`pkg/engine`)
- **우선순위**: P2

---

## 1. 배경 및 프로파일 근거

2026-12-16 WiredTiger 기준 `pprof` (`alloc_space`, 총 `4.85 GB`) 측정 결과, `SELECT` 및 인덱스 스캔 경로에서 불필요한 `map[string]any` / `map[string]storage.Value` 할당이 상위 병목으로 확인되었다:

- **`execIndexSelect` (`pkg/engine/sqlexec_eval.go`)**: 누적 할당 `1.15 GB` (`23.77%`), `Case 2 (IndexScan + Residual)` 기준 쿼리당 `2.25 ms/op`, `1.87 MB/op`, `18,894 allocs/op`
- **`(*TableSchema).RowToRecord`**: `0.81 GB` (`16.74%`)
- **`DecodeTupleToRowWithArena`**: `0.41 GB` (`8.55%`)

---

## 2. 작업 범위

### 2.1 `sqlexec_select.go` `Values`/`Rows` 이중 할당 제거 및 Wire 직결 (기존 범위)
- `PGWire` / `TDS` / `QueryResult` 소비자가 `Values [][]any`를 직접 읽을 수 있는 경로에서 `Rows ([]map[string]any)` 중복 생성을 제거한다.
- 내부 Go API나 JSON 응답처럼 `Rows`가 꼭 필요한 호출자만 지연 변환하거나 명시적으로 요청하도록 정리한다.

### 2.2 `execIndexSelect` (`pkg/engine/sqlexec_eval.go`) `RowToRecord` 및 `Rows` 맵 우회 (추가 범위)
- 현재 `execIndexSelect` 루프는 매 행마다 다음 3단계 비용을 치르고 있다:
  1. `cursor.Record()` 호출 -> 전체 컬럼 디코딩 + `RowToRecord` (`map[string]storage.Value`) 할당
  2. `evaluateWhereConditionWithSession(rec, whereClause, cs)` 평가
  3. 통과 행마다 `make(map[string]any, len(selectedCols))` 추가 생성 후 `QueryResult.Rows`에 적재
- 개선 방향:
  - `cursor.Row()` 또는 선택 컬럼 디코딩 경로로 `RowToRecord` 맵 생성을 우회한다.
  - 잔여 `WHERE` 평가도 `Tuple` / `Row` 슬롯 기반으로 처리한다.
  - 최종 결과는 다른 `sqlexec_select.go` 패스트패스처럼 `QueryResult.Values ([][]any)`로 직결한다 (`Rows`를 기대하는 호출자가 없을 때).

---

## 3. TDD 검증 계획

1. `execIndexSelect`가 선택 컬럼/잔여 `WHERE`/`ORDER BY`/`LIMIT` 조건에서 기존과 동일한 결과 집합(`Values`)을 반환하는 단위 테스트 작성
2. `BenchmarkProfile` (`IndexScan + Residual`) 재측정으로 `allocs/op` 및 `B/op` 감소 확인
3. `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql` 및 `go test -v -race ./pkg/engine/...` 통과
