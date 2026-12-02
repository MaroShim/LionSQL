# `UPDATE ... FROM` Canonical DML Validator 통합 계획서 (`UPDATE_FROM_CANONICAL_VALIDATOR_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **상태**: 구현 완료 및 검증됨 (Completed & Verified)  
> **과제 식별 코드**: `FIX-UPDATE-FROM-VALIDATOR-1`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:RadicalKISS]`, `[RULE:ModularAbstraction]`, `[Invariant 7: Zero-Regex]`, `[Invariant 12]`

---

## 1. 배경 및 문제 진단

1. **현행 우회 경로**:
   - [`pkg/engine/dml_validator.go:29-33`](../../pkg/engine/dml_validator.go#L29-L33): `ValidateDMLStatementAST`가 `UPDATE` + `FROM` 조합을 만나면 검증 없이 `return nil`로 조기 반환함.
   - [`pkg/engine/sqlexec_dml.go:1650-1670`](../../pkg/engine/sqlexec_dml.go#L1650-L1670): `execUpdate`가 `dml.From != ""`인 경우 `updateScope = nil`로 비우고 `ValidateWhereClause(dml.Where)`만 수행한 뒤 `execUpdateFromJoin`으로 넘김.
2. **문제점**:
   - `UPDATE ... FROM`에서 0행이 매칭되거나 `execSelect`로 넘어가기 전 단계에서:
     - 최상위 `SET` 우변 / `WHERE` 절의 **직접 집계 함수(`SUM`, `COUNT` 등) 및 윈도우 함수(`OVER (...)`)** 사용이 `drivingQuery`(`SELECT ... FROM ...`)로 인해 잘못 허용될 수 있음.
     - `FROM` / `JOIN` / 별칭 / `SET` 좌변 컬럼 오류에 대한 Canonical Validator 일관성이 깨져 Audit 지적 대상이 됨.
   - 반대로, `UPDATE ... FROM`을 단일 테이블 전용인 `validateUpdateWhereStmt`에 그대로 넣으면 `FROM` 테이블/별칭 컬럼 참조가 거절되어 실앱·ORM 호환성이 깨짐.

---

## 2. 아키텍처 설계 (3단계 경계 분리)

### Phase 1: `ValidateUpdateFromAST` 공통 검증기 구축 (`pkg/engine/dml_validator.go`)
`ValidateDMLStatementAST`와 `execUpdate` / `execUpdateFromJoin`이 공유하는 `UPDATE ... FROM` 전용 검증 진입점을 추가합니다.

1. **타겟 테이블 및 `SET` 좌변 검증**:
   - `ParseDMLCommand`로 `Table`, `TableAlias`, `Set`, `From`, `Where`, `Output` 분리.
   - `ValidateDMLTableTarget` + `getTable` / `resolveUpdatableView`로 대상 테이블 존재 여부 및 읽기 전용 시스템 뷰(`sys.*`, `information_schema.*`, `pg_catalog.*`) 차단.
   - 각 `SET` 할당 좌변 컬럼이 대상 테이블 스키마에 실제 존재하는지 검증 (존재하지 않으면 즉시 Fail-Closed).
   - `dml.HasWhere && dml.Where == ""` 및 `Output` 절 검증 유지.

2. **최상위 `SET` 우변 / `WHERE` 집계·윈도우 함수 차단**:
   - 각 `SET` 우변 표현식과 `WHERE` 표현식을 `proc` 표현식 파서로 파싱.
   - **최상위 표현식 트리**를 순회하되 `SubqueryExpr` 내부로는 재귀하지 않음 (`FROM (SELECT ... SUM(...) ...)` 파생 테이블 및 `SET col = (SELECT COUNT(*) ...)` 스칼라 서브쿼리는 정상 허용).
   - 최상위에서 집계 함수(`proc.IsAggregateFunctionName`) 또는 윈도우 함수(`WindowSpec != nil` / `Over != nil`)가 발견되면 표준 SQL/PG/MSSQL 규약에 따라 즉시 에러 반환:
     - 집계: `aggregate functions are not allowed in UPDATE`
     - 윈도우: `window functions are not allowed in UPDATE`

3. **`drivingQuery` 기반 `SELECT` 스코프/조인/별칭 검증 재사용**:
   - `execUpdateFromJoin`과 동일한 `SELECT <pk>, (<exprVal>) ... FROM <fromClause> [WHERE <where>]` 구조를 사용해 `SELECT`의 스코프 검증기(`ValidateSelectScope` / `buildAndValidateSelectScope`)로 `FROM` 조인 테이블, 별칭, 컬럼 참조 유효성을 검증.
   - `ValidateDMLStatementAST`에서도 `UPDATE ... FROM`을 더 이상 `return nil`로 건너뛰지 않고 이 검증기를 호출하도록 통합.

### Phase 2: `execUpdate` / `execUpdateFromJoin` 중복 제거 및 연동 (`pkg/engine/sqlexec_dml.go`)
- `execUpdate`가 `ValidateDMLStatementAST` 통과 후 `dml.From != ""`일 때 `execUpdateFromJoin`으로 일관되게 진입하며, `execUpdateFromJoin`은 0행 매칭 시에도 이미 검증된 타겟/좌변/스코프 불변식을 보장.

### Phase 3: 회귀 테스트 & 3-Stage Pipeline 검증
- **테스트 추가** (`pkg/engine/update_from_validator_test.go` 또는 `dml_validator_test.go`):
  1. **허용(호환성)**:
     - `UPDATE t SET val = s.val FROM src s WHERE t.id = s.id`
     - `UPDATE t SET val = sub.total FROM (SELECT id, SUM(x) AS total FROM src GROUP BY id) sub WHERE t.id = sub.id`
     - `UPDATE t SET val = sub.rn FROM (SELECT id, ROW_NUMBER() OVER (ORDER BY id) AS rn FROM src) sub WHERE t.id = sub.id`
     - `UPDATE t SET val = (SELECT COUNT(*) FROM src WHERE src.id = t.id) FROM src WHERE t.id = src.id`
  2. **차단(Audit Fail-Closed)**:
     - `UPDATE t SET val = SUM(s.x) FROM src s WHERE t.id = s.id` ➔ 에러
     - `UPDATE t SET val = ROW_NUMBER() OVER (ORDER BY s.id) FROM src s WHERE t.id = s.id` ➔ 에러
     - `UPDATE t SET nonexistent = s.val FROM src s WHERE t.id = s.id` ➔ 에러 (0행 매칭이어도 차단)
     - `UPDATE t SET val = s.unknown_col FROM src s WHERE t.id = s.id` ➔ 에러
     - `UPDATE t SET val = s.val FROM src s WHERE t.unknown_col = s.id` ➔ 에러
     - `UPDATE pg_class SET relname = 'x' FROM src s` ➔ 읽기 전용 카탈로그 차단
- **검증**:
  - `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
  - `go test -race -tags wiredtiger ./pkg/engine/...` (관련 테스트 및 `TestArch_*`)
  - `.sprint.db` / `TASKS.md` `DONE` 동기화 후 커밋·푸시.
