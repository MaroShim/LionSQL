# LionSQL 1.0 이후 핵심 4대 모듈 고도화 아키텍처 설계서 (Post-1.0 Core Modules Refinement Plan)
(`notes/POST_1_0_CORE_MODULES_REFINEMENT_PLAN.ko.md`)

> - **문서 식별자**: `PLAN-POST-1.0-CORE-REFINEMENT-1`
> - **문서 상태**: Approved & Queued (Post-1.0 Architecture Backlog)
> - **작성일자**: 2026-11-28
> - **목표 마일스톤**: `Post-1.0` (1.0-GA 정식 릴리즈 완료 후 온디맨드 추진)
> - **준수 불변식**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:ZeroAllocation]`, `[RULE:RadicalKISS]`, `[RULE:BoundedBuffers]`, `[RULE:CleanTeardown]`, `[RULE:LockHierarchy]`

---

## 1. 개요 및 목적 (Context & Objectives)

LionSQL은 v0.95.0 마일스톤을 거치며 38만 쿼리 SQLLogicTest(SLT) 100% 무결점 통과, 15회차 극한 스펙 퍼징(33만 쿼리 0 결함), TPC-C 30,000+ TPS 달성을 통해 상용급 엔터프라이즈 정합성과 안정성을 입증하였습니다.

10월 말 정립된 핵심 아키텍처 뼈대(T-SQL VDBE VM, 이중 스토리지, 단일 정적 바이너리, Model B 논리 3단 계층)는 이미 견고하게 검증되었으므로, 1.0 릴리즈 이후의 과제는 구조를 변경하는 것이 아니라 **"핵심 4대 모듈(Validator, Binder, Tx Module, Storage)의 나노초(ns) 단위 정밀 튜닝과 메모리 무할당(Zero-Allocation) 및 리소스 경계 강화"**로 귀결됩니다.

본 문서는 향후 대규모 엔터프라이즈 실서비스 운영 환경에서 극단적인 효율성과 완전 무결성을 달성하기 위해 보완할 수 있는 4대 모듈 10개 핵심 과제의 기술적 스펙과 구현 지침을 보존합니다.

---

## 2. 모듈별 고도화 과제 매트릭스 (Summary Matrix)

| 도메인 | 과제 식별자 | 과제명 | 난이도 | 영향 범위 | 핵심 목표 및 기대 효과 |
| :--- | :--- | :--- | :---: | :---: | :--- |
| **Validator & Binder** | `BINDER-EVOL-PHASE-5` | `BoundAST` $O(1)$ 정수 슬롯 Volcano 전면 직결 | 중 (★★☆) | 플래너 / 실행기 | 런타임 컬럼명 문자열 맵 검색 및 방어 코드 100% 영구 제거 |
| **Validator & Binder** | `BINDER-CORR-SUBQ-1` | 다중 중첩 상관 서브쿼리 정적 렉시컬 스코프 체인화 | 중 (★★☆) | 플래너 바인더 | 3단계 이상 중첩 서브쿼리의 심볼 바인딩 엄밀화 |
| **Validator & Binder** | `VALID-WINDOW-FRAME-1` | 윈도우 함수 프레임 스펙(RANGE/ROWS) 사전 컴파일 차단 | 하 (★☆☆) | 플래너 검증기 | 음수 오프셋 및 비스칼라 RANGE 키의 Fail-Closed 사전 차단 |
| **Tx Module** | `TX-XACT-ABORT-STRICT-1`| `SET XACT_ABORT ON` 모드 전역 Doomed Tx 상태 전이 | 중 (★★☆) | 세션 / 트랜잭션 | 제약조건 위반 시 전체 트랜잭션 즉시 강제 무효화 (`XACT_STATE = -1`) |
| **Tx Module** | `TX-SAVEPOINT-BOUND-1` | 세이브포인트 스택 무제한 누적 방어 상한선 가드 | 하 (★☆☆) | 트랜잭션 모듈 | 세션당 최대 128개 세이브포인트 상한으로 DoS성 힙 남용 방어 |
| **Tx Module** | `TX-SESSION-TIMEOUT-1` | 세션 비정상 단절 시 1.5초 롤백 타임아웃 강제 | 하 (★☆☆) | 세션 수명주기 | 스토리지 I/O 지연 시 세션 잔류 고루틴 누수 원천 차단 |
| **Storage Engines** | `PERF-STORAGE-SCAN-1` | 스토리지 원시 바이트 레벨 조기 필터 푸시다운 | 하 (★☆☆) | 스토리지 코덱 | 불일치 행 전체 역직렬화 스킵으로 Wide Table 스캔 CPU 30~50% 절감 |
| **Storage Engines** | `PERF-WT-CGO-BATCH-1` | WiredTiger B-Tree 스캔 CGO 커서 배치 프리페치 | 중 (★★☆) | 스토리지 CGO | 64개 단위 배치 페치로 CGO 런타임 스위칭 오버헤드 80% 감축 |
| **Storage Engines** | `STORAGE-WAL-PRUNE-1` | `memengine` WAL 자동 체크포인트 및 로그 회전 데몬 | 중 (★★☆) | 메모리 스토리지 | 장기 가동 시 디스크 공간 무한 누적 방지 및 구 세그먼트 원자적 절삭 |
| **Storage Engines** | `PERF-WT-ROW-DIRECT-1` | WiredTiger `InsertRow` 중간 맵 우회 직접 인코딩 | 중 (★★☆) | 스토리지 인코더 | 중간 `map[string]any` 생성 제거 및 V2 바이너리 튜플 1단계 직렬화 |
| **Wire Protocol** | `WIRE-CHUNK-STREAM-1` | 대량 조회 결과 32KB 단위 소켓 다이렉트 플러시 | 중 (★★☆) | 와이어 계층 | 결과셋 전체 메모리 상주 방지 및 버퍼 풀 제로카피 직결 |
| **Wire Protocol** | `WIRE-PREP-LRU-1` | Prepared Statement 세션 캐시 LRU 상한선 (Max 256) | 하 (★☆☆) | 세션 레지스트리 | 장기 커넥션 풀에서의 동적 쿼리 준비 구문 메모리 누수 방지 |

---

## 3. 모듈별 상세 설계 (Detailed Architecture Specifications)

### 3.1. Validator & Binder 모듈

#### 1) `BoundAST` $O(1)$ 정수 슬롯 Volcano 전면 직결 (`BINDER-EVOL-PHASE-5`)
- **현황**: T-SQL VM은 VDBE 레지스터 기반으로 실행되지만, Volcano 실행기 노드(Filter, Projection, GroupBy) 일부에는 여전히 컬럼명을 문자열로 맵에서 찾거나 검증하는 레거시 경로(`row.Get(colName)`)가 남아있음.
- **설계 지침**:
  - `BoundColumnRef`가 확정한 `ColumnIdx`(물리 튜플 내의 절대 오프셋)를 Volcano 연산자 구조체 필드로 직접 주입.
  - 실행기 내부의 `row.Get(colName)` 및 문자열 기반 루프 전면 삭제 ➔ `row.Values[ref.ColumnIdx]` 또는 `ExtractColumnFromTuple` 즉시 접근.
  - 실행 핫패스 내 방어용 문자열 검증 코드 및 `strings.*` 호출을 100% 소멸.

#### 2) 다중 중첩 상관 서브쿼리 심볼 렉시컬 스코프 체인화 (`BINDER-CORR-SUBQ-1`)
- **현황**: 단일 부모 쿼리를 참조하는 상관 서브쿼리(`OuterLevel = 1`)는 완벽히 바인딩되나, 3단계 이상 중첩된 다단계 서브쿼리의 경우 스코프 추적이 분산됨.
- **설계 지침**:
  - 컴파일러 표준의 정적 렉시컬 스코프(Lexical Scope) 체인을 구축하여 부모-자식-손자 서브쿼리 간의 식별자 바인딩 경로를 단일화.
  - 외부 테이블 별칭 충돌 및 섀도잉(Shadowing) 규칙을 ANSI SQL-92/99 표준에 맞추어 컴파일 타임에 결정론적으로 확정.

---

### 3.2. Transaction (Tx) Module

#### 1) `SET XACT_ABORT ON` 모드 전역 Doomed Tx 상태 전이 (`TX-XACT-ABORT-STRICT-1`)
- **현황**: 런타임 에러 시 문장 롤백과 트랜잭션 롤백이 분기 처리됨.
- **설계 지침**:
  - `cs.IsXactAbortOn()` 활성화 시, 단 하나의 DML 제약조건(FK, Check, Unique) 위반이라도 즉시 `TxMgr.SetInError(err)`를 호출하여 트랜잭션 상태를 `XACT_STATE() = -1` (Doomed Tx)로 강제 전이.
  - 이후 인입되는 모든 쓰기 쿼리를 `SQLSTATE 25P02` (current transaction is aborted)로 Fail-Closed 차단하고 오직 `ROLLBACK TRANSACTION`만 수용.

#### 2) 세이브포인트 스택 무제한 누적 방어 상한선 가드 (`TX-SAVEPOINT-BOUND-1`)
- **현황**: `savepointStack`에 무제한 푸시 가능.
- **설계 지침**:
  - 세션당 최대 세이브포인트 개수 상한선(`MaxSavepointsPerTx = 128`) 도입 (`[RULE:BoundedBuffers]`).
  - 상한선 초과 시 `ErrTooManySavepoints` (Msg 3950)를 즉시 반환하여 악의적이거나 잘못 작성된 루프 쿼리에 의한 세션 힙 메모리 고갈 방어.

#### 3) 세션 비정상 단절 시 1.5초 롤백 타임아웃 강제 (`TX-SESSION-TIMEOUT-1`)
- **현황**: 클라이언트 소켓 단절 시 백그라운드에서 롤백을 수행함.
- **설계 지침**:
  - `cs.TxMgr.Rollback(ctx)` 호출 시 `context.WithTimeout(context.Background(), 1500*time.Millisecond)`를 적용 (`[RULE:CleanTeardown]`).
  - 디스크 I/O 병목이나 락 대기로 인해 롤백 고루틴이 무한 대기하는 현상을 원천 방지.

---

### 3.3. Storage Engines (`memengine` & `wiredtiger`)

#### 1) 스토리지 원시 바이트 레벨 조기 필터 푸시다운 (`PERF-STORAGE-SCAN-1`)
- **현황**: 행 버퍼(`rawBytes`)를 읽어 V2 튜플 코덱으로 전체 역직렬화(`FormatRow`)한 뒤 WHERE 조건을 평가함.
- **설계 지침**:
  - WHERE 조건의 고정 길이 컬럼(예: `id = 100`, `status = 1`)을 `rawBytes`의 고정 오프셋에서 `binary.LittleEndian`으로 직접 비교.
  - 조건 불일치 시 뒤따르는 가변 길이(`VARCHAR`, `TEXT`, `JSON`) 파싱 및 `make([]any, n)` 할당을 완전히 건너뜀(Skip).
  - Wide Table 스캔 시 디코딩 CPU 비용 및 GC 할당 압박 30~50% 절감.

#### 2) WiredTiger CGO 커서 배치 프리페치 (`PERF-WT-CGO-BATCH-1`)
- **현황**: B-Tree 범위 스캔 시 행마다 `wt_cursor->next` CGO 호출 (호출당 50~100ns 스택 스위칭).
- **설계 지침**:
  - C 커널에서 64개 단위로 키/값 포인터 배열을 Go 버퍼로 한 번에 복사하는 배치 API(`wt_cursor_next_batch`) 구현.
  - 대용량 테이블 인덱스 스캔 시 CGO 트랜지션 오버헤드 80% 감축.

#### 3) `memengine` WAL 자동 체크포인트 및 로그 회전 데몬 (`STORAGE-WAL-PRUNE-1`)
- **현황**: AOF 스냅샷(`persistence.go`)은 수행되나 구 세그먼트 WAL 파일 정리가 수동에 의존함.
- **설계 지침**:
  - 메모리 스토리지 스냅샷이 디스크에 원자적으로 커밋되면, 이전 LSN에 해당하는 WAL 세그먼트 파일들을 백그라운드에서 안전하게 `os.Remove`하는 회전 데몬 가동 (`[RULE:HandleHygiene]`).

---

### 3.4. Wire Protocols & Client Handlers

#### 1) 대량 조회 결과 32KB 단위 소켓 다이렉트 플러시 (`WIRE-CHUNK-STREAM-1`)
- **설계 지침**:
  - PGWire 및 TDS 스트리머에서 수만 행의 쿼리 결과셋을 메모리 슬라이스에 모두 담아두지 않고, 32KB 프레임 버퍼가 찰 때마다 소켓으로 즉시 플러시(`net.Conn.Write`).
  - 대용량 배치 다운로드 시 서버 메모리 점유 시간 최소화 및 캐시 친화적 스트리밍 보장.

#### 2) Prepared Statement 세션 캐시 LRU 상한선 (`WIRE-PREP-LRU-1`)
- **설계 지침**:
  - 커넥션 풀링 환경에서 동적 쿼리가 무한히 `sp_prepare`되거나 PGWire `Parse`될 때 세션당 준비 구문 캐시 상한(최대 256개) LRU 축출 규칙 적용.

---

## 4. 로드맵 및 추진 원칙 (Execution Principles)

1. **안정성 최우선 (Stability First)**:
   - 1.0-GA 정식 출시 전까지는 본 과제들에 착수하지 않고, 현행 0.95.0의 고정된 골격과 6대 릴리즈 게이트 신뢰성을 유지합니다.
2. **독립성 및 모듈 단위 점진적 추진**:
   - 1.0 이후 본 계획의 과제들은 상호 강한 의존성이 없으므로, 필요와 비즈니스 요구에 따라 모듈 단위로 독립적으로 채택하여 개발 및 검증을 진행합니다.
3. **불변식 및 TDD 준수**:
   - 각 과제 착수 시 `[RULE:ZeroAllocation]`, `[RULE:BoundedBuffers]`, `[RULE:PipelineVerification]`(Build ➔ Test ➔ Commit)을 엄격히 적용합니다.
