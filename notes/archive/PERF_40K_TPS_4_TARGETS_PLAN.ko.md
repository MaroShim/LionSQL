# LionSQL 40k~50k TPS 가속 4대 핵심 병목 제거 계획서 (`PERF_40K_TPS_4_TARGETS_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **상태**: 구현 완료 및 검증됨 (Completed & Verified)  
> **과제 식별 코드**: `PERF-40K-TPS-4-TARGETS-1`  
> **관련 규칙**: `[RULE:ZeroAllocation]`, `[RULE:LatencyBudget]`, `[RULE:RadicalKISS]`, `[RULE:PlanPersistence]`

---

## 1. 프로파일 진단 요약 (`/tmp/prof.txt`)

| 순위 | 대상 | 프로파일 비중 | 근본 원인 |
|---:|---|---:|---|
| **1** | `PGWire resolveColumnOIDs` (`pkg/wire/server.go:2683`) | **agg CPU 10.6%** | `TargetTables` 미스(예: `SUM`, `COUNT`, 별칭, 연산식) 시마다 `s.engine.ListTables()` 호출로 전체 스키마 딥 클론 |
| **2** | `sqlutil.scanKeyword` (`pkg/sqlutil/tokenizer.go:1020`) | **agg 할당 17.3%**, CPU 6~9% | 매 호출마다 `strings.Fields(keyword)`로 힙 슬라이스 할당 |
| **3** | 조인 PK/인덱스 Seek 푸시다운 (`pkg/planner` / `pkg/execution`) | **join CPU 30%+** | `WHERE t.tid = :tid` 등가 필터가 있어도 `SeqScan + Filter + HashJoin`으로 전 테이블 스캔 및 해시 빌드 |
| **4** | 스캔/집계 루프 per-row / per-query 할당 | `NewColumnIndexMap` **11.4%**, `FormatRow` **9.2%**, `RawTupleBuffer` **10.9%** | `mallocgc` 24.1% 유발 |

---

## 2. 단계별 구현 계획

### Phase 1: `sqlutil.scanKeyword` 제로 할당화 (할당 -17.3%, CPU -6~9%)
- **대상 파일**: `pkg/sqlutil/tokenizer.go`
- **설계**:
  - `strings.Fields(keyword)` 제거: 단일 단어 fast-path(`strings.IndexByte(keyword, ' ') == -1`) 및 다중 단어 스택 버퍼(`[4]string`, `strings.Fields` 대체 인덱스 스캐너) 적용.
  - `firstOnly == true`인 `ContainsKeyword` / `FindTopLevelKeyword` 경로에서 불필요한 `[]int` 슬라이스 할당까지 제거하는 `scanKeywordFirst(s, keyword, allowInsideParens) int` 내부 헬퍼 분리.
  - `AllocsPerRun == 0` 단위 테스트 가드 추가 (`pkg/sqlutil/tokenizer_test.go`).

### Phase 2: `PGWire resolveColumnOIDs`의 `ListTables()` 제거 (agg CPU -10.6%)
- **대상 파일**: `pkg/wire/server.go` (`resolveColumnOIDs`, lines 2649-2732)
- **설계**:
  - `qc.TargetTables`로 이미 쿼리 대상 테이블 스키마(`tables`)를 조회한 상태에서, 계산식/집계/별칭 컬럼(`SUM(...)`, `COUNT(...)`, 리터럴 등) 때문에 `oid == 0`일 때 **`s.engine.ListTables()` 전체 스캔 폴백을 호출하지 않음**.
  - 대신 `COUNT` / 시스템 카탈로그 고정 OID / `sampleRow != nil` (`inferPgOID`)를 먼저 적용하고, `tables`가 비어 있고 `sampleRow == nil`인 극히 예외적인 경우에만 최소한으로 제한.
  - `TestResolveColumnOIDs_ZeroListTablesFallback` 회귀 테스트 추가.

### Phase 3: 조인 PK/인덱스 등가 조건 Seek 푸시다운 (join CPU 30%+ 절감)
- **대상 파일**: `pkg/planner/` (`BuildMultiJoinPlanWithStats` 등), `pkg/execution/join.go`
- **설계**:
  - `SELECT ... FROM t1 JOIN t2 ON ... WHERE t1.pk = <val>` 또는 `WHERE t2.idx_col = <val>`처럼 조인 입력 테이블에 PK/인덱스 등가 조건이 있을 때, `SeqScanIterator + FilterIterator` 대신 **`IndexSeek` / `PKPointGet` 스캔 노드로 직접 하향 푸시다운** (특히 `pgbench` 규모 소형/중형 조인에서 100행 전체 스캔 + 해시 테이블 빌드 제거).
  - 조인 순서/결과 동등성 회귀 테스트 추가.

### Phase 4: 스캔/집계 루프 Per-Row / Per-Query 힙 할당 제거 (`mallocgc` 절반 이하 감축)
- **대상 파일**: `pkg/execution/` (`NewColumnIndexMap`, `FormatRowWithSelectedCols`), `pkg/storage/` (`RawTupleBuffer`)
- **설계**:
  1. `NewColumnIndexMap`: 쿼리 단위 스키마 1회 해석 또는 슬라이스 기반 O(1) 슬롯 인덱스 캐싱으로 per-row/per-scan 맵 할당 제거.
  2. `FormatRowWithSelectedCols`: 결과 슬라이스/맵 사전 용량 지정 및 불필요한 중간 복사 제거.
  3. `RawTupleBuffer`: `sync.Pool` 기반 버퍼 재사용으로 `mallocgc` 대폭 절감.

---

## 3. 검증 및 목표
- 각 Phase 완료 시마다:
  - `go test -race -tags wiredtiger` 해당 패키지 통과
  - `go test -bench=. -benchmem` 전후 `ns/op` 및 `allocs/op` 실측 비교 기록
- 최종 `pgbench` / `BenchmarkPKLookupBypass` / 조인·집계 벤치마크에서 **2배(40k~50k TPS)** 수준 처리량 및 `mallocgc` 절반 이하 감축 달성 확인.
