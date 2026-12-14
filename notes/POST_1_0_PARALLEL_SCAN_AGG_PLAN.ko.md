# 1.0 이후 대량 스캔 및 집계 성능 고도화 통합 플랜 (`POST_1_0_PARALLEL_SCAN_AGG_PLAN.ko.md`)

> **작성 일자**: 2026-12-02 (갱신: 2026-12-14)  
> **대상 마일스톤**: `v0.98.0` (Phase 3 Step 1-B 마무리) / `Post-1.0` (Phase 2, Phase 1)  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:ZeroAllocation]`, `[RULE:ZeroOrphan]`, `[RULE:NonBlockingSink]`, `[RULE:RadicalKISS]`  
> **선행 관련 문서**:
> - [PARALLEL_SCAN_AND_GATHER_MERGE_PLAN.ko.md](archive/PARALLEL_SCAN_AND_GATHER_MERGE_PLAN.ko.md) (`ARCH-PARALLEL-SCAN-1`, `GatherIterator` 기본 구현 완료)
> - [PARALLEL_HASH_JOIN_AND_OPERATOR_FUSION_PLAN.ko.md](archive/PARALLEL_HASH_JOIN_AND_OPERATOR_FUSION_PLAN.ko.md) (`PERF-PARALLEL-HASH-JOIN-LOCAL-AGG-1`)
> - [SCAN_AGGREGATE_FUSION_PLAN.ko.md](archive/SCAN_AGGREGATE_FUSION_PLAN.ko.md) (`RawTuple` 제로-할당 집계 융합)

---

## 1. 배경 및 벤치마크 근거

2026-12-02 macOS 네이티브 동일 조건(`pgbench -i -s 10`, 100만 행 `pgbench_accounts`, `-M prepared -T 8`) 비교 결과:

| 패턴 | 쿼리 | PostgreSQL 16 (Native) | LionSQL WiredTiger | 격차 원인 요약 |
|---|---|---:|---:|---|
| 4 | `SELECT COUNT(*), SUM(abalance), AVG(abalance) FROM pgbench_accounts;` (`-c 4 -j 4`) | 60.22 TPS (66.426 ms) | 14.49 TPS (276.083 ms) | 단일 커서 순차 스캔 + 단일 집계기 |
| 5 | `SELECT bid, COUNT(*), SUM(abalance) FROM pgbench_accounts GROUP BY bid ORDER BY bid;` (`-c 4 -j 4`) | 42.75 TPS (93.575 ms) | 14.00 TPS (285.622 ms) | 단일 커서 순차 스캔 + 단일 집계기 |

OLTP 포인트 쿼리(1~3번: 49k~61k TPS)는 `0.26~0.32 ms` 수준으로 이미 튜닝 한계에 근접했으나, **100만 행 풀스캔 집계(4~5번)**는 PostgreSQL 대비 24~33% 수준에 머물러 있다.

### 현행 병목 구조
1. **`GatherIterator` 단일 Feeder 병목** ([pkg/execution/gather.go](../pkg/execution/gather.go#L176-L240))
   - `GatherIterator.Open()`이 단일 `g.tx.Scan(g.tableName)` 커서 1개를 Feeder 고루틴 1개로 순회하며 `cursor.Next()`를 100만 회 순차 호출하고, 행마다 `make([]byte, ...)` 힙 복사를 수행한다.
   - 디코딩/필터링만 워커 풀에 분산되고 **스토리지 커서 스캔 자체는 단일 스레드**다.
2. **워커 로컬 부분 집계(Partial Aggregate) 부재** ([pkg/execution/gather.go](../pkg/execution/gather.go#L110))
   - 현재 `GatherIterator`에 구현된 푸시다운은 `SetParallelJoin`(해시 조인 프로브)뿐이며, `COUNT`/`SUM`/`AVG`/`MIN`/`MAX` 및 `GROUP BY`의 워커별 부분 집계가 없다.
   - 100만 행이 모두 상위 단일 집계기(또는 단일 VDBE 루프)를 통과해야 하므로 멀티코어 이득이 상쇄된다.

---

## 2. 핵심 개선 과제 (3단계)

### Phase 1: Pure-Go 스토리지(`kittyengine`) 키 범위 분할 기반 멀티 커서 병렬 스캔 (`Post-1.0`)
- **구현 대상 엔진**: **WiredTiger(CGO)가 아닌 차기 Pure-Go 스토리지 엔진(`kittyengine`)에서 구현**한다.
  - **선정 사유**:
    1. CGO 경계 왕복 비용(`next()`당 호출 오버헤드)이 0이며, B+Tree 노드/페이지 구조를 Go에서 직접 다뤄 키 범위(`[startKey, endKey)`) 분할을 단순하게 구현할 수 있다.
    2. C 세션/커서 수명 관리 리스크 없이 순수 Go 고루틴, `context.Context`, `go test -race`만으로 동시성 안전성을 검증할 수 있다.
- **목표**: Feeder 고루틴 1개 의존을 제거하고, 워커 $W$개가 각자 독립 커서로 서로 다른 키 구간을 동시 스캔.
- **구현 방향**:
  1. Pure-Go 엔진(`kittyengine`)에 테이블 키 범위 $W$분할 SPI 추가 (스냅샷 시점 B+Tree 루트/내부 노드의 구분 키(separator key) $W-1$개 추출 기반 `[startKey, endKey)` 반열린 구간 산출).
  2. `GatherIterator`의 각 워커가 동일한 부모 읽기 트랜잭션의 단일 스냅샷(`readTS`)을 공유한 상태에서, 자신의 구간에 대해 `Seek(startKey)`로 시작해 `key < endKey` 조건까지만 `RawTupleBuffer`를 직접 순회.
  3. 100만 회 `make([]byte, ...)` 복사 및 `jobCh` 채널 직렬화 제거.
- **동시성 및 스냅샷 안전 불변식 (Write Tx 격리)**:
  1. **단일 부모 스냅샷 고정**: 워커마다 별도 `BeginTx()`를 열지 않고 부모 쿼리의 단일 `readTS` 스냅샷을 공유한다(워커 간 시점 불일치로 인한 집계 오차 방지).
  2. **논리 키 반열린 구간 `[startKey, endKey)`**: 물리 페이지 번호가 아닌 논리 키 값으로 경계를 고정하므로, 스캔 도중 쓰기 트랜잭션의 페이지 분할(Split)/삽입이 발생해도 행 중복이나 누락이 생기지 않는다.
  3. **SMO 및 MVCC GC 보호**: CoW 페이지/Epoch 기반 회수(EBR)로 동시 페이지 분할 중 읽기 커서를 보호하고, 모든 워커가 종료될 때까지 부모 `readTS`를 활성 스냅샷에 유지해 MVCC 구버전 조기 회수를 차단한다(`[RULE:HandleHygiene]`, `[RULE:ZeroOrphan]`).

### Phase 2: `Scan-Aggregate` 제로-할당 융합 적용 (`Post-1.0`, `PERF-SCAN-AGG-ZEROALLOC-DECODE-1`)
- **목표**: [SCAN_AGGREGATE_FUSION_PLAN.ko.md](archive/SCAN_AGGREGATE_FUSION_PLAN.ko.md)의 `DecodeTupleSelectedInto` + 원시 누산기를 병렬 스캔 워커 내부에 직접 결합.
- **구현 방향**:
  1. `GROUP BY` 키가 단순 컬럼이고 집계 함수가 `COUNT(*)`, `COUNT(col)`, `SUM(col)`, `AVG(col)`, `MIN(col)`, `MAX(col)`인 경우 `FormatRowWithSelectedCols` / `[]any` 박싱 생략.
  2. `RawTuple` 바이트에서 필요한 컬럼(`bid`, `abalance`)만 스택/재사용 버퍼로 읽어 즉시 누산.

### Phase 3: 워커 로컬 부분 집계(Partial Aggregate) + Gather 머지 (`v0.98.0`, `PERF-GATHER-LOCAL-PARTIAL-AGG-1`)
- **권장 실행 순서**: `v0.98.0`에서는 **Phase 3(워커 로컬 부분 집계 + Gather 머지)**를 먼저 구현해 정합성과 분산 머지 구조를 확립한 뒤, **Phase 2(`RawTuple` 제로-할당 선택 디코딩)**를 워커 내부 핫패스에 결합한다. (미지원 패턴: `DISTINCT` 집계, 표현식 `GROUP BY`, `ROLLUP`/`CUBE`, 서브쿼리 포함 집계의 경우 기존 `AggregateIterator`로 폴백)
- **Step 1-A (완료 — 전역 집계 + 라우팅, `f3306324` / `76645d52`)**:
  1. `GatherIterator.SetParallelAgg(*ParallelAggConfig)` 추가 (`COUNT(*)`, `COUNT(col)`, `SUM`, `AVG(sum, count)`, `MIN`, `MAX` 단일 슬롯 부분 누산 -> EOF 시 워커당 1행만 `partialAggs`로 방출).
  2. `AggregateIterator`가 `GatherIterator`의 워커별 부분 상태를 머지해 최종 결과 산출.
  3. **라우팅 조건 정비 (`pkg/engine/sqlexec_select.go`)**: 기본 DB 단일 테이블 쿼리라도 `qInfo.HasAggregates`이면서 추정 행 수가 대량 스캔 기준(`>= 1000`) 이상이면 단일 스레드 `execVDBESelect`를 건너뛰고 `execVolcanoSelect` (`Gather + PartialAgg`) 경로로 라우팅.
- **Step 1-B (진행 중 — 단순 `GROUP BY` 워커별 로컬 부분 집계 + Gather 머지)**:
  1. **워커 기동 전 읽기 전용 초기화 (`-race`)**: `AggregateIterator.Open`이 `a.child.Open(ctx)` 호출 전에 `groupKeyIdx`, `groupKeyIsCS`, `initAccumulatorNeeds()`, `f.argColIdx`를 선행 확정하고, 워커 스폰 이후에는 덮어쓰지 않음.
  2. **Collation(CS vs CI) / `PAD SPACE` / `NULL` 그룹키 정합성**: 워커 로컬 맵이 `AggregateIterator`의 `groupKeyIsCS` 규칙(`hashStringVal`, `groupKeysEqual` — CI 모드 후행 공백 `TrimRight` + 대소문자 무시, CS 모드 정확 일치, `NULL` 별도 슬롯)을 그대로 재사용해 `DOP=1`과 `DOP=N` 결과 100% 일치 보장.
  3. **고카디널리티 `GROUP BY` 역효과 방지 (상한·폴백 가드)**: 워커당 로컬 그룹 수 상한(`MaxWorkerLocalGroupByKeys = 8192`) 초과 시 해당 워커는 로컬 맵 확장을 중단하고, 이미 누적된 부분 그룹은 `partialAggs`로 보존한 채 이후 튜플만 일반 `chunkCh` 스트리밍으로 폴백(코디네이터가 `partialAggs`와 잔여 `chunkCh` 튜플을 통합 머지).
  4. **`AVG` / 오버플로우 `Decimal` 병합 & `SubArena` 수명**: `mergeGroupAccumulator`로 워커별 부분 누산기(`counts`, `intSums`, `decSums`, `mins`, `maxs`)를 키별로 병합하고, 워커의 `SubArena`는 `GatherIterator.Close()`까지 유지.
  5. **Pushdown 제외 조건**: `DISTINCT` 집계, `FILTER (WHERE ...)`, `ROLLUP`/`CUBE`/`GROUPING SETS`, 복합 표현식 `GROUP BY`(단순 컬럼 Ref가 아닌 경우), `parallelJoin != nil`은 기존 경로로 유지.
- **목표**: [PARALLEL_HASH_JOIN_AND_OPERATOR_FUSION_PLAN.ko.md](archive/PARALLEL_HASH_JOIN_AND_OPERATOR_FUSION_PLAN.ko.md)의 `PERF-PARALLEL-HASH-JOIN-LOCAL-AGG-1`을 단일 테이블 `GROUP BY`/전역 집계까지 통합 지원.
- **구현 방향**:
  1. 각 워커가 자신의 키 구간을 스캔하면서 **워커 로컬 해시 테이블(또는 전역 단일 슬롯)**에 부분 상태(`count`, `sum`, `min`, `max`)를 누적.
     - `AVG(x)`는 워커 단계에서 `(sum, count)` 쌍으로 유지하고 최종 Gather 단계에서 `sum / count` 계산.
  2. 스캔 종료 시 각 워커는 100만 행 대신 **그룹 수만큼의 부분 집계 결과만** `Gather` 노드로 전달.
  3. `Gather` 노드가 $W$개 워커의 부분 집계를 머지한 뒤 `HAVING` / `ORDER BY`를 적용해 반환.
  4. `4_agg_1m`, `5_groupby_1m`처럼 `VDBE` 우선 경로로 빠지는 경우, 추정 행 수가 큰 대량 스캔 집계는 Volcano `Gather + PartialAgg` 경로로 라우팅되도록 조건 정비.

---

## 3. 검증 및 완료 기준 (Post-1.0 착수 시)

1. **정합성 검증**:
   - 빈 테이블, 전체 `NULL`, `COUNT(*)` vs `COUNT(col)`, `AVG` 정밀도, 다중 그룹 키, `ORDER BY` 결합 시 단일 스레드 결과와 100% 일치.
   - `go test -tags wiredtiger -race ./pkg/storage/... ./pkg/execution/... ./pkg/engine/...` 통과.
2. **성능 게이트**:
   - 동일 `pgbench -i -s 10` 기준 `4_agg_1m` 및 `5_groupby_1m` 레이턴시와 TPS를 네이티브 PostgreSQL 16 대비 50% -> 80%+ 수준으로 개선 여부 측정.
