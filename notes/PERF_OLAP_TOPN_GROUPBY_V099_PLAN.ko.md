# OLAP `GROUP BY` 및 `ORDER BY ... LIMIT N` 성능 가속 계획 (`v0.99.0`)

- **Task ID**: `PERF-OLAP-TOPN-GROUPBY-1` (Stage 1, `v0.99.0`) / `PERF-OLAP-PARALLEL-PUSHDOWN-1` (Stage 2, `Post-1.0`)
- **Target Milestone**: `v0.99.0` (Stage 1) / `Post-1.0` (Stage 2)
- **Priority**: `P2`
- **Goal**: `v0.99.0`에서는 부작용 없는 경량 핫패스 최적화(Stage 1)만 선반영하고, 복잡도·OLTP 간섭·부동소수점/동점 리스크가 있는 병렬 Pushdown(Stage 2)은 `Post-1.0`으로 분리 이관한다.

---

## 1. 베이스라인 측정 (`2026-12-20`, `pgx/v5`, `5877923f`)

| 쿼리 | PG16 | LionSQL-WT | LionSQL-Mem | 비고 |
| :--- | :---: | :---: | :---: | :--- |
| Full Scan + Filter `COUNT(*)` (5만 행) | `828µs` | `2.347ms` | `1.538ms` | 스캔 자체는 10만 행 기준 ~3~5ms |
| `#5` `GROUP BY` (`COUNT, SUM, AVG`, 5만 행) | `6.569ms` | `44.382ms` | `28.377ms` | PG16 대비 0.15x |
| `#7` `ORDER BY amount DESC LIMIT 50` (10만 행) | `4.951ms` | `41.952ms` | `53.494ms` | PG16 대비 0.12x |

---

## 2. 병목 원인

1. **`SortIterator` Top-N 루프 (`pkg/execution/sort.go:1298-1316`)**
   - 힙 진입 여부(`compareTuples < 0`)를 판정하기 전에 모든 10만 행에 대해 `EstimateTupleSize(tuple)`를 호출하고 있음.
   - 단일 `float64`/`int64` 키 정렬에서도 범용 `compareTuples` 경로를 타며, `SeqScan` -> `SortIterator` 구간이 단일 스레드로 동작함.
2. **`[]any` 인터페이스 박싱 및 대량 튜플 전송**
   - 10만 행 전부를 `[]any`로 박싱해 `SortIterator`까지 끌어올린 뒤 상위 50개만 남김.
3. **`GROUP BY` (`AggregateIterator`) 병렬 부분 집계 및 슬롯 직결 미흡**
   - `COUNT(*), SUM(age), AVG(age)` 조합이 `GatherIterator` 워커별 로컬 부분 집계(`AVG` = `sum + count` 부분 병합)를 타지 않거나, 작은 정수 그룹키(`dept_id`) 직접 배열 인덱싱 대신 해시맵/박싱 경로를 탐.

---

## 3. 단계별 최적화 계획

### Stage 1 (`v0.99.0` — `PERF-OLAP-TOPN-GROUPBY-1`): 경량 핫패스 정리 (`pkg/execution/sort.go`, `pkg/execution/aggregate.go`)
1. `SortIterator` Top-N 루프에서 `EstimateTupleSize(tuple)`를 `h.Len() < s.limit` 또는 `compareTuples < 0` 통과 시에만 계산하도록 이동.
2. 단일 `float64`/`int64` 정렬 키에 대한 `fastFloat` / `fastInt` 슬롯 직결 비교기 적용 (`s.hasExpr == false` & 단일 키, 기존 `NULL`/`NaN`/혼합 타입 규약 100% 보존).

### Stage 2 (`Post-1.0` 이관 — `PERF-OLAP-PARALLEL-PUSHDOWN-1`): 병렬 Pushdown & 제로 박싱 (`pkg/execution/gather.go`, `pkg/execution/aggregate.go`, `pkg/planner/planner.go`)
1. **Parallel Top-N Pushdown (`#7`)**: `GatherIterator` 각 스캔 워커가 로컬 Top-N(크기 `limit`) 힙만 유지해 상위 `SortIterator`로 전달 (`WITH TIES`/`PERCENT` 제외, `k <= 1024` 상한 가드 필수).
2. **Parallel `AVG` Partial Aggregation & Int-Key Direct Indexing (`#5`)**: `GatherIterator` 로컬 부분 집계에 `AVG`(`sum + count` 병합, T-SQL `INT32` 오버플로우 및 `FLOAT` 비결합성 가드)를 포함하고, 정수 그룹키(`span <= 4096` 가드 필수) 직접 슬라이스 인덱싱 활성화.

---

## 4. 검증 계획 (`[RULE:PipelineVerification]`)

1. `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. `go test -tags wiredtiger -race ./pkg/execution/... ./pkg/planner/... ./pkg/engine/...`
3. 동일 `pgbench` 9종 쿼리 재측정으로 `#5`, `#7` 지연시간 단축 및 결과 정합성 확인.
