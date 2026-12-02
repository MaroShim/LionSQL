# PostgreSQL 호환성 핵심 5대 항목 보완 계획서 (`PG_COMPAT_5_FEATURES_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **상태**: 계획 수립 완료 및 승인 대기 (Plan v1.0)  
> **과제 식별 코드**: `FEAT-PG-COMPAT-5`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:RadicalKISS]`, `[RULE:ZeroAllocation]`, `[Invariant 1: Dual-Parser]`, `[Invariant 7: Zero-Regex]`

---

## 1. 배경 및 목표 (`/tmp/pg.txt` 실측 결과 기반)

PostgreSQL 16 대비 호환성 테스트에서 확인된 7개 미지원/불일치 항목 중, 실무 ORM(Prisma, Drizzle, SQLAlchemy, TypeORM) 및 BI/관리 도구(DBeaver, Metabase, pgAdmin, `psql`) 연동에 직접적인 영향을 주는 **핵심 5개 항목**을 1차 단위로 일괄 보완합니다.

| 번호 | 항목 | 현행 증상 | 목표 동작 |
|---:|---|---|---|
| **#1** | `FROM` 절 포함 쿼리 내 `current_schema()`, `to_regclass()` | 빈 문자열(`""`) 반환 | 테이블 없는 스칼라 `SELECT`와 동일하게 `"public"`(또는 세션 스키마) 및 실제 릴레이션명/`NULL` 반환 |
| **#2** | `IS [NOT] DISTINCT FROM` | 파서 에러 (`expected projection expression, got DISTINCT`) | NULL-safe 동등/비동등 비교(`3VL`) 완벽 지원 |
| **#3** | SQL 표준 타입 리터럴 (`DATE '...'`, `TIMESTAMP '...'`, `INTERVAL '...'`, `TIME '...'`) | 파서 에러 (`unexpected trailing token`) | `::date` / `::timestamp` 캐스트 및 `INTERVAL` 연산과 동등하게 파싱·평가 |
| **#4** | `EXTRACT(field FROM expr)` | `requires 2 argument(s)` 에러 | Volcano/스칼라/프로시저 전 경로에서 `FROM` 절 표준 문법 지원 |
| **#7** | `pg_typeof(expr)` | `unknown scalar function pg_typeof` | 표현식/컬럼의 PostgreSQL 표준 타입명(`integer`, `text`, `boolean`, `timestamp`, `numeric` 등) 반환 |

*(참고: `#5 STRING_AGG(... ORDER BY ...)` 및 `#6 SELECT DISTINCT ON (...)`는 2차 후속 단위로 분리)*

---

## 2. 항목별 구현 설계

### Phase 1: `FROM` 절 내 `current_schema()` / `to_regclass()` 컨텍스트 연결 (#1)
- **진단**:
  - 테이블 없는 스칼라 `SELECT`에서는 `sqlexec_select.go`의 스칼라 평가기가 `current_schema()`, `to_regclass()`를 직접 처리하나, `FROM pg_class` 등이 포함된 쿼리는 Volcano 플래너/실행기(`pkg/planner` ➔ `pkg/execution/eval.go`)를 타면서 스칼라 함수 결과 매핑 또는 세션 컨텍스트 전달이 누락되어 빈 문자열을 반환함.
- **구현**:
  1. `pkg/execution/eval.go` 및 `pkg/planner/`에서 `SELECT` 프로젝션의 `FunctionCallExpr`(`current_schema()`, `to_regclass(...)`, `current_database()`, `current_schemas(...)`) 평가 경로 추적.
  2. `proc.EvalRowExpr` / `EvalBuiltinWithErrAndSession` 호출 시 세션 ID(`sessID`)와 `evalMap`이 정상 전달되도록 보완하고, `to_regclass` 글로벌 핸들러 및 `current_schema` 기본값(`DialectPostgres`일 때 `"public"`, T-SQL일 때 `"dbo"`) 일관성 확보.

### Phase 2: `IS [NOT] DISTINCT FROM` 지원 (#2)
- **진단**: `pkg/proc/parser_expr.go:229` (`case TokenIs:`)가 `IS [NOT] NULL`만 처리하고 `DISTINCT` 키워드를 만나면 `nil`을 반환함.
- **구현**:
  1. **AST / Parser** (`pkg/proc/ast.go`, `pkg/proc/parser_expr.go`):
     - `case TokenIs:`에서 `NOT` 이후 `TokenDistinct` + `FROM`을 인식해 `IsDistinctFromExpr{Left, Right, Not}`(또는 `BinaryExpr` / `IsDistinctExpr`) 파싱.
  2. **Evaluator / VM / Execution** (`pkg/proc/eval.go`, `pkg/proc/runtime/`, `pkg/execution/eval.go`):
     - `IS DISTINCT FROM`: 둘 다 `NULL`이면 `false`, 한쪽만 `NULL`이면 `true`, 둘 다 non-NULL이면 `Left != Right`.
     - `IS NOT DISTINCT FROM`: 위 결과의 부정(`!distinct`).

### Phase 3: SQL 표준 타입 리터럴 (`DATE '...'`, `TIMESTAMP '...'`, `INTERVAL '...'`, `TIME '...'`) (#3)
- **진단**: `pkg/proc/parser_expr.go`의 prefix 파서에서 `DATE`, `TIME`, `TIMESTAMP`, `TIMESTAMPTZ`, `INTERVAL` 키워드 뒤에 `TokenString`이 바로 이어지는 ANSI SQL 타입 리터럴 문법이 처리되지 않음.
- **구현**:
  1. **Parser** (`pkg/proc/parser_expr.go`):
     - Prefix 위치에서 `DATE | TIME | TIMESTAMP | TIMESTAMPTZ` 토큰(또는 식별자) 직후에 `TokenString`이 오면 `CastExpr{Expr: LiteralExpr(str), TargetType: ...}`로 파싱 (단 `DATE(...)` 함수 호출과 충돌하지 않도록 다음 토큰이 `TokenString`인 경우만 처리).
     - `INTERVAL '...'`: `IntervalExpr` 또는 `FunctionCallExpr`/`LiteralExpr`로 파싱해 `TIMESTAMP '...' + INTERVAL '1 day'` 등 기본 날짜 산술 및 비교 지원.

### Phase 4: `EXTRACT(field FROM expr)` 전 경로 통일 (#4)
- **진단**: `pkg/proc/parser_expr.go:939`에는 `EXTRACT(field FROM expr)` 파싱이 구현되어 있으나, `pkg/engine/sqlexec_select.go` 또는 플래너의 함수 인자 파싱 경로에서 `FROM`을 구분하지 못해 1개 인자로 오인(`requires 2 argument(s)`)하거나 #3과 결합 시 실패함.
- **구현**:
  - `sqlexec_select.go` / `planner` / `execution` 중 `EXTRACT`가 1-arg로 떨어지는 경로를 찾아 `proc.ParseExpr` 기반 AST 파싱 또는 `FROM` 분리를 통일하고, `EXTRACT(YEAR FROM DATE '2026-12-01')` 및 컬럼 기반 `EXTRACT(MONTH FROM created_at)` 모두 통과시킴.

### Phase 5: `pg_typeof(expr)` 내장 함수 추가 (#7)
- **구현**: `pkg/proc/builtins.go` 및 `pkg/proc/builtins_sys.go`에 1-인자 스칼라 함수 `PG_TYPEOF` 등록.
  - `storage.Value.Type`에 따라 표준 PG 타입명 반환 (`TypeInt` ➔ `"bigint"`/`"integer"`, `TypeFloat` ➔ `"double precision"`, `TypeDecimal` ➔ `"numeric"`, `TypeVarChar` ➔ `"text"`, `TypeBool` ➔ `"boolean"`, `TypeDateTime` ➔ `"timestamp without time zone"`, `TypeDate` ➔ `"date"`, `TypeTime` ➔ `"time"`, `TypeVarBinary` ➔ `"bytea"`, `NULL` ➔ `"unknown"` 등).

---

## 3. 검증 계획
1. **단위 및 통합 테스트 추가**:
   - `pkg/engine/pg_compat_test.go` (또는 `pkg/proc/` + `pkg/engine/`): `/tmp/pg.txt`의 5개 항목(#1, #2, #3, #4, #7) 전체 케이스 검증.
2. **3-Stage Pipeline**:
   - `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -race -tags wiredtiger ./pkg/proc/... ./pkg/execution/... ./pkg/planner/...`
   - 관련 `pkg/engine` 및 `pkg/wire` 호환성 테스트 통과 후 커밋·푸시.
