# LionSQL v1.0 장시간 검증 종합 리포트 (24시간 소크 · 12시간 카오스 · 12시간 퍼징)

- **작성일**: 2026-12-26
- **대상 버전**: LionSQL v1.0.0 GA 사전 검증 (`v0.98.0` ~ `Unreleased`)
- **관련 문서**:
  - 검증 계획: [`notes/1_0_LONG_HORIZON_VERIFICATION_PLAN.ko.md`](../notes/1_0_LONG_HORIZON_VERIFICATION_PLAN.ko.md)
  - 변경 이력: [`CHANGELOG.md`](../CHANGELOG.md)
  - 릴리즈 게이트 개요: [`HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md`](HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.ko.md)

---

## 1. 종합 요약

LionSQL v1.0 GA 출시 전, **생존성(OOM·누수·단편화)**과 **정합성(데이터 레이스·인덱스 대칭성·엔진/프로토콜 동치성)**을 검증하기 위해 양대 스토리지 엔진(`memengine`, `wiredtiger`)과 이중 와이어 프로토콜(`PGWire`, `TDS`) 전반에 걸쳐 총 **72시간 상당(24h x 2 + 12h x 2)**의 장시간 연속 검증을 수행했으며, 최종 완주 기준 **전 항목 0건 결함으로 통과**했습니다.

| 검증 트랙 | 태스크 ID | 도구 / 대상 | 실행 시간 | 핵심 처리량 / 규모 | 최종 결과 |
| :--- | :--- | :--- | :---: | :--- | :---: |
| **In-Memory 24h 소크 및 단편화** | `TEST-OCC-FLAT-4` | `TestCompact_VarLenUpdateFragmentationAndSoak` (`memengine`) | `86400.11s` (24h) | 가변 길이 `UPDATE` 단편화 · AOF 컴팩션 연속 검증 | **PASS** (0 errors) |
| **WiredTiger 24h 소크** | `DURA-SOAK-1` | `cmd/soaktest` (`wiredtiger`, 8 workers) | `24h` | `17,276,547` ops (`200.0 ops/s`), `9,429,987` commits | **PASS** (누수 비율 `1.00`) |
| **12h `-race` 혼합 카오스 감사** | `CHAOS-INVARIANT-AUDIT-1` | `cmd/chaosaudit -engine=both` (`-race`, 4 workers) | `12h0m0.934s` | `58,546,543` ops (`mem` `47.5M` + `wt` `11.0M`), 감사 `1,440`회 | **PASS** (0 races, 0 위반) |
| **12h Differential & 프로토콜 퍼징** | `FUZZ-LONG-HORIZON-PARITY-1` | `cmd/spec_fuzz -oracle=all -protocol=true` (4 workers) | `12h0m0.378s` | `468,831` 테이블, `11,376,837` 쿼리 (`263.4 QPS`) | **PASS** (0 discrepancies) |

---

## 2. 트랙별 상세 검증 결과

### 2.1. 24시간 연속 안정성 소크 테스트 (2026-12-18 완료)

1. **In-Memory (`memengine`) — `TEST-OCC-FLAT-4`**
   - 실행 대상: `TestCompact_VarLenUpdateFragmentationAndSoak`
   - 실행 시간: **`86400.11s`** (24시간)
   - 검증 범위: 장시간 가변 길이 `UPDATE` 반복에 따른 메모리 단편화, AOF 컴팩션 안정성
   - 결과: **0 errors, PASS**

2. **WiredTiger (`wiredtiger`) — `cmd/soaktest`**
   - 구성: `8` workers, 목표 부하 `200.0 ops/s`, `24h` 연속 실행
   - 처리량:
     - 총 연산: **`17,276,547` ops**
     - 정상 커밋: **`9,429,987` acknowledged commits**
     - 재시도 가능 경합: `73,119` (`SQLSTATE 40001`)
     - 오류: **`0` errors**
   - 회계 불변식: **`SUM(balance) = 1000000`** 정확히 유지
   - 자원 누수 및 지연 지표 (초기 대비 최종 비율):
     - `rss_kb`: `266,656 KB` (ratio **`1.00`**)
     - `goroutines`: `28` (ratio **`1.00`**)
     - `open_fds`: `32` (ratio **`1.00`**)
     - `p99_latency_us`: `4,232 us` (ratio **`1.00`**, `p50=1.10ms`)

---

### 2.2. 12시간 `-race` 혼합 카오스 및 전역 불변식 감사 (`CHAOS-INVARIANT-AUDIT-1`, 2026-12-25 완료)

- **실행 명령**:
  ```bash
  ./bin/chaosaudit-race -engine=both -duration=12h -workers=4 -audit-interval=30s
  ```
- **검증 내용**:
  - 4개 동시 워커가 `INSERT`, 가변 길이 `UPDATE`, `DELETE`, 중첩 `SAVEPOINT`(`SAVE TRANSACTION` / `ROLLBACK TO`), `ALTER TABLE ADD/DROP COLUMN`, `CREATE/DROP INDEX`, `VACUUM`을 무작위로 혼합 실행
  - 30초마다 배리어를 걸고 전역 불변식 감사 패스를 수행하여 다음 3가지를 전수 확인:
    1. 보조 인덱스(`_idx_*`) 스캔 결과와 본 테이블 풀스캔 결과의 1:1 대칭성 (고아/누락 키 0건)
    2. DDL 직후 구버전/신버전 튜플 디코딩 오류 및 플랜 캐시 무효화 누락 0건
    3. `PK`/`UNIQUE` 중복 0건 및 `SUM(bal)` 회계 불변식 100% 유지
- **최종 완주 결과 (`exit code 0`)**:

| 엔진 | 시드 (`seed`) | 총 연산 (`ops`) | 감사 패스 (`audits`) | 경과 시간 | 데이터 레이스 / 불변식 위반 |
| :--- | :--- | :---: | :---: | :---: | :---: |
| **`mem`** | `1798127459990883000` | **`47,499,244`** | `720` | `6h0m0.097s` | **0 / 0** |
| **`wiredtiger`** | `1798127459991883003` | **`11,047,299`** | `720` | `6h0m0.837s` | **0 / 0** |
| **합계** | - | **`58,546,543`** | **`1,440`** | **`12h0m0.934s`** | **0 / 0** |

---

### 2.3. 12시간 Differential / Metamorphic & Wire Protocol 대칭성 퍼징 (`FUZZ-LONG-HORIZON-PARITY-1`, 2026-12-26 완료)

- **실행 명령**:
  ```bash
  ./bin/spec_fuzz -duration=12h -oracle=all -protocol=true -max-discrepancies=10 -report-interval=5m -v=false
  ```
- **검증 내용**:
  - 무작위 스키마(`TINYINT`, `DECIMAL(10,2)`, `VARCHAR(MAX)`, `BIT`, `DATETIME`), 복합 인덱스(`DESC INCLUDE`), 극단 경계값(`-9223372036854775808`, `9223372036854775807`, `NULL` 3값 논리식), 조인/서브쿼리/변형(Mutation)을 자동 생성
  - **Dual-Engine 동치성**: `memengine` vs `wiredtiger`
  - **논리/변형 오라클**: `NoREC`, `TLP`, `PQS`
  - **Wire Protocol 대칭성**: 인프로세스 `Coordinator.ExecuteSessionSQL` vs `PGWire(:5433)` vs `TDS(:1433)` 간 행 수, `NULL` 구분, 값 정규화, 에러 일관성(`22003`, `42883` 등) 대조
- **최종 완주 결과 (`exit code 0`)**:
  - 경과 시간: **`12h0m0.378s`**
  - 유효 시드: **`1798170705086923000`**
  - 퍼징 테이블: **`468,831`개**
  - 평가 쿼리: **`11,376,837`건** (**`263.4 QPS`**)
  - 검출 불일치 (`Discrepancies`): **`0`건**
  - 생성된 TDD 결함 파일 (`test/spec_defects`): **`0`개**

---

## 3. 검증 과정에서 발견 및 수정된 실제 결함

장시간 고경합 검증과 CI `-race` 검증을 통해, 단기 단위 테스트로는 재현하기 어려운 희귀 동시성 결함 2건을 조기에 발견하고 수정했습니다.

### 3.1. `memengine` `txPool` + 이중 `Rollback()` 경합으로 인한 `ErrTxClosed` 누출
- **발견 경로**: `chaosaudit-race` 1~3차 실행에서 약 2.2M ~ 20.3M ops 구간(`worker 3` / `worker 2` / `worker 1`)에서 간헐적으로 `[DELETE] execVBDEDML(explicit=false, eph=true): transaction is already closed` 발생.
- **근본 원인**:
  - `defer func() { _ = tx.Rollback() }()`와 에러 분기의 명시적 `_ = tx.Rollback()`이 함께 존재하는 임시 트랜잭션 경로에서, 첫 `Rollback()`이 `*memengine.Transaction`을 `eng.txPool`에 반환한 뒤 두 번째 `Rollback()`이 실행되기 전에 다른 워커가 동일한 포인터를 재할당받음.
  - 두 번째 `Rollback()` 진입 시 `inPool`이 다시 `false`이므로 다른 워커의 활성 트랜잭션을 강제로 닫아(`closed = true`) 버림. 양쪽 모두 `tx.mu.Lock()`으로 보호되어 Go `-race`에는 잡히지 않음.
- **근본 수정**:
  - `pkg/storage/memengine/tx.go`: `txPool`이 `*Transaction` 포인터 자체가 아닌 내부 컨테이너(`*txScratch`)만 풀링하도록 변경하고 `Rollback()` 완료 시 `tx.scratch`를 분리해, 오래된 `*Transaction` 포인터의 재호출이 다른 트랜잭션에 절대 영향을 주지 못하도록 차단(`[RULE:DoubleCloseSafety]`).
  - `pkg/engine/session.go`: `sessionTxWrapper`에 `rolledBack atomic.Bool` 가드를 추가해 `Rollback()` 호출을 멱등화.
  - 회귀 테스트 추가: `pkg/engine/session_tx_wrapper_test.go` (`TestSessionTxWrapper_DoubleRollbackDoesNotCloseRecycledTx`, `-race` PASS).
- **검증 확인**: 수정 후 재실행한 12시간 `chaosaudit-race`에서 `mem` `47,499,244` ops + `wiredtiger` `11,047,299` ops 동안 **`ErrTxClosed` 0건**으로 완주.

### 3.2. `RowLockQueue` 콜드 스타트 24워커 버스트 시 재시도 소진
- **발견 경로**: GitHub Actions `Dual-Engine & NoREC Differential Fuzzing` (`TestPGWire_WritableCTE_ReserveContention`, `-race`)에서 `worker 2 iter 0`가 `SQLSTATE 40001`로 실패.
- **근본 원인**: 24개 워커가 `HasActiveOrHot() == false`인 콜드 스타트에서 동시에 `attempt == 0`에 진입한 뒤, `heldLock` 획득 후 확장 재시도 한도(`maxRetries + 16 = 19`)가 동시 진입 워커 수(24)보다 작아 초기 경합이 해소되기 전에 소진됨.
- **수정**: `pkg/proc/runtime/vm.go`, `pkg/engine/sqlexec_explain.go`, `pkg/engine/prepared_dml.go`의 `RowLockQueue` 유계 확장 재시도 상한을 `+48`로 상향(`[RULE:BoundedBuffers]`).

---

## 4. 운영 메모 (테스트 하네스 안정성 개선)
- `cmd/chaosaudit/main.go`, `pkg/speckit/runner/runner.go`: `-race` 계측 및 동시 DDL 폭격 환경에서의 불필요한 로그 스팸을 줄이기 위해 하네스 내부 `SlowThreshold`를 `500ms`로 분리 상향 (제품 기본값 `DefaultSlowQueryThreshold = 50ms`는 그대로 유지).
- `cmd/chaosaudit/main.go`: 실패 시 정확한 SQL 단계를 즉시 특정할 수 있도록 `[BEGIN]`, `[UPDATE]`, `[INSERT]`, `[ROLLBACK_SP]`, `[COMMIT]`, `[DELETE]`, `[DDL]`, `[VACUUM]`, `[SELECT]` 에러 태그 추가.

---

## 5. 결론

- **생존성 (24h x 2)**: 메모리·FD·고루틴·`p99` 지연 누수 비율 `1.00`, 회계 불변식 유지, 0 errors.
- **동시성 정합성 (12h `-race` 카오스)**: 총 `58,546,543` ops / `1,440`회 전역 감사 패스 동안 데이터 레이스 0건, 인덱스-테이블/카탈로그/회계 불변식 위반 0건.
- **논리·프로토콜 동치성 (12h 퍼징)**: 총 `468,831`개 테이블 / `11,376,837`개 쿼리 평가 동안 엔진·오라클·와이어 프로토콜(`PGWire`/`TDS`) 불일치 0건.

이로써 LionSQL `v1.0.0 GA`를 위한 장시간 검증 트랙(`TEST-OCC-FLAT-4`, `CHAOS-INVARIANT-AUDIT-1`, `FUZZ-LONG-HORIZON-PARITY-1`)이 모두 완료되었습니다.
