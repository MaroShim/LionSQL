# LionSQL 2차 4대 고위험 시스템 심층 감사 및 완치 계획서 (`ROUND2_4_AREAS_DEEP_AUDIT_PLAN.ko.md`)

## 1. 개요 및 목적
1차 5대 핵심 영역(트랜잭션, 보조 인덱스, 볼케이노 스필, 와이어 단선, 카탈로그 동시성) 감사를 성공적으로 완수한 데 이어, 데이터베이스 엔진의 상태 공간(State Space) 전이 및 서브시스템 간 경계면에서 발생할 수 있는 **차기 4대 고위험 시스템 결함**을 선제적으로 발굴하고 완치합니다.

본 감사는 단일 세션 내 **Dual-AI 2중 적대적 분석(Antigravity Lens × Claude Lens)**을 동일하게 적용하며, 발굴된 모든 취약점은 **엄격한 TDD Red-Green (실패 재현 테스트 ➔ 최소 패치 ➔ Race Sweep ➔ 커밋)** 파이프라인으로 무결성을 검증합니다.

---

## 2. 차기 4대 심층 감사 대상 영역

### 영역 1: 커넥션 풀 세션 오염 및 무균 반환 방어 (`AUDIT-POOL-STATE-POISONING-ZERO-LEAK-1`)
- **타겟 패키지**: `pkg/engine` (`session_pool.go`, `session.go`, `coordinator_impl.go`)
- **감사 초점**:
  1. 클라이언트 연결이 풀(Pool)로 반환되거나 `sp_reset_connection`이 호출될 때, 이전 클라이언트의 세션 임시 테이블(`#temp`), 테이블 변수(`@tv`), 트랜잭션 Private Workspace가 물리적으로 완전히 파기되는가?
  2. 세션 변수(`@@IDENTITY`, `@@ROWCOUNT`, `SET IDENTITY_INSERT`, `SET TRANSACTION ISOLATION LEVEL`, `SET ANSI_NULLS`)가 안전한 기본값으로 재설정되어 다음 사용자에게 테넌트 데이터 또는 상태 오염(State Poisoning)이 전파되지 않는가?
  3. 열린 트랜잭션이 잔존한 상태에서 풀로 반환될 때, 자동 롤백 및 하위 락 해제가 누락 없이 완벽히 수행되는가?

### 영역 2: DDL 스키마 변경 시 바이트코드 플랜 캐시 무효화 (`AUDIT-PLAN-CACHE-DDL-INVALIDATION-1`)
- **타겟 패키지**: `pkg/proc/runtime` (`plan_cache.go`, `vm.go`), `pkg/engine` (`sqlexec_ddl.go`, `pk_bypass.go`)
- **감사 초점**:
  1. `ALTER TABLE ADD/DROP COLUMN`, `CREATE/DROP INDEX`, `RENAME TABLE` 등의 DDL 실행 시 컴파일된 바이트코드 캐시(`runtime.PlanCache`), AST 플랜 캐시(`proc.PlanCache`), PK 바이패스 슬롯(`pkBypassCache`)이 즉각적이고 완벽하게 무효화되는가?
  2. 스키마가 변경된 후 이전 플랜이 캐시에서 반환되어, 변경된 컬럼 오프셋이나 삭제된 인덱스를 참조하여 메모리 오염, 잘못된 데이터 읽기, 또는 런타임 패닉을 유발하지 않는가?
  3. 고동시성 워커 환경에서 플랜 캐시 제거와 새 쿼리 컴파일 간 Data Race가 발생하지 않는가?

### 영역 3: 단축 평가(Short-Circuit) 누락 및 표현식 런타임 패일세이프 (`AUDIT-VOLCANO-EXPR-SHORT-CIRCUIT-FAILSAFE-1`)
- **타겟 패키지**: `pkg/execution`, `pkg/proc` (`eval.go`, `builtins_*.go`, `compiler.go`)
- **감사 초점**:
  1. `CASE WHEN cond THEN expr1 ELSE expr2 END`, `COALESCE`, `NULLIF`, `AND`, `OR` 등 논리적 분기문에서 조건이 거짓인 분기의 표현식을 불필요하게 선행 평가(Eager Evaluation)하지 않는가?
  2. 예: `SELECT CASE WHEN x = 0 THEN 0 ELSE 100 / x END` 또는 유효하지 않은 타입 변환(`CAST('bad' AS INT)`)이 거짓 분기에 위치할 때 런타임 Divide-by-Zero 패닉이나 예외를 유발하여 쿼리 전체가 비정상 중단되지 않는가?
  3. 볼케이노 엔진의 프로젝션 및 필터 평가기가 3치 논리(Three-Valued Logic: TRUE, FALSE, UNKNOWN) 및 NULL 단축 평가를 완벽하게 준수하는가?

### 영역 4: TDS 다중 구문 배치 및 어텐션 취소 토큰 레이스 (`AUDIT-TDS-BATCH-ATTENTION-RACE-1`)
- **타겟 패키지**: `pkg/wire/tds` (`server.go`, `tokens.go`, `batch.go`)
- **감사 초점**:
  1. 클라이언트가 여러 쿼리를 하나의 SQL 배치 패킷(`SELECT 1; SELECT 2; SELECT 3;`)으로 전송했을 때, 중간 쿼리 실행 도중 `ATTENTION(0x06)` 취소 요청이 도착하면 후속 쿼리 실행이 즉각 중단되는가?
  2. 어텐션 수신 후 TDS 토큰 스트림(`DONE`, `ERROR`, `ENVCHANGE`)의 패킷 동기화가 어긋나 클라이언트 드라이버(ADO.NET, JDBC, mssql-cli)가 무한 대기나 프로토콜 파싱 에러를 겪지 않는가?
  3. 어텐션 핸들러와 쿼리 실행 워커 고루틴 간의 취소 컨텍스트(`ctx.Cancel()`) 전파가 지연되거나 소실되지 않는가?

---

## 3. 다차원 검증 기법 (Dual-AI 4대 축 통합)

| 검증 축 | 기법 및 도구 | 주요 실행 내용 |
| :--- | :--- | :--- |
| **축 1: 정적 불변식 추적** | AST/콜그래프 분석, 정적 락 DAG 추적 | 세션 리셋 경로 전수 검사, 플랜 캐시 키 해싱 및 무효화 전파 경로 정적 분석 |
| **축 2: 적대적 결함 주입** | 소켓 카오스 인젝션, 동시 DDL 스트레스 | 배치 쿼리 중 어텐션 패킷 주입, 동시 DDL 중 캐시된 플랜 반복 호출, 불량 표현식 퍼징 |
| **축 3: 동적 하네스 실측** | `go test -race`, 동시성 하네스 | 고동시성 풀 세션 재사용 시 상태 누출 실측, Divide-by-Zero 및 패닉 방어 검증 |
| **축 4: 전수 TDD Red-Green 완치** | 엄격한 Red-Green 파이프라인 | 결함 100% 재현 테스트 우선 구현 ➔ 최소 단위 패치 ➔ Race Sweep ➔ 3-Stage Pipeline Commit |

---

## 4. 스프린트 태스크 등록

- `AUDIT-POOL-STATE-POISONING-ZERO-LEAK-1` (Priority 1, Milestone v1.0-GA, Domain: Engine)
- `AUDIT-PLAN-CACHE-DDL-INVALIDATION-1` (Priority 1, Milestone v1.0-GA, Domain: Execution)
- `AUDIT-VOLCANO-EXPR-SHORT-CIRCUIT-FAILSAFE-1` (Priority 1, Milestone v1.0-GA, Domain: Execution)
- `AUDIT-TDS-BATCH-ATTENTION-RACE-1` (Priority 1, Milestone v1.0-GA, Domain: Wire)
