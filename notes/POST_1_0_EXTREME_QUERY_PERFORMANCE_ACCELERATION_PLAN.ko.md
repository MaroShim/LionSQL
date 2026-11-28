# LionSQL 1.0 이후 극한 쿼리 성능 가속 아키텍처 설계서 (Post-1.0 Extreme Query Performance Acceleration Plan)
(`notes/POST_1_0_EXTREME_QUERY_PERFORMANCE_ACCELERATION_PLAN.ko.md`)

> - **문서 상태**: Approved & Streamlined (Post-1.0 Focused Backlog)
> - **작성일**: 2026-11-28 (사용자 피드백 반영: 오버엔지니어링 요소 배제 및 중복 설계 정리)
> - **목표 마일스톤**: `Post-1.0`
> - **관련 불변식 규칙**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:ZeroAllocation]`, `[RULE:RadicalKISS]`, `[RULE:BoundedBuffers]`
> - **설계 철학**:
>   - **실속형 3대 기둥 집중**: OLTP 본질을 해치지 않고 실제 체감 지연시간을 단축하는 핵심 과제에 집중.
>   - **기존 설계 존중**: 대용량 디스크 분할 조인은 이미 수립된 **[`SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md`](plans/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md)** (`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`)를 그대로 승계 및 참조.
>   - **오버엔지니어링 영구 배제 (Spec-Out)**: 순수 Columnar Vectorization 전면 재작성은 LionSQL의 고성능 행 지향 OCC/MVCC B-Tree 스토리지 및 VDBE 가상 머신 아키텍처와 충돌하며 복잡도를 과도하게 증가시키므로 영구 기각(`SPEC-OUT`).

---

## 1. 3대 실속형 성능 가속 기둥 (Core 3 Pillars)

```mermaid
flowchart TD
    subgraph Core3 [Post-1.0 실속형 핵심 성능 가속 3대 기둥]
        P1["1. 표현식 바이트코드 평탄화<br>(PERF-EXPR-BYTECODE-FLATTENING-1)<br>AST 트리 순회 & 힙 할당 100% 제거, 0-Alloc"]
        P2["2. Morsel-Driven 병렬 조인 & 집계<br>(PERF-MORSEL-PARALLEL-HASH-JOIN-1)<br>공유 해시맵 동시 프로브 + 워커 로컬 집계 트리 머지"]
        P3["3. 스토리지 원시 바이트 조기 필터링<br>(PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1)<br>B-Tree 고정 오프셋 바이트 직결 판정, 가변 컬럼 디코드 스킵"]
    end
    
    subgraph ExistingPlan [기 수립된 대용량 스필 플랜 연계]
        Spill["Simplified Spill Hash Join<br>(EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1)<br>고정 16-버킷 디스크 분할로 work_mem 초과 OOM 방어<br>notes/plans/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md"]
    end
```

---

## 2. 3대 과제별 상세 설계

### 2.1 [기둥 1] 표현식 바이트코드 평탄화 및 제로 얼로케이션 (`PERF-EXPR-BYTECODE-FLATTENING-1`)

- **문제 분석**:
  - `pkg/execution/eval.go`의 `EvalTupleExprWithContext`는 AST 트리를 재귀적으로 순회(Tree-Walking)하며 노드마다 dynamic type switch와 인터페이스 박싱/언박싱을 수행함.
  - 바인딩되지 않은 표현식 평가나 `BoundBinaryExpr` 평가 시 핫패스에서 `&proc.BinaryExpr{...}` 구조체 힙 할당이 일어나며, 컬럼 참조 시 `strings.Index(name, ".")` 같은 식별자 정규화 비용 발생.
- **KISS 해결책**:
  - **1차원 선형 레지스터 바이트코드 컴파일**: WHERE 및 SELECT 산술/논리 수식을 VDBE 스타일의 평탄화된 명령어 배열(`[]ExprOp`)로 사전 컴파일.
  - **레지스터 머신 구조**: `R0 = R[slotA] * R[slotB]; R0 = R0 + Literal; Return R0 > 100`.
  - 재귀 호출 스택 오버헤드와 힙 메모리 할당 0회(`0-Alloc`) 달성.
- **기대 효과**: 복합 WHERE 조건 평가 CPU 연산 비용 **40~60% 절감**.

---

### 2.2 [기둥 2] Morsel-Driven 멀티코어 병렬 해시 조인 (`PERF-MORSEL-PARALLEL-HASH-JOIN-1`)

- **문제 분석**:
  - 현재 `ParallelSeqScan`은 테이블 청크를 8개 워커로 나누어 스캔하지만, 상위 `HashJoinIterator`는 단일 고루틴 1개가 프로브 스트림을 순차 처리하므로 스캔 이후 조인/집계 단계에서 멀티코어 확장성이 제한됨.
- **KISS 해결책**:
  - **Morsel-Driven Parallelism**: 작은 Build 테이블로 구축된 해시맵(Flat Swiss Table)을 읽기 전용 불변 객체로 공유 메모리에 상주.
  - 8~16개 워커 고루틴이 각자의 Morsel(1,024~64,000행 청크)을 스캔함과 동시에 **공유 해시맵을 락 없이 동시 프로브**.
  - 워커마다 스레드 로컬 집계 슬롯(`local_hash_map`)을 유지하여 부분 집계를 완료한 뒤, 최상위 Coordinator가 **트리 리덕션(Tree Reduction) 머지**를 수행.
- **기대 효과**: 대규모 팩트 테이블 조인 쿼리 레이턴시 **2~3배 단축** (5~8ms ➔ 1.8~2.5ms).

---

### 2.3 [기둥 3] 스토리지 원시 바이트 레벨 조기 필터링 (`PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1`)

- **문제 분석**:
  - B-Tree 디스크 블록에서 레코드를 꺼낼 때 전체 컬럼을 Go 튜플로 역직렬화(Decode)한 후 비로소 필터 조건을 평가함.
- **KISS 해결책**:
  - 고정 길이 헤더(V2 Codec) 및 고정 컬럼의 바이트 오프셋을 기반으로, 필터 조건 컬럼(`colA = 10`)의 바이트 영역만 디스크 버퍼에서 직접 비교.
  - 조건 불일치(Mismatch) 판정 즉시 나머지 대용량 가변 컬럼(`VARCHAR`, `TEXT`, `JSON`) 역직렬화를 건너뜀(Skip).
- **기대 효과**: 와이드 테이블(Wide Table) 스캔 시 CPU 디코딩 비용 및 GC 할당 압박 **30~50% 절감**.

---

## 3. 기 수립 계획 연계 및 Spec-Out (오버엔지니어링 배제)

1. **기 수립 계획 연계: Simplified Spill Hash Join (`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`)**:
   - `work_mem` 초과 대용량 조인 처리는 이미 수립된 독립 설계서 **[`notes/plans/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md`](plans/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md)**를 그대로 계승.
   - 복잡한 Grace Hash Join 대신 고정 16-버킷 분할을 통해 수억 건 조인을 OOM 없이 처리.
2. **영구 기각 (Spec-Out): 순수 Columnar Vectorization 전면 재작성 (`PERF-EXEC-VECTORIZED-BATCH-1`)**:
   - LionSQL의 엔진 코어를 순수 컬럼형(Arrow/DuckDB 스타일)으로 전면 재작성하는 것은 OLTP 트랜잭션 무결성과 VDBE 가상 머신, In-Memory OCC/WiredTiger B-Tree 모델을 파괴하고 복잡성을 폭증시킴.
   - `[RULE:RadicalKISS]` 원칙에 의거하여 **영구 기각 (`SPEC-OUT`)** 처리.

---

## 4. 정예화된 스프린트 백로그 (Post-1.0 Dual-Sync)

| 태스크 ID | 도메인 | 마일스톤 | 우선순위 | 작업 내용 | 상태 |
| :--- | :---: | :---: | :---: | :--- | :---: |
| **`PERF-EXPR-BYTECODE-FLATTENING-1`** | `Execution` | `Post-1.0` | **P1** | 표현식 바이트코드 평탄화 및 0-Alloc 선형 레지스터 평가 엔진 | `PENDING` |
| **`PERF-MORSEL-PARALLEL-HASH-JOIN-1`** | `Execution` | `Post-1.0` | **P1** | Morsel-Driven 병렬 해시 조인 및 워커 로컬 집계 트리 리덕션 | `PENDING` |
| **`PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1`** | `Storage` | `Post-1.0` | **P2** | 스토리지 레벨 원시 바이트 오프셋 조기 필터링 및 가변 컬럼 디코드 스킵 | `PENDING` |
| **`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`** | `Execution` | `Post-1.0` | **P2** | 고정 16-버킷 Simplified Spill Hash Join ([SIMPLIFIED_SPILL_HASH_JOIN_PLAN](plans/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md) 연계) | `PENDING` |
| **`PERF-EXEC-VECTORIZED-BATCH-1`** | `Execution` | `Spec-Out` | **P3** | 순수 Columnar Vectorization 전면 재작성 (엔진 복잡도 폭증으로 기각) | `SPEC_OUT` |
