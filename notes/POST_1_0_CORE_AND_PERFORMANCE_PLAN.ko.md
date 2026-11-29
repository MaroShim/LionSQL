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
            A6["A-6: 다중 중첩 상관 서브쿼리 스코프 체인<br><b>[Spec-Out / 기각]</b>"]
            A7["A-7: memengine WAL 자동 회전/절삭<br>난이도: 중 | 디스크 무한 누적 방어"]
        end

        subgraph TrackB [Track B: 스토리지 및 쿼리 성능 가속 (4-Step Pipeline)]
            B1["Step 1: 스토리지 원시 바이트 조기 필터링<br>(PERF-STORAGE-SCAN-FILTER-BYTE-FUSION-1)<br>난이도: 하 | 가성비 최고, 150줄 내외 즉시 이득"] --> B2["Step 2: 표현식 바이트코드 평탄화<br><b>[Spec-Out / 기각]</b>"]
            B2 -.-> B2_Alt["Step 2-Alt: FilterIterator Open() AST 슬롯 사전 캐싱<br>(PERF-FILTER-AST-SLOT-BIND-1)"]
            B2 -.-> B3["Step 3: 16-버킷 Simplified Spill Hash Join<br>(EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1)<br>난이도: 중 | OOM 크래시 방어용 안전망"]
            B3 -.-> B4["Step 4: Morsel-Driven 멀티코어 병렬 조인<br><b>[Spec-Out / 기각]</b>"]
        end

        subgraph AuxB [Track B 보조 최적화 과제]
            B5["B-Aux 1: BoundAST O(1) 정수 슬롯 Volcano 전면 직결<br><b>[Spec-Out / 기각]</b>"]
            B5_Alt["B-Aux 1-Alt: Project & Window 연산자 Open() 슬롯 사전 캐싱<br>(PERF-PROJ-WINDOW-SLOT-RESOLVE-1)"]
            B6["B-Aux 2: WiredTiger CGO 커서 64-Batch 프리페치<br><b>[Spec-Out / 기각]</b>"]
            B7["B-Aux 3: WiredTiger InsertRow 중간 맵 우회 직접 인코딩"]
            B8["B-Aux 4: 대량 쿼리 결과 32KB 단위 청크 소켓 스트리밍"]
        end
    end
```

---

## 2. 통합 과제 종합 매트릭스 (Summary Matrix)

| 트랙 | 식별자 | 과제명 | 마일스톤 / 상태 | 난이도 | 영향 범위 | ROI 및 시스템 기대 효과 |
| :---: | :--- | :--- | :---: | :---: | :---: | :--- |
| **A** | **`TX-SAVEPOINT-BOUND-1`** | 세이브포인트 스택 무제한 누적 방어 상한선 가드 | **`v0.95.0` (기완료)** | **하 (★☆☆)** | 트랜잭션 | **완료 (10줄)**. 세션당 최대 128개 세이브포인트 상한으로 DoS성 힙 남용 원천 방어 (`[RULE:BoundedBuffers]`) |
| **A** | **`TX-SESSION-TIMEOUT-1`** | 세션 비정상 단절 시 1.5초 롤백 타임아웃 강제 | **`v0.95.0` (기완료)** | **하 (★☆☆)** | 세션 수명주기 | **완료 (10줄)**. 스토리지 I/O 블로킹 시 롤백 세션 고루틴 영구 잔류 방어 (`[RULE:CleanTeardown]`) |
| **A** | **`WIRE-PREP-LRU-1`** | Prepared Statement 세션 캐시 LRU 상한선 (Max 256) | **`v0.94.0` (기완료)** | **하 (★☆☆)** | 와이어 계층 | **완료**. PGWire/TDS 모두 DefaultMaxPreparedPerSession=256 Bounded LRU 적용 완료 |
| **A** | **`VALID-WINDOW-FRAME-1`** | 윈도우 함수 프레임 스펙(RANGE/ROWS) 사전 컴파일 차단 | `Post-1.0` | **하 (★☆☆)** | 플래너 검증기 | **코드 40줄**. 음수 오프셋 및 비스칼라 RANGE 키의 Fail-Closed 사전 차단 |
| **A** | **`TX-XACT-ABORT-STRICT-1`**| `SET XACT_ABORT ON` 모드 전역 Doomed Tx 상태 전이 | `Post-1.0` | **중 (★★☆)** | 세션 / 트랜잭션 | 제약조건 위반 시 전체 트랜잭션 즉시 강제 무효화 (`XACT_STATE = -1`, `25P02`) |
| **A** | **`BINDER-CORR-SUBQ-1`** | 다중 중첩 상관 서브쿼리 정적 렉시컬 스코프 체인화 | **`Spec-Out` (기각)** | **중 (★★☆)** | 플래너 바인더 | 3단계 이상 중첩 서브쿼리의 심볼 바인딩 엄밀화 및 섀도잉 규칙 확립 |
| **A** | **`STORAGE-WAL-PRUNE-1`** | `memengine` WAL 자동 체크포인트 및 로그 회전 데몬 | `Post-1.0` | **중 (★★☆)** | 메모리 스토리지 | 장기 가동 시 디스크 공간 무한 누적 방지 및 구 세그먼트 원자적 절삭 (`[RULE:HandleHygiene]`) |
| **B** | **`PERF-STORAGE-SCAN-1`** | **[Step 1]** 스토리지 원시 바이트 레벨 조기 필터 푸시다운 | `Post-1.0` | **하 (★☆☆)** | 스토리지 코덱 | **가성비 최고 (150줄 내외)**. 불일치 행 전체 역직렬화 스킵으로 Wide Table 스캔 CPU 30~50% 절감 |
| **B** | **`PERF-EXPR-BYTECODE-1`** | **[Step 2]** 수식 표현식 바이트코드 평탄화 및 무할당화 | **`Spec-Out` (기각)** | **중 (★★☆)** | 플래너 / 실행기 | 미니 VM 중복 옥상옥으로 기각, 국소 캐싱(`Step 2-Alt`)으로 대체 |
| **B** | **`PERF-FILTER-AST-SLOT-BIND-1`** | **[Step 2-Alt]** FilterIterator Open() AST 리프 슬롯 캐싱 | `Post-1.0` | **하 (★☆☆)** | 실행 엔진 | **코드 30줄**. FilterIterator.Open() 시점 AST 리프 치환으로 필터 조건 내 문자열 검색 0회 및 GetIdx() 직결 |
| **B** | **`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`**| **[Step 3]** 16-버킷 Simplified Spill Hash Join | `Post-1.0` | **중 (★★☆)** | 실행 엔진 | **OOM 방어벽**. `work_mem` 초과 시 디스크 16버킷 분할로 프로세스 사망 방지 및 안전 완료 보장 |
| **B** | **`PERF-MORSEL-JOIN-1`** | **[Step 4]** Morsel-Driven 멀티코어 병렬 해시 조인 | **`Spec-Out` (기각)** | **상 (★★★)** | 실행 엔진 | 분할 버킷 기반 멀티코어 동시 프로브 & 트리 리덕션 머지로 초대형 조인 속도 극대화 |
| **B** | **`BINDER-EVOL-PHASE-5`** | **[B-Aux 1]** `BoundAST` $O(1)$ 정수 슬롯 Volcano 전면 직결 | **`Spec-Out` (기각)** | **중 (★★☆)** | 실행 엔진 | 기구현 핫패스 중복 및 고위험 전면 재작성 기각, 국소 캐싱(`B-Aux 1-Alt`)으로 대체 |
| **B** | **`PERF-PROJ-WINDOW-SLOT-RESOLVE-1`** | **[B-Aux 1-Alt]** Project & Window 연산자 Open() 슬롯 사전 캐싱 | `Post-1.0` | **하 (★☆☆)** | 실행 엔진 | **코드 15줄**. 잔여 2개 연산자의 Open() 정수 슬롯 1회 캐싱으로 Volcano 문자열 검색 99% 소멸 |
| **B** | **`PERF-WT-CGO-BATCH-1`** | WiredTiger B-Tree 스캔 CGO 커서 배치 프리페치 | **`Spec-Out` (기각)** | **중 (★★☆)** | 스토리지 CGO | 64개 단위 배치 페치로 CGO 런타임 스위칭 오버헤드 80% 감축 |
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
- **위치**: `pkg/engine/session.go`, `pkg/tx/manager.go`, `pkg/proc/runtime/`
- **설계 지침**:
  - `cs.IsXactAbortOn()` 활성화 시, 단 하나의 DML 제약조건 위반이라도 즉시 `TxMgr.SetInError(err)`를 호출하여 트랜잭션 상태를 `XACT_STATE() = -1` (Doomed Tx)로 강제 전이. 후속 쓰기 쿼리를 `SQLSTATE 25P02`로 차단.
  - T-SQL `TRY...CATCH` 블록 내 예외 포착 시 `XACT_ABORT ON` 모드에서는 CATCH 블록 내에서도 `XACT_STATE() = -1`로 고정하여 커밋을 원천 차단하고 오직 롤백만 허용.
  - *(참고: 세션 맵 참조 제거 및 `pkg/tx` 1급 시민화는 `v0.95.0`에서 `REFAC-TX-XACT-ABORT-FIRST-CLASS-1`로 선반영 완료됨)*

### A-6. 다중 중첩 상관 서브쿼리 심볼 렉시컬 스코프 체인화 (`BINDER-CORR-SUBQ-1`, 중 ★★☆) — [Spec-Out]
- **판정**: **영구 기각 (Spec-Out)**
- **기각 사유 (`[RULE:RadicalKISS]`, YAGNI)**: 실무 OLTP 환경의 상관 서브쿼리는 99.9%가 1단계 부모 참조입니다. 3단계 이상의 학술적/희귀 쿼리를 지원하기 위해 바인더에 프로그래밍 언어 컴파일러 수준의 복잡한 정적 렉시컬 심볼 테이블 체인을 구현하는 것은 복잡도 대비 실익이 전혀 없는 과잉 설계이므로 기각합니다. 현행 단일 스코프 바인딩을 유지합니다.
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

#### [Step 2] 수식 표현식 바이트코드 평탄화 및 제로 얼로케이션 (`PERF-EXPR-BYTECODE-1`, 중 ★★☆) — [Spec-Out]
- **판정**: **영구 기각 (Spec-Out, 국소 캐싱 대체)**
- **기각 사유 (`[RULE:RadicalKISS]`, 옥상옥 방지)**: LionSQL에는 이미 Sybase/MSSQL 30년 계보의 완성된 SQLite VDBE 스타일 레지스터 VM(`pkg/proc/runtime`)이 탑재되어 있습니다. 일반 수식을 위해 별도의 `[]ExprOp` 바이트코드 컴파일러와 VM을 새로 구축하는 것은 엔진 내 옥상옥(미니 VM 중복 구현)입니다. 수식 평가 가속이 필요할 경우 별도 VM을 파지 않고 기존 VDBE VM 컴파일러로 단일화하는 원칙을 수호합니다.
- **추진 이유**: 쿼리 필터 및 산술식 평가 루프에서 발생하는 임시 구조체 할당과 재귀 트리 순회 오버헤드 소멸.
- **핵심 원리**:
  - WHERE 및 SELECT 수식을 VDBE 스타일의 1차원 선형 명령어 배열(`[]ExprOp`)로 사전 컴파일.
  - 단일 `for` 루프에서 CPU 레지스터 연산으로 직결.
- **효과**: 복합 수식 평가 속도 **40~60% 향상**, Zero-Alloc 달성.

#### [Step 2-Alt] FilterIterator Open() 시점 AST 리프 컬럼 정수 슬롯 인플레이스 캐싱 (`PERF-FILTER-AST-SLOT-BIND-1`, 하 ★☆☆)
- **추진 이유**: 거대한 미니 VM(바이트코드 평탄화) 구축을 배제하고, `Open()` 시점의 1회 AST 리프 노드 치환만으로 `FilterIterator`의 런타임 문자열 해시맵 검색을 영구 소멸 (코드 30줄 내외).
- **핵심 원리**:
  - `FilterIterator.Open()` 시점에 조건식 AST 트리를 1회 순회(`proc.WalkExpr`).
  - 리프 노드인 `*proc.ColumnRefExpr`를 만났을 때 자식의 `ColIndexMap`에서 인덱스(`idx`)를 찾아 `*planner.BoundColumnRef{TupleSlot: idx}`로 제자리 치환(In-place Rewrite).
  - 런타임 `Next()` 평가 시 이미 구현되어 있는 `BoundColumnRef` 분기(`pkg/execution/eval.go:101-105`)를 타면서 `t.GetIdx(slot)`로 해시맵 검색 없이 $O(1)$ 즉시 직결.
- **효과**: 아키텍처 대수술 없이 극소 변경만으로 복합 조인/HAVING 필터 평가 레이턴시 가속.

#### [Step 3] 16-버킷 Simplified Spill Hash Join (`EXEC-SIMPLIFIED-SPILL-HASH-JOIN-1`, 중 ★★☆)
- **위상**: **Post-1.0 안전망 후보 (OOM 크래시 방어벽으로 재지정)**
- **재지정 사유 (`[RULE:BoundedBuffers]`, `[RULE:CleanTeardown]`)**: 당초 순수 OLAP 가속 목적으로는 과잉 엔지니어링으로 보아 기각되었으나, 실무 운영 중 초대형 조인 쿼리 발생 시 **전체 DB 프로세스가 OOM으로 비정상 종료(`kill -9`)되는 치명적 중단을 방어하는 Fail-Safe 안전망**으로서의 가치를 인정하여 Post-1.0 안전 과제로 후보 복원합니다.
- **추진 이유**: 속도 극대화가 아닌 **프로세스 생존 및 서비스 연속성 보장**. 가용 RAM 초과 시에도 쿼리가 중단되지 않고 디스크 16버킷을 통해 안전하게 끝까지 완수되도록 보장 ([`notes/plans/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md`](notes/plans/SIMPLIFIED_SPILL_HASH_JOIN_PLAN.ko.md)).
- **핵심 원리**:
  - `work_mem`(기본 64MB) 초과 시 양측 테이블의 튜플을 해시 하위 4비트(`0~15`) 기준으로 16개 임시 파일로 분할 스트리밍 (`<datadir>/tmp_spill/`).
  - 버킷 단위로 순차 로드하여 매칭 후 즉시 임시 파일을 원자적으로 제거 (`defer` + `sync.Once`).
- **효과**: 예상치 못한 초대형 결합 쿼리 유입 시에도 프로세스 크래시 없이 100% 안전하게 실행 완료.

#### [Step 4] Morsel-Driven 멀티코어 병렬 해시 조인 (`PERF-MORSEL-JOIN-1`, 상 ★★★) — [Spec-Out]
- **판정**: **영구 기각 (Spec-Out)**
- **기각 사유 (DuckDB/Umbra 흉내내기 배제, `[RULE:RadicalKISS]`)**: Morsel-Driven 멀티코어 병렬 실행은 순수 OLAP 전용 엔진의 상징적 고난도 기술이며, 수만 줄의 워크 스틸링 스케줄러와 스레드 동기화 복잡도를 요구합니다. 이미 LionSQL은 2-Tier CBO 플래너와 인덱스 스캔을 통해 TPC-C 및 Star Schema SSB 분석 쿼리를 8ms 이내에 처리하고 있으므로, OLTP 엔진에 불필요한 과잉 분산 엔진을 추가하지 않습니다.
- **추진 이유**: 안전성과 분할 구조(Step 3) 위에서 순수한 대규모 조인 '속도 극대화' 달성.
- **핵심 원리**:
  - Step 3의 분할 해시 버킷을 바탕으로, 8~16개 워커 고루틴이 공유 해시맵을 락 없이 동시 프로브하고 워커 로컬 해시맵에 부분 집계 후 트리 리덕션(Tree Reduction) 머지.
- **효과**: 대규모 복합 분석 쿼리 처리량 **멀티코어 비례(3~6배) 폭증**.

---

### 4.2. Track B 보조 최적화 과제 (Auxiliary Optimizations)

#### [B-Aux 1] `BoundAST` $O(1)$ 정수 슬롯 Volcano 전면 직결 (`BINDER-EVOL-PHASE-5`, 중 ★★☆) — [Spec-Out]
- **판정**: **영구 기각 (Spec-Out, 국소 캐싱 대체)**
- **기각 사유 (`[RULE:RadicalKISS]`, 기구현 핫패스 중복)**: 핵심 핫패스 3대 연산자(`HashJoin`, `Aggregate`, `Sort`)는 이미 `Open()` 시점의 `resolveColIndex`를 통해 $O(1)$ 정수 슬롯(`GetIdx`)으로 가동 중이며(`PERF-HOTPATH-TRIO-SLOT-ACCELERATION-1`), 단순 쿼리는 VDBE VM이 전담하고 있습니다. 수천 줄의 Volcano 연산자 인터페이스 전체를 뜯어고치는 전면 재작성은 복잡도 증가 및 슬롯 오프셋 계산 오류로 인한 데이터 오염 위험 대비 실익이 극히 미미하므로 기각하고, 실속형 국소 캐싱(`PERF-PROJ-WINDOW-SLOT-RESOLVE-1`)으로 대체합니다.
- **핵심 원리**: `BoundColumnRef.ColumnIdx`를 Volcano 연산자에 직접 주입하여 런타임 `row.Get(colName)` 및 문자열 맵 검색 완전 제거.

#### [B-Aux 1-Alt] ProjectIterator & WindowIterator Open() 정수 슬롯 사전 캐싱 (`PERF-PROJ-WINDOW-SLOT-RESOLVE-1`, 하 ★☆☆)
- **추진 이유**: 전면 재작성을 배제하고, `HashJoin`/`Sort`의 성공적인 국소 캐싱 패턴을 아직 미적용된 잔여 2개 연산자에 적용하여 Volcano의 모든 문자열 해시 검색을 99% 영구 소멸 (코드 15줄 내외).
- **핵심 원리**:
  - `ProjectIterator.Open()` 시점에 프로젝션 표현식의 컬럼 인덱스(`srcIdx`)를 사전 해석 및 캐싱.
  - `WindowIterator.Open()` 시점에 파티션 키 및 정렬 컬럼의 인덱스(`pColIdxs`, `ordColIdxs`)를 사전 캐싱하여 평가 루프에서 `row.GetIdx(idx)` 직결.
- **효과**: 아키텍처 리팩토링 리스크 없이 국소적 15줄 변경만으로 Volcano 반복자 내 문자열 해시 룩업을 사실상 100% 소멸.

#### [B-Aux 2] WiredTiger B-Tree 스캔 CGO 커서 배치 프리페치 (`PERF-WT-CGO-BATCH-1`, 중 ★★☆) — [Spec-Out]
- **판정**: **영구 기각 (Spec-Out)**
- **기각 사유 (크로스 플랫폼 빌드 파괴 위험, `[RULE:PlatformPrimitives]`)**: WiredTiger 공식 C 라이브러리에는 `cursor_next_batch` API가 존재하지 않습니다. 커스텀 C 소스코드를 추가해 CGO 메모리 래퍼를 수동 구축하는 것은 Windows MSVC DLL 크로스 빌드 환경에서 심각한 링킹 취약점을 재발시킵니다. 현재 단일 CGO 호출로도 P50 0.52ms, 30,000 TPS라는 상용 최고 수준의 속도를 기록 중이므로 비표준 C 래퍼 추가는 영구 기각합니다.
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
