# PG 16 불일치·미지원 4건 해결 계획서 (`PG_MISMATCH_4_ITEMS_PLAN.ko.md`)

> - **Status**: DONE (Archived)
> **작성 일자**: 2026-12-02  
> **상태**: 설계 확정 (`1.0-GA`)  
> **과제 식별 코드**: `COMPAT-PG16-MISMATCH-4`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:RadicalKISS]`, `[RULE:PipelineVerification]`  
> **출처**: `/tmp/mismatch.txt` (연계: `notes/PG_ORM_BI_EDGE_COMPAT_PLAN.ko.md`)

---

## 1. 대상 4건 요약

| # | 테스트 구문 | 현재 LionSQL | PostgreSQL 16 기대값 |
| :---: | :--- | :--- | :--- |
| 1 | `TIMESTAMP '2026-12-02 00:00:00' - INTERVAL '1 day'` | `0` (에러 없이 오계산) | `2026-12-01 00:00:00` |
| 2 | `SELECT current_schema(), to_regclass('pgbench_accounts'), relname FROM pg_class ...` | 빈 문자열 반환 | `public`, `pgbench_accounts` |
| 3 | `STRING_AGG(id::text, ',' ORDER BY id)` | 파서 에러 (`expected ) closing function STRING_AGG`) | `1,2` |
| 4 | `SELECT DISTINCT ON (grp) ...` | 파서 에러 (`SELECT list cannot be empty`) | 그룹별 첫 행 |

*(1번·2번의 세부 설계는 [PG_ORM_BI_EDGE_COMPAT_PLAN.ko.md](file:///Users/maro/Projects/SQLion/notes/PG_ORM_BI_EDGE_COMPAT_PLAN.ko.md)와 공유합니다.)*

---

## 2. 항목별 해결 계획

### 항목 1: `TIMESTAMP '...' - INTERVAL '...'` 오계산 해결
- **원인**: `TIMESTAMP '...'` 및 `INTERVAL '...'` 타입 프리픽스 리터럴이 파서에서 인식되지 않아 문자열/숫자 `0`으로 폴백 평가됨.
- **해결**:
  1. `pkg/proc/parser.go` (`parsePrimaryExpr`): `DATE`, `TIME`, `TIMESTAMP`, `TIMESTAMPTZ`, `INTERVAL` 뒤 `TokenString`이 오면 각각 `CastExpr` / `IntervalLiteralExpr`로 파싱.
  2. `pkg/proc/eval.go` 및 `pkg/execution/expr.go`: `TypeDateTime` +/- `Interval` (예: `'1 day'`, `'2 hours'`, `'30 minutes'`, `'10 seconds'`, `'1 month'`, `'1 year'`) 산술 연산 구현.

### 항목 2: `FROM` 절 포함 쿼리 내 `current_schema()` / `to_regclass()` 빈 문자열 해결
- **원인**: 스칼라 경로(`evalScalarExprCore`)에만 구현되어 있고 `execVirtualCatalogSelect`(`pg_class` 등) 및 `EvalBuiltinWithSession` 경로에 누락됨.
- **해결**:
  1. `pkg/proc/builtins_sys.go`: `current_schema`, `current_schemas`, `pg_catalog.current_schema`, `pg_catalog.to_regclass` 등록.
  2. `pkg/engine/sqlexec_select.go` (`execVirtualCatalogSelect`): 가상 카탈로그 프로젝션 평가 시 내장 함수(`current_schema()`, `to_regclass(...)`) 평가 연결.

### 항목 3: PostgreSQL 인라인 `ORDER BY` in `STRING_AGG(expr, sep ORDER BY ...)`
- **현황**: `pkg/execution/aggregate.go`에는 T-SQL 스타일 `STRING_AGG(tag, '|') WITHIN GROUP (ORDER BY tag DESC)` 정렬 로직이 **이미 구현되어 있음**.
- **원인**: `pkg/proc/parser.go`의 함수 인자 파서가 마지막 인자 뒤에 오는 `ORDER BY ...` 절을 허용하지 않고 즉시 `)`를 요구함.
- **해결**:
  1. `pkg/proc/parser.go`: 함수 호출 인자 파싱 루프에서 `ORDER BY` 토큰이 등장하면 `OrderByItem` 리스트를 파싱해 `FunctionCallExpr` (또는 `WithinGroup`) 메타데이터로 저장.
  2. `pkg/planner` (`ParseWindowDef` / `Aggregate` 프로젝션 추출) 및 `pkg/execution/aggregate.go`: 기존 `WITHIN GROUP (ORDER BY ...)` 처리 경로로 정규화해 중복 구현 없이 동일 정렬 실행 (`[RULE:RadicalKISS]`).

### 항목 4: `SELECT DISTINCT ON (expr1, ...) ...`
- **원인**: `pkg/proc/parser.go`의 `parseGeneralSelect`가 `DISTINCT` 직후 `ON (...)` 절을 처리하지 못해 프로젝션 파싱이 깨짐.
- **해결**:
  1. **AST & Planner (`pkg/proc`, `pkg/planner`)**:
     - `GeneralSelectStmt` / `QueryInfo`에 `DistinctOn []Expr` / `DistinctOnExprs []string` 필드 추가.
     - `parseGeneralSelect`: `DISTINCT` 다음 `ON (`이 오면 괄호 안의 표현식 목록을 `DistinctOn`으로 파싱한 뒤 이어지는 `SELECT` 프로젝션 리스트를 정상 파싱.
  2. **Execution (`pkg/execution`)**:
     - `DistinctOnIterator` (또는 `DistinctIterator` 확장): 입력 스트림(또는 `ORDER BY`가 있을 경우 정렬된 스트림)에서 `DistinctOn` 키 튜플을 해시/비교해 **각 키 조합의 첫 번째 행만 방출**하고 나머지 중복 키 행은 스킵 (`[RULE:BoundedBuffers]` 준수).
     - `pkg/planner` / `pkg/execution/builder.go`: `DistinctOn`이 있으면 `Sort`(필요 시) ➔ `DistinctOnIterator` ➔ `ProjectionIterator` 순으로 플랜/실행 트리 구성.

---

## 3. 검증 계획
1. **단위/통합 테스트 (PGWire + TDS + Engine)**:
   - `TIMESTAMP '2026-12-02 00:00:00' - INTERVAL '1 day'` ➔ `2026-12-01 00:00:00`
   - `SELECT current_schema(), to_regclass('pgbench_accounts'), relname FROM pg_class ...` ➔ `public`, `pgbench_accounts`
   - `SELECT STRING_AGG(id::text, ',' ORDER BY id) FROM ...` ➔ `1,2` (오름차순/내림차순 모두 검증)
   - `SELECT DISTINCT ON (grp) grp, val FROM ... ORDER BY grp, val DESC` ➔ 그룹별 첫 행 반환 검증
2. **전체 파이프라인**:
   - `go build -tags wiredtiger`, `go test -tags wiredtiger -race ./pkg/proc/... ./pkg/planner/... ./pkg/execution/... ./pkg/engine/... ./pkg/wire/...`
