# WiredTiger 크로스 플랫폼 명시적 `isolation=snapshot` 격리 정합화 계획서 (`WT_SNAPSHOT_ISOLATION_PARITY_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **개정 일자**: 2026-12-01 (구현 및 검증 완료: `go_wt_open_session` 및 `go_wt_session_begin`에 `"isolation=snapshot"` 명시 강제, Lost Update 회귀 테스트 추가)  
> **상태**: 구현 및 실측 검증 완료 (Completed & Verified)  
> **과제 식별 코드**: `FIX-WT-SNAPSHOT-ISOLATION-PARITY-1`  
> **관련 규칙**: `[RULE:HermeticParity]`, `[RULE:ZeroAllocation]`, `[RULE:PlanPersistence]`, `[RULE:PipelineVerification]`, `[Invariant 3: Snapshot Isolation]`

---

## 1. 장애 현상 및 근본 원인 (`/tmp/error2.txt`)

### 1.1 플랫폼별 상반된 테스트 결과
커밋 `499cd323`에서 추가된 `TestSpinYieldRetry_Tier2_WiredTiger_SingleRowHotspotACID` 실행 시:
- **macOS / Windows 벤더링 (WiredTiger 11.x)**: `open_session(NULL)` 기본 isolation이 **`snapshot`** ➔ 동시 갱신 시 `WT_ROLLBACK` 발생 ➔ **100% PASS (Lost Update 0건)**.
- **Linux Ubuntu 24.04 apt (`libwiredtiger-dev 3.2.1-1ubuntu1`)**: `/usr/include/wiredtiger.h`의 기본 isolation이 **`read-committed`** ➔ **Lost Update 발생 ➔ FAIL**.

### 1.2 Lost Update 발생 메커니즘
1. [`pkg/storage/wiredtiger/wt_engine.go:83-85`](../../pkg/storage/wiredtiger/wt_engine.go)의 `go_wt_open_session`이 `conn->open_session(conn, NULL, NULL, sessionp)`으로, `:2827`의 `BeginTx`가 `C.go_wt_session_begin(s.sess, nil)`로 호출되어 WiredTiger 버전별 기본 격리 수준에 암묵적으로 의존함.
2. Ubuntu `libwiredtiger 3.2.1`에서는 `read-committed`가 기본값이므로:
   - `T1`, `T2`가 동시에 `balance = 10`을 읽음
   - `T1`이 `11`로 갱신 후 커밋 및 쓰기 락 해제
   - 직후 `T2`가 쓰기 락을 획득하고 `11`로 덮어쓰기를 시도할 때, `read-committed` 모드라 WiredTiger가 `WT_ROLLBACK`을 반환하지 않고 **Last-Write-Wins로 커밋**하여 `+1` 증발(Lost Update) 발생.

---

## 2. 수정 아키텍처 (Zero-Allocation CGo 정적 리터럴 방식)

매 트랜잭션(`BeginTx`)마다 Go에서 `C.CString("isolation=snapshot")` + `C.free`를 호출하면 146k TPS 핫패스에서 불필요한 C 힙 할당이 발생합니다 (`[RULE:ZeroAllocation]`).
따라서 CGo 정적 래퍼 2곳에서 **정적 C 문자열 리터럴 `"isolation=snapshot"`**을 직접 전달하여 **0 할당 + 모든 내부/사용자 트랜잭션 100% 일괄 커버**를 달성합니다.

### 2.1 [`pkg/storage/wiredtiger/wt_engine.go`](../../pkg/storage/wiredtiger/wt_engine.go) (2곳 수정)
1. **`go_wt_open_session` (`:83-85`)**:
   ```c
   static int go_wt_open_session(WT_CONNECTION *conn, WT_SESSION **sessionp) {
       return conn->open_session(conn, NULL, "isolation=snapshot", sessionp);
   }
   ```
   - 사용자 세션(`NewSession`), DDL/인덱스 백필 세션 등 모든 WiredTiger 세션의 기본 격리 수준을 버전에 무관하게 `snapshot`으로 고정.
2. **`go_wt_session_begin` (`:114-116`)**:
   ```c
   static int go_wt_session_begin(WT_SESSION *session, const char *config) {
       if (config == NULL || config[0] == '\0') {
           config = "isolation=snapshot";
       }
       return session->begin_transaction(session, config);
   }
   ```
   - `BeginTx` (`:2827`), `buildIndexEntries` (`:2109`), `removeIndexRange` (`:2208`) 등 모든 `go_wt_session_begin(sess, nil)` 호출에 `isolation=snapshot`을 명시 강제하면서도 C 힙 할당 0회 유지.

### 2.2 회귀 방지 테스트 추가 (`pkg/storage/wiredtiger/wt_engine_test.go`)
- **`TestWT_ExplicitSnapshotIsolation_PreventsLostUpdate`**:
  1. 두 트랜잭션 `T1`, `T2`가 동시에 `balance = 10`을 읽음.
  2. `T1`이 `11`로 갱신 후 `Commit()` 완료 (락 해제 상태).
  3. 직후 `T2`가 동일 행을 `11`로 갱신 시도(또는 커밋)할 때 **반드시 `ErrSerializationFailure` / `WT_ROLLBACK`으로 거부**되고, 최종 DB 값이 `11`로 보존되는지 결정론적으로 검증 (`[RULE:DeterministicTesting]`, `[RULE:HermeticParity]`).
  - Ubuntu `libwiredtiger 3.2.1`에서 `isolation=snapshot`이 빠지면 즉시 실패하는 영구 회귀 방어선 역할.

---

## 3. 검증 및 반영 절차 (`[RULE:PipelineVerification]`)
1. **Build**: `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. **Test (`-race`)**:
   - `go test -tags wiredtiger -v -race -run="TestWT_ExplicitSnapshotIsolation_PreventsLostUpdate|TestWiredTiger_PerfGate" ./pkg/storage/wiredtiger`
   - `go test -tags wiredtiger -v -race -run=TestSpinYieldRetry_Tier2_WiredTiger_SingleRowHotspotACID ./pkg/engine`
3. **Commit & Push**: `fix(storage/wiredtiger): enforce explicit isolation=snapshot on open_session and begin_transaction for WT 3.x/11.x parity (FIX-WT-SNAPSHOT-ISOLATION-PARITY-1)`
