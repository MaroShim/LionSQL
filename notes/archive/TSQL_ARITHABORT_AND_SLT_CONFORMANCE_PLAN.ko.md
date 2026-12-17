# LionSQL T-SQL SET ARITHABORT 세션 표준 규격 및 SQLLogicTest 100% 정합성 계획서

> - **Status**: DONE (Archived)

## 1. 개요 및 배경

### 1.1. 배경
SQLLogicTest(SLT)는 본래 SQLite의 정합성 검증용으로 설계된 블랙박스 관계대수 오라클 스위트(90개 파일, 527,068개 구문/쿼리)입니다.
- **SQLite**: `x / 0` ➔ `NULL` 반환 (비표준 동작).
- **PostgreSQL**: `x / 0` ➔ `ERROR: division by zero` (SQLSTATE 22012) 발생.
- **Microsoft SQL Server (T-SQL)**:
  - `SET ARITHABORT ON` (기본값): `Msg 8134, Level 16, State 1: Divide by zero error encountered` 발생.
  - `SET ARITHABORT OFF` & `SET ANSI_WARNINGS OFF`: 에러 대신 `NULL` 반환 (SQL Server 공식 문서 규격).

### 1.2. 아키텍처 결정 (CockroachDB 우회 취소 및 T-SQL 네이티브 표준 채택)
- 이전에 시도되었던 CockroachDB 530만 개 테스트셋 전환은 182만 개 인덱스 퍼징(fuzzing) 지연(10분 이상 소요)과 64비트 정수 별칭(`INT8`)으로 인한 T-SQL 32비트 오버플로우 규격과의 충돌로 인해 기각 및 롤백되었습니다.
- 엔진 내부에 `isSQLite` 같은 외래 방언 꼼수를 넣지 않고, **Microsoft SQL Server 공식 T-SQL 언어 규격인 `SET ARITHABORT` 및 `SET ANSI_WARNINGS`**를 엔진 세션 레벨에서 공식 지원합니다.
- 일반 프로덕션 환경(SSMS, DBeaver, PGWire, TDS)에서는 `ARITHABORT ON`이 기본 적용되어 엄격한 Fail-Closed 무결성이 보장되며, SLT 러너(`cmd/sqllogictest`)는 T-SQL 표준 세션 명령(`SET ARITHABORT OFF; SET ANSI_WARNINGS OFF;`)을 통해 90개 파일 전체 100% 정합성을 달성합니다.

---

## 2. 세부 구현 사양

### 2.1. 세션 상태 관리 (`pkg/engine/session.go`, `coordinator_impl.go`)
- `ClientSession.IsArithAbortOff() bool`: `cs.Vars["arithabort"] == false` 여부를 안전하게 확인.
- `Coordinator.SetSessionVar(id, name, val)`: 세션 설정 변수 외부 주입 SPI.
- `Coordinator.newPlannerForSession(cs)`: 세션의 `ArithAbortOff` 상태를 플래너에 전파.

### 2.2. 연산자 평가 계층 (`pkg/execution/eval.go`, `pkg/proc/eval.go`)
- `isArithAbortOff(sessionVars)`:
  - `false` (기본값): 0 나눗셈 시 `division by zero: divide by zero error encountered`, 32비트 오버플로우 시 `Msg 8115` 발생.
  - `true` (`SET ARITHABORT OFF`): SQL Server 규격대로 `NULL` 반환.

### 2.3. VDBE 가상 머신 계층 (`pkg/proc/runtime/vm.go`, `vm_dispatcher.go`)
- `VMFrame.arithAbortOff bool`: 파라미터 `arithabort`로부터 바인딩.
- `OpDiv`, `OpIntDiv`, `OpMod`, `OpAdd`, `OpSub`, `OpMul`: `arithAbortOff` 활성화 시 0 나눗셈 및 오버플로우에서 `NULL` 레지스터 세팅.

### 2.4. 플래너 상수 검증 계층 (`pkg/planner/validator.go`)
- `validateConstantBounds`: `arithAbortOff`가 `false`일 때만 컴파일 타임 상수 0 나눗셈을 `division by zero (SQLSTATE 22012)`로 Fail-Closed 차단하고, `true`일 때는 런타임 평가로 위임.

---

## 3. 검증 전략 (3-Stage Pipeline)
1. **Build**: `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql && go build -buildvcs=false -o bin/sqllogictest ./cmd/sqllogictest`
2. **Race Test**: `go test -race ./pkg/storage/memengine ./pkg/execution ./pkg/planner ./pkg/proc` (0 Data Race)
3. **Full SLT Conformance**: `./bin/sqllogictest -dir test/slt -parallel 16` (90개 파일, 527,068개 쿼리 100% PASS)
