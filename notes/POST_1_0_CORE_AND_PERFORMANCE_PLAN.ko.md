# LionSQL 1.0 이후 핵심 모듈 고도화 및 쿼리 성능 가속 통합 마스터 플랜 (Post-1.0 Unified Master Plan)
(`notes/POST_1_0_CORE_AND_PERFORMANCE_PLAN.ko.md`)

> - **문서 식별자**: `PLAN-POST-1.0-UNIFIED-MASTER-1`
> - **문서 상태**: Approved & Sequenced (Post-1.0 SSOT Master Roadmap)
> - **작성일자**: 2026-11-28
> - **목표 마일스톤**: `Post-1.0` (1.0-GA 정식 릴리즈 완료 후 온디맨드 추진)
> - **준수 불변식**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:ZeroAllocation]`, `[RULE:RadicalKISS]`, `[RULE:BoundedBuffers]`, `[RULE:CleanTeardown]`, `[RULE:LockHierarchy]`
> - **통합 배경**: 기존 분산되어 있던 모듈별 고도화 과제(`POST_1_0_CORE_MODULES_REFINEMENT_PLAN`)와 쿼리 성능 가속 4단계 로드맵(`POST_1_0_EXTREME_QUERY_PERFORMANCE_ACCELERATION_PLAN`)의 중복을 완전 제거하고, **안정성 트랙(Track A)**과 **성능 가속 트랙(Track B)**으로 구성된 단일 진실 공급원(SSOT)으로 통합.

---

## 1. 개요 및 2-Track 추진 원칙

LionSQL은 v0.95.0 마일스톤을 거치며 38만 쿼리 SQLLogicTest(SLT) 100% 무결점 통과, 15회차 극한 스펙 퍼징(33만 쿼리 0 결함), TPC-C 30,000+ TPS 달성을 통해 상용급 엔터프라이즈 정합성과 안정성을 입증하였습니다.

10월 말 정립된 핵심 아키텍처 뼈대(T-SQL VDBE VM, 이중 스토리지, 단일 정적 바이너리, Model B 논리 3단 계층)는 이미 견고하게 검증되었으므로, 1.0 릴리즈 이후의 과제는 구조를 변경하는 것이 아니라 **"시스템 리소스 방어벽 강화(Track A)"**와 **"나노초 단위 마이크로 최적화 및 초대형 쿼리 성능 가속(Track B)"**의 2대 트랙으로 질서정연하게 추진합니다.

```mermaid
flowchart TD
    subgraph Master [LionSQL Post-1.0 통합 마스터 플랜]
        direction TB
        subgraph TrackA [Track A: 리소스 방어벽 & 엔진 안정성 (조기 수확)]
            A1["A-1: 세이브포인트 상한선 (Max 128)<br>난이도: 하 | 메모리 누수 방어"]
            A2["A-2: 세션 단절 1.5초 롤백 타임아웃<br>난이도: 하 | 고루틴 잔류 방어"]
            A3["A-3: 준비 구문 캐시 LRU (Max 256)<br>난이도: 하 | 커넥션 풀 메모리 방어"]
            A4["A-4: 윈도우 프레임 스펙 컴파일 차단<br>난이도: 하 | Fail-Closed 사전 방어"]
            A5["A-5: SET XACT_ABORT ON 상태 전이<br>난이도: 중 | Doomed Tx 일원화"]
            A6["A-6: 다중 중첩 상관 서브쿼리 스코프 체인<br>난이도: 중 | 심볼 바인딩 엄밀화"]
            A7["A-7: memengine WAL 자동 회전/절삭<br>난이도: 중 | 디스크 무한 누적 방어"]
        end

        subgraph TrackB [Track B: 스토리지 및 쿼리 성능 가속 (4-Step Pipeline)]
            B1["Step 1: 스토리지 원시 바이트 조기 필터링<br>(PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1)<br>난이도: 하 | 가성비 최고, 150줄 내외 즉시 이득"] --> B2["Step 2: 표현식 바이트코드 평탄화<br>(PERF-EXPR-BYTECODE-FLATTENING-1)<br>난이도: 중 | AST 힙 할당 100% 제거, 0-Alloc"]
            B2 --> B3["Step 3: 16-버킷 Simplified Spill Hash Join<br>(EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1)<br>난이도: 중 | work_mem 초과 OOM 방어 & 버킷 분할 확립"]
            B3 --> B4["Step 4: Morsel-Driven 멀티코어 병렬 조인<br>(PERF-MORSEL-PARALLEL-HASH-JOIN-1)<br>난이도: 상 | 분할 버킷 기반 동시 프로브 & 트리 머지"]
        end

        subgraph AuxB [Track B 보조 최적화 과제]
            B5["B-Aux 1: BoundAST O(1) 정수 슬롯 Volcano 전면 직결"]
            B6["B-Aux 2: WiredTiger CGO 커서 64-Batch 프리페치"]
            B7["B-Aux 3: WiredTiger InsertRow 중간 맵 우회 직접 인코딩"]
            B8["B-Aux 4: 대량 쿼리 결과 32KB 단위 청크 소켓 스트리밍"]
        end
    end
```

---

## 2. 통합 과제 종합 매트릭스 (Summary Matrix)

| 트랙 | 식별자 | 과제명 | 마일스톤 | 난이도 | 영향 범위 | ROI 및 시스템 기대 효과 |
| :---: | :--- | :--- | :---: | :---: | :---: | :--- |
| **A** | **`TX-SAVEPOINT-BOUND-1`** | 세이브포인트 스택 무제한 누적 방어 상한선 가드 | **`v0.96.0` (Fast-Track)** | **하 (★☆☆)** | 트랜잭션 | **코드 10줄**. 세션당 최대 128개 세이브포인트 상한으로 DoS성 힙 남용 원천 방어 (`[RULE:BoundedBuffers]`) |
| **A** | **`TX-SESSION-TIMEOUT-1`** | 세션 비정상 단절 시 1.5초 롤백 타임아웃 강제 | **`v0.96.0` (Fast-Track)** | **하 (★☆☆)** | 세션 수명주기 | **코드 10줄**. 스토리지 I/O 블로킹 시 롤백 세션 고루틴 영구 잔류 방어 (`[RULE:CleanTeardown]`) |
| **A** | **`WIRE-PREP-LRU-1`** | Prepared Statement 세션 캐시 LRU 상한선 (Max 256) | **`v0.94.0` (기완료)** | **하 (★☆☆)** | 와이어 계층 | **완료**. PGWire/TDS 모두 DefaultMaxPreparedPerSession=256 Bounded LRU 적용 완료 |
| **A** | **`VALID-WINDOW-FRAME-1`** | 윈도우 함수 프레임 스펙(RANGE/ROWS) 사전 컴파일 차단 | `Post-1.0` | **하 (★☆☆)** | 플래너 검증기 | **코드 40줄**. 음수 오프셋 및 비스칼라 RANGE 키의 Fail-Closed 사전 차단 |
| **A** | **`TX-XACT-ABORT-STRICT-1`**| `SET XACT_ABORT ON` 모드 전역 Doomed Tx 상태 전이 | `Post-1.0` | **중 (★★☆)** | 세션 / 트랜잭션 | 제약조건 위반 시 전체 트랜잭션 즉시 강제 무효화 (`XACT_STATE = -1`, `25P02`) |
| **A** | **`BINDER-CORR-SUBQ-1`** | 다중 중첩 상관 서브쿼리 정적 렉시컬 스코프 체인화 | `Post-1.0` | **중 (★★☆)** | 플래너 바인더 | 3단계 이상 중첩 서브쿼리의 심볼 바인딩 엄밀화 및 섀도잉 규칙 확립 |
| **A** | **`STORAGE-WAL-PRUNE-1`** | `memengine` WAL 자동 체크포인트 및 로그 회전 데몬 | `Post-1.0` | **중 (★★☆)** | 메모리 스토리지 | 장기 가동 시 디스크 공간 무한 누적 방지 및 구 세그먼트 원자적 절삭 (`[RULE:HandleHygiene]`) |
| **B** | **`PERF-STORAGE-SCAN-1`** | **[Step 1]** 스토리지 원시 바이트 레벨 조기 필터 푸시다운 | `Post-1.0` | **하 (★☆☆)** | 스토리지 코덱 | **가성비 최고 (150줄 내외)**. 불일치 행 전체 역직렬화 스킵으로 Wide Table 스캔 CPU 30~50% 절감 |
| **B** | **`PERF-EXPR-BYTECODE-1`** | **[Step 2]** 수식 표현식 바이트코드 평탄화 및 무할당화 | `Post-1.0` | **중 (★★☆)** | 플래너 / 실행기 | AST 재귀 트리 순회 제거, 단일 `for` 루프 레지스터 연산화로 수식 평가 40~60% 가속 (Zero-Alloc) |
| **B** | **`EXEC-SPILL-HASH-JOIN-1`**| **[Step 3]** 16-버킷 Simplified Spill Hash Join | `Post-1.0` | **중 (★★☆)** | 실행 엔진 | `work_mem` 초과 시 디스크 16버킷 분할로 OOM 크래시 방어 및 병렬 조인 기반 확립 |
| **B** | **`PERF-MORSEL-JOIN-1`** | **[Step 4]** Morsel-Driven 멀티코어 병렬 해시 조인 | `Post-1.0` | **상 (★★★)** | 실행 엔진 | 분할 버킷 기반 멀티코어 동시 프로브 & 트리 리덕션 머지로 초대형 조인 속도 극대화 |
| **B** | **`BINDER-EVOL-PHASE-5`** | `BoundAST` $O(1)$ 정수 슬롯 Volcano 전면 직결 | `Post-1.0` | **중 (★★☆)** | 실행 엔진 | 실행 계층 컬럼명 문자열 맵 검색 및 방어용 `if` 문 100% 영구 제거 |
| **B** | **`PERF-WT-CGO-BATCH-1`** | WiredTiger B-Tree 스캔 CGO 커서 배치 프리페치 | `Post-1.0` | **중 (★★☆)** | 스토리지 CGO | 64개 단위 배치 페치로 CGO 런타임 스위칭 오버헤드 80% 감축 |
| **B** | **`PERF-WT-ROW-DIRECT-1`** | WiredTiger `InsertRow` 중간 맵 우회 직접 인코딩 | `Post-1.0` | **중 (★★☆)** | 스토리지 인코더 | 중간 `map[string]any` 생성 제거 및 V2 바이너리 튜플 1단계 직렬화 |
| **B** | **`WIRE-CHUNK-STREAM-1`** | 대량 조회 결과 32KB 단위 소켓 다이렉트 플러시 | `Post-1.0` | **중 (★★☆)** | 와이어 계층 | 결과셋 전체 메모리 상주 방지 및 버퍼 풀 제로카피 직결 |

---

## 3. Track A: 시스템 리소스 방어벽 & 엔진 안정성 (Quick Wins)

### A-1. 세이브포인트 스택 무제한 누적 방어 (`TX-SAVEPOINT-BOUND-1`, 하 ★☆☆)
- **위치**: `pkg/tx/savepoint.go`
- **설계 지침**:
  - `Savepoint(name string)` 진입 시 세이브포인트 개수 상한선(`MaxSavepointsPerTx = 128`) 검사 도입 (`[RULE:BoundedBuffers]`).
  - 상한선 초과 시 `ErrTooManySavepoints` (Msg 3950) 반환으로 DoS성 세션 힙 메모리 고갈 원천 차단.

### A-2. 세션 단절 시 1.5초 롤백 타임아웃 강제 (`TX-SESSION-TIMEOUT-1`, 하 ★☆☆)
- **위치**: `pkg/engine/session.go` (`Close()` / `Detach()`)
- **설계 지침**:
  - 클라이언트 소켓 단절 시 백그라운드 롤백에 `context.WithTimeout(context.Background(), 1500*time.Millisecond)` 바인딩 (`[RULE:CleanTeardown]`).
  - 스토리지 디스크 I/O 지연 시 세션 정리 고루틴이 백그라운드에 무한 잔류하는 현상 방어.

### A-3. Prepared Statement 세션 캐시 LRU 상한선 (`WIRE-PREP-LRU-1`, 하 ★☆☆)
- **위치**: `pkg/wire/pgwire`, `pkg/wire/tds`
- **설계 지침**:
  - 세션당 준비 구문 맵(`preparedStatements`)의 크기가 256개를 초과하면 가장 오래된 핸들을 제거(Evict)하는 LRU 규칙 적용.
  - 장기 커넥션 풀 환경에서 동적 쿼리 준비 구문 누적으로 인한 메모리 누수 방어.

### A-4. 윈도우 프레임 스펙 컴파일 차단 (`VALID-WINDOW-FRAME-1`, 하 ★☆☆)
- **위치**: `pkg/planner/validator.go`
- **설계 지침**:
  - `ROWS BETWEEN -1 PRECEDING`과 같은 음수 오프셋이나, `RANGE` 절에서 정렬 키가 비스칼라인 경우 실행 전 컴파일 단계에서 `ErrInvalidWindowFrame` Fail-Closed 반환.

### A-5. `SET XACT_ABORT ON` 모드 전역 Doomed Tx 상태 전이 (`TX-XACT-ABORT-STRICT-1`, 중 ★★☆)
- **위치**: `pkg/engine/session.go`, `pkg/tx/manager.go`
- **설계 지침**:
  - `cs.IsXactAbortOn()` 활성화 시, 단 하나의 DML 제약조건 위반이라도 즉시 `TxMgr.SetInError(err)`를 호출하여 트랜잭션 상태를 `XACT_STATE() = -1` (Doomed Tx)로 강제 전이. 후속 쓰기 쿼리를 `SQLSTATE 25P02`로 차단.

### A-6. 다중 중첩 상관 서브쿼리 심볼 렉시컬 스코프 체인화 (`BINDER-CORR-SUBQ-1`, 중 ★★☆)
- **위치**: `pkg/planner/binder.go`
- **설계 지침**:
  - 3단계 이상 중첩된 다단계 서브쿼리의 식별자 바인딩을 위한 정적 렉시컬 스코프 체인 구조 확립.

### A-7. `memengine` WAL 자동 체크포인트 및 로그 회전 데몬 (`STORAGE-WAL-PRUNE-1`, 중 ★★☆)
- **위치**: `pkg/storage/memengine/persistence.go`, `wal.go`
- **설계 지침**:
  - 메모리 스토리지 스냅샷 커밋 완료 후, 이전 LSN에 해당하는 WAL 세그먼트 파일들을 백그라운드에서 안전하게 제거하는 회전 데몬 가동 (`[RULE:HandleHygiene]`).

---

## 4. Track B: 스토리지 및 쿼리 성능 가속 (4-Step Pipeline & Aux)

### 4.1. 4단계 단계적 추진 파이프라인 (The 4-Step Core Pipeline)

#### [Step 1] 스토리지 원시 바이트 레벨 조기 필터 푸시다운 (`PERF-STORAGE-SCAN-1`, 하 ★☆☆)
- **추진 이유**: 가장 구현이 단순하고(100~150줄 내외), 아키텍처 변경 없이 즉각적인 메모리/CPU 절감 효과 달성.
- **핵심 원리**:
  - V2 튜플 헤더의 고정 오프셋을 활용, 전체 행 역직렬화(`FormatRow`) 전에 디스크 버퍼(`rawBytes`)의 필터 컬럼 바이트만 직접 비교(`binary.LittleEndian.Uint32/Uint64`).
  - 조건 불일치 시 긴 가변 컬럼(`VARCHAR`, `TEXT`, `JSON`) 파싱 및 `make([]any, n)` 할당을 100% 스킵.
- **효과**: Wide Table 스캔 시 CPU 디코딩 비용 및 GC 압박 **30~50% 즉각 절감**.

#### [Step 2] 수식 표현식 바이트코드 평탄화 및 제로 얼로케이션 (`PERF-EXPR-BYTECODE-1`, 중 ★★☆)
- **추진 이유**: 쿼리 필터 및 산술식 평가 루프에서 발생하는 임시 구조체 할당과 재귀 트리 순회 오버헤드 소멸.
- **핵심 원리**:
  - WHERE 및 SELECT 수식을 VDBE 스타일의 1차원 선형 명령어 배열(`[]ExprOp`)로 사전 컴파일.
  - 단일 `for` 루프에서 CPU 레지스터 연산으로 직결.
- **효과**: 복합 수식 평가 속도 **40~60% 향상**, Zero-Alloc 달성.

#### [Step 3] 16-버킷 Simplified Spill Hash Join (`EXEC-SPILL-HASH-JOIN-1`, 중 ★★☆)
- **추진 이유**: **병렬 조인보다 반드시 선행되어야 하는 필수 안전망**. 물리 RAM 초과 시 프로세스가 OOM으로 사망하는 한계를 해결하고 워커 분할 기반 마련.
- **핵심 원리**:
  - `work_mem` 초과 시 양측 테이블을 16개 임시 파일로 분할 스트리밍한 뒤 버킷 단위로 순차 매칭.
- **효과**: 수억 건의 초대형 조인도 OOM 크래시 없이 100% 안전하게 완수.

#### [Step 4] Morsel-Driven 멀티코어 병렬 해시 조인 (`PERF-MORSEL-JOIN-1`, 상 ★★★)
- **추진 이유**: 안전성과 분할 구조(Step 3) 위에서 순수한 대규모 조인 '속도 극대화' 달성.
- **핵심 원리**:
  - Step 3의 분할 해시 버킷을 바탕으로, 8~16개 워커 고루틴이 공유 해시맵을 락 없이 동시 프로브하고 워커 로컬 해시맵에 부분 집계 후 트리 리덕션(Tree Reduction) 머지.
- **효과**: 대규모 복합 분석 쿼리 처리량 **멀티코어 비례(3~6배) 폭증**.

---

### 4.2. Track B 보조 최적화 과제 (Auxiliary Optimizations)

#### [B-Aux 1] `BoundAST` $O(1)$ 정수 슬롯 Volcano 전면 직결 (`BINDER-EVOL-PHASE-5`, 중 ★★☆)
- **핵심 원리**: `BoundColumnRef.ColumnIdx`를 Volcano 연산자에 직접 주입하여 런타임 `row.Get(colName)` 및 문자열 맵 검색 완전 제거.

#### [B-Aux 2] WiredTiger B-Tree 스캔 CGO 커서 배치 프리페치 (`PERF-WT-CGO-BATCH-1`, 중 ★★☆)
- **핵심 원리**: 64개 단위로 키/값 포인터 배열을 C에서 Go 버퍼로 한 번에 복사해 와 CGO 런타임 스위칭 오버헤드 80% 감축.

#### [B-Aux 3] WiredTiger `InsertRow` 중간 맵 우회 직접 인코딩 (`PERF-WT-ROW-DIRECT-1`, 중 ★★☆)
- **핵심 원리**: `storage.Row` 슬라이스에서 중간 `map[string]any` 맵 생성을 거치지 않고 V2 바이너리 튜플 버퍼로 1단계 직렬화.

#### [B-Aux 4] 대량 조회 결과 32KB 단위 소켓 다이렉트 플러시 (`WIRE-CHUNK-STREAM-1`, 중 ★★☆)
- **핵심 원리**: 수만 행의 SELECT 결과를 메모리에 모아두지 않고 32KB 프레임 버퍼가 찰 때마다 소켓으로 즉시 플러시하여 서버 메모리 점유 최소화.

---

## 5. 실행 원칙 및 마일스톤 가이드라인

1. **1.0 릴리즈 절대 안정성 수호**:
   - 1.0-GA 정식 릴리즈 전까지는 본 계획의 코드를 병합하지 않고, 현행 v0.95.0의 고정된 안정성과 6대 릴리즈 게이트 신뢰성을 유지합니다.
2. **트랙별 유연한 온디맨드 착수**:
   - **Track A (안정성)**: 간단한 가드레일(A-1, A-2)부터 언제든 부담 없이 수시 배포 가능.
   - **Track B (성능)**: Step 1(원시 바이트 필터)부터 순차적으로 추진하여 안전망(Step 3 Spill)을 확보한 뒤 최종 병렬화(Step 4 Morsel)로 진행.
3. **불변식 및 TDD 엄수**:
   - 모든 과제는 반드시 `[RULE:PipelineVerification]` (Build ➔ Test ➔ Commit) 3-Stage 파이프라인과 회귀 테스트 오라클을 수반하여 적용합니다.
