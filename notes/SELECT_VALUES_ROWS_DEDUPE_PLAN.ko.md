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

## 2. 리스크 격리형 3단계 분할 전략 (3개 독립 PR)

한 번에 `Rows`와 `RowToRecord`를 전면 교체하면 영향 범위(`.Rows` 참조 수천 곳)와 회귀 위험이 커지므로, 아래 **3개의 독립된 작은 단계**로 나누어 각 단계마다 `BenchmarkProfile`과 `-race` 전체 테스트로 검증한 뒤 다음 단계로 넘어간다.

### Stage 1: `execIndexSelect` 내부 `RowToRecord` 우회 (외부 계약 100% 유지)
- `cursor.Record()` 호출(`map[string]storage.Value` 생성, 전체 `alloc_space`의 `16.74%`)만 제거하고, `cursor.Row()` / `DecodeTupleSelectedInto` 기반으로 행 데이터를 읽는다.
- 반환값(`QueryResult.Rows` + `Values`)의 외부 계약은 그대로 유지하므로, 기존 `.Rows` 호출자 및 테스트 수천 곳에 **영향이 전혀 없다**.

### Stage 2: Wire 세션(`pg-*`, `tds-*`) 전용 `ValuesOnly` 옵트인 적용
- `QueryResult.Rows`를 전역에서 제거하지 않고, 이미 `Values [][]any` 직결을 지원하는 `PGWire` / `TDS` 세션(`ClientSession.ValuesOnly = true`)에만 옵트인한다.
- REST API(`/api/sql`), 내부 Go API, 기존 단위 테스트는 기본값(`ValuesOnly = false`)으로 기존 `Rows`를 그대로 받으며, 필요 시 `QueryResult.EnsureRows()` 지연 변환을 제공한다.
- `sqlexec_select.go` 및 `execIndexSelect`는 `ValuesOnly == true`일 때만 `make(map[string]any, ...)` 생성을 생략한다.

### Stage 3: 잔여 `WHERE` 슬롯 평가 (Strict Fail-Safe Volcano 폴백)
- `execIndexSelect`의 잔여 `WHERE` 평가를 문자열/맵 기반(`evaluateWhereConditionWithSession`)에서 **AST + 컬럼 슬롯 오프셋 기반**으로 전환한다.
- **안전 우선 폴백 원칙**:
  - 단순 단일 컬럼 비교(`col = lit`, `col > lit`, `IS [NOT] NULL`, `AND` 결합)만 슬롯 평가기에서 직접 처리한다.
  - `OR`, 서브쿼리, 함수 호출, `CASE`, 타입 변환 경계, 미지원 AST 노드가 하나라도 포함되면 즉시 `return nil, false`로 **Volcano 엔진에 안전하게 위임**한다 (Invariant 7/12 준수, 무리한 인라인 파싱 금지).

---

## 3. TDD 및 벤치마크 검증 계획

1. **정확성 회귀 테스트**: `execIndexSelect`가 선택 컬럼/잔여 `WHERE`/`ORDER BY`/`LIMIT`/중복 컬럼명 조건에서 `Values`와 `EnsureRows()` 모두 기존과 동일한 결과를 반환하는지 검증.
2. **Wire 대칭성 검증**: PGWire Extended/Simple Query 및 TDS SQLBatch/RPC에서 `ValuesOnly` 모드 응답 바이트가 기존과 100% 일치하는지 E2E 테스트.
3. **벤치마크 재측정**: `BenchmarkProfile` (`IndexScan + Residual`) 전후 비교로 `ms/op`, `B/op`, `allocs/op` 감소 폭 정량 기록.
4. **파이프라인 검증**: `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql` 및 `go test -tags wiredtiger -race ./pkg/engine/... ./pkg/wire/...` 100% 통과.
