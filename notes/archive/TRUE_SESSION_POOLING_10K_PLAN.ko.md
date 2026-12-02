# LionSQL 진정한 내장 트랜잭션/스테이트먼트 세션 풀링 아키텍처 계획서 (`TRUE_SESSION_POOLING_10K_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **개정 일자**: 2026-12-01  
> **상태**: 구현 완료 및 검증됨 (Completed & Verified)  
> **과제 식별 코드**: `ARCH-TRUE-SESSION-POOLING-10K-1`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:RadicalKISS]`, `[RULE:BoundedBuffers]`, `[RULE:HandleHygiene]`, `[RULE:CooperativeAbort]`, `[RULE:LockHierarchy]`, `[Invariant 4: Standalone Self-Contained Binary]`

---

## 1. 추진 배경 및 현상 진단 (`/tmp/commit.txt` + 코드베이스 전수 감사)

### 1.1 10,000 커넥션 스트레스 테스트 현상
- **Go 네트워크 / PGWire 계층의 압도적 확장성 확인**:
  - 10,000개 TCP 동시 연결을 **0.52초** 만에 수락하고, 5초 동안 **206만 건(455k TPS)**을 에러 0건으로 처리.
  - 10,000개 동시 연결 유지 상태에서 프로세스 메모리 **350 MB**, OS 스레드 **85개**에 불과.
- **실제 테이블 쿼리에서의 병목 (~2,000 연결에서 `-31802` 차단)**:
  - 실제 테이블 조회(`SELECT ... FROM tbl WHERE id = ...`)를 2,000개 이상 동시 연결로 수행하면 WiredTiger **`code -31802` (`WT_ERROR`: `session_max=2000` 한도 초과)** 발생.
  - 서버 기동 배너에는 `[Session Pooler] Max Workers: 144, Max Idle Sessions: 64 (No PgBouncer required)`로 표기되나, 실제 내부 구현은 클라이언트 연결당 스토리지 세션(`cs.Session`)을 **1:1 영구 고정(Pinning)**하고 있어 PgBouncer 수준의 멀티플렉싱이 작동하지 않음.

### 1.2 코드베이스 전수 감사로 식별된 5대 1:1 고정 결함
`/tmp/commit.txt`가 지적한 `ExecutePointLookup` 외에도, 코드베이스 감사 결과 **총 5곳의 구조적 결함**이 복합적으로 1:1 세션 고갈을 유발하고 있음이 확인됨:

| # | 위치 | 현재 동작 (문제점) | 10,000 연결 시 결과 |
| :--- | :--- | :--- | :--- |
| **1** | [`pkg/engine/coordinator_impl.go:658-708`](../../pkg/engine/coordinator_impl.go) (`GetOrCreateSession`) | 클라이언트 첫 진입 시 무조건 `c.pool.AcquireSession()`으로 `cs.Session`을 즉시 할당 및 영구 바인딩 | 유휴 연결이나 `SELECT 1`만 날려도 2,000개에서 즉시 `-31802` 폭발 |
| **2** | [`pkg/engine/sqlexec.go:455`](../../pkg/engine/sqlexec.go) (`ExecuteSessionSQLContext`) | 모든 최상위 쿼리마다 `ensureClientStorageSession(cs)`를 호출해 `cs.Session`을 영구 고정 | 단발성 Autocommit 쿼리 1회만으로 세션 1개 영구 점유 |
| **3** | [`pkg/engine/sqlexec_pointlookup.go:248`](../../pkg/engine/sqlexec_pointlookup.go) (`ExecutePointLookup`) | `tx == nil` Autocommit Point Lookup 시 `ensureClientStorageSession(cs)` 호출 후 반납 없이 영구 고정 + `AcquireWorker` 우회 | 2,000+ 연결이 Point Lookup을 실행하는 순간 `session_max=2000` 초과 |
| **4** | [`pkg/engine/sqlexec.go:882-1040`](../../pkg/engine/sqlexec.go) (`CommitSessionTx`, `RollbackSessionTx`) | 명시적 `COMMIT`/`ROLLBACK` 완료 후에도 `cs.Session`을 떼지 않고 5분 Idle Reaper까지 방치 | 트랜잭션이 끝난 유휴 클라이언트들이 WT 세션을 수 분간 점유 |
| **5** | [`pkg/engine/session_pool.go:168-239`](../../pkg/engine/session_pool.go) (`SessionPool.AcquireSession`) | **`MaxActiveSessions` 상한(세마포어) 부재** + 단일 `sync.Mutex` 경합 + 매 `ReleaseSession`마다 CGo `WTSession.Reset()` 강제 호출 | 동시 스파이크 시 무제한 `NewSession()` 호출로 `-31802` 유발 및 커서 캐시 무효화 |

---

## 2. 핵심 아키텍처 설계: 진정한 내장 트랜잭션/스테이트먼트 멀티플렉싱

### 2.1 LionSQL만의 구조적 우위 (PgBouncer 대비 상위 호환)
일반적인 외부 PgBouncer Transaction Pooling은 임시 테이블(`#temp`), Prepared Statement, `SET` 세션 변수, `USE <db>`, `LASTVAL()`을 깨뜨리는 치명적 단점이 있습니다.
그러나 코드베이스 감사 결과, **LionSQL의 모든 SQL 세션 상태는 이미 스토리지 세션(`storage.Session`)이 아닌 Go 메모리 객체(`ClientSession`)에 100% 분리 보관**되어 있습니다:
- `ClientSession` 소유 상태 (연결 전체 수명주기 유지): `Database`, `Dialect`, `Vars`, `VarTypes`, `TempTableMap`, `EphemeralTables`, `PreparedStmts`, `Cursors`, `lastSeqVals`, `User`
- `storage.Session` 소유 상태 (오직 활성 ACID 트랜잭션 실행 순간만 필요): WiredTiger `WT_SESSION`, 커서 캐시, 활성 `WTTx` / `MemTx` 스냅샷

따라서 **클라이언트 연결(Go `ClientSession`: 10,000+개)과 물리 스토리지 세션(`storage.Session`: <= 256개)의 생명주기를 완전히 분리**하면, **Prepared Statement / `#temp` / `SET` / `USE` 100% 호환성을 유지하면서 동시에 10,000+ 동시 연결을 256개 이하의 WiredTiger 세션으로 멀티플렉싱**할 수 있습니다.

### 2.2 세션 수명주기 상태 전이 모델

```
┌──────────────────────────────────────────────────────────────────────────────┐
│                10,000+ ClientSession (Go 경량 객체, ~수 KB)                    │
│   (Vars, PreparedStmts, TempTableMap, Database, Dialect, User 100% 유지)      │
└──────────────────────────┬─────────────────────────────┬─────────────────────┘
                           │                             │
        [경로 A: Autocommit 쿼리]             [경로 B: 명시적 트랜잭션]
        (Point Lookup, SELECT, DML, SP)       (BEGIN ... DML ... COMMIT/ROLLBACK)
                           │                             │
                           ▼                             ▼
           ┌───────────────────────────┐   ┌─────────────────────────────────┐
           │ Statement-Level Lease     │   │ Transaction-Level Pinning       │
           │ 1. cs.Session = nil 유지  │   │ 1. BEGIN 시 Lease ➔ cs.Session  │
           │ 2. Pool에서 즉석 대여     │   │ 2. TranCount > 0 동안 고정 유지 │
           │ 3. 쿼리 종료 즉시 반납    │   │ 3. 최상위 COMMIT/ROLLBACK 즉시  │
           │    (clean fast-return)    │   │    detach & Pool 즉시 반납      │
           └──────────────┬────────────┘   └───────────────┬─────────────────┘
                          │                                │
                          ▼                                ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│            Bounded Lock-Free SessionPool (채널 기반, 상한 <= 256)             │
│  - MaxActiveSessions (기본 256, session_max 이하 엄격 상한 + Backpressure)   │
│  - Fast-Path Buffered Channel (idleCh chan storage.Session, 무잠금 대여/반납)│
│  - Clean Release (Autocommit RO) vs Reset Release (Explicit TX / Error)     │
│  - Background Sweep (Idle TTL 회수 + 주기적 WT session_reset 유지)           │
└──────────────────────────────────────────────────────────────────────────────┘
                          │
                          ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│            WiredTiger Engine (session_max=2000 유지, 실사용 <= 256)          │
│       -31802 원천 차단 | 커서 캐시 상시 Warm | CGo open/close 0회            │
└──────────────────────────────────────────────────────────────────────────────┘
```

---

## 3. 세부 모듈별 설계 및 변경 계획

### 3.1 Bounded High-Throughput `SessionPool` 고도화 (`pkg/engine/session_pool.go`)
1. **`PoolConfig` 확장 (`[RULE:BoundedBuffers]`)**:
   - `MaxActiveSessions int`: 스토리지 엔진에서 동시에 생성/활성화할 수 있는 물리 `storage.Session`의 **엄격한 상한** (기본값: `256`, 최소 `max(MaxWorkers*2, 128)`, WiredTiger `session_max`보다 항상 안전하게 작게 유지).
   - `MaxIdleSessions int`: 기본값을 `64`에서 **`min(MaxActiveSessions, 256)`** (기본 `256`)으로 상향하여, 활성 풀 전체가 커서 캐시를 따뜻하게 유지한 채 재사용되도록 개선 (CGo `open_session`/`close_session` 스래싱 완전 제거).
2. **하드 바운드 세마포어 + 컨텍스트 백프레셔 (`AcquireSessionContext(ctx)`)**:
   - `semSessions chan struct{}` (용량 = `MaxActiveSessions`) 도입.
   - 10,000개 고루틴이 동시에 Point Lookup을 폭주시켜도 최대 `MaxActiveSessions`(256개)까지만 물리 WT 세션을 생성하며, 257번째 요청은 `semSessions`에서 수 µs 대기(Backpressure) 후 즉각 슬롯을 이어받아 실행 (`-31802` 구조적 불가능).
   - `ctx.Done()` 및 `AcquireTimeout` 초과 시 `ErrPoolTimeout` / `ctx.Err()`로 협조적 취소 (`[RULE:CooperativeAbort]`).
   - 기존 `AcquireSession()`은 `AcquireSessionContext(context.Background())` 래퍼로 하위 호환성 유지.
3. **고속 채널 기반 Idle Pool + Clean/Reset 이원 반납 (Hot-Path 무경합)**:
   - 기존 단일 `p.mu.Lock()` 슬라이스 대신 `idleCh chan idleSessionItem` (버퍼 크기 `MaxIdleSessions`) 도입:
     - **대여 Fast-Path**: `select { case item := <-p.idleCh: ... default: engine.NewSession() }` — 단일 뮤텍스 락 경합 제거!
     - **반납 이원화**:
       - `ReleaseCleanSession(sess storage.Session)`: 정상 종료된 Autocommit 읽기/단일문(이미 `tx.Rollback()`/`tx.Commit()` 완료 확인됨)용. **CGo `WTSession.Reset()` 호출을 생략**하여 WiredTiger `cursorCache`를 따뜻하게 유지하고 `pgbench` 초고속 성능 보존.
       - `ReleaseSession(sess storage.Session)`: 명시적 트랜잭션 종료, 에러 발생, 연결 강제 종료용. 안전하게 `sess.Reset()` 수행 후 반납(기존 동작 100% 보존).
     - **배경 `Sweep()` 유지**: 유휴 세션의 `IdleSessionTTL` 만료 회수 및 `SweepInterval` 주기적 `Reset()`은 그대로 유지하여 WiredTiger 60분 idle sweep 경고 방지.
4. **관측성 메트릭 보강 (`PoolStats`)**:
   - `MaxActiveSessions`, `SessionWaits`, `SessionTimeouts` 추가 및 Prometheus/기동 배너 반영.

### 3.2 `ClientSession` 지연/트랜잭션 한정 바인딩 (`pkg/engine/coordinator_impl.go`, `pkg/engine/sqlexec.go`)
1. **`GetOrCreateSession(id)` (`coordinator_impl.go:647`)**:
   - 연결 생성 시 **물리 스토리지 세션을 미리 점유하지 않음** (`Session: nil`, `TxMgr: tx.NewManager(id, nil, c.engine, nil)`).
   - 10,000개 클라이언트가 동시에 접속해도 WiredTiger 세션 소비량 = **0개**!
2. **`ExecuteSessionSQLContext` (`sqlexec.go:454`)**:
   - 무조건 호출하던 `s.ensureClientStorageSession(cs)` 제거.
   - `BEGIN TRANSACTION` 진입 시(`BeginSessionTx` 및 `execSingleStatement` 내 `BEGIN`)에만 `ensureClientStorageSession(cs)`로 세션을 지연 획득하여 `cs.Session`과 `cs.TxMgr`에 바인딩.
3. **트랜잭션 종료 시 즉시 분리 및 풀 반납 (`sqlexec.go` `detachClientStorageSession`)**:
   - 최상위 `CommitSessionTx` (단, `TranCount == 1 -> 0`일 때), `RollbackSessionTx`, 배치 실패 시 자동 롤백, `ResetSession` 완료 직후:
     - `cs.Mu.Lock()` 하에서 `cs.Tx() == nil && !cs.sessInUse` 검증 후 `sess := cs.Session; cs.Session = nil; cs.TxMgr.SetSession(nil)` 수행.
     - 락 해제 후 `s.pool.ReleaseSession(sess)` 호출 (트랜잭션 종료이므로 안전하게 `Reset()` 후 풀 반납).
4. **`acquireSessionForQuery(cs)` (`coordinator_impl.go:713`)**:
   - **활성 트랜잭션(`cs.Session != nil && !cs.sessInUse`)**: 기존처럼 `cs.Session` 고정 임대(트랜잭션 내부 Zero-Pool-Bypass 불변식 100% 유지).
   - **Autocommit (`cs.Session == nil`)**: `c.pool.AcquireSessionContext(ctx)`에서 즉석 대여 후 쿼리 완료 시 `c.pool.ReleaseCleanSession(sess)` (정상 종료 시) 또는 `c.pool.ReleaseSession(sess)` (에러 시)로 **즉시 반납**.
   - **Idle Reaper (`ReapIdleClientSessions`)**:
     - Autocommit 연결은 이미 `cs.Session == nil`이므로 스토리지 세션을 점유하지 않음.
     - `BEGIN` 후 커밋 없이 방치된 **Idle-in-Transaction** 연결만 `ClientSessionIdleTTL` 초과 시 강제 롤백 + `cs.Session` 분리 및 풀 반납.

### 3.3 `ExecutePointLookup` 고속 풀링 전환 (`pkg/engine/sqlexec_pointlookup.go`)
- 현재 코드 (246~278행): `ensureClientStorageSession(cs)`로 영구 고정 + `tx == nil` 시 `cs.Session` 직접 사용(동시성/고갈 유발).
- 개선 설계:
  - `cs.Tx() != nil` (명시적 트랜잭션 내부): 기존처럼 `tx = cs.Tx()` 그대로 사용.
  - `cs.Tx() == nil` (Autocommit Point Lookup):
    - `cs.Session`을 절대 고정하지 않고, `s.pool.AcquireSessionContext(ctx)`에서 즉시 대여 (`defer s.pool.ReleaseCleanSession(leasedSess)`).
    - `leasedSess.BeginTx(storage.TxOptions{ReadOnly: true})` ➔ `tx.GetRow(...)` ➔ `tx.Rollback()` ➔ `ReleaseCleanSession(leasedSess)` (에러 시 `ReleaseSession(leasedSess)`).
    - **효과**: `ExecutePointLookup`은 여전히 `AcquireWorker`와 `TxMgr.Lock`을 우회하는 초고속 경로를 유지하면서도, `SessionPool.semSessions`(<= 256)로 완벽히 통제되어 10,000개 동시 요청에서도 `-31802`가 **절대 발생하지 않음**!

### 3.4 서버 기동 설정 및 WiredTiger `session_max` 정합화 (`cmd/lionsql/server.go`)
- 현재 [`cmd/lionsql/server.go:565-569`](../../cmd/lionsql/server.go#L565-L569):
  ```go
  if cfg.Resources.WTSessionMax > 0 {
      wtEng.SetSessionMax(cfg.Resources.WTSessionMax)
  } else if cfg.Resources.MaxConnections > 0 {
      wtEng.SetSessionMax(cfg.Resources.MaxConnections + 64) // 10,000이면 WT에 10,064 세션 강제!
  }
  ```
- 개선 설계:
  - `MaxConnections`(예: 10,000)와 `PoolConfig.MaxActiveSessions`(기본 256)를 명확히 분리.
  - WiredTiger `session_max`는 명시적 `WTSessionMax` 지정이 없으면 `max(2000, MaxActiveSessions + 256)`으로 설정하여 불필요한 10,000개 C 세션 테이블 메모리 낭비를 방지.
  - 기동 배너에 `Max Clients`, `Max Workers`, `Max Active Storage Sessions`, `Max Idle Sessions`를 명확히 출력.

### 3.5 기존 테스트 스위트 영향도 분석 및 정합화
코드베이스 감사에서 기존 1:1 고정 동작을 전제로 작성된 테스트 4건을 사전 식별함:
1. [`pkg/engine/session_transaction_invariant_test.go`](../../pkg/engine/session_transaction_invariant_test.go) (`TestSessionTransactionInvariant_ZeroPoolBypass`):
   - `GetOrCreateSession` 직후가 아닌 `BEGIN TRANSACTION` 이후 `cs.Session` 고정 및 Zero-Pool-Bypass 검증으로 업데이트 + Autocommit 시 `cs.Session == nil` 및 풀 즉시 반납 검증 추가.
2. [`pkg/engine/session_pool_sweep_test.go`](../../pkg/engine/session_pool_sweep_test.go) (`TestCoordinator_IdleReapedSession_ReacquiresOnNextQuery`):
   - Autocommit 쿼리 완료 후 `cs.Session == nil` 즉시 반납 확인 + Idle-in-Transaction 방치 세션 회수 후 다음 쿼리 정상 실행 검증으로 정합화.
3. [`pkg/engine/session_disconnect_rollback_regression_test.go`](../../pkg/engine/session_disconnect_rollback_regression_test.go):
   - 활성 트랜잭션 중 연결 종료 시 in-flight 쿼리 완료 전 조기 풀 반납 금지 불변식 유지 확인 및 테스트 보강.
4. [`pkg/engine/savepoint_ddl_rollback_test.go`](../../pkg/engine/savepoint_ddl_rollback_test.go):
   - `cs.Session.BeginTx` 직접 호출부에서 `ensureClientStorageSession` 또는 `BeginSessionTx` 사용으로 정합화.

---

## 4. 5단계 실행 로드맵

```
┌──────────────────────────────────────────────────────────────────────────────┐
│              ARCH-TRUE-SESSION-POOLING-10K-1 추진 로드맵                      │
├──────────────────────────────────────────────────────────────────────────────┤
│  Phase 1. [Bounded Fast SessionPool] MaxActiveSessions 세마포어,             │
│           idleCh 채널 풀, AcquireSessionContext, ReleaseCleanSession 구현    │
│                                    │                                         │
│  Phase 2. [Transaction/Statement Decoupling] GetOrCreateSession 지연 바인딩, │
│           Autocommit 즉시 반납, COMMIT/ROLLBACK 시 cs.Session 즉시 분리       │
│                                    │                                         │
│  Phase 3. [PointLookup & CLI Alignment] ExecutePointLookup 풀 대여 전환,     │
│           cmd/lionsql/server.go WTSessionMax & 풀 사이징 분리                │
│                                    │                                         │
│  Phase 4. [10k 연결 & WiredTiger -31802 검증] 기존 세션 테스트 정합화 +      │
│           2,500~10,000 동시 클라이언트 + WiredTiger(session_max=500/2000)    │
│           테이블 Point Lookup & DML 무에러(0건) 스트레스 테스트 + 벤치마크   │
│                                    │                                         │
│  Phase 5. [3단계 파이프라인 검증] Build ➔ Test(-race) ➔ Commit & Push        │
└──────────────────────────────────────────────────────────────────────────────┘
```

---

## 5. 정량적 검증 기준 (Acceptance Criteria)

1. **WiredTiger `session_max` 초과(`-31802`) 완전 근절 테스트**:
   - WiredTiger 엔진을 의도적으로 낮은 `session_max=128` + `PoolConfig{MaxActiveSessions: 64}`로 열고, **2,500개 동시 클라이언트 세션**이 실제 테이블 `ExecutePointLookup`, `SELECT`, `UPDATE`, `BEGIN...COMMIT`을 병렬 실행:
     - **`-31802` 에러 0건**, 전체 요청 **100% 성공**.
     - 테스트 전 구간에서 `Pool.Stats().ActiveSessions <= 64` 엄격 유지.
     - 테스트 종료 후 유휴 클라이언트 2,500개가 열려 있는 상태에서 물리 활성 세션 **`ActiveSessions == 0`**.
2. **10,000 동시 클라이언트 멀티플렉싱 검증 (In-Memory / PGWire)**:
   - 10,000개 클라이언트 세션이 `ClientSession` 상태(`SET`, `USE`, `PreparedStmt`)를 유지하면서 테이블 Point Lookup 실행 시 물리 스토리지 세션 생성 총량 `<= MaxActiveSessions(256)` 유지 및 에러 0건.
3. **세션 상태 보존 및 ACID 격리 100% 유지**:
   - 명시적 `BEGIN` ~ `COMMIT`/`ROLLBACK` 중에는 동일 `cs.Session` 고정 유지(스냅샷/세이브포인트/격리성 100% 보장).
   - Autocommit 전후로 `Vars`, `Database`, `TempTableMap`, `PreparedStmts`, `LASTVAL()` 100% 유지.
4. **성능 무회귀 (Zero Performance Regression)**:
   - `ReleaseCleanSession`을 통한 Warm 커서 캐시 유지로 `ExecutePointLookup` 및 `TestRegression_TransferFundsPerfGate` / `pkg/storage/wiredtiger` 성능 게이트(>= 50,000 TPS) 100% 통과.
5. **3단계 파이프라인 (`[RULE:PipelineVerification]`)**:
   - `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -race ./pkg/storage/... ./pkg/engine/... ./pkg/wire/...` (0 Data Race, 100% PASS)
