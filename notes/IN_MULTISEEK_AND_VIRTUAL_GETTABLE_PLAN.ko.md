# IN-List Index Multi-Seek & Virtual Catalog GetTable Fast-Path Plan

- **Milestone**: `v0.97.0`
- **Status**: `COMPLETED`
- **Related Tasks**:
  - `PERF-IN-LIST-INDEX-MULTISEEK-1`: `WHERE col IN (v1, v2, ...)` PK/보조 인덱스 Multi-Seek 최적화
  - `PERF-VIRTUAL-CATALOG-GETTABLE-1`: 가상 카탈로그(`pkg/catalog/virtual/pg.go`) 단일 테이블 `GetTable` Fast-Path

---

## 1. 배경 및 문제 정의

### 1.1 `IN (...)` 리스트 인덱스 Multi-Seek (`PERF-IN-LIST-INDEX-MULTISEEK-1`)
- **기존 문제**: `WHERE id IN (1, 2, 3)` 또는 `WHERE tenant_id IN ('a', 'b')` 같은 정적 `IN (...)` 조건이 단일 컬럼 동등(`=`)이나 범위(`BETWEEN`, `<`, `>`)로 인식되지 않아 옵티마이저가 `Seq Scan` + `Filter`로 떨어지는 문제가 있었음.
- **목표**: `IN (...)` 우변이 정적 리터럴/세션 변수(`@var`)로만 구성된 경우(최대 1,024개), 옵티마이저(`pkg/planner`)가 PK 또는 보조 인덱스를 선택하고 실행기(`pkg/execution`)가 각 키를 순차적으로 Point-Lookup / Index-Seek 하도록 개선.

### 1.2 가상 카탈로그 `GetTable` Fast-Path (`PERF-VIRTUAL-CATALOG-GETTABLE-1`)
- **기존 문제**: `pkg/catalog/virtual/pg.go`의 `pg_class`, `pg_attribute`, `pg_index`, `information_schema` 제약조건/인덱스 조회 함수들이 단일 테이블명 필터(`targetRel`)가 있는 경우에도 매번 `src.ListTables()`를 호출해 전체 카탈로그를 순회한 뒤 루프에서 필터링하고 있었음.
- **목표**: 단일 테이블명 동등 필터(`hasRelFilter && targetRel != ""`)가 주어지면 `src.GetTable(targetRel)` O(1) 단건 조회로 전환하여 ORM(TypeORM, Prisma, Drizzle 등)의 메타데이터 Introspection 부하를 제거.

---

## 2. 아키텍처 및 구현 설계

### 2.1 `IN (...)` 리스트 인덱스 Multi-Seek
1. **정적 IN-List 검증 및 키 파싱 (`pkg/planner/bounds.go`)**
   - `IsStaticInList(inExpr *proc.InExpr) bool` / `isStaticInListItem(expr proc.Expr) bool`:
     - `Not == false`, `Query == nil`, `len(List) > 0` 확인.
     - 리스트 각 항목이 `*proc.LiteralExpr`, `*proc.VariableExpr` 및 이를 조합한 `UnaryExpr`, `BinaryExpr`, `CastExpr`, `CollateExpr`, `FunctionCallExpr`인지 AST 레벨에서 검증.
     - `*proc.ColumnRefExpr`(예: `WHERE a IN (b, c)` 또는 비상관 서브쿼리 치환 토큰 `__SUBQUERY_HASHSET_*`) 및 서브쿼리는 `false`로 제외하여 기존 Volcano/HashSet 경로로 안전하게 폴백.
   - `ParseIndexInListWithVars(indexCond, schema, vars)`:
     - 각 정적 항목을 `proc.EvalRowExpr(item, vars, nil)`로 평가하고 대상 컬럼 타입(`ParseValueToType`)으로 변환.
     - `NULL` 항목은 SQL 3-value logic(`x = NULL`은 항상 UNKNOWN)에 따라 seek 키에서 제외하고, 중복 키는 제거.
2. **플래너 비용 모델 연동 (`pkg/planner/planner.go`)**
   - `BuildMultiJoinPlanWithStats`에서 `IsStaticInList(inExpr) && len(inExpr.List) <= 1024`인 경우 PK 또는 보조 인덱스를 후보로 평가.
   - 추정 행 수 `estRows = min(len(inExpr.List), totalRows)` 기반으로 `indexScanCost`를 산출해 `tableScanTotalCost`보다 저렴하면 `PlanIndexScan` 선택.
3. **실행기 Multi-Seek 이터레이터 (`pkg/execution/scan.go`, `pkg/execution/builder.go`)**
   - `builder.go`: `ParseIndexInListWithVars` 성공 시 `NewIndexMultiSeekIterator` 생성.
   - `scan.go`:
     - **PK 모드 (`pkMode == true`)**: 각 키마다 `tx.GetRow(tableName, k)` 직접 조회(`ErrKeyNotFound` 스킵).
     - **보조 인덱스 모드 (`pkMode == false`)**: `openNextSecondarySeekCursor()`로 각 키에 대한 `[k, k]` 범위 `tx.IndexScan` 커서를 순차 오픈하여 튜플 수집.
     - 잔여 `filterExpr`이 있는 경우 튜플별 필터링 유지.

### 2.2 가상 카탈로그 `GetTable` Fast-Path
- `pkg/catalog/virtual/pg.go`에 `listTargetTables(src Source, targetRel string, hasRelFilter bool) []*storage.TableSchema` 헬퍼를 도입.
- `hasRelFilter && targetRel != ""`이면 `src.GetTable(targetRel)`만 단건 조회(테이블 미존재 시 빈 슬라이스 반환), 그 외에는 `src.ListTables()` 호출.
- `execTypeORMConstraintSelect`, `execConstraintMetadataSelect`, `execPgIndexSelect`, `execColumnMetadataSelect` 내 10개 호출 지점을 일괄 교체.

---

## 3. 검증 계획 및 결과

1. **단위/통합 테스트 추가**
   - `pkg/catalog/virtual/pg_fastpath_test.go`: `TestPGVirtual_SingleTableGetTableFastPath` (모의 `Source`로 `ListTables` 호출 횟수 0회 및 `GetTable` 단건 호출 검증).
   - `pkg/engine/in_multiseek_test.go`: `TestPlanner_INListIndexMultiSeek` (`EXPLAIN` 상 `Index Scan` 선택 및 PK/보조 인덱스/중복/`NULL`/잔여 `AND` 필터/미존재 키 결과 정합성 검증).
2. **회귀 검증**
   - `TestStringSplit_SessionVariablesAndSubqueries`: `IN (SELECT value FROM STRING_SPLIT(...))`가 `__SUBQUERY_HASHSET_*` 토큰으로 치환된 경우 `IsStaticInList`가 `false`를 반환해 정상 동작함을 검증.
   - `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql` 및 `go test -race ./pkg/catalog/virtual ./pkg/planner ./pkg/execution ./pkg/engine ./pkg/wire` 전수 통과.
