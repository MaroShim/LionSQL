# Binder Scope Policy, Nested JOIN 계약 및 Differential Test 구현 계획

> 작성일: 2026-12-23
> 대상 패키지: `pkg/planner`, `pkg/engine`
> 관련 리뷰: LionSQL Binder / Semantic Validator 리뷰 (2026-12-22, 2번/3번/6번 항목)

---

## 1. 목표 (Scope & Objectives)

1. **Nested JOIN 인덱스/슬롯 계약 고정 (리뷰 2번)**
   - `flattenASTJoins()` 평탄화 순서와 `cur.Tables[i+1]` / `BoundJoin.Table.TableID` / `SlotOffsets` 일치 계약을 회귀 테스트로 고정한다.
   - `FromAST()`의 `convertASTJoinClause()`가 `Nested` JOIN 정보를 보존하는지 함께 검증한다.
2. **일반 Derived Table vs `APPLY` 외부 Scope 허용 정책 분리 (리뷰 3번, P1)**
   - `FROM (SELECT ...)` 및 일반 `JOIN (SELECT ...)` (예: `CROSS JOIN`, `INNER JOIN`, `LEFT JOIN`)은 외부 `FROM` Scope를 참조할 수 없도록 `ScopeLocalOnly` (`Parent = nil`)를 적용한다.
   - `CROSS APPLY (SELECT ...)` / `OUTER APPLY (SELECT ...)` (`LATERAL` 포함)만 외부 `FROM` Scope 참조를 허용하는 `ScopeAllowOuter` (`Parent = cur`)를 적용한다.
   - `pkg/planner/binder.go`와 `pkg/planner/validator.go`(`collectSubqueriesFromQuery` -> `validateQueryASTInternal`) 양쪽에 동일 정책을 일관되게 반영한다.
3. **`ValidateSelectScope` vs `Binder.BindSelect` Differential Test 추가 (리뷰 6번)**
   - `Prepared SELECT` 경로의 `engine.ValidateSelectScope`와 `planner.Binder.BindSelect`에 동일 SQL을 통과시켜 허용/거부 일치 여부를 검증하는 비교 테스트를 추가한다.
   - 비교 대상: Qualified Alias, Ambiguous Column, `ORDER BY` Projection Alias, `GROUP BY` Projection Alias, Correlated Subquery, Nested JOIN, Aggregate + Window 혼합.

---

## 2. 세부 변경 계획

### 2.1 `pkg/planner/binder.go`
- `ScopePolicy` 열거형 도입:
  ```go
  type ScopePolicy int

  const (
      ScopeLocalOnly ScopePolicy = iota
      ScopeAllowOuter
  )
  ```
- `newScopeContextWithPolicy(parent *ScopeContext, policy ScopePolicy) *ScopeContext` 헬퍼 추가 (`ScopeLocalOnly`일 때 `parent = nil` 처리).
- `isApplyOrLateralJoin(joinType string) bool` 헬퍼 추가 (`APPLY` / `LATERAL` 판별).
- `bindSelectInternal()`에서:
  - `stmt.From.Subquery != nil`: `newScopeContextWithPolicy(cur, ScopeLocalOnly)` 사용.
  - `j.Table.Subquery != nil`: `isApplyOrLateralJoin(j.Type)`이면 `ScopeAllowOuter`, 아니면 `ScopeLocalOnly` 사용.

### 2.2 `pkg/planner/validator.go`
- `subqueryValidationItem` 구조체(`stmt *proc.GeneralSelectStmt`, `allowOuter bool`) 도입.
- `collectSubqueriesFromQuery()`가 각 서브쿼리 출처별로 `allowOuter`를 태깅해 반환:
  - `stmt.From.Subquery`: `allowOuter = false`
  - `j.Table.Subquery` (`flattenASTJoins`): `allowOuter = isApplyOrLateralJoin(j.Type)`
  - 식 내부 서브쿼리 (`j.On`, `Projections`, `Where`, `Having`, `GroupBy`, `OrderBy`): `allowOuter = true`
- `validateQueryASTInternal()` Step 8에서 `item.allowOuter`가 `false`이면 `parentScope = nil`, `true`이면 `parentScope = scope`로 재귀 검증 호출.

### 2.3 회귀 테스트 (`pkg/planner/binder_scope_regression_test.go`)
- Nested JOIN 3테이블(`a JOIN (b JOIN c ON b.id = c.id) ON a.id = b.id`)의:
  - `Binder.BindSelect()` `TableID`, `SlotOffsets`, `Joins[i].On` 바인딩 슬롯 검증
  - `FromAST()` `Joins` / `Nested` 변환 회귀 검증
- Derived Table Scope 분리 검증 (`ValidateQueryAST` + `Binder.BindSelect` 양쪽):
  - `SELECT d.id FROM t CROSS JOIN (SELECT t.id AS id) AS d` -> 거부(에러)
  - `SELECT d.id FROM t, (SELECT t.id AS id) AS d` (`FROM` / 암묵적 `CROSS JOIN`) -> 거부(에러)
  - `SELECT d.id FROM (SELECT outer_t.id AS id) AS d` (중첩 서브쿼리 안의 일반 Derived Table) -> 거부(에러)
  - `SELECT d.id FROM t CROSS APPLY (SELECT t.id AS id) AS d` -> 허용
  - `SELECT d.id FROM t OUTER APPLY (SELECT t.id AS id) AS d` -> 허용
  - `SELECT t.id FROM t WHERE EXISTS (SELECT 1 FROM u WHERE u.id = t.id)` -> 허용

### 2.4 Differential Test (`pkg/engine/validator_binder_diff_test.go`)
- 동일 스키마(`users`, `orders`, `items`)를 구성하고, `engine.ValidateSelectScope`와 `planner.NewBinder(schemas).BindSelect`를 나란히 실행해 결과를 비교.
- 현재 두 검증기의 의도된 차이(예: `ValidateSelectScope`가 지원하지 않거나 다르게 처리하는 케이스)가 있다면 명시적으로 문서화/분류하고, 공통 영역에서의 불일치 회귀를 차단.

---

## 3. 검증 계획
1. `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. `go test -v -race ./pkg/planner/... ./pkg/engine/...`
3. 전체 스위트 `go test -race ./...` (또는 영향 범위 확인 후 전체 실행)
4. `CHANGELOG.md` 업데이트 및 커밋
