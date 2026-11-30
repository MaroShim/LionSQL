# LionSQL 코어 DBMS 심층 리뷰 후속 안정화 및 무결성 강화 계획서 (`20261130_POST_REVIEW_STABILIZATION_PLAN.ko.md`)

> **문서 상태**: 승인 대기 / 실행 계획 수립 (Pending Execution)  
> **기준 커밋**: `8073e283` (2026-11-30)  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:PipelineVerification]`, `[RULE:RadicalKISS]`, `[RULE:ExplicitError]`, Invariant 3 (Non-Blocking OCC/MVCC), Invariant 10 (Zero-transaction_sync)

---

## 1. 개요 및 배경

2026년 11월 30일 자 최신 코드베이스(`8073e283`)에 대한 외부 심층 기술 검토 결과, 단순 SQL 문법 확장을 넘어 **DBMS 코어 정합성(ACID Isolation, Concurrency Control, Crash Recovery, Session Lifecycle)**의 수학적 정확성과 실질 검증성을 끌어올리기 위한 5대 핵심 개선 과제가 도출되었다.

### 주요 리뷰 분석 요약
1. **[P0] Elle Writer 추적의 모호성 해소 및 불변 스냅샷 보장**: 동일 키에 대해 여러 트랜잭션이 동일한 값(예: `balance = 100`)을 순차적으로 갱신했을 때, 단순 값 기반 매핑(`keyValWriter[key][val]`)으로 인해 나중 Writer가 이전 Writer를 덮어써 Read-From 의존성 간선이 왜곡되는 알고리즘적 결함 및 `History.Record()` 시점의 포인터 가변성 문제.
2. **[P0] WiredTiger Schema Generation 검증과 Commit 사이 TOCTOU 경쟁 조건 차단**: 트랜잭션 커밋 직전 `schemaEpoch`와 테이블별 `generation`을 확인한 후 실제 WiredTiger C 트랜잭션 `commit_transaction()`을 호출하기 직전의 취약 창(Vulnerability Window)에서 DDL이 실행될 경우 발생하는 불일치 방어 및 결정적 동시성 배리어 테스트 구축.
3. **[P1] 카오스 테스트(1,152개 시나리오) 등급 체계화 및 실제 엔진 복구(Integration) 검증 확대**: 인터셉터/목 기반 시뮬레이션과 실제 물리 엔진(스토리지 B-Tree, WAL fsync, 크래시 복구)의 복구 검증 수준을 3등급(`Integration`, `Component`, `Simulation`)으로 명확히 구분하고, 실제 WiredTiger 물리 파일 결함 주입 복구 확대.
4. **[P1] 세션 라이프사이클 및 임시 테이블 세대 번호(InstanceID) 결정적 배리어 테스트**: 세션 종료(`Close`)와 동일 세션 ID로의 재접속 사이의 임시 테이블 정리 경쟁 조건을 50회 비결정적 반복이 아닌 동기화 배리어(Barrier) 기반의 5단계 엄격한 시퀀스로 고정 검증.
5. **[P1] Savepoint 다중 DDL Undo 실패 시 Fail-Closed 정합성 검증**: 트랜잭션 내 다수의 DDL 작업 롤백 중 중간 Undo 실패 발생 시 에러 누락 없이 안전하게 전체 트랜잭션을 중단(`[RULE:ExplicitError]`)하는 예외 복원력 검증.

---

## 2. 작업 분류 및 우선순위 (Task Backlog)

| 우선순위 | 태스크 ID | 도메인 | 작업명 | 핵심 대상 파일 |
| :--- | :--- | :--- | :--- | :--- |
| **P0** | `ELLE-WRITER-TEMPORAL-INTERVAL-1` | TX / Elle | Elle 다중 Writer 시간 간격 기반 버전 해결 및 History 불변 복사 | `pkg/tx/elle/elle.go`, `pkg/tx/elle/engine_test.go` |
| **P0** | `WT-COMMIT-SCHEMA-TOCTOU-LATCH-1` | Storage | WiredTiger SchemaEpoch RWMutex 동시성 래치 및 배리어 레이스 테스트 | `pkg/storage/wiredtiger/wt_engine.go`, `schema_generation_test.go` |
| **P1** | `CHAOS-TIERED-INTEGRATION-EXPANSION-1`| Test / Chaos | 카오스 테스트 3-Tier 분류체계 및 WiredTiger 실제 크래시 복구 통합 | `test/fault_injection/matrix_def.go`, `tier2_matrix_test.go` |
| **P1** | `SESSION-BARRIER-RACE-DETERMINISTIC-1` | Engine | 세션 종료/재접속 배리어 기반 결정적 레이스 테스트 및 케이스 정규화 | `pkg/engine/temp_table_test.go`, `pkg/engine/session.go` |
| **P1** | `TX-SAVEPOINT-MULTI-UNDO-FAULT-1` | Transaction | 다중 DDL Undo 실패 시 Fail-Closed 예외 전파 및 롤백 무결성 검증 | `pkg/tx/manager.go`, `pkg/tx/tx_test.go` |

---

## 3. 상세 설계 및 구현 계획

### 3.1. [P0] `ELLE-WRITER-TEMPORAL-INTERVAL-1`: Elle Writer 추적 고도화 및 불변 스냅샷

#### 문제 정의
현재 [pkg/tx/elle/elle.go](file:///Users/maro/Projects/SQLion/pkg/tx/elle/elle.go)는 `keyValWriter map[string]map[int64]uint64` 구조로 키와 값의 조합당 1개의 Writer TxID만 보관한다.
* 예: T1이 Key `A`에 100 기록 $\to$ T2가 Key `A`에 100 기록 $\to$ T3가 Key `A`의 100을 읽음.
* 이 경우 `keyValWriter["A"][100]`이 T2로 덮어써지며, T3가 T1의 100을 읽었더라도 T2를 읽은 것으로 오인되거나 인과 순서가 뒤틀려 거짓 이상현상(False Anomaly) 또는 이상현상 누락(False Negative)이 발생할 수 있다.
* 또한 `History.Record(rec *TxRecord)`가 호출자의 포인터를 그대로 저장하여 분석 도중 외부 슬라이스 변경 시 데이터 레이스가 발생할 수 있다.

#### 구현 방안
1. **버전 순서 기반 시간 간격(Temporal Version Interval) 구조 도입**:
   ```go
   type KeyVersionRecord struct {
       TxID       uint64
       Value      int64
       CommitTime time.Time
       IsFinal    bool
   }
   ```
   키마다 커밋된 버전의 이력 슬라이스 `keyVersions map[string][]KeyVersionRecord`를 `CommitTime` 순으로 관리한다.
2. **Read-From 해석 알고리즘 개선**:
   * 트랜잭션 $T_{reader}$가 시간 $t_{read}$에 Key $K$에서 값 $V$를 읽었을 때:
     1) `Operation.WriterTxID`가 명시되어 있다면 해당 TxID를 최우선 확정한다.
     2) 그렇지 않은 경우, $K$의 커밋 이력 중 $CommitTime \le t_{read}$ 조건을 만족하며 $Value == V$인 **가장 최신의 커밋 버전**을 탐색하여 Writer를 결정한다.
     3) 만약 $t_{read}$ 시점 이전에 다른 값 $V' \ne V$를 쓴 트랜잭션이 커밋되어 버전이 덮어써졌다면, 이는 오래된 값 읽기이거나 중간 읽기(`G1a` / `G1b`)로 정확히 판별된다.
3. **방어적 깊은 복사(Deep Copy) 및 불변 스냅샷**:
   * `History.Record(rec *TxRecord)`:
     ```go
     h.mu.Lock()
     defer h.mu.Unlock()
     cloned := *rec
     cloned.Ops = make([]Operation, len(rec.Ops))
     copy(cloned.Ops, rec.Ops)
     h.records = append(h.records, &cloned)
     ```
   * `History.Analyze()`:
     호출 시작 시 `h.mu.RLock()`으로 현재 `h.records`의 불변 슬라이스 스냅샷을 생성하여 분석 도중 동시 `Record()` 호출과 완벽히 격리한다.

---

### 3.2. [P0] `WT-COMMIT-SCHEMA-TOCTOU-LATCH-1`: WiredTiger Schema Generation TOCTOU 방어

#### 문제 정의
WiredTiger 스토리지 엔진([pkg/storage/wiredtiger/wt_engine.go](file:///Users/maro/Projects/SQLion/pkg/storage/wiredtiger/wt_engine.go))의 `Commit()` 메서드는:
1) `tx.readSchemaEpoch == e.schemaEpoch.Load()` 검사
2) `tx.readTableGenerations`와 현재 `e.tableGenerations` 일치 검사
3) 물리 C API `session.commit_transaction()` 호출
의 단계를 거친다. 2번 검증과 3번 커밋 사이에 다른 고루틴이 DDL(예: `CREATE INDEX`, `ALTER TABLE`)을 실행하면 스키마 세대 번호가 증가하거나 B-Tree 파일 레이아웃이 변경되어, 유효하지 않은 구 스키마 상태에서 트랜잭션이 물리 커밋되는 TOCTOU(Time-of-Check to Time-of-Use) 경쟁 조건이 발생할 수 있다.

#### 구현 방안
1. **스탠다드 라이브러리 `sync.RWMutex` 기반 스키마 커밋 래치 (`[RULE:PlatformPrimitives]`)**:
   * `Engine` 구조체에 `schemaEpochLock sync.RWMutex` 추가.
   * **DDL 실행 경로**(`CreateTable`, `DropTable`, `AlterTable`, `CreateIndex`, `DropIndex`):
     * `e.schemaEpochLock.Lock()` 획득 $\to$ 메타데이터 및 B-Tree 변경 $\to$ `schemaEpoch` 및 테이블 `generation` 증가 $\to$ `schemaEpochLock.Unlock()`.
   * **트랜잭션 물리 커밋 경로**(`Engine.Commit`):
     * `e.schemaEpochLock.RLock()` 획득.
     * `epoch` 및 `tableGenerations` 검증.
     * 불일치 시 `e.schemaEpochLock.RUnlock()` 후 트랜잭션 롤백 및 `ErrSchemaGenerationMismatch` 반환.
     * 일치 시 유효한 RLock 보호 하에 `session.commit_transaction()` 호출 $\to$ 완료 후 `e.schemaEpochLock.RUnlock()`.
   * **결과**: DDL은 독점 잠금(`Lock`), 일반 트랜잭션 커밋은 공유 읽기 잠금(`RLock`)을 사용하므로, 복수의 일반 트랜잭션 커밋 간에는 성능 저하가 전혀 발생하지 않으며($O(1)$), DDL과 커밋 간의 TOCTOU 창이 100% 원자적으로 닫힌다.
2. **동기화 배리어 기반 실제 고루틴 동시 실행 테스트 구축**:
   * [pkg/storage/wiredtiger/schema_generation_test.go](file:///Users/maro/Projects/SQLion/pkg/storage/wiredtiger/schema_generation_test.go)에 `TestWiredTiger_DDL_Commit_BarrierRace` 추가:
     * Goroutine 1 (Tx): 트랜잭션 시작 $\to$ 행 읽기 및 쓰기 $\to$ 커밋 직전 `Barrier 1` 대기.
     * Goroutine 2 (DDL): `Barrier 1` 도달 확인 $\to$ `CREATE INDEX` 실행(세대 번호 증가) $\to$ `Barrier 2` 해제.
     * Goroutine 1: `Barrier 2` 통과 후 `Commit()` 진입 $\to$ `ErrSchemaGenerationMismatch` 반환 및 Fail-Closed 롤백 확인.

---

### 3.3. [P1] `CHAOS-TIERED-INTEGRATION-EXPANSION-1`: 카오스 테스트 등급화 및 실전 복구 강화

#### 문제 정의
[test/fault_injection/tier2_matrix_test.go](file:///Users/maro/Projects/SQLion/test/fault_injection/tier2_matrix_test.go)의 1,152개 시나리오는 실제 엔진 복구 경로와 목/인터셉터 시뮬레이션을 혼용하고 있어, 외부 검토자가 보기에 "1,152개 전 시나리오가 실전 물리 복구를 검증했다"는 오해를 살 수 있다.

#### 구현 방안
1. **3-Tier 검증 등급 정의 (`matrix_def.go`)**:
   ```go
   type VerificationTier string
   const (
       TierIntegration VerificationTier = "INTEGRATION" // 실제 물리 엔진 스토리지/WAL/AOF 복구 검증
       TierComponent   VerificationTier = "COMPONENT"   // 실제 컴포넌트 로직 및 상태 머신 검증
       TierSimulation  VerificationTier = "SIMULATION"  // 인터셉터 및 가상 버퍼 결함 주입
   )
   ```
2. **8대 서브시스템 등급 매핑 및 리포트 출력**:
   * `MemEngine`: `TierIntegration` (실제 WAL append, fsync 에러, 크래시 복구)
   * `WiredTiger`: `TierIntegration` (기존 단순 인터셉터 호출에서 실제 WT 물리 디렉토리 결함 복구로 승격!)
   * `Backup`: `TierIntegration` (실제 백업 스트림 파일 결함 및 물리 복구)
   * `Transaction`: `TierComponent` (실제 TxManager 및 Savepoint 스택 롤백)
   * `TempTable`: `TierComponent` (실제 세션 인스턴스 격리 및 임시 테이블 카탈로그)
   * `Wire`: `TierComponent` (실제 net.Pipe 기반 PG/TDS 프레임 에러 주입)
   * `CDC`: `TierComponent` (CDC 이벤트 파이프라인 및 청크 직렬화)
   * `Outbox`: `TierComponent` (Outbox 버퍼 큐 및 재시도 상태 전이)
3. **WiredTiger 실제 물리 결함 주입 및 크래시 복구 구현**:
   * 임시 디렉토리에 실제 WiredTiger 엔진 생성 $\to$ 트랜잭션 쓰기 수행 중 `TearDownWrite`/`FsyncFailure` 결함 인터셉트 $\to$ 엔진 비정상 중단 후 재기동 $\to$ 커밋된 트랜잭션의 무결성 및 미커밋 트랜잭션의 클린 롤백 확인.

---

### 3.4. [P1] `SESSION-BARRIER-RACE-DETERMINISTIC-1`: 세션 임시 테이블 결정적 배리어 검증

#### 문제 정의
`InstanceID` 도입으로 세션 소유권 분리는 완료되었으나, 기존 테스트는 `go func()` 50회 비결정적 반복으로 실행 순서가 OS 스케줄러에 종속되어 있었다.

#### 구현 방안
1. **5단계 배리어 동기화 테스트 작성 (`temp_table_test.go`)**:
   * 채널 배리어 `step1Terminating`, `step2NewCreated`, `step3OldDone` 구성.
   * 단계 1: 기존 세션 $S_1$ (InstanceID=1)이 임시 테이블 `#shared_temp` 등록.
   * 단계 2: $S_1$의 `Close()` 고루틴 시작 $\to$ 종료 마킹 직후 `step1Terminating` 알림 후 배리어 대기.
   * 단계 3: 동일 세션 ID로 새 세션 $S_2$ (InstanceID=2) 생성 $\to$ 동명 임시 테이블 `#shared_temp` 등록 $\to$ `step2NewCreated` 해제.
   * 단계 4: $S_1$의 cleanup 루프가 재개되어 종료 완료 $\to$ `step3OldDone` 해제.
   * 단계 5: $S_2$의 `#shared_temp`가 삭제되지 않고 온전히 조회 가능한지 최종 단언(`Assert`).
2. **식별자 대소문자 정규화 일치 검증**:
   * `#Temp`, `#TEMP`, `#temp` 등 대소문자 혼용 입력 시 카탈로그 맵 및 스토리지 물리 테이블 매핑이 동일하게 정규화(`strings.ToLower`)되어 동작하는지 일관성 확인.

---

### 3.5. [P1] `TX-SAVEPOINT-MULTI-UNDO-FAULT-1`: Savepoint 다중 Undo 실패 복원력

#### 문제 정의
단일 세이브포인트 내에 복수의 DDL Undo 액션(예: 여러 임시 테이블 생성의 Undo 핸들러들)이 등록되어 있을 때, 물리 스토리지 롤백 후 DDL Undo 중간에 에러가 발생하면 전체 상태가 부분적으로만 복구되는 위험을 방어해야 한다.

#### 구현 방안
1. **Fail-Closed 롤백 보장 (`pkg/tx/manager.go`)**:
   * `RollbackToSavepoint` 수행 중 DDL Undo 핸들러 중 하나라도 에러를 반환하면:
     * 에러를 결코 삼키지 않고 상위로 반환 (`[RULE:ExplicitError]`).
     * 트랜잭션 상태를 `TxFailed` 또는 에러 플래그로 마킹하여 이후 쿼리가 오염된 상태에서 계속 진행되지 못하도록 원천 차단.
2. **단위 테스트 추가 (`pkg/tx/tx_test.go`)**:
   * 의도적으로 실패하는 mock DDL Undo 핸들러를 포함한 다중 액션 세이브포인트 롤백 테스트를 작성하여, 에러 전파 및 트랜잭션 방어 확인.

---

## 4. 실행 순서 및 검증 파이프라인 (Execution Roadmap)

```
[Phase 1: P0 코어 정합성]
  Step 1: ELLE-WRITER-TEMPORAL-INTERVAL-1 (Elle 시간 간격 기반 버전 해결 & 불변 복사)
  Step 2: WT-COMMIT-SCHEMA-TOCTOU-LATCH-1 (WiredTiger schemaEpoch RWMutex 동시성 래치)

[Phase 2: P1 안정성 및 회귀 검증]
  Step 3: CHAOS-TIERED-INTEGRATION-EXPANSION-1 (카오스 테스트 3-Tier 등급화 & WT 실전 복구)
  Step 4: SESSION-BARRIER-RACE-DETERMINISTIC-1 (세션 임시 테이블 배리어 결정적 레이스 검증)
  Step 5: TX-SAVEPOINT-MULTI-UNDO-FAULT-1 (Savepoint 다중 DDL Undo 실패 복원력)

[Phase 3: 3-Stage Pipeline Verification & Commit]
  1. go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
  2. go test -v -race ./... (100% PASS, 0 Data Races)
  3. Git Commit & Push (Conventional Commits, No Emojis)
```

---

## 5. 지속적 백로그 연동 (`.sprint.db` & `TASKS.md`)

`[RULE:ContinuousBacklog]`에 따라 상기 5개 태스크를 프로젝트 스프린트 데이터베이스에 즉시 등록하고 `TASKS.md`와 이중 동기화(Dual-Sync)를 완료한다.
* `ELLE-WRITER-TEMPORAL-INTERVAL-1` (Prio 1, v0.97.0)
* `WT-COMMIT-SCHEMA-TOCTOU-LATCH-1` (Prio 1, v0.97.0)
* `CHAOS-TIERED-INTEGRATION-EXPANSION-1` (Prio 2, v0.97.0)
* `SESSION-BARRIER-RACE-DETERMINISTIC-1` (Prio 2, v0.97.0)
* `TX-SAVEPOINT-MULTI-UNDO-FAULT-1` (Prio 2, v0.97.0)
