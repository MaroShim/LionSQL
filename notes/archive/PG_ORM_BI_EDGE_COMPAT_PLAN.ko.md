# PG 호환 ORM/BI 실무 엣지 2건 해결 계획서 (`PG_ORM_BI_EDGE_COMPAT_PLAN.ko.md`)

> - **Status**: DONE (Archived)
> **작성 일자**: 2026-12-02  
> **상태**: 설계 확정 (`1.0-GA`)  
> **과제 식별 코드**: `COMPAT-PG-ORM-BI-EDGE-1`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:RadicalKISS]`, `[RULE:PipelineVerification]`  
> **출처**: `/tmp/edge.txt` (`pg_compat_suite.sql` / Prisma·SQLAlchemy·Metabase 실무 호환성 점검)

---

## 1. 배경 및 진단

외부 ORM/BI 도구(Prisma, SQLAlchemy, Metabase 등)가 PostgreSQL 호환 계층에서 자주 생성하는 다음 2가지 SQL 패턴이 현재 부분 미지원 상태입니다.

1. **`FROM` 절 포함 쿼리 내 `current_schema()` / `to_regclass()` 빈 문자열 반환**:
   - 단독 스칼라 쿼리(`SELECT current_schema();`, `SELECT to_regclass('pgbench_accounts');`)는 [pkg/engine/sqlexec_select.go](file:///Users/maro/Projects/SQLion/pkg/engine/sqlexec_select.go)의 `evalScalarExprCore`를 통해 정상 동작합니다.
   - 반면 **`FROM` 절이 포함된 쿼리**(`SELECT current_schema(), to_regclass('pgbench_accounts'), relname FROM pg_class ...` 또는 일반 테이블 `FROM t`)는 가상 카탈로그 평가기(`execVirtualCatalogSelect`) 및 Volcano `ProjectionIterator`(`EvalBuiltinWithSession`)를 거치면서 `current_schema` / `to_regclass` 평가가 누락되어 빈 문자열이 반환됩니다.

2. **SQL 표준 타입 프리픽스 리터럴 & `IS [NOT] DISTINCT FROM` 미지원**:
   - `'2026-12-01'::date` 같은 PostgreSQL `::` 캐스트는 동작하지만, ORM/BI가 생성하는 SQL 표준 문법:
     - 타입 프리픽스 리터럴: `DATE '2026-12-01'`, `TIMESTAMP '2026-12-01 12:00:00'`, `INTERVAL '1 day'`
     - NULL-safe 비교 연산자: `a IS DISTINCT FROM b`, `a IS NOT DISTINCT FROM b`
     가 `pkg/proc` 파서/평가기 및 `pkg/execution` 표현식 평가기에서 파싱/평가되지 않습니다.

---

## 2. 단계별 구현 계획

### Phase 1: `FROM` 절 내 `current_schema()` / `to_regclass()` 일관 평가
1. **`pkg/proc/builtins_sys.go` 내장 함수 통합**:
   - `EvalBuiltinWithSession`에 `current_schema`, `current_schemas` (및 `pg_catalog.` 접두사 제거 정규화)를 등록하여 Volcano `ProjectionIterator` / `FilterIterator` / VDBE 어디서든 동일한 스키마명(`"public"` / 세션 스키마)을 반환하도록 통일합니다.
   - `to_regclass` 글로벌 핸들러가 `pg_catalog.to_regclass(...)`까지 동일하게 처리하는지 확인합니다.
2. **가상 카탈로그(`execVirtualCatalogSelect`) 프로젝션 평가 보강**:
   - `pg_class`, `pg_namespace` 등 가상 카탈로그 테이블 조회 시에도 `SELECT` 목록에 포함된 `current_schema()`, `to_regclass(...)` 함수 호출을 `EvalBuiltinWithSession` / `evalScalarExpr`과 동일한 경로로 평가하도록 연결합니다.

### Phase 2: SQL 표준 타입 프리픽스 리터럴 (`DATE`, `TIMESTAMP`, `INTERVAL`)
1. **Pratt 파서 확장 (`pkg/proc/parser.go`)**:
   - `DATE '...'`, `TIME '...'`, `TIMESTAMP '...'`, `TIMESTAMPTZ '...'` (단, 직후 토큰이 `TokenString`인 경우): 기존 `CastExpr` 또는 `LiteralExpr` (`TypeDateTime`)로 파싱해 `'...'::date` / `'...'::timestamp`와 완전히 동일한 AST로 통합합니다 (`[RULE:RadicalKISS]`).
   - `INTERVAL '...'`: `IntervalLiteralExpr` 또는 `Storage` 기간 값(예: `'1 day'`, `'2 hours'`, `'30 minutes'`, `'10 seconds'`)으로 파싱하고 `TIMESTAMP '...' + INTERVAL '1 day'` / `- INTERVAL '...'` 날짜 가감산 연산을 `pkg/proc/eval.go` 및 `pkg/execution/expr.go`에서 지원합니다.
2. **VDBE & Volcano 양쪽 평가 일관성 확보**:
   - `pkg/proc/eval.go`와 `pkg/execution/expr.go` 모두 동일 AST 노드를 처리하도록 검증합니다.

### Phase 3: `IS [NOT] DISTINCT FROM` NULL-Safe 비교 연산자
1. **파서 확장 (`pkg/proc/parser.go`, `pkg/proc/token.go`)**:
   - `IS` 키워드 파싱 분기에서 `IS NULL` / `IS NOT NULL` 외에 `IS DISTINCT FROM <expr>` 및 `IS NOT DISTINCT FROM <expr>`을 인식해 `TokenIsDistinctFrom` / `TokenIsNotDistinctFrom` 이항 연산 AST로 파싱합니다.
2. **3VL NULL-Safe 평가 (`pkg/proc/eval.go`, `pkg/execution/expr.go`)**:
   - `NULL` vs `NULL` ➔ `IS DISTINCT FROM` = `false`, `IS NOT DISTINCT FROM` = `true`
   - `NULL` vs `non-NULL` ➔ `IS DISTINCT FROM` = `true`, `IS NOT DISTINCT FROM` = `false`
   - `non-NULL` vs `non-NULL` ➔ 일반 `!=` / `=` 비교 결과와 동일

### Phase 4: 검증 및 회귀 테스트
1. **단위·통합 테스트**:
   - `FROM pg_class` 및 일반 테이블 `FROM` 절 내 `current_schema()`, `to_regclass('pgbench_accounts')` 검증
   - `DATE '...'`, `TIMESTAMP '...'`, `INTERVAL '1 day'` 및 `IS [NOT] DISTINCT FROM` (PGWire + TDS 양쪽) 검증
2. **전체 파이프라인**:
   - `go build -tags wiredtiger`, `go test -tags wiredtiger -race ./pkg/proc/... ./pkg/execution/... ./pkg/engine/... ./pkg/wire/...`
