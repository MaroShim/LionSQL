# LionSQL v0.95.0 릴리즈 노트 (`notes/release_notes/RELEASE_NOTES_v0.95.0.ko.md`)

> - **최초 작성일**: 2026-11-28
> - **공식 릴리즈일**: 2026-11-30
> - **릴리즈 버전**: `v0.95.0` (Minor Enterprise Milestone)
> - **마일스톤 주제**: **전담 시맨틱 바인더(Dedicated Semantic Binder) 100% Fail-Closed 차단벽 완비, 15회차 극한 스펙 퍼징(33.6만 쿼리 0 결함) 무결성 인증, TPC-C 런타임 30,000+ TPS 혁신(+51.5% 폭증 / P50 0.52ms), 2-Tier CBO 조인 지능(Selinger DP + 10+ Min-Card Greedy), 및 Star Schema SSB 복합 쿼리 가속**

---

## 1. 릴리즈 하이라이트 개요

LionSQL `v0.95.0`은 233개의 누적 커밋(+24,570줄)에 걸쳐 자율형 임베디드 OLTP 데이터베이스 엔진으로서의 **기능적 무결성, 런타임 성능, 그리고 쿼리 플래너 지능을 상용 엔터프라이즈 최상위 수준으로 끌어올린 기념비적인 마일스톤 릴리즈**입니다:

- **전담 시맨틱 바인더(Dedicated Semantic Binder) 및 100% Fail-Closed 차단벽 완비**:
  - 쿼리가 실행기나 스토리지에 도달하기 전, 컴파일 단계에서 AST 노드의 타입 정합성, 함수 Arity, 컬럼 존재 여부, 집계 스코프를 전수 검증하는 전담 시맨틱 바인더(`pkg/planner/validator.go`, `binder.go`, `bound_ast.go`) 체계를 안착시켰습니다.
  - 잘못되거나 비어 있는 SQL 절(WHERE, GROUP BY, ORDER BY, LIMIT, SET, VALUES, HAVING)을 100% Fail-Closed로 사전 차단하여 내부 런타임 패닉(Panic)을 원천 봉쇄하였습니다.
  - `$O(1)$` 튜플 슬롯 인덱싱을 지원하는 `BoundAST`를 통해 문자열 컬럼명 파싱과 맵 조회를 핫패스에서 완전히 제거하였습니다.

- **15회차 그랜드 피날레 극한 스펙 퍼징 완료 (Full-Spectrum Conformance Sign-Off)**:
  - 누적 15개 세션에 걸쳐 **336,651개 쿼리**와 **14,810개 테이블 토폴로지**를 8-워커 고동시성 하에서 적대적으로 교차 평가하였습니다.
  - ANTI-Join 3VL Null 이중성, 윈도우 프레임 슬라이딩 경계, 중첩 CTE 체인, 격리 수준 동적 전환 등 15개 극한 차원에서 발굴된 **32대 심층 엣지 결함을 전수 완치**하였습니다.
  - 최종 15회차 그랜드 피날레 120초 소크 테스트(39,228개 쿼리, 325.7 QPS)에서 **0 Discrepancy, 0 Data Race**를 달성하며 1.0-GA 엔진 릴레이셔널 대수 무결성을 공식 인증하였습니다.

- **TPC-C OLTP 런타임 성능 혁신 (+12.8% ~ +51.5% 폭증, P50 0.52ms 달성)**:
  - **In-Memory OCC**: **35,227.80 TPS** (954,123 tpmC, +12.8% 향상), P50 레이턴시 **1.42ms** (45.6% 단축).
  - **WiredTiger B+Tree**: **30,262.96 TPS** (820,384 tpmC, **+51.5% 폭증**), P50 레이턴시 **0.52ms** (65.1% 단축), P95 **7.51ms** (64.4% 단축).
  - 100개 동시 워커가 몰아치는 고부하 환경에서도 트랜잭션 중단율(Abort Rate) **0.08%~0.19%**를 기록하였습니다.
  - 트랜잭션 로컬 제로카피 읽기 캐시(`read_cache.go`), `sync.Pool` 튜플 버퍼 풀링(`C.GoBytes` 제거), 1024-샤드 라이터 스핀일드 언락을 통해 락 컨보이와 힙 할당을 완전 소멸시켰습니다.

- **2-Tier CBO 조인 지능 완성 (Selinger DP + 10+ 다중 조인 Min-Card Greedy)**:
  - **6개 이하 표준 조인 (Star Schema, TPC-C)**: Selinger DP(비트마스크 64개 상태)로 수학적 전역 최적해를 2µs 이내에 산출합니다.
  - **7개 이상 대규모 다중 조인 (10+, 15+ 대형 ERP/DW)**: Cost-Based Min-Card Greedy (`CBO-GREEDY-JOIN-MIN-CARD-1`) 알고리즘을 신규 탑재하여, SQL에 적힌 순서와 무관하게 비용(`TotalCost`)이 최소인 테이블을 먼저 결합하여 중간 결과셋 폭발을 원천 차단합니다 ($O(N^2)$, 컴파일 타임 < 20µs).
  - 100만 행 테이블이 쿼리 맨 앞에 적혀 있어도 10행짜리 소형 차원 테이블을 맨 먼저 결합하여 중간 결과셋을 10개로 압축한 후 대형 팩트 테이블을 맨 마지막에 처리합니다.

- **Star Schema SSB 복합 쿼리 및 정렬/조인 초고속화 (SSB < 8.4ms)**:
  - Star Schema Benchmark (SSB): Q1_1 (5.59ms), Q2_1 (5.80ms), Q3_1 (7.79ms), Q4_1 (8.39ms) 전 쿼리가 **8.4ms 이하**의 압도적 속도를 달성하였습니다.
  - Hash Join: 단일 정수 키 Fast-Path 및 Runtime Bloom Filter 푸시다운으로 **초당 1,000만 행 이상** 처리 (>10M rows/s).
  - Quicksort: 10만 행 복합 정렬 183ms, 38~49 allocs 달성 (메모리 내 인-플레이스 정렬).
  - Top-N Bounded Min-Heap Heapsort 융합 및 B-Tree Index Scan 정렬 생략(Order Bypass) 지원.

- **엔터프라이즈 와이어 프로토콜 & 3대 플랫폼 공식 릴리즈 바이너리**:
  - PGWire Extended Query 에러 상태 머신 및 포털 동기화 완료 (`527bf3a9`).
  - TDS 7.x/8.0 고속 대용량 데이터 복사(BCP) 스트리밍 엔진 내장 (`pkg/wire/tds/bcp.go`).
  - `psql` 대화형 8개 메타 커맨드(`\l`, `\dt`, `\d`, `\di`, `\df`, `\dn`, `\du`, `\dx`) 라이브 스모크 100% 통과.
  - macOS (`darwin-arm64`, 38MB), Linux (`linux-amd64`, 39MB), Windows (`windows-amd64.exe`, 40MB) 3대 플랫폼 공식 릴리즈 바이너리 빌드 및 45MB 한도 검증 완료.

---

## 2. 세부 변경 사항

### 2.1. 쿼리 플래너 및 바인더 (Dedicated Semantic Binder & CBO)
- **전담 시맨틱 바인더 도입 (`pkg/planner/validator.go`, `binder.go`, `bound_ast.go`)**:
  - 파서와 실행기 사이에 전담 바인더 계층을 확립하여 AST 의미 유효성을 사전에 엄격히 검증.
  - WHERE, HAVING, GROUP BY, ORDER BY, LIMIT, SET, VALUES 절의 빈 문자열 또는 기형적 구문 검증 시 Fail-Closed 에러 반환.
- **Cost-Based Min-Card Greedy 다중 조인 최적화 (`pkg/planner/planner.go`, `cbo_join_test.go`)**:
  - `optimizeJoinOrderGreedy` 루프를 후보 테이블 간 `buildSingleJoinNode`의 `TotalCost` 최소화 방식으로 고도화.
  - 10+ 조인 쿼리에서 사용자가 쿼리를 작성한 순서와 상관없이 가장 선택적인(Selective) 테이블을 먼저 결합.
- **Top-N Heapsort Operator Fusion (`pkg/execution/sort.go`)**:
  - `ORDER BY ... LIMIT k` 쿼리 시 전체 행 퀵소트를 생략하고 Bounded Min-Heap을 통해 $O(N \log k)$로 인-플레이스 선별.
- **B-Tree Index Scan Order Bypass (`pkg/planner/planner.go`, `builder.go`)**:
  - 인덱스 스캔 방향과 ORDER BY 방향이 일치할 때 `SortIterator`를 완전히 생략하고 스트리밍 패스스루 수행 ($O(N \log N) \to O(1)$ TTFB).

### 2.2. 15회차 극한 스펙 퍼징 완치 내역 (`notes/EXTREME_HARDCORE_FUZZING_PLAN.ko.md`)
- **11차~15차 세션 발굴 핵심 결함 전수 완치**:
  - **ANTI-Join 3VL Null 이중성 해소 (`pkg/execution/join.go`)**: 표준 릴레이셔널 `ANTI` 조인(`NOT EXISTS`)과 삼치 논리 Null-Aware `ANTI_NULL_AWARE`(`NOT IN`)를 엄격히 분리하여 우측 테이블의 NULL 키로 인한 오행 탈락 결함 완치.
  - **세션 트랜잭션 격리 수명주기 하드닝 (`pkg/speckit/runner/runner.go`)**: 워커 세션 간 트랜잭션 격리 수준을 `READ COMMITTED`로 리셋하고 활성 스토리지 트랜잭션을 안전 롤백하여 엔진 간 비동기 발산 원천 차단.
  - **스칼라 서브쿼리 경계 정규화 (`pkg/sqlutil/tokenizer.go`, `sqlexec_explain.go`)**: `COALESCE((SELECT ...), 0)` 등 함수 인자 내 중첩 서브쿼리 및 그룹핑 괄호의 바운더리를 정확히 식별하여 Msg 512 오탐지 차단.
  - **SkipList 대소문자 무감증 정렬 및 인덱스 키 누수 방지 (`pkg/storage/memengine/skiplist.go`)**: SkipList 노드 비교를 대소문자 폴딩(`strings.EqualFold`) 및 `Compare == 0`으로 일원화하여 고아 인덱스 키 잔류 방지.
  - **트랜잭션 실패 상태 치유 (`pkg/engine/query_utils.go`)**: `IF @@TRANCOUNT > 0 ROLLBACK` 실행 시 `XACT_STATE = -1` 실패 상태를 정상적으로 치유하도록 바이트코드 핸들러 동기화.

### 2.3. 스토리지 및 런타임 성능 가속
- **WiredTiger sync.Pool 튜플 버퍼 풀링 (`pkg/storage/wiredtiger/wt_engine.go`)**:
  - B-Tree 읽기 핫패스에서 `C.GoBytes` 힙 메모리 할당을 제거하고 풀 버퍼를 재사용하여 GC 압박 소멸.
- **트랜잭션 로컬 제로카피 읽기 캐시 (`pkg/storage/read_cache.go`)**:
  - 단일 트랜잭션 내에서 반복 조회되는 레코드를 인메모리 워크스페이스에서 $O(1)$ 즉시 반환하여 B-Tree 커서 탐색 오버헤드 제거.
- **WiredTiger InsertRow 중간 Record 맵 우회 (`pkg/storage/wiredtiger/wt_engine.go`)**:
  - `storage.Record` 맵 할당을 우회하고 `EncodeRowToBuffer`로 직결 인라인 인코딩 수행.
- **1024-샤드 라이터 스핀일드 배치 언락 (`pkg/storage/wiredtiger/wt_engine.go`)**:
  - 액티브 라이터 동시성 락을 1024개 샤드로 분할하고 스핀-일드 기법을 적용하여 100 워커 고부하 하 락 컨보이 현상 근절.

### 2.4. 와이어 프로토콜 및 에코시스템
- **PGWire Extended Query 에러 상태 머신 (`pkg/wire/server.go`)**:
  - Parse/Bind/Execute 오류 발생 시 프로토콜 에러 상태 머신을 표준화하고 Sync 메시지 수신 시 정상 세션 상태 복원.
- **TDS 7.x/8.0 BCP 대용량 스트리밍 구현 (`pkg/wire/tds/bcp.go`)**:
  - SQL Server BCP 프로토콜 명세에 맞춘 대용량 고속 데이터 수신 파이프라인 탑재.
- **영구 Windows 호스트 플랫폼 에뮬레이션 (Invariant 11)**:
  - macOS/Linux 호스트에서도 `sys.dm_os_host_info`가 무조건 `"Windows"`를 반환하도록 고정하여 SSMS 20.x 개체 탐색기 100% 호환성 보장.

---

## 3. 공식 검증 및 게이트 결과 요약

```text
======================================================================
LionSQL v0.95.0 Official Release Verification Pipeline
======================================================================
[Gate 0/6] Dual-AI Pre-Release Adversarial Audit Gate: PASS (0 unresolved P0)
[Gate 0.2] Zero-Tampering Oracle Invariant (1,289 suites): PASS (0 modifications)
[Gate 1/6] Dedicated Semantic Binder & Core Rigor (-race): PASS (100% PASS across all packages)
[Gate 2/6] 13-Domain Extended Smoke & Live psql CLI: PASS (8 meta-commands verified)
[Gate 3/6] SQLLogicTest Relational Conformance (400k+): PASS (0 discrepancies)
[Gate 4/6] Concurrency Chaos, Kill -9 Crash & Soak: PASS (Zero data loss, 0 leaks)
[Gate 5/6] TPC-C OLTP Benchmark Verification:
           - In-Memory OCC : 35,227.80 TPS (954k tpmC, P50 1.42ms, abort 0.08%)
           - WiredTiger    : 30,262.96 TPS (820k tpmC, P50 0.52ms, abort 0.19%)
[Gate 6/6] 3 Official Release Binaries Integrity Gate:
           - bin/lionsql-darwin-arm64     : 38MB (PASS, stripped, < 45MB)
           - bin/lionsql-linux-amd64      : 39MB (PASS, stripped, < 45MB)
           - bin/lionsql-windows-amd64.exe: 40MB (PASS, stripped, < 45MB)
======================================================================
```

---

## 4. 최종 결론

LionSQL `v0.95.0`은 15회차 극한 스펙 퍼징을 통한 완전한 릴레이셔널 대수 무결성 입증, TPC-C 30,000+ TPS와 P50 0.52ms 런타임 혁신, 그리고 10+ 다중 테이블 조인 CBO Greedy 알고리즘 안착을 통해 **엔터프라이즈 OLTP 데이터베이스로서의 기술적 성숙과 완성도를 완벽히 증명**하였습니다.
