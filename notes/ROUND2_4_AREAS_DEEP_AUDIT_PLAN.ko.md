# LionSQL 2차 4대 고위험 시스템 심층 감사 및 완치 계획서 (`ROUND2_4_AREAS_DEEP_AUDIT_PLAN.ko.md`)

## 1. 개요 및 목적
1차 5대 핵심 영역(트랜잭션, 보조 인덱스, 볼케이노 스필, 와이어 단선, 카탈로그 동시성) 감사를 성공적으로 완수한 데 이어, 데이터베이스 엔진의 상태 공간(State Space) 전이 및 서브시스템 간 경계면에서 발생할 수 있는 **차기 4대 고위험 시스템 결함**을 선제적으로 발굴하고 완치합니다.

본 감사는 단일 세션 내 **Dual-AI 2중 적대적 분석(Antigravity Lens × Claude Lens)**을 동일하게 적용하며, 발굴된 모든 취약점은 **엄격한 TDD Red-Green (실패 재현 테스트 ➔ 최소 패치 ➔ Race Sweep ➔ 커밋)** 파이프라인으로 무결성을 검증합니다.

---

## 2. 차기 4대 심층 감사 대상 영역 및 완치 결과

### 영역 1: 커넥션 풀 세션 오염 및 무균 반환 방어 (`AUDIT-POOL-STATE-POISONING-ZERO-LEAK-1`) [완료]
- **타겟 패키지**: `pkg/engine` (`session_pool.go`, `session.go`, `coordinator_impl.go`)
- **감사 결과 및 발굴 결함**:
  1. `ResetSessionWithOptions` 호출 시 트랜잭션 롤백 조건이 `cs.TxMgr != nil && cs.TxMgr.InTransaction()`에만 의존하여, 비정상 중단되었거나 에러 상태의 트랜잭션(`cs.Tx() != nil || cs.TxMgr.Current() != nil`)이 존재하는 경우 롤백이 누락될 수 있는 구조적 결함 발굴.
  2. 세션 취소 플래그(`CancelRequested`, `CancelFunc`, `RunningQuery`) 및 로컬 변수 슬롯(`LocalVars`)이 풀 반환 시 초기화되지 않아 다음 세션 사용자에게 취소 상태 또는 메모리 오염이 전파되는 취약점 발굴.
- **완치 조치**:
  - `ResetSessionWithOptions`에서 트랜잭션 롤백 조건을 `cs.TxMgr != nil && (cs.TxMgr.InTransaction() || cs.Tx() != nil || cs.TxMgr.Current() != nil)`로 방어벽 강화.
  - 세션 풀 반환 시 `CancelRequested = false`, `CancelFunc = nil`, `RunningQuery = ""`, `LocalVars = make(map[string]interface{})` 무균화 리셋 추가.
- **검증**: `pkg/engine/session_pool_poisoning_audit_test.go` 작성, 100% PASS with `-race`.
- **커밋**: `fc597e3f`

### 영역 2: DDL 스키마 변경 시 바이트코드 플랜 캐시 무효화 (`AUDIT-PLAN-CACHE-DDL-INVALIDATION-1`) [완료]
- **타겟 패키지**: `pkg/proc/runtime`, `pkg/wire`, `pkg/wire/tds`, `pkg/engine`
- **감사 결과 및 발굴 결함**:
  1. TDS 프로토콜 서버(`s.byteCache`)와 PGWire 프로토콜 서버(`s.byteCache`)가 Coordinator의 전역 플랜 캐시와 동기화되지 않고 독립 인스턴스를 유지할 수 있어, DDL 실행 후에도 stale 플랜이 실행될 위험 발굴.
  2. `InvalidatePKBypassCache()` 실행 시 바이트코드 플랜 캐시(`c.planCache.Clear()`) 호출이 누락되어 있던 결함 발굴.
  3. TDS(`TdsPreparedStatement`) 및 PGWire(`PreparedStatement`) 구조체에 `SchemaVersion uint64`가 없어, `ALTER TABLE DROP COLUMN` 등으로 스키마가 변경된 후에도 캐시된 쿼리 플랜이 구 스키마로 실행되어 패닉 또는 데이터 왜곡 위험 발굴.
- **완치 조치**:
  - `SQLCoordinator` 인터페이스에 `SchemaVersion() uint64` 및 `ValidatePreparedStatementSchema(query string) error` 계약 추가.
  - TDS 및 PGWire PreparedStatement 생성 시점의 `SchemaVersion`을 캡처하고, 실행 직전 글로벌 스키마 버전과 비교하여 스키마 진전 시 `ValidatePreparedStatementSchema`로 재검증 및 stale 플랜 무효화/Fail-Closed(Msg 207) 처리.
  - `syncCoordinatorCaches`를 통해 TDS/PGWire 서버의 바이트코드 캐시와 Coordinator 캐시 완전 일원화.
- **검증**: `pkg/wire/tds/plan_cache_invalidation_audit_test.go`, `pkg/wire/plan_cache_invalidation_audit_test.go` 작성, 100% PASS with `-race`.
- **커밋**: `a66051f6`

### 영역 3: 단축 평가(Short-Circuit) 누락 및 표현식 런타임 패일세이프 (`AUDIT-VOLCANO-EXPR-SHORT-CIRCUIT-FAILSAFE-1`) [완료]
- **타겟 패키지**: `pkg/planner`, `pkg/execution`, `pkg/proc`
- **감사 결과 및 발굴 결함**:
  1. `ValidateConstantDomainBounds`(`pkg/planner/validator.go`)가 AST를 순회하며 조건부 분기문(`COALESCE`, `CASE`, `IIF`, `NULLIF`, `OR`, `AND`) 내부에 위치한 0 나누기 리터럴(`100/0`)까지 무조건 정적으로 거부(`SQLSTATE 22012`)하여, SQL 표준 단축 평가 쿼리가 파싱 단계에서 거부되던 결함 발굴.
  2. 볼케이노 튜플 평가기(`pkg/execution/eval.go`)의 `EvalTupleExprWithContext`에서 `CaseExpr` 및 `FunctionCallExpr`을 처리하지 않아 매 행마다 `RowToMap` 변환 맵 할당이 발생하고 성능이 저하되던 문제 발굴.
  3. 불리언 논리 연산자(`AND`, `OR`)에서 비불리언(truthy/falsy) 값 단축 평가 미흡 및 VDBE 컴파일러의 `COALESCE` 다중 인자 조기 평가 결함 발굴.
- **완치 조치**:
  - `ValidateConstantDomainBounds`에 `inConditional` 플래그를 도입하여 조건 분기 내부의 0 나누기는 컴파일 시점 거부 대신 런타임 단축 평가로 위임.
  - `EvalTupleExprWithContext`에 `CaseExpr`, `COALESCE`, `IIF`, `NULLIF`를 네이티브 0-Alloc 경로로 구현하여 조건 만족 시 즉시 리턴하고 미평가 분기에서 0 나누기/오류 완전 격리.
  - VDBE 컴파일러에 `OpIsNotNull` 및 `OpJumpIfTrue` 기반 쇼트서킷 바이트코드 생성 도입.
- **검증**: `pkg/execution/short_circuit_audit_test.go` 작성, 100% PASS with `-race`.
- **커밋**: `f24ed2cd`

### 영역 4: TDS 다중 구문 배치 및 어텐션 취소 토큰 레이스 (`AUDIT-TDS-BATCH-ATTENTION-RACE-1`) [완료]
- **타겟 패키지**: `pkg/wire/tds` (`server.go`, `attention_race_audit_test.go`)
- **감사 결과 및 발굴 결함**:
  1. **Defect TDS-001 (P0)**: 트랜잭션 내부에서 준비된 문장(`sp_execute`) 실행 도중 클라이언트 Attention 패킷(0x06)이 도착하여 컨텍스트가 취소될 때, `executeVDBEPreparedFastPath`가 `ctx.Err() != nil` 검사보다 `cs.InTransaction() && runErr != nil` 검사를 먼저 수행하여 잘못된 `TokenError (0xAA, "context canceled")` 및 `TokenDoneProc` 패킷을 클라이언트에 선행 송출하던 중대 결함 발굴.
  2. 이로 인해 클라이언트는 `[ERROR] [DONEPROC] [DONEATTN]` 토큰 스트림을 수신하게 되어 MS-TDS 명세(어텐션 취소 시 Error 토큰 송출 금지, 오직 DoneAttn만 송출)를 위반하고 드라이버 desync 유발.
- **완치 조치**:
  - `executeVDBEPreparedFastPath`에서 `cs.ExecuteProgram(...)` 직후 즉시 `if ctx.Err() != nil { return true }`를 검사하도록 이동. 취소 발생 시 어떠한 Error/DoneProc 토큰도 송출하지 않고 `runQueryWithAttention`이 깨끗한 단일 Attention ACK(`TokenDone` with `DoneAttn 0x0020`)만을 반환하도록 보장.
  - 다중 구문 배치 취소 시 후속 구문 실행 차단 및 연속(Back-to-Back) 다중 어텐션 패킷 수신 시 데드락 없는 정상 복구 하네스 검증.
- **검증**: `pkg/wire/tds/attention_race_audit_test.go` 작성, 100% PASS with `-race`.
- **커밋**: `d3f2ce68`

---

## 3. 다차원 검증 기법 (Dual-AI 4대 축 통합 실행 결과)

| 검증 축 | 기법 및 도구 | 주요 실행 결과 |
| :--- | :--- | :--- |
| **축 1: 정적 불변식 추적** | AST/콜그래프 분석, 정적 락 DAG 추적 | 세션 리셋 경로 전수 검사 완료, 스키마 버전 락 검증, 플랜 캐시 전역 동기화 확립 |
| **축 2: 적대적 결함 주입** | 소켓 카오스 인젝션, 동시 DDL 스트레스 | 어텐션 패킷 레이스 인젝션, DDL 변경 직후 구버전 핸들 호출, 0 나누기 포함 복합 CASE/COALESCE 퍼징 |
| **축 3: 동적 하네스 실측** | `go test -race`, 동시성 하네스 | 고동시성 환경 레이스 컨디션 0건 확인, 순수 메모리 파이프 기반 무결점 통과 |
| **축 4: 전수 TDD Red-Green 완치** | 엄격한 Red-Green 파이프라인 | 4대 영역 전수 실패 재현 테스트(RED) 작성 ➔ 최소 단위 패치 ➔ 성공(GREEN) ➔ 3-Stage Pipeline Commit |

---

## 4. 최종 스프린트 태스크 상태 (Dual-Sync 완결)

- [x] `AUDIT-POOL-STATE-POISONING-ZERO-LEAK-1` (DONE, commit `fc597e3f`)
- [x] `AUDIT-PLAN-CACHE-DDL-INVALIDATION-1` (DONE, commit `a66051f6`)
- [x] `AUDIT-VOLCANO-EXPR-SHORT-CIRCUIT-FAILSAFE-1` (DONE, commit `f24ed2cd`)
- [x] `AUDIT-TDS-BATCH-ATTENTION-RACE-1` (DONE, commit `d3f2ce68`)
