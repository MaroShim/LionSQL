# LionSQL 1.0 이후 극한 쿼리 성능 가속 아키텍처 설계서 (Post-1.0 Extreme Query Performance Acceleration Plan)
(`notes/POST_1_0_EXTREME_QUERY_PERFORMANCE_ACCELERATION_PLAN.ko.md`)

> - **문서 상태**: Approved & Registered (Post-1.0 Backlog)
> - **작성일**: 2026-11-28
> - **목표 마일스톤**: `Post-1.0` (차세대 대용량 분석 및 서브-밀리초 쿼리 가속)
> - **관련 불변식 규칙**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:ZeroAllocation]`, `[RULE:RadicalKISS]`, `[RULE:BoundedBuffers]`
> - **설계 목표**: 
>   - 복합 분석/조인 쿼리(Star Schema SSB, TPC-H) 지연시간 **5~8ms ➔ 1~3ms 이하** 단축 (DuckDB/ClickHouse 수준 초고속 OLAP 달성).
>   - 단순 스캔/필터 처리량 **10M rows/sec ➔ 100M+ rows/sec** (SIMD 벡터화 기반).
>   - `work_mem` 초과 대용량 데이터셋(수억 행) 대상 OOM-Free Out-of-Core 디스크 스필 조인 완비.

---

## 1. 개요 및 배경

LionSQL은 `v0.95.0`에 이르러 다음과 같은 비약적인 성능 혁신을 완성하였다:
- TPC-C New-Order VDBE 런타임: In-Memory 35,227 TPS, WiredTiger 30,262 TPS (P50 0.52ms).
- Star Schema SSB Q1~Q4 전 쿼리 5.59ms ~ 8.39ms (CBO 조인 재정렬, 8-워커 ParallelSeqScan, Bloom Filter 조기 탈락).
- Hash Join 초당 1,000만 행 처리, Quicksort 10만 행 제로 얼로케이션(38~49 allocs) 달성.

이로써 상용 RDBMS(PostgreSQL, SQL Server)와의 성능 경쟁에서 우위를 점하였으나, **전문 분석용 인메모리/컬럼형 엔진(DuckDB, ClickHouse)의 영역인 1~2ms대 극초단 레이턴시와 100M+ rows/sec 대역폭에 도달하기 위한 5대 차세대 아키텍처 개척 과제**를 Post-1.0 백로그로 정립한다.

```mermaid
flowchart TD
    subgraph Post10Pillars [Post-1.0 극한 쿼리 가속 5대 기둥]
        P1["1. 표현식 바이트코드 평탄화<br>(PERF-EXPR-BYTECODE-FLATTENING-1)<br>트리 탐색 & 힙 할당 100% 제거, 0-Alloc"]
        P2["2. Morsel-Driven 병렬 조인<br>(PERF-MORSEL-PARALLEL-HASH-JOIN-1)<br>공유 해시맵 동시 프로브 + 로컬 집계 트리 머지"]
        P3["3. 벡터화 컬럼 슬라이스 실행<br>(PERF-EXEC-VECTORIZED-BATCH-1)<br>Apache Arrow 스타일 원시 슬라이스 & SIMD 루프"]
        P4["4. 스토리지 원시 바이트 조기 탈락<br>(PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1)<br>고정 오프셋 바이트 직결 판정, 가변 컬럼 스킵"]
        P5["5. Simplified Spill Hash Join<br>(EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1)<br>고정 16-버킷 디스크 분할, OOM 없는 대용량 조인"]
    end
```

---

## 2. 5대 핵심 아키텍처 기둥 (Core 5 Pillars)

### 2.1 [기둥 1] 표현식 바이트코드 평탄화 및 제로 얼로케이션 (`PERF-EXPR-BYTECODE-FLATTENING-1`)

- **현황 문제점**:
  - `pkg/execution/eval.go`의 `EvalTupleExprWithContext`는 AST 트리를 재귀 순회(Tree-Walking)하며 노드마다 dynamic type switch와 인터페이스 박싱/언박싱을 수행.
  - 바인딩되지 않은 표현식 평가나 `BoundBinaryExpr` 평가 시 핫패스에서 `&proc.BinaryExpr{...}` 구조체 힙 할당이 일어나며, 컬럼 참조 시 `strings.Index(name, ".")` 같은 식별자 정규화 비용 발생.
- **아키텍처 혁신**:
  - **1차원 선형 레지스터 바이트코드 컴파일**: WHERE 및 SELECT 산술/논리 수식을 VDBE 스타일의 평탄화된 명령어 배열(`[]ExprOp`)로 사전 컴파일.
  - **레지스터 머신 구조**: `R0 = R[slotA] * R[slotB]; R0 = R0 + Literal; Return R0 > 100`.
  - 재귀 호출 스택 오버헤드와 힙 메모리 할당 0회(`0-Alloc`) 달성.
- **기대 효과**: 복합 WHERE 조건 평가 CPU 연산 비용 **40~60% 절감**.

---

### 2.2 [기둥 2] Morsel-Driven 멀티코어 병렬 해시 조인 (`PERF-MORSEL-PARALLEL-HASH-JOIN-1`)

- **현황 문제점**:
  - 현재 `ParallelSeqScan`은 테이블 청크를 8개 워커로 나누어 스캔하지만, 최상위 `HashJoinIterator`는 단일 고루틴 1개가 프로브 스트림을 순차 처리하므로 스캔 이후 조인/집계 단계에서 멀티코어 확장성이 제한됨.
- **아키텍처 혁신**:
  - **Morsel-Driven Parallelism**: 작은 Build 테이블로 구축된 해시맵(Flat Swiss Table)을 읽기 전용 불변 객체로 공유 메모리에 상주.
  - 8~16개 워커 고루틴이 각자의 Morsel(1,024~64,000행 청크)을 스캔함과 동시에 **공유 해시맵을 락 없이 동시 프로브**.
  - 워커마다 스레드 로컬 집계 슬롯(`local_hash_map`)을 유지하여 부분 집계를 완료한 뒤, 최상위 Coordinator가 **트리 리덕션(Tree Reduction) 머지**를 수행.
- **기대 효과**: 팩트 테이블 대형 조인 레이턴시 **2~3배 단축** (5~8ms ➔ 1.8~2.5ms).

---

### 2.3 [기둥 3] 벡터화 컬럼 슬라이스 실행 엔진 (`PERF-EXEC-VECTORIZED-BATCH-1`)

- **현황 문제점**:
  - 현재 Volcano 반복자는 1,024건씩 청크를 넘기지만 내부 표현은 행 지향 `Tuple{[]storage.Value}` 형태임.
  - 연속된 정수/실수 데이터 접근 시 CPU L1 데이터 캐시 라인 미스 및 인터페이스 언박싱 지연 발생.
- **아키텍처 혁신**:
  - **Columnar Primitive Slices**: Apache Arrow 형식과 유사하게 `ColumnVector`를 원시 배열 슬라이스(`[]int64`, `[]float64`, `[]byte`, `Bitmap`)로 배치화.
  - `Filter(colA > 100)` 실행 시 단일 컴파일된 타이트 루프(Tight Loop)로 1,024개 정수를 순회하여 분기 예측 실패율(Branch Misprediction)을 극소화하고 Go 컴파일러의 자동 SIMD 벡터화(AVX-512 / ARM Neon) 유도.
- **기대 효과**: 필터링 및 집계 처리 대역폭 **10M rows/s ➔ 100M+ rows/s** (10배 확장).

---

### 2.4 [기둥 4] 스토리지 원시 바이트 레벨 조기 필터링 (`PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1`)

- **현황 문제점**:
  - B-Tree 디스크 블록에서 레코드를 꺼낼 때 전체 컬럼을 Go 튜플로 역직렬화(Decode)한 후 비로소 필터 조건을 평가함.
- **아키텍처 혁신**:
  - 고정 길이 헤더(V2 Codec) 및 고정 컬럼의 바이트 오프셋을 기반으로, 필터 조건 컬럼(`colA = 10`)의 바이트 영역만 디스크 버퍼에서 직접 비교.
  - 조건 불일치(Mismatch) 판정 즉시 나머지 대용량 가변 컬럼(`VARCHAR`, `TEXT`, `JSON`) 역직렬화를 건너뜀(Skip).
- **기대 효과**: 와이드 테이블(Wide Table) 스캔 시 CPU 디코딩 비용 및 GC 할당 압박 **30~50% 절감**.

---

### 2.5 [기둥 5] Simplified Spill Hash Join (`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`)

- **현황 문제점**:
  - 해시 조인은 빌드 테이블이 `work_mem`(64MB)에 전부 상주한다는 전제로 실행되므로, 초대형 데이터셋에서 OOM 위험 존재.
- **아키텍처 혁신 (`notes/plans/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md`)**:
  - 복잡한 2-Pass Hybrid Grace Hash Join 대신, 실속형 고정 16-버킷 디스크 분할 도입.
  - `Hash(Key) % 16`으로 양측 테이블을 16개 임시 파일로 스트리밍한 뒤, 버킷 단위로 순차 매칭하여 물리 RAM 크기를 초과하는 수천만~수억 건의 데이터도 OOM 없이 안정적으로 조인 완수.
- **기대 효과**: RAM 초과 대용량 쿼리 안정성 100% 확보 (수억 건 조인 지원).

---

## 3. 스프린트 백로그 태스크 매핑 (Post-1.0 Dual-Sync)

| 태스크 ID | 도메인 | 마일스톤 | 우선순위 | 작업 내용 | 상태 |
| :--- | :---: | :---: | :---: | :--- | :---: |
| **`PERF-EXPR-BYTECODE-FLATTENING-1`** | `Execution` | `Post-1.0` | **P1** | 표현식 바이트코드 평탄화 및 0-Alloc 선형 레지스터 평가 엔진 | `PENDING` |
| **`PERF-MORSEL-PARALLEL-HASH-JOIN-1`** | `Execution` | `Post-1.0` | **P1** | Morsel-Driven 병렬 해시 조인 및 워커 로컬 집계 트리 리덕션 | `PENDING` |
| **`PERF-EXEC-VECTORIZED-BATCH-1`** | `Execution` | `Post-1.0` | **P2** | 1024-Row 원시 슬라이스 기반 벡터화 컬럼 배치 실행 파이프라인 | `PENDING` |
| **`PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1`** | `Storage` | `Post-1.0` | **P2** | 스토리지 레벨 원시 바이트 오프셋 조기 필터링 및 가변 컬럼 디코드 스킵 | `PENDING` |
| **`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`** | `Execution` | `Post-1.0` | **P2** | 고정 16-버킷 Simplified Spill Hash Join (대용량 Out-of-Core 스필 조인) | `PENDING` |

---

## 4. 결론 및 마일스톤 운영 원칙

1. **v0.95.0의 안정성 동결**:
   - `v0.95.0`은 Dedicated Binder Fail-Closed 차단벽, 15차 스펙 퍼징 0 결함, TPC-C 3만 TPS를 핵심 업적으로 확정짓고 월요일에 안정적으로 릴리즈한다.
2. **Post-1.0 전용 가속**:
   - 본 문서에 명시된 5대 극한 성능 가속 기둥은 `v0.95.0`의 안정성을 해치지 않도록 `Post-1.0` 마일스톤으로 안전하게 이관하여 단계적으로 추진한다.
