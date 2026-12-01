# LionSQL 프로덕션 코드 중복 리뷰 및 정리 계획

작성일: 2026-12-01  
목표 마일스톤: **Post-1.0 (v1.1+)** (`REFAC-LEGACY-OVERLAP-PRUNING-1`)  
목적: 진화 과정에서 겹쳐 쌓인 4가지 중복/우회 레이어(Legacy Overlap)를 v1.0 안정화 이후 안전하게 통합·제거하기 위한 리뷰 및 실행 계획서.

> **[결정 사항: v1.0 이후 이관]**  
> 위 4가지 중복은 기능 장애나 데이터 정합성 결함을 유발하는 상태가 아니므로, v1.0 출시 전 대규모 리팩터링 대상에서 제외하고 **Post-1.0** 백로그로 등록함.  
> - **v1.0 이전 원칙**: 신규 중복 분기 추가 금지. `evalScalarExprCore`(Case 2)는 스칼라 버그 수정 시 해당 수동 분기만 점진적으로 제거해 `EvalRowExpr`로 위임.  
> - **Post-1.0 원칙**: 아래 우선순위에 따라 회귀 테스트를 동반한 단계적 통합 수행.

---

## 1. 리뷰 대상 4가지 중복 케이스

### Case 1. 단일 PK 점조회 Fast-Path 이중 구현
- **관련 파일**:
  - `pkg/engine/sqlexec_pointlookup.go` (`ParsePointLookupCandidate`, `ExecutePointLookup`)
  - `pkg/engine/pk_bypass.go` (`tryPKLookupBypass`, 약 497줄)
- **현황**:
  - 동일한 목적의 PK 단건 점조회 우회 경로가 두 군데에 별도로 구현되어 있음.
  - 앞단의 `ExecutePointLookup`이 일반 패턴(`WHERE id = 3`)을 먼저 가로채기 때문에, 뒤단의 `tryPKLookupBypass`는 역순(`WHERE 3 = id`) 등 일부 예외 케이스만 처리하는 중복 레이어 상태로 남아 있음.
- **리뷰 포인트**:
  - `ParsePointLookupCandidate`가 역순 리터럴 비교 등 나머지 케이스를 흡수할 수 있는지 확인 후 `pk_bypass.go`를 제거/통합할지 결정.

---

### Case 2. 스칼라 `SELECT` 수동 분기 (~1,000줄 중복)
- **관련 파일**:
  - `pkg/engine/sqlexec_select.go` (`evalScalarExprCore`, 라인 361~1410 부근)
- **현황**:
  - `evalScalarExprCore` 끝단에 이미 `proc.NewParser` + `proc.EvalRowExpr` 기반 AST 평가 폴백이 존재함.
  - 그럼에도 앞단 약 1,000줄에 `strings.HasPrefix` 기반 함수/식별자별 수동 분기가 길게 남아 있어 AST 평가기와 기능이 중복됨.
- **리뷰 포인트**:
  - 앞단 수동 분기 중 `proc.EvalRowExpr`가 이미 동일하게 처리하는 항목부터 단계적으로 제거하고, `EvalRowExpr`에 누락된 내장 함수/세션 변수만 보강해 단일 경로로 수렴.

---

### Case 3. 표현식 평가기(Evaluator) 3중화
- **관련 파일**:
  - `pkg/proc/eval.go` (`EvalRowExpr`)
  - `pkg/proc/runtime/vm_dispatcher.go` (VDBE 바이트코드 VM)
  - `pkg/execution/eval.go` (`EvalTupleExprWithContext`)
- **현황**:
  - AST 표현식 평가 로직이 스칼라/행 평가기, VDBE VM, Volcano 실행기 세 곳에 각각 구현되어 있음.
  - 새 연산자나 SQL 함수를 추가할 때마다 3곳을 동시에 수정해야 하며, 경로 간 미세한 동작 불일치가 발생할 위험이 큼.
- **리뷰 포인트**:
  - `EvalRowExpr`과 `EvalTupleExprWithContext` 간의 공통 연산/함수 디스패치 통합 가능 여부 점검 (VDBE VM은 바이트코드 명령어 구조상 별도 유지하되 스칼라 내장 함수/형변환 헬퍼 공유 검토).

---

### Case 4. 문자열 기반 SQL 전처리/재작성 레이어 (12/01 상세 점검 완료)
- **관련 파일**:
  - `pkg/engine/sqlexec_select.go` (`execSelect` 앞단: `normalizeMSSQLPagination`, `desugarBareTableIn`, `NormalizePgCurrentSchemas`)
  - `pkg/engine/sqlexec_derived.go` (`resolveDerivedTables`)
  - `pkg/sqlutil/pagination.go`, `pkg/sqlutil/predicate.go`, `pkg/sqlutil/tokenizer.go`
  - `pkg/proc/parser_dml.go`, `pkg/planner/planner.go`, `pkg/planner/validator.go`, `pkg/planner/binder.go`
- **상세 진단 결과**:
  1. **`resolveDerivedTables` (당장 제거 불가 — 필수 경로)**:
     - `validator.go`와 `binder.go`에는 `From.Subquery` / `j.Table.Subquery` 검증·바인딩이 구현되어 있으나, 물리 실행 플랜을 생성하는 `pkg/planner/planner.go`에는 `.Subquery` 처리가 없음.
     - 따라서 `FROM (SELECT ...)` / `FROM (VALUES ...)` / `JOIN (SELECT ...)` 파생 테이블 실행은 현재 전적으로 `resolveDerivedTables`의 `#__dt_*` 임시 테이블 실체화에 의존 중.
     - 제거하려면 `planner.go` + `pkg/execution`에 Subquery Scan 플랜 노드를 먼저 구현해야 함.
  2. **`normalizeMSSQLPagination` (부분 중복)**:
     - `OFFSET ... FETCH ...` 등은 이미 `pkg/proc/parser_dml.go`(라인 1299~1369)에서 AST로 직접 파싱하므로 이중 처리 성격이 있음. (`TOP`, `WITH (NOLOCK)`, `OPTION (...)` 제거 역할은 남아 있음.)
  3. **`desugarBareTableIn` / `NormalizePgCurrentSchemas` (방언 호환 패치)**:
     - `IN table_name`이나 PostgreSQL `CURRENT_SCHEMAS[...]` 구문을 문자열 치환으로 우회 처리 중이며, 매 `SELECT`마다 문자열 스캔 비용이 발생함.
- **리뷰 포인트**:
  - 단기: `parser_dml.go`가 이미 지원하는 `OFFSET ... FETCH` 정규화 중복부터 축소 가능한지 확인.
  - 중기: `planner.go`에 파생 테이블(`Subquery`) 실행 노드를 도입한 뒤 `resolveDerivedTables` 제거 여부 결정.

---

## 2. Post-1.0 리뷰 및 실행 순서 (권장)

1. **영향 범위 대비 효과가 큰 순서로 착수 여부 결정**:
   - 1순위: Case 1 (`pk_bypass.go` vs `sqlexec_pointlookup.go`) — 범위가 명확하고 회귀 테스트 검증이 빠름.
   - 2순위: Case 2 (`evalScalarExprCore` 앞단 수동 분기 축소) — 코드량 절감 효과가 가장 큼 (~1,000줄).
   - 3순위: Case 4 중 `normalizeMSSQLPagination` / `desugarBareTableIn` 정리 (단, `resolveDerivedTables`는 `planner.go` 서브쿼리 플랜 구현 선행 필요).
   - 4순위: Case 3 (`eval.go` 간 헬퍼/평가기 통합 설계).
2. **참고 (함께 확인된 테스트 이슈)**:
   - `test/slt`의 `TestSQLLogicTest_Duality_DualPath_PGWire`에서 `PGWire_Extended_PBE`가 표현식 컬럼(`-a`, `payload->>'user'` 등)에 `NULL`을 반환하는 불일치 현상이 관측됨 (리팩터링 전/후 기준선 확인 시 참고).
   - 전체 테스트 실행 시 WiredTiger 테스트(`cmd/lionsql/doctor_test.go`) 검증을 위해 `-tags wiredtiger` 포함 필요.
