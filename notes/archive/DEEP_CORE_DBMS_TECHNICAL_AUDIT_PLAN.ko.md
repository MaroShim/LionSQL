# LionSQL 코어 DBMS 종합 기술 감사 대응 및 복구 정합성 종합 계획서 (`DEEP_CORE_DBMS_TECHNICAL_AUDIT_PLAN.ko.md`)

- **작성일자**: 2026-11-30
- **상태**: ACTIVE (v0.96.0 핵심 엔지니어링 과제 수립)
- **마일스톤**: `v0.96.0`
- **태스크 ID**: `AUDIT-CORE-DBMS-REMEDIATION-1` (Priority: P1)
- **소속 도메인**: `Integrity` / `Storage` / `Execution` / `Transaction`
- **감사 기준선**: 커밋 `e85fe1c` 분석 및 `HEAD` (`036fed03`) 실사 대조

> **규칙 및 불변식 준수 (Rule Primacy)**:
> - `[RULE:PlanPersistence]`: 계획 수립 즉시 `notes/*_PLAN.ko.md` 물리 파일로 영구 보존.
> - `[RULE:ContinuousBacklog]`: SQLite `.sprint.db` 및 `TASKS.md` 1:1 듀얼 동기화.
> - `[RULE:ExplicitError]`: 에러를 절대 묵살하지 않음(`_ = err` 전면 박멸).
> - `[RULE:DeterministicTesting]`: 임의의 Sleep을 배제하고 Barrier/Channel/Fault Injection 기반 재현 테스트 구축.
> - `[Invariant 9]`: WAL Crash Recovery Fail-Closed 복구 보장.
> - `[Invariant 10]`: WiredTiger 고동시성 및 트랜잭션 정합성 수호.
> - `[RULE:PipelineVerification]`: Build ➔ Test (-race 100% PASS) ➔ Commit (Zero Emoji) 엄수.

---

## 1. 개요 및 배경 (Background & Objectives)

LionSQL은 44만 건 이상의 Dual-Engine Differential Fuzzing(NoREC, TLP, PQS)을 통과하며 SQL 파서 및 실행기(DQL/DML)의 관계대수적 의미론 일치성을 입증했습니다.
그러나 외부 전문가의 전면 기술 감사(Comprehensive Technical Audit)를 통해, 단일 쿼리 의미론 너머의 **스토리지 동시성, WAL 장애 복구, 트랜잭션 경합, 백업/CDC 일관성 계약** 영역에서 총 49개 항목의 심층 결함 및 정합성 사각지대가 식별되었습니다.

본 계획서는 제기된 모든 기술 감사 항목을 체계적으로 분류하고, 실제 소스코드 위치와 검증 메커니즘을 규명하며, `v0.96.0` 개발 주기 동안 단계별로 완치하기 위한 엔지니어링 청사진을 정의합니다.

---

## 2. 5대 핵심 클러스터별 결함 분석 및 해결 사양

```
+---------------------------------------------------------------------------------------------------------+
|                                    코어 DBMS 5대 결함 클러스터 및 해결 아키텍처                           |
|                                                                                                         |
|  [Cluster A: 무결성/에러 전파]   CHECK 에러 전파, Restore 에러 묵살 제거, MergeJoin 수명주기 초기화       |
|  [Cluster B: 동시성/세션 격리]   CloseSession-임시테이블 소유권 레이스 차단, Savepoint 스택-물리 정렬     |
|  [Cluster C: 스토리지/장애복구]  AOF Rewrite SnapshotLSN Commit Barrier, DROP TABLE 세대 검증, FK UPDATE  |
|  [Cluster D: 백업/CDC 계약]     Online Backup 시점 스냅샷 보장, CDC Snapshot-Stream 핸드오프 원자화      |
|  [Cluster E: 메모리 바운드]     ORDER BY 사전 평가, Top-N work_mem 전환, Hash/Merge Join 버퍼 가드         |
+---------------------------------------------------------------------------------------------------------+
```

---

### 클러스터 A: 데이터 무결성 및 오류 전파 즉각 패치 (Immediate Error Propagation)

#### A.1. `CHECK` 제약조건 평가 오류 소실 수정 (발견 사항 ①, ⑱, ㊼)
- **심각도**: **HIGH** (데이터 무결성 결함)
- **위치**: `pkg/proc/eval.go` (`ValidateRecordChecks`)
- **원인**:
  ```go
  // 현재 코드: err != nil 인 경우에도 UNKNOWN과 함께 통과시켜 버림
  val, err := EvalRowExpr(expr, rowMap, nil)
  if err != nil || isNullVal(val) {
      return nil // SQL 표준: UNKNOWN(NULL)만 통과해야 함
  }
  ```
  CHECK 수식 평가 중 산술 오류(0으로 나누기, 오버플로우, 타입 불일치)가 발생해도 조용히 `nil`을 반환하여 잘못된 행이 저장됨.
- **해결책**:
  ```go
  val, err := EvalRowExpr(expr, rowMap, nil)
  if err != nil {
      return fmt.Errorf("%w: evaluation error in check constraint (%s): %w", storage.ErrCheckViolation, checkStr, err)
  }
  if isNullVal(val) {
      return nil // SQL standard: UNKNOWN (NULL) passes CHECK constraint
  }
  ```

#### A.2. `RestoreBackup` 시 인덱스/테이블/카탈로그 복구 에러 삼킴 전면 제거 (발견 사항 ㊶)
- **심각도**: **HIGH** (`[RULE:ExplicitError]` 위반)
- **위치**: `pkg/backup/restore.go`
- **원인**:
  - `_ = eng.CreateIndex(&schema.Indexes[idx])`: 인덱스 생성 실패를 무시하여 인덱스가 누락된 채 Restore 성공 반환.
  - `_ = eng.DropTable(...)`, `_ = cat.RegisterProcedure(...)`: 기존 객체 삭제 실패 및 프로시저 복구 실패 무시.
- **해결책**:
  - 인덱스 생성, 테이블 삭제, 카탈로그 객체 등록의 모든 에러를 검사하고, 실패 시 즉시 중단 및 보상 롤백 트리거.

#### A.3. `MergeJoinIterator.Open()` 수명주기 재사용 플래그 리셋 (발견 사항 ⑧)
- **심각도**: **HIGH**
- **위치**: `pkg/execution/merge_join.go`
- **원인**: `Open()` 호출 시 `closed`, `closeOnce`, `leftEOF`, `rightEOF`, `curLeft`, `curRight`, `bufferedRight`, `bufIdx`가 초기화되지 않아 반복 실행 시 이전 상태 잔존.
- **해결책**: `Open()` 진입 시 스트리밍 및 버퍼링 상태 전면 리셋, `closeOnce` 재생성.

#### A.4. `EvalBoolExpr` 오류 소실 호출 경로 정비 (발견 사항 ②)
- **심각도**: **HIGH**
- **위치**: `pkg/proc/eval.go`, `pkg/proc/runtime/vm.go`, `pkg/execution/aggregate.go`
- **원인**: `EvalBoolExpr`가 내부적으로 `EvalBoolExprWithErr`의 에러를 버리고 `false`로 변환. VDBE VM의 UPDATE WHERE 절 및 Aggregate의 HAVING 절에서 산술 에러가 단순 미매칭으로 처리됨.
- **해결책**: 정확성이 요구되는 DML/DQL 경로를 `EvalBoolExprWithErr`로 교체하여 에러 전파.

---

### 클러스터 B: 동시성 경합 및 세션/수명주기 격리 (Concurrency & Lifecycle)

#### B.1. `CloseSession`과 `GetOrCreateSession` 간 전역 임시 테이블 소유권 정리 레이스 차단 (발견 사항 ③)
- **심각도**: **HIGH**
- **위치**: `pkg/engine/coordinator_impl.go` (`CloseSession`)
- **원인**: `c.sessMu`를 해제한 뒤 `c.globalTempMu`를 잠그는 틈새 사이에 새 세션이 동일한 세션 ID로 생성되어 `##temp` 테이블을 생성하면, 이전 세션의 종료 루틴이 새 세션의 전역 임시 테이블을 삭제함.
- **해결책**:
  1. 세션 인스턴스에 고유 단조 증가 Generation ID (`cs.generation uint64`) 부여.
  2. 전역 임시 테이블 등록 시 세션 ID 문자열뿐만 아니라 Generation ID 또는 세션 포인터를 함께 기록.
  3. 세션 정리 시 동일 Generation ID의 테이블만 원자적으로 정리.

#### B.2. `Savepoint` 스택 상태 변경과 물리 스토리지 트랜잭션 롤백 순서 보장 (발견 사항 ④)
- **심각도**: **MEDIUM**
- **위치**: `pkg/tx/manager.go`, `pkg/tx/savepoint.go`
- **원인**: 메모리의 `SavepointStack`을 먼저 롤백/해제한 뒤 스토리지 트랜잭션(`StorageTx.RollbackTo`)을 호출하여, 물리 작업 실패 시 메모리와 스토리지 상태 불일치 유발.
- **해결책**: 물리 스토리지 작업을 먼저 수행하고 성공한 경우에만 메모리 스택 상태를 최종 커밋하는 2단계 원자적 전이 적용.

---

### 클러스터 C: 스토리지 엔진 정합성, WAL 및 장애 복구 (Storage & Crash Recovery)

#### C.1. `RewriteAOF` 및 `SaveSnapshot` 시 `SnapshotLSN`과 데이터 스냅샷 시점 일치 (발견 사항 ⑩, ㉑, ㉒)
- **심각도**: **CRITICAL** (장애 복구 데이터 정합성)
- **위치**: `pkg/storage/memengine/persistence.go` (`RewriteAOF`, `saveDiskSnapshotLocked`)
- **원인**:
  1. `RewriteAOF`는 `snapLSN := e.nextLSN.Load()`를 읽고 active WAL을 회전한 뒤 락을 해제함.
  2. 그 직후 새 트랜잭션이 새 WAL에 커밋되고 메모리 행을 갱신함.
  3. 이후 `saveDiskSnapshotLocked()`가 테이블 락을 잡고 데이터를 복사하면, 스냅샷 데이터에는 `snapLSN` 이후의 커밋이 포함되지만 파일 헤더의 `SnapshotLSN`은 이전 LSN으로 기록됨.
  4. 재시작 시 `ReplayWAL`이 `rec.LSN <= snapLSN`만 건너뛰므로, 이미 스냅샷에 포함된 트랜잭션이 중복 재실행됨.
- **해결책**:
  - **Commit Barrier / LSN 확정 역전**: 모든 대상 테이블의 락(`td.mu.Lock()`)을 정해진 순서로 모두 획득하여 진행 중인 커밋이 완전히 멈춘 상태에서 `snapLSN`을 캡처하고 WAL을 회전하거나, 스냅샷 생성 중의 커밋 구간을 엄격히 직렬화하는 원자적 Commit Barrier 수립.

#### C.2. MemEngine `DROP TABLE` 이후 기존 트랜잭션의 고아 `TableData` Commit 차단 (발견 사항 ⑯, ⑲)
- **심각도**: **HIGH**
- **위치**: `pkg/storage/memengine/ddl.go`, `pkg/storage/memengine/tx.go`
- **원인**: 트랜잭션 시작 시 캐시한 `*TableData` 포인터를 보유한 상태에서 다른 트랜잭션이 해당 테이블을 `DropTable`하더라도, 기존 트랜잭션이 `Commit()` 시 `td.mu.RLock()`을 잡고 변경을 적용하며 WAL에 기록할 수 있음.
- **해결책**: `TableData`에 `dropped atomic.Bool` 및 `generation uint64`를 두고, `DropTable` 시 `td.dropped.Store(true)`를 설정. `tx.Commit()` 시 `td.dropped`를 확인하여 테이블이 삭제되었으면 즉시 `storage.ErrTableNotFound`로 롤백.

#### C.3. MemEngine 외래키 참조 잠금과 부모 PK/Unique 키 UPDATE 충돌 보호 (발견 사항 ⑭)
- **심각도**: **HIGH**
- **위치**: `pkg/storage/memengine/tx.go` (`tryAcquireWriteLockInternal`, `Update`)
- **원인**: 자식 INSERT 시 부모 행에 건 `tryAcquireRefLockLocked`는 `isDelete = true`일 때만 충돌 검사함. 부모 행의 PK 또는 참조 대상 Unique 컬럼을 UPDATE하는 경우 `tryAcquireWriteLockLocked`(`isDelete = false`)가 호출되어 참조 잠금과 충돌하지 않고 커밋될 위험.
- **해결책**: `Update()` 시 갱신되는 컬럼에 PK 또는 FK 부모 컬럼이 포함된 경우, `isDelete = true` 플래그로 쓰기 잠금을 획득하도록 잠금 규칙 통합.

#### C.4. WiredTiger `CREATE INDEX` 및 `ALTER TABLE` 시 활성 트랜잭션의 `TableSchema` 캐시 무효화 (발견 사항 ⑰, ⑳)
- **심각도**: **HIGH**
- **위치**: `pkg/storage/wiredtiger/wt_engine.go`
- **원인**: 트랜잭션이 캐시한 `*TableSchema`를 보유한 상태에서 `CreateIndex()`가 완료되면, 기존 트랜잭션의 INSERT가 새 인덱스 B-Tree에 키를 삽입하지 않고 커밋될 위험.
- **해결책**: `TableSchema`에 `Generation uint64`를 도입. DDL 발생 시 Generation을 증가시키고, 트랜잭션 커밋 시 스키마 Generation 불일치 검출 시 직렬화 실패 반환 또는 인덱스 갱신 강제.

---

### 클러스터 D: 백업/복구/CDC 일관성 계약 (Backup, CDC & PITR Consistency)

#### D.1. Online Backup 및 CDC 스냅샷의 Point-in-Time 일관성 계약 명확화 (발견 사항 ⑬, ⑮, ㉓, ㉖)
- **심각도**: **HIGH**
- **위치**: `pkg/storage/memengine/tx.go`, `pkg/backup/backup.go`, `pkg/cdc/snapshot.go`
- **원인**: MemEngine의 `ReadOnly` 트랜잭션은 시작 시점의 다중 테이블 데이터 스냅샷(MVCC)을 제공하지 않고 스캔 시점의 현재 데이터를 읽음. 다중 테이블 간 외래키 불일치가 발생한 백업이 생성될 위험.
- **해결책**:
  - Consistent Online Backup 프로토콜 수립: 백업 시작 시 글로벌 읽기 잠금 또는 일시적 Commit Barrier로 테이블 스냅샷 메타데이터를 고정하고, 백업 도중 발생한 변경분을 WAL 재생으로 보정하는 일관성 아키텍처 정립.

#### D.2. WAL Archive 및 디렉터리 내구성 Sync 강화 (발견 사항 ㊲)
- **심각도**: **MEDIUM**
- **위치**: `pkg/backup/wal_archive.go`
- **해결책**: `dst.Sync()` 및 `dst.Close()` 에러를 정상 검사 및 반환하고, 세그먼트 Rename 후 부모 디렉터리 `syncDir()` 호출 보장.

---

### 클러스터 E: 메모리 바운드 및 리소스 안전성 (Memory Bounds & Safe Budgets)

#### E.1. `ORDER BY` 표현식 사전 평가 및 에러 전파 (발견 사항 ⑤)
- **심각도**: **HIGH**
- **위치**: `pkg/execution/sort.go` (`compareTuples`)
- **원인**: `sort.SliceStable` 비교 콜백 내부에서 `EvalTupleExpr`를 매번 호출하며 에러를 `_`로 무시. 산술 에러가 소실되고 $O(N \log N)$ 회 중복 수식 평가로 성능 저하.
- **해결책**: 정렬 실행 전 각 튜플의 ORDER BY 키를 $O(N)$으로 사전 평가하여 슬롯에 캐시. 평가 중 에러 발생 시 `Open()` 단계에서 즉시 반환. 정렬 비교는 사전 계산된 값만 비교하여 성능과 정합성 동시 회수.

#### E.2. Top-N 정렬 및 Join 연산자 `work_mem` 초과 방어 (발견 사항 ⑥, ⑦, ⑨)
- **심각도**: **MEDIUM**
- **위치**: `pkg/execution/sort.go`, `join.go`, `merge_join.go`
- **해결책**: Top-N 정렬 시 힙 크기가 `work_mem`을 초과하면 External Sort로 전환하거나 Fail-Closed 에러 반환. Merge Join N:M 중복 키 버퍼 초과 시 명시적 `ErrMergeJoinWorkMemExceeded` 전파.

---

## 3. 작업 타이밍 분석: 이 작업은 먼저? 나중에? 언제 해야 하는가?

### 3.1. 전략적 판정: **[v0.96.0 마일스톤의 핵심 본체로 즉시 수행]**
- **절대 나중(Post-1.0)으로 미뤄서는 안 되는 이유**:
  1. **단순 버그가 아닌 데이터베이스 존립의 문제**: 본 감사 보고서에서 지적된 문제들(WAL vs 메모리 시점 불일치, DROP vs Commit 경합, CHECK 제약조건 무시, Restore 시 인덱스 누락)은 일반적인 기능 부족이 아니라 **"데이터 손실(Data Loss)" 및 "데이터 오염(Silent Corruption)"**을 유발하는 시스템 레벨의 정합성 결함입니다.
  2. **1.0-GA 릴리스의 핵심 전제조건**: 44만 건의 Dual-Fuzzing으로 관계대수적 연산자 무결성은 입증되었으나, 스토리지 복구와 트랜잭션 정합성이 증명되지 않으면 1.0-GA의 프로덕션 투입은 불가능합니다.
  3. **따라서 v0.96.0의 개발 테마를 "Engine Concurrency & Crash Recovery Hardening"으로 공식 명명하고 본 작업을 최우선으로 진행해야 합니다.**

### 3.2. 실행 로드맵 및 결함 주입(Fault Injection) 계층화 계획

```
[결함 주입(Fault Injection) & 기술 감사 로드맵]
Stage 0: Fast-Track P1 즉시 패치 (CHECK 에러 전파, Restore 에러 묵살 제거, MergeJoin/CloseSession 락) [완료: origin/main]
   │
   ▼
Stage 1: Tier 1: 100대 직교 매트릭스 결함 주입 및 충돌 복구 하네스 구축 (TEST-CHAOS-TIER1-MATRIX-1, v0.96.0 - 현 작업)
   │
   ▼
Stage 2: 패키지 골조 공사 (REFAC-CODEBASE-MODULAR-ARCHITECTURE-1 Phase 1: pkg/ast 신설 및 DAG 정리)
   │
   ▼
Stage 3: 스토리지 엔진 정합성 & 장애 복구 심층 완치 (AOF SnapshotLSN Barrier, DROP 세대, FK UPDATE 락)
   │
   ▼
Stage 4: 세션 옵션 합성 뷰 및 백업/CDC 계약 (REFAC-SESSION-SYNTHESIZED-OPTIONS-1 & Backup 정합성)
   │
   ▼
Post-v0.96.0 / v0.97.0:
Stage 5: Tier 2: 1,000대 전수 매트릭스 결함 주입 하네스 확장 (TEST-CHAOS-TIER2-MATRIX-1, v0.97.0)
```

1. **Stage 0 (Fast-Track P1 즉시 패치 - 완료)**:
   - `ad7bce90`: `ValidateRecordChecks()` 평가 에러 전파 (`pkg/proc/eval.go`)
   - `d5b35e2f`: `MergeJoinIterator.Open()` 수명주기 상태 리셋 (`pkg/execution/merge_join.go`)
   - `5538f4a4`: `RestoreBackup` 내 `_ = err` 에러 전파 (`pkg/backup/restore.go`)
   - `831b0821`: `CloseSession` Generation ID 기반 임시 테이블 소유권 정리 (`pkg/engine/coordinator_impl.go`)
2. **Stage 1 (Tier 1: 100대 직교 매트릭스 결함 주입 하네스 구축 - v0.96.0 착수)**:
   - 감사관 지적 및 Red-First TDD 원칙에 따라, 스토리지/트랜잭션 골조 수정 전 **선제적 결함 주입 하네스(`test/fault_injection/`)**를 구축.
   - 단일 `FaultFS / FaultInterceptor` 코어를 기반으로 **[5대 장애 유형] × [5대 주입 시점] × [4대 서브시스템] = 100개 직교 결함 시나리오**를 즉시 가동.
   - 현 엔진의 결함 베이스라인을 명확히 붉은색(RED)으로 확정하고 회귀 방지 안전망 완비.
3. **Stage 2 (패키지 골조 공사 - `pkg/ast` 신설 및 분리 - 완료)**:
   - 기합의된 `pkg/ast` 신규 패키지 신설 (`pkg/ast/ast.go`, `pkg/ast/token.go`, `pkg/ast/ast_test.go`).
   - 87종 AST 구조체 및 171종 토큰 상수를 zero-dependency `pkg/ast`로 추출하고 `pkg/proc`에 100% 투명한 타입 별칭(Type Alias) 구축으로 완전한 하위호환성 확보.
   - `pkg/planner/bound_ast.go`가 `pkg/ast`를 직접 import하도록 전환.
   - `pkg/storage/memengine/tx.go` 프로시저 임시 테이블/테이블 변수 삭제 정합성 보존.
   - 아키텍처 가드 `TestArch_NoSwallowedErrors`에 `../ast` 등록 완료.
4. **Stage 3 (스토리지 엔진 정합성 & 장애 복구 심층 완치 - 완료)**:
   - `[C.1 / T2]` AOF Rewrite / SnapshotLSN Commit Barrier 확립 (`pkg/storage/memengine/persistence.go`, `aof_barrier_test.go`)
   - `[C.2 / T3]` MemEngine `DROP TABLE` 시 `td.dropped = true` 마킹 및 `Commit()` 시 검증 차단 (`test/fault_injection/`)
   - `[C.3 / T4]` FK 부모 키 UPDATE 시 참조 잠금 충돌 검사 통합 (`pkg/storage/memengine/tx.go`, `fk_conflict_test.go`)
   - `[C.4 / T5]` WiredTiger 스키마 캐시 세대(Generation) 카운터 도입 및 커밋 차단 (`pkg/storage/wiredtiger/wt_engine.go`, `schema_generation_test.go`)
   - `[B.2]` Savepoint 물리 스토리지 롤백 선행 및 메모리 스택 2단계 원자적 커밋 (`pkg/tx/manager.go`, `pkg/tx/savepoint.go`, `tx_test.go`)
   - `[E.1 / T8]` `Sort.compareTuples` ORDER BY 표현식 사전 평가 전환 및 0-나누기 Fail-Closed 에러 전파 (`pkg/execution/sort.go`, `sort_eval_error_test.go`)
5. **Stage 4 (세션 옵션 합성 프로젝션 뷰 및 백업 일관성 - 완료)**:
   - `REFAC-SESSION-SYNTHESIZED-OPTIONS-1` (세션 옵션 1급 필드 단일화 및 `cs.Vars` 이중 쓰기 전면 제거).
   - `cs.GetVar(name)` 및 `cs.SystemOptions()` 온디맨드 합성 프로젝션 뷰 도입으로 SSOT 확립.
   - `Coordinator.SetSessionVar()` 및 SQL SET 구문에서 1급 필드 전용 라우팅 확립.
   - `pkg/backup/wal_archive.go` 내 `dst.Sync()`, `dst.Close()` 에러 전파 및 `syncDir` 디렉터리 내구성 보장 (Finding ㊲ 완치).
   - `doc/internal/BACKUP_AND_CDC_CONSISTENCY_SPEC.ko.md` 백업/PITR/CDC Point-in-Time 일관성 계약 명문화.
6. **Stage 5 / v0.97.0 (Tier 2: 1,000대 전수 매트릭스 결함 주입 하네스 확장 - v0.97.0)**:
   - Stage 1의 `FaultInterceptor` 인터페이스를 재사용하여 **12대 장애 × 12대 생명주기 × 8대 서브시스템 = 1,152개 전수 매트릭스**로 확장 (`TEST-CHAOS-TIER2-MATRIX-1`).

---

## 4. 감사관 제시 10대 핵심 장애 주입(Fault Injection) 테스트 스위트

| 번호 | 테스트 명칭 | 시나리오 및 검증 목표 | 대상 파일 |
| :---: | :--- | :--- | :--- |
| **T1** | `TestFault_CheckConstraint_ArithmeticError` | `CHECK (100 / col > 0)`에 `col=0` 입력 시 에러 반환 및 삽입 거부 검증 | `pkg/proc/eval_test.go` |
| **T2** | `TestFault_AOF_Rewrite_Concurrent_Commit` | AOF Rewrite 중 동시 다중 INSERT/UPDATE 주입 후 재시작 시 중복 Replay 0건 검증 | `pkg/storage/memengine/persistence_test.go` |
| **T3** | `TestFault_DropTable_vs_Concurrent_Commit` | `DROP TABLE` 진행 중 이전 트랜잭션의 `Commit()`이 거부(`ErrTableNotFound`)되는지 검증 | `pkg/storage/memengine/ddl_test.go` |
| **T4** | `TestFault_FK_Parent_PK_Update_vs_Child_Insert` | 부모 PK UPDATE와 자식 INSERT 동시 경합 시 참조 무결성 100% 보존 검증 | `pkg/storage/memengine/fk_test.go` |
| **T5** | `TestFault_WT_CreateIndex_vs_Concurrent_Insert` | WiredTiger `CreateIndex` 도중 진행된 INSERT가 인덱스 스캔 결과와 100% 일치하는지 검증 | `pkg/storage/wiredtiger/wt_engine_test.go` |
| **T6** | `TestFault_CloseSession_TempTable_Race` | 세션 종료와 동일 세션 ID 재사용 동시 경합 시 신규 세션의 `##temp` 테이블 보존 검증 | `pkg/engine/coordinator_session_test.go` |
| **T7** | `TestFault_RestoreBackup_PropagateErrors` | 복구 중 인덱스 생성 실패 주입 시 Restore 성공 반환 방지 및 원자적 롤백 검증 | `pkg/backup/restore_test.go` |
| **T8** | `TestFault_OrderBy_Expr_Evaluation_Error` | `ORDER BY 100 / divisor` 정렬 시 0으로 나누기 발생 시 에러 즉시 전파 검증 | `pkg/execution/sort_test.go` |
| **T9** | `TestFault_MergeJoin_Reopen_Lifecycle` | `MergeJoinIterator`를 `Open ➔ Next ➔ Close ➔ Open` 재실행 시 정상 동작 검증 | `pkg/execution/merge_join_test.go` |
| **T10**| `TestFault_WAL_PostFsync_ApplyFailure_Taint` | WAL fsync 후 메모리 적용 단계 실패 주입 시 엔진 Taint 격리 및 일관성 보장 | `pkg/storage/memengine/wal_test.go` |

---

## 5. 결론 및 승인 요청

- 본 기술 감사는 LionSQL이 단순한 기능 구현체를 넘어 **진정한 엔터프라이즈급 신뢰성과 장애 복구 능력을 갖춘 고성능 DBMS**로 도약하기 위한 가장 결정적인 지침입니다.
- **권고 일정**: 즉시 **Stage 0(긴급 무결성 4대 패치)**을 착수한 뒤, **Stage 1(`pkg/ast` 분리)**과 **Stage 2(스토리지 장애 복구 완치)**를 순차적으로 전개하여 `v0.96.0`을 최고의 완성도로 출시하는 것을 제안합니다.
