# Scan-Aggregate 직접 융합 (RawTuple Zero-Box Aggregation) 계획서 (`SCAN_AGGREGATE_FUSION_PLAN.ko.md`)

> - **Status**: DONE (Archived)
> **작성 일자**: 2026-12-02  
> **근거 프로파일**: `/tmp/agg.txt` (`agg_cpu.pprof`, 그룹 집계 27,866 TPS → 40k+ TPS 목표)  
> **관련 규칙**: `[RULE:ZeroAllocation]`, `[RULE:DefensiveIndexing]`, `[RULE:PipelineVerification]`, `[Invariant 13]`

---

## 1. 병목 현황 및 원인 분석

현재 `SeqScanIterator`([pkg/execution/scan.go:140-185](file:///Users/maro/Projects/SQLion/pkg/execution/scan.go#L140-L185))는 `rawCur.RawTupleBuffer` + `Scan-Filter Fusion`을 통해 `WHERE` 조건 불일치 행은 0-alloc으로 조기 탈락시키고 있으나, 집계가 뒤따를 때는 매칭된 모든 행이 무거운 3단계 박싱/언박싱 파이프라인을 거칩니다.

1. **`pkg/execution/scan.go`**:
   - `storage.DecodeTupleSelectedWithArena` → `[]storage.Value` 슬라이스 생성 (**CPU 9.7%**)
   - `FormatRowWithSelectedCols` → `[]any` 힙 박싱 + `Tuple` 청크 조립 (**할당 9.2%**)
2. **`pkg/execution/aggregate.go`**:
   - `PullChunk`([L1220, L1272, L1370](file:///Users/maro/Projects/SQLion/pkg/execution/aggregate.go#L1220-L1370))로 `Tuple` 청크를 받은 뒤,
   - `EvalTupleExprWithContext`(**할당 4.0%**)로 `[]any`에서 값을 다시 꺼내 `int64` / `float64`로 언박싱하여 `COUNT`/`SUM`/`AVG`/`MIN`/`MAX` 누산기에 반영.

**핵심 목표**: `AggregateIterator`의 자식이 `SeqScanIterator`이고 단순 컬럼/기본 집계(`GROUP BY bid, SUM(tbalance), COUNT(*)`)일 때, 중간 `Chunk` · `[]storage.Value` · `[]any` 박싱(`FormatRowWithSelectedCols`)을 전부 건너뛰고 **스캔 커서의 `RawTuple` 바이트에서 필요한 컬럼만 원시 타입으로 즉시 읽어 곧바로 집계 버킷에 누적**합니다.

---

## 2. 단계별 구현 계획

### Phase 1: V2 `RawTuple` 제로-할당 컬럼 직접 추출기 (`pkg/storage/tuple.go`)
- **목표**: `DecodeTupleSelectedWithArena`처럼 `Row` / `[]storage.Value` 힙 할당을 유발하지 않고, V2 바이너리 튜플(`0x02` 헤더 + NullBitmap)에서 지정된 컬럼 인덱스만 직접 읽는 API 추가.
- **구현 내용**:
  1. `DecodeTupleSelectedInto(schema *TableSchema, data []byte, selectedCols []int, dest []Value) error`:
     - 호출자가 스택 또는 재사용 버퍼로 넘긴 `dest []Value` 슬라이스에 선택 컬럼만 직접 디코딩 (0-alloc).
  2. (옵션 Fast-Path) `ExtractRawTupleInt64(schema *TableSchema, data []byte, colIdx int) (val int64, isNull bool, ok bool)`:
     - 고정 길이 `TypeInt` 컬럼이 앞단에 배치된 경우 헤더 + NullBitmap 확인 후 오프셋에서 리틀엔디언 `int64`를 즉시 판독.
  3. `[Invariant 13]` / `[RULE:DefensiveIndexing]` 준수: 버전 바이트(`0x02`), 16MB 상한, 버퍼 경계 검사 유지.

### Phase 2: `SeqScanIterator` RawTuple 직접 순회 훅 (`pkg/execution/scan.go`)
- **목표**: `Chunk` 조립과 `FormatRowWithSelectedCols` 없이 필터를 통과한 `RawTuple` 바이트를 `AggregateIterator`에 직접 넘김.
- **구현 내용**:
  1. `SeqScanIterator.ForEachRawTuple(ctx context.Context, fn func(raw []byte) error) error` (또는 동일 역할의 스트리밍 메서드) 구현:
     - `Open()`과 동일하게 트랜잭션/커서(`RawTupleCursor` 우선)를 열고 루프를 순회.
     - `filterExpr != nil`이면 기존 `Scan-Filter Fusion`(`EvalTupleBoolExprWithContextErr`)으로 0-alloc 필터링을 먼저 수행.
     - 필터를 통과한 `raw []byte`(`RawTupleBuffer` / `RawTuple`)를 `fn(raw)`에 즉시 전달.
     - `RawTupleCursor` 미지원(예: 가상/임시 테이블 등) 시에는 `(supported=false)`를 반환해 기존 `PullChunk` 경로로 안전 폴백.

### Phase 3: `AggregateIterator` Scan-Aggregate 융합 Fast-Path (`pkg/execution/aggregate.go`)
- **적용 가능 조건 (Strict Fast-Path Guard)**:
  1. `a.child`가 `*SeqScanIterator`인 경우 (및 `a.havingExpr == nil` 또는 단순 사후 필터 가능 여부 확인).
  2. 각 `GROUP BY` 키가 **단순 컬럼 참조**(`*proc.ColumnRefExpr`)이고, 각 집계 함수가 `COUNT(*)`, `COUNT(col)`, `SUM(col)`, `AVG(col)`, `MIN(col)`, `MAX(col)` 중 하나이며 `DISTINCT` 집계가 아닐 것 (`!fn.Distinct`, 인자도 단순 컬럼 또는 `*`).
  3. 위 조건 중 하나라도 맞지 않으면(표현식 산술 `SUM(a + b)`, `COUNT(DISTINCT x)`, 서브쿼리, 조인 자식 등) **기존 `PullChunk` + `EvalTupleExprWithContext` 경로를 그대로 사용**.
- **실행 흐름**:
  1. **사전 슬롯 바인딩**: `Open()` 시점에 `GROUP BY` 컬럼 인덱스 목록과 각 집계 인자 컬럼 인덱스를 `schema`에서 1회 해석하고, 필요한 컬럼 인덱스만 중복 없이 모은 `neededCols []int`와 재사용 `valBuf []storage.Value`를 준비.
  2. **단일 정수 `GROUP BY` 특화 버킷 (`map[int64]*aggGroup` / 슬라이스)**:
     - `GROUP BY` 컬럼이 단일 `TypeInt` 1개인 경우(예: `GROUP BY bid`), 문자열 키 조립(`strings.Builder` / `fmt.Sprintf`)조차 생략하고 `int64` 키로 바로 해시 버킷을 조회해 누산.
     - 복합 키 또는 문자열 키는 재사용 `strings.Builder` 바이트 키로 버킷 조회.
  3. **원시 누산 (`SUM`/`COUNT`/`AVG`/`MIN`/`MAX`)**:
     - `valBuf[slot]`에서 `storage.TypeInt` / `TypeFloat` 등을 `switch v.Type`으로 직접 꺼내 누산 (`[]any` 박싱 및 `EvalTupleExprWithContext` 완전 제거).
     - `ARITHABORT` / 오버플로우 및 `NULL` 무시 규칙은 기존 `AggregateIterator`와 100% 동일하게 유지.

### Phase 4: 검증 및 성능 게이트
1. **단위·정합성 테스트**:
   - 빈 테이블, 전 행 `NULL`, `GROUP BY` 단일/복합 키, `WHERE` 필터 동반, `COUNT(*)` vs `COUNT(col)`, `SUM`/`AVG`/`MIN`/`MAX`, `DECIMAL`/`INT`/`FLOAT` 혼합 케이스에 대해 기존 `PullChunk` 경로와 결과 100% 일치 검증.
2. **동시성 및 양 엔진 검증**:
   - `go test -tags wiredtiger -race ./pkg/storage/... ./pkg/execution/... ./pkg/engine/...` 100% PASS.
   - `test/slt` 집계 스위트(`agg_stress.slt`, `aggregate.slt`, `group_having.slt`) 통과 확인.
3. **성능 측정**:
   - `BenchmarkAggregate_*` 및 집계 워크로드(In-Memory / WiredTiger) 전후 TPS, `ns/op`, `allocs/op` 측정 (`27.8k → 40k+ TPS` 및 할당 25%+ 절감 확인).
