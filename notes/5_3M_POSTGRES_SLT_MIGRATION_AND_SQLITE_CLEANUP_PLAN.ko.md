# LionSQL 530만 쿼리 CockroachDB PostgreSQL SLT 전면 전환 및 SQLite 특화 분기 롤백 아키텍처 계획 (`notes/5_3M_POSTGRES_SLT_MIGRATION_AND_SQLITE_CLEANUP_PLAN.ko.md`)

> - **작성일**: 2026-11-28
> - **상태**: 승인 및 실행 중 (Approved & In-Progress)
> - **태스크 ID**: `TEST-530M-POSTGRES-SLT-MIGRATION-1`, `CLEANUP-SQLITE-DIALECT-REVERT-1`
> - **관련 규칙**: `[RULE:ZeroOracleTampering]`, `[RULE:RadicalKISS]`, `[RULE:PipelineVerification]`, `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`

---

## 1. 추진 배경 및 문제 의식

### 1.1 SQLite 원본 SLT와 엔진 정체성의 충돌
LionSQL은 본래 **Microsoft SQL Server(T-SQL) 및 PostgreSQL과 1:1 호환되는 엔터프라이즈 ACID OLTP 데이터베이스 엔진**입니다.
그러나 SQLite 창시자가 만든 40만 쿼리 SQLLogicTest(SLT)를 100% 통과시키기 위해, 최근 다음과 같은 SQLite 특화 동작이 엔진 내부에 침투했습니다:
1. **0 나눗셈 시 NULL 반환**: ANSI SQL, PostgreSQL, SQL Server는 0 나눗셈에 대해 즉시 예외(`SQLSTATE 22012` / `Msg 8134`)를 발생시켜야 하지만, SQLite는 `NULL`을 반환합니다.
2. **64비트 정수 연산 폴스루**: SQL Server의 32비트 정수 오버플로우 방어망(`Msg 8115`)을 SQLite 호환 시 우회했습니다.
3. **불필요한 방언 분기 누적**: `pkg/planner/validator.go`, `pkg/execution/eval.go`, `pkg/proc/eval.go`, `pkg/proc/runtime/vm_dispatcher.go` 전반에 `if f.isSQLite` 분기가 삽입되어 코드 순수성과 유지보수성이 저하되었습니다.

### 1.2 CockroachDB 선례와 530만 쿼리 PostgreSQL 오라클의 발견
CockroachDB 또한 초기 SQLite SLT를 도입했을 때 동일한 의미론적 충돌을 겪었으며, 이를 해결하기 위해 원본 SLT를 포크하여 **PostgreSQL 공식 기준에 맞는 `skipif postgresql` 지시어를 전면 반영한 5,299,761개(622개 파일) 규모의 대규모 정적 스위트(`cockroachdb/sqllogictest`)**를 정립했습니다.

LionSQL의 SLT 파서(`pkg/slt/parser.go`)는 이미 `skipif/onlyif`를 완벽히 지원하므로, 엔진을 억지로 SQLite에 맞추는 대신 **CockroachDB의 530만 쿼리 PostgreSQL 오라클로 공식 전환**하는 것이 아키텍처적으로 완벽한 해법입니다.

---

## 2. 핵심 목표 및 아키텍처 원칙

1. **엔진 코드베이스 순수성 회복 (`[RULE:RadicalKISS]`)**:
   - `c252a896`에서 도입된 `DialectSQLite` 검증기 우회 및 VM/Volcano 내부의 `isSQLite` 분기를 전면 롤백합니다.
   - 0 나눗셈 발생 시 모든 세션에서 엄격한 PostgreSQL(`SQLSTATE 22012`) 및 SQL Server(`Msg 8134`) Fail-Closed 에러를 던지도록 복원합니다.
2. **검증 모수 13배 확장 (409,116개 ➔ 5,299,761개)**:
   - 기존 `random/` 4대 영역 40만 개에 머물던 검증 범위를, CockroachDB의 `index/` (between, commute, delete, in, orderby, random, view) 전 영역을 포함한 **622개 파일, 5,299,761개 쿼리**로 확장합니다.
   - LionSQL의 고유 핵심 기능(CTE, Window, JSON, 3VL, Transaction)을 검증하는 `test/slt/core/` (32개 파일)는 100% 온전히 보존하여 병합합니다.
3. **오라클 무변조 원칙 준수 (`[RULE:ZeroOracleTampering]`)**:
   - 외부 기준점인 CockroachDB의 검증된 `.test` 파일들을 단 1바이트도 수정하지 않고 그대로 배치합니다.
   - SLT 러너의 타깃 방언을 `postgresql, lionsql`로 지정하여, PostgreSQL 규격에 어긋나는 쿼리는 스킵하고 올바른 쿼리들만 엄격히 통과시킵니다.

---

## 3. 단계별 실행 계획

### Phase 1: 엔진 소스코드 SQLite 분기 롤백 (Fail-Closed 복원)
- `pkg/planner/validator.go`: `ValidateConstantDomainBoundsWithDialect` 및 `DialectSQLite` 분기 정리. 상수 0 나눗셈 시 무조건 22012 에러 반환.
- `pkg/execution/eval.go`: 32비트 정수 연산 오버플로우 검증 복원 (`!isSQLiteCompat` 제거).
- `pkg/proc/eval.go`: Modulo 연산자에서 `if isSQLite` 분기 제거.
- `pkg/proc/runtime/vm.go` & `vm_dispatcher.go`: `isSQLite` 플래그 및 `OpAdd`, `OpSub`, `OpMul`, `OpDiv`, `OpIntDiv`, `OpMod` 내 SQLite 전용 NULL 반환 분기 제거.
- `pkg/engine/coordinator_impl.go` & `sqlexec_select.go`: 불필요한 SQLite 플래너 방언 주입 정리.

### Phase 2: CockroachDB 530만 쿼리 SLT 스위트 배치
- `/tmp/cockroach_slt/test`의 전체 구조를 `test/slt/`로 동기화:
  - `test/evidence/`
  - `test/index/` (between, commute, delete, in, orderby, orderby_nosort, random, view: 총 500여 개 파일)
  - `test/random/` (aggregates, expr, groupby, select)
  - `test/select1.test` ~ `test/select5.test`
- 기존 `test/slt/core/` (32개 파일) 및 `test/slt/boundary/`, `whitespace/` 유지 및 결합.

### Phase 3: 러너 타깃 방언 및 파이프라인 정합
- `cmd/sqllogictest/main.go`:
  - 기본 `targetFlag`를 `postgresql,lionsql`로 정합.
  - Inproc 모드 기본 세션 방언을 `engine.DialectPostgres` (또는 Default)로 설정.
- `scripts/release.sh`:
  - Gate 3 검증 커맨드 업데이트 (`./bin/sqllogictest -dir test/slt -target "postgresql,lionsql" -parallel 16`).

### Phase 4: 530만 쿼리 전수 검증 및 문서 동기화
- 16코어 병렬 실행을 통해 5.3M 쿼리 적합성 전수 검증 (Zero Mismatches).
- `GEMINI.md`, `doc/SQLLOGICTEST_INDUSTRY_PRACTICES_AND_SCOPE.ko.md`, `notes/ENGINEERING_CONTEXT.ko.md`, `notes/reports/TEST_VERIFICATION_REPORT.ko.md`, `CHANGELOG.md`, `RELEASE_NOTES_v0.95.0.md` 일괄 동기화.
