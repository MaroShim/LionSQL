# Validator & Binder 아키텍처 통합 및 하드닝 계획 (`v0.99.0`)

- **Task ID**: `HARDEN-VALIDATOR-V099-1` (Batch A~C, `v0.99.0`) / `HARDEN-VALIDATOR-POST10-1` (Batch D, `Post-1.0`)
- **Target Milestone**: `v0.99.0` (Batch A~C) / `Post-1.0` (Batch D)
- **Priority**: `P1`
- **Goal**: `v0.99.0`에서는 Batch A(선반영 완료) + Batch B~C(`nilerr` 제거, `validator.go` 버그 수정, `type_validator.go` 보완)를 완료하고, `Binder` 프로덕션 연결 및 `SELECT` 검증 관문 전면 교체를 수반하는 Batch D는 `Post-1.0`으로 이관한다.

---

## 1. 현황 요약

1. **검증 이원화**: 일반 `SELECT`는 여전히 `pkg/engine/sqlexec_eval.go`의 문자열 기반 `ValidateSelectScope`를 타며, `planner.ValidateQueryAST*`는 일부 서브경로(`INSERT ... SELECT`, `UPDATE ... FROM`, `MERGE USING`)에서만 호출되고 `planner.Binder`는 프로덕션 미연결 상태다.
2. **무음 통과 (`nilerr`) 및 우회**: `dml_validator.go`의 `ParseSQL` 실패 시 `return nil`, `DELETE ... JOIN` 무검증 통과, `prepared_plan.go`/`prepared_select.go`의 에러 시 우회 폴백, `PK bypass`/`Apply`/`CTE`/`SetOp`의 검증 누락이 존재한다.
3. **구체적 버그**: `ValidateInsertValueExpr` 따옴표 우회(`'a' + ghost_col + 'b'`), `validateMergeStmt` 스키마 한정 타겟(`dbo.target`) 오탐, `validateProjectionUnderHaving`/`GroupBy` 순환 별칭 무한 재귀, `type_validator.go`의 `TypeFloat`/`TypeDecimal`/`TypeBinary` 누락 등.

---

## 2. Batch 구성 및 상세 계획

### Batch A: 저위험 버그 및 우회 즉시 차단 (`Done` — `dcee5578`, `d95ee3d4` 선반영 완료)

1. **`ValidateInsertValueExpr` 따옴표 우회 제거 (`pkg/engine/dml_validator.go:296-298`)**
   - `strings.HasPrefix(valStr, "'") && strings.HasSuffix(valStr, "'")` 조기 `return nil` 제거 -> `proc.ParseExpr` 기반 AST 검증을 항상 타도록 수정.
2. **`validateProjectionUnderHaving` / `validateProjectionUnderGroupBy` 무한 재귀 차단 (`pkg/planner/validator.go:2349-2354, 2622-2627`)**
   - `visited` 집합(또는 `depth <= 64`)을 전달해 자기참조 별칭(`SELECT x + 1 AS x FROM t HAVING x > 0`) 순환 재귀 방지 (`[RULE:BoundedRecursion]`), `CleanIdentifier` 적용.
   - `validateProjectionUnderHaving`의 `"window functions are not allowed in HAVING"` 오탐 메시지 문맥 분리.
3. **`validateConstantBounds` 누락 AST 노드 재귀 추가 (`pkg/planner/validator.go:2011-2218`)**
   - `CollateExpr`, `IsDistinctExpr`, `LikeExpr`, `TupleExpr`, `QuantifiedComparisonExpr` 내부 재귀 보완.
4. **`validateMergeStmt` 스키마 한정 타겟 파싱 수정 (`pkg/planner/validator.go:3125-3146`)**
   - `MERGE INTO dbo.target`에서 첫 토큰만 읽지 않고 `.`으로 이어진 2/3-tier 테이블명 전체를 파싱하도록 수정.
5. **`validateGeneralInsertStmt` 일관성 정비 (`pkg/planner/validator.go:2865-2875`)**
   - `ComputedExpr != ""` -> `HasComputedExpr()`, `NOT NULL` 검사에 `!col.Hidden` 추가.

### Batch B: `dml_validator.go` & `prepared_*` 무음 에러 삼킴(`nilerr`) 제거

1. **`ValidateDMLStatementAST` 파싱 실패 폴백 제거 (`pkg/engine/dml_validator.go:39-43, 212-249, 264-279, 300-304`)**
   - `proc.ParseSQL` / `ParseExpr` 실패 시 `nil`을 반환해 문자열 검증으로 우회하던 경로를 차단(파싱 에러 명시적 반환, 미지원 구문만 명시적 whitelist).
   - `DELETE ... JOIN ...` (`dml_validator.go:34-36`)에 대상 테이블·JOIN·WHERE·OUTPUT AST 검증 추가.
   - `buildValidationSchemas` (`L82, L123`) 에러 무시 제거.
2. **`prepared_plan.go` / `prepared_select.go` / `prepared_dml.go` 검증 강화**
   - `prepared_plan.go:225-238`: `ValidatePreparedStatementSchemaForDialect` 에러 시 `canVDBE = false`로 삼키지 않고 에러 전파.
   - `prepared_dml.go:95`: `ValidateDMLStatementAST(trimmed, cs)`로 세션 컨텍스트 전달.
   - `resolveUpdatableView` (`dml_validator.go:409-412`): `strings.ContainsAny`/`strings.Fields` 대신 `sqlutil`/`proc.Lexer` 기반으로 교체 (Invariant 12).

### Batch C: `validator.go` 미완성 규칙·중복 제거·`type_validator.go` 보완

1. **`validator.go` 시맨틱 정합성 보완**
   - `ValidateSubqueryExprsWithParent` (`L1800-L1823`): 튜플 `IN` (`(a, b) IN (SELECT * FROM t)`) arity 계산 시 확장 컬럼 수 반영.
   - `validateGroupByClause` (`L673-L680`): `GROUP BY 1` 서수 참조 시 `HasOver` 윈도우 함수 거부, `OverClause` 내부 비집계 컬럼 검사.
   - `TableScope.RegisterWithOpen` (`L996-L1025`): `db1.users JOIN db2.users` bare 이름 충돌 검사.
   - `TableScope.isNumericExpr` (`L1536-L1550`): 한정자 유지로 `t1.num` vs `t2.str` 오분류 제거.
   - `validateGeneralInsertStmt` / `validateLegacyInsertStmt` 통합 및 `VALUES`/`UPDATE SET` RHS의 `ValidateSubqueryExprs`, `ValidateNoNestedAggregates`, `ValidateNoNestedWindowFunctions`, `ValidateConstantDomainBounds` 일괄 적용.
   - `ValidateDMLStmt` (`L2779-L2801`): `OutputCols`, `Exec`, `FromClause` 검증 일관화.
2. **`type_validator.go` 타입 허점 완치 (`pkg/storage/type_validator.go`)**
   - `TypeFloat` / `TypeReal`: 문자열 파싱 실패 시 에러 반환, `TypeDecimal -> TypeFloat` 시 `val.Decimal().Float64()` 사용.
   - `TypeInt`: float/decimal 변환 시 `NaN`/`Inf`/`int64` 오버플로우 검사.
   - `TypeBinary`: `val.Type == TypeBinary` 확인(또는 변환/거부), `TypeVarChar` 태그 정규화, `TypeDecimal(Precision==0)` 검증, `TypeJSON`/`TypeUUID`/`TypeTime` 검증 추가.
   - `ValidateAndNormalizeRecord` 대소문자 무관 매칭 및 `ValidateAndNormalizeRow` 후행 `NOT NULL` 누락 검사.

### Batch D (`Post-1.0` 이관 — `HARDEN-VALIDATOR-POST10-1`): 단일 검증 관문 통합 (`Binder` 연결 & 문자열 검증 퇴역)

1. **일반 `SELECT` 및 우회 경로(`PK bypass`, `CTE`, `SetOp`, `APPLY`, `Proc runtime`)를 `planner.ValidateQueryAST*` / `Binder` 단일 관문으로 통합**
   - `planner.FromASTWithArithAbort` (`planner.go:374`)에 카탈로그 스키마 전달.
   - `sqlexec_eval.go` 문자열 기반 검증과 `dml_validator.go` 중복 헬퍼를 단계적으로 제거 (`[RULE:RadicalKISS]`).
   - `Binder` (`pkg/planner/binder.go`)를 프로덕션 플래너에 연결하거나 `validator.go`와 단일 모듈로 통합, 미구현 AST 노드(`CastExpr`, `CaseExpr`, `LikeExpr` 등) 바인딩 완성.

---

## 3. 검증 계획 (`[RULE:PipelineVerification]`)

각 Batch 구현 후:
1. `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. `go test -tags wiredtiger -race ./pkg/planner/... ./pkg/storage/... ./pkg/engine/...`
3. 전체 테스트: `go test -tags wiredtiger -p 2 ./...`
