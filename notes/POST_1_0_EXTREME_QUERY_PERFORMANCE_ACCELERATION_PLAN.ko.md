# LionSQL 1.0 이후 극한 쿼리 성능 가속 아키텍처 설계서 (Post-1.0 Extreme Query Performance Acceleration Plan)
(`notes/POST_1_0_EXTREME_QUERY_PERFORMANCE_ACCELERATION_PLAN.ko.md`)

> - **문서 상태**: Approved & Sequenced (Post-1.0 Roadmap)
> - **작성일**: 2026-11-28 (사용자 피드백 반영: 안전성 및 의존성 기반 우선순위 재정렬)
> - **목표 마일스톤**: `Post-1.0`
> - **관련 불변식 규칙**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:ZeroAllocation]`, `[RULE:RadicalKISS]`, `[RULE:BoundedBuffers]`
> - **로드맵 원칙**:
>   1. **안정성/가용성이 속도보다 우선 (Stability before Raw Speed)**: 대용량 조인 시 OOM 크래시를 방지하는 디스크 분할 조인(Spill Hash Join)이 인메모리 병렬 조인보다 선행되어야 함.
>   2. **구현 의존성 반영**: 해시 키 기반 분할(`Hash(Key) % N`) 구조가 먼저 서야, 분할된 버킷을 멀티코어 워커에게 분배하는 병렬 조인의 구현이 자연스럽고 단순해짐.
>   3. **가성비(ROI) 순서의 단계적 추진**: 즉시 도입 가능한 스토리지 조기 필터링 ➔ 표현식 평탄화 ➔ 디스크 스필 분할 조인 ➔ 최종 멀티코어 병렬 조인 순으로 순차 진행.

---

## 1. 4단계 단계적 추진 로드맵 (Phased Execution Roadmap)

```mermaid
flowchart LR
    Step1["Step 1: 스토리지 원시 바이트 조기 필터링<br>(PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1)<br>난이도: 하 | 가성비 최고, 150줄 내외 즉시 이득"] --> Step2["Step 2: 표현식 바이트코드 평탄화<br>(PERF-EXPR-BYTECODE-FLATTENING-1)<br>난이도: 중 | AST 힙 할당 100% 제거, 0-Alloc"]
    Step2 --> Step3["Step 3: 16-버킷 Simplified Spill Hash Join<br>(EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1)<br>난이도: 중 | work_mem 초과 OOM 방어 & 버킷 분할 확립"]
    Step3 --> Step4["Step 4: Morsel-Driven 멀티코어 병렬 조인<br>(PERF-MORSEL-PARALLEL-HASH-JOIN-1)<br>난이도: 상 | 분할 버킷 기반 동시 프로브 & 트리 머지"]
```

---

## 2. 4대 과제별 상세 설계 및 추진 우선순위

### 2.1 [Step 1] 스토리지 원시 바이트 레벨 조기 필터링 (`PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1`, P1)
- **추진 이유**: 가장 구현이 쉽고(100~150줄 내외), 아키텍처 변경 없이 즉각적인 메모리 절감 효과를 거둘 수 있음.
- **핵심 원리**:
  - LionSQL의 V2 튜플 코덱 고정 오프셋을 활용, 전체 행 역직렬화(`FormatRow`) 전에 디스크 버퍼(`rawBytes`)의 필터 컬럼 바이트만 직접 비교(`binary.LittleEndian.Uint32/Uint64`).
  - 조건 불일치 시 긴 가변 컬럼(`VARCHAR`, `TEXT`, `JSON`) 파싱 및 `make([]any, n)` 할당을 완전히 건너뜀(Skip).
- **효과**: Wide Table 스캔 시 디코딩 CPU 비용 및 GC 할당 압박 30~50% 즉시 절감.

---

### 2.2 [Step 2] 표현식 바이트코드 평탄화 및 제로 얼로케이션 (`PERF-EXPR-BYTECODE-FLATTENING-1`, P1)
- **추진 이유**: 쿼리 필터 및 산술식 평가 루프에서 발생하는 임시 구조체(`&proc.BinaryExpr{...}`) 할당과 재귀 트리 순회 오버헤드를 근본적으로 소멸시킴.
- **핵심 원리**:
  - WHERE 및 SELECT 수식을 VDBE 스타일의 1차원 선형 명령어 배열(`[]ExprOp`)로 사전 컴파일.
  - 레지스터 머신 루프로 단일 for 루프에서 CPU 레지스터 연산으로 직결.
- **효과**: 복합 조건식 평가 CPU 연산 비용 40~60% 절감, Zero-Alloc 달성.

---

### 2.3 [Step 3] 16-버킷 Simplified Spill Hash Join (`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`, P2)
- **추진 이유**: 
  - **병렬 조인보다 반드시 선행되어야 하는 필수 안전망**. 메모리 초과 시 프로세스가 OOM으로 사망하는 치명적 한계를 먼저 해결해야 함.
  - 해시 버킷 분할(`Hash(Key) % 16`) 아키텍처가 확립되어야, 후속 병렬 조인에서 워커들에게 작업을 쪼개어 주는 기반이 완성됨.
- **핵심 원리 ([기존 정식 플랜](plans/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md))**:
  - `work_mem` 초과 시 양측 테이블을 16개 임시 파일로 분할 스트리밍한 뒤 버킷 단위로 순차 매칭.
- **효과**: 물리 RAM 크기를 초과하는 수억 건의 초대형 조인도 OOM 크래시 없이 100% 안전하게 완수.

---

### 2.4 [Step 4] Morsel-Driven 멀티코어 병렬 해시 조인 (`PERF-MORSEL-PARALLEL-HASH-JOIN-1`, P3)
- **추진 이유**:
  - 안전성(OOM 방어)과 분할 구조가 Step 3에서 완성된 이후, 순수한 대규모 조인 '속도 극대화'를 달성하기 위한 최종 단계.
- **핵심 원리**:
  - Step 3의 분할 해시 버킷을 바탕으로, 8~16개 워커 고루틴이 공유 해시맵을 락 없이 동시 프로브하고 워커 로컬 해시맵에 부분 집계 후 트리 리덕션(Tree Reduction) 머지.
- **효과**: 팩트 테이블 대형 조인 레이턴시 5~8ms ➔ 1~2ms대로 최종 단축.

---

## 3. 영구 기각 (Spec-Out)
- **`PERF-EXEC-VECTORIZED-BATCH-1` (순수 Columnar Vectorization 전면 재작성)**:
  - OLTP 행 지향 OCC/WiredTiger 및 VDBE 가상 머신 아키텍처와 충돌하며, 단일 행 OLTP 처리량을 급격히 퇴보시키므로 영구 기각(`SPEC-OUT`).

---

## 4. 재정렬된 스프린트 백로그 (Post-1.0 Dual-Sync)

| 단계 | 태스크 ID | 도메인 | 마일스톤 | 우선순위 | 작업 내용 | 상태 |
| :---: | :--- | :---: | :---: | :---: | :--- | :---: |
| **Step 1** | **`PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1`** | `Storage` | `Post-1.0` | **P1** | 스토리지 레벨 원시 바이트 오프셋 조기 필터링 (가장 쉬움, 즉시 적용) | `PENDING` |
| **Step 2** | **`PERF-EXPR-BYTECODE-FLATTENING-1`** | `Execution` | `Post-1.0` | **P1** | 표현식 바이트코드 평탄화 및 0-Alloc 선형 레지스터 평가 엔진 | `PENDING` |
| **Step 3** | **`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`** | `Execution` | `Post-1.0` | **P2** | 고정 16-버킷 Simplified Spill Hash Join (OOM 방어망 및 버킷 분할 확립) | `PENDING` |
| **Step 4** | **`PERF-MORSEL-PARALLEL-HASH-JOIN-1`** | `Execution` | `Post-1.0` | **P3** | Morsel-Driven 병렬 해시 조인 (분할 버킷 기반 최종 멀티코어 가속) | `PENDING` |
| 기각 | **`PERF-EXEC-VECTORIZED-BATCH-1`** | `Execution` | `Spec-Out` | **P4** | 순수 Columnar Vectorization 전면 재작성 (오버엔지니어링으로 영구 기각) | `SPEC_OUT` |
