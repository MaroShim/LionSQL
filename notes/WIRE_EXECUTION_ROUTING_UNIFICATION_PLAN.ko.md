# PGWire & TDS 실행 라우팅 단일화 및 Dual-Wire Parity 계획

- **작성일**: 2026-12-03
- **목표**: PGWire(`pkg/wire`)와 TDS(`pkg/wire/tds`)가 각자 중복 구현한 VDBE 컴파일 가드, `Executor` 인스턴스 생성, Prepared Plan 라우팅 판정을 `pkg/engine`으로 단일화(`ARCH-WIRE-ROUTING-UNIFY-1`, `[RULE:ModularAbstraction]`)하여 두 프로토콜 간 실행 경로 불일치를 구조적으로 차단합니다.

---

## 1. 배경 및 해결할 비대칭 지점
1. **`Executor` 소유권 분리 (`a66051f6` 이후 잔존)**:
   - TDS는 `8c7015a7`에서 `coord.Executor()`를 공유하도록 수정되었으나, PGWire(`pkg/wire/server.go`)의 `NewServerWithCache`와 `syncCoordinatorCaches`는 여전히 자체 `runtime.NewExecutor`를 생성하고 있음.
2. **VDBE 컴파일 가드 중복 (`e3a29bb6` 이후 분리)**:
   - PGWire는 `canCompileToVDBE` + `isVirtualCatalogQuery` + `referencesCatalogView`를, TDS는 `canCompileToVDBETDS`를 별도 파일에서 유지 중.
3. **Prepared Plan Fast-Path 비대칭**:
   - PGWire는 `Program` -> `SelectPlan` -> `DMLPlan` 순으로 준비/실행하지만, TDS는 `DMLPlan` 연결이 빠져 있음.

---

## 2. 구현 설계

### Step 1: `pkg/engine/wire_routing.go` 신설
- `CanCompileToVDBE(query string, qc proc.QueryCharacteristics, cat *catalog.Catalog) bool`:
  - TX 제어문, 가상 카탈로그(`pg_catalog`, `information_schema`, `sys`, `mssql`, 카탈로그 뷰), `RETURNING`/`OUTPUT`, `ON CONFLICT`, `WITH` CTE, `JOIN`/`Subquery`/`DerivedTable` 여부를 단일 규칙으로 판정.
- `IsVirtualCatalogQuery(query string, qc proc.QueryCharacteristics, cat *catalog.Catalog) bool`:
  - PGWire에 있던 가상 카탈로그 판별 로직을 엔진 공용 헬퍼로 승격.
- `PreparedExecutionRoute` / `(s *Coordinator) PrepareExecutionRoute(rawQuery string, qc *proc.QueryCharacteristics, tokens []proc.Token) *PreparedExecutionRoute`:
  - `Program` (VDBE) -> `SelectPlan` (`PrepareSelectPlan`) -> `DMLPlan` (`PrepareDMLPlan`) 순서의 판정을 단일화하여 PGWire와 TDS가 동일한 우선순위와 동일한 폴백 규칙을 공유.

### Step 2: `pkg/wire/server.go` 및 `pkg/wire/tds/server.go` 통합
- **PGWire (`pkg/wire/server.go`)**:
  - `NewServerWithCache`와 `syncCoordinatorCaches`에서 `coord.Executor()`를 직접 공유(별도 캐시 지정 시 `GetQueryExecutor()` 복사).
  - 로컬 `canCompileToVDBE`, `isVirtualCatalogQuery`, `referencesCatalogView`를 `engine.CanCompileToVDBE` / `s.coordinator.PrepareExecutionRoute` 호출로 대체.
- **TDS (`pkg/wire/tds/server.go`)**:
  - 로컬 `canCompileToVDBETDS` 제거 후 `engine.CanCompileToVDBE` 및 `s.coordinator.PrepareExecutionRoute` 사용.
  - `PreparedStatement.DMLPlan` 추가 및 `ExecutePreparedDMLPlan` 연결(단일 테이블 `@p1`/`$1` 파라미터 바인딩 지원).

### Step 3: Dual-Wire Parity 테스트 (`pkg/wire/dual_wire_parity_test.go`)
- 동일 `Engine` + `Coordinator` 위에 PGWire(`pgx/v5`)와 TDS(`go-mssqldb`) 서버를 동시에 기동.
- 양쪽 `Coordinator` 및 `Executor`(`QueryExecutor != nil`) 공유 여부를 검증.
- 동일 SQL 시나리오(Writable CTE `WITH ... UPDATE ... RETURNING *`, `UPDATE ... RETURNING *`, `JOIN + GROUP BY`, `BEGIN ... COMMIT`, `ROLLBACK`, `information_schema` 조회)를 양쪽 프로토콜로 실행해 결과 일치 검증.

### Step 4: 검증 및 커밋
- `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
- `go test -tags wiredtiger -race -count=1 ./pkg/engine ./pkg/wire/... ./pkg/api`
- Conventional Commit으로 커밋 및 `origin/main` 푸시.
