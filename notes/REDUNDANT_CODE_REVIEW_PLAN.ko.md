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
  - `pkg/engine/sqlexec_pointlookup.go` (757줄: `ParsePointLookupCandidate`, `ExecutePointLookup`)
  - `pkg/engine/pk_bypass.go` (497줄: `parsePKLookupQuery`, `tryPKLookupBypass`) — 합계 1,254줄
- **호출 경로 및 코드 분석**:
  - `sqlexec_pointlookup.go`는 4곳(`pkg/wire/server.go:1101, 2503`, `pkg/engine/sqlexec.go:418`, `pkg/api/server.go:457`)에서 호출되는 주력 경로이며 `TestParsePointLookupCandidate_AllocBudget`로 할당량 게이트가 걸려 있음.
  - 반면 `pk_bypass.go`의 `tryPKLookupBypass`는 오직 `pkg/engine/sqlexec_select.go:2276` (`execSelect` 최상단) 단 한 곳에서만 호출됨.
  - `sqlexec.go:418`에서 이미 `ParsePointLookupCandidate`를 먼저 태우기 때문에, `tryPKLookupBypass`가 실제로 추가로 받아주는 것은 `ParsePointLookupCandidate`가 놓치는 일부 패턴(예: `parsePKLookupQuery` L226-228의 역순 비교 `literal = col`, L173-176의 `TOP 1` 스트립, `execSelect` 직접 호출 경로)뿐임.
  - 그 외 `FROM` 단일 테이블 검증, 별칭 처리, PK 값 파싱, 스토리지 점조회, 프로젝션 구성 로직은 두 파일에 중복 구현되어 있음.
- **통합 방안 (Post-1.0)**:
  - `ParsePointLookupCandidate`에 역순 비교(`literal = col`) 및 `TOP 1` 처리를 추가하고(0-alloc 예산 유지), `execSelect`의 `tryPKLookupBypass` 호출을 `ExecutePointLookup`으로 일원화한 뒤 `pkg/engine/pk_bypass.go`(497줄) 제거.

---

### Case 2. 스칼라 `SELECT` 수동 분기 (~1,050줄)
- **관련 파일**:
  - `pkg/engine/sqlexec_select.go` (`evalScalarExprCore`, 라인 361~1410)
- **코드 분석**:
  - **앞단 수동 분기 (L377~L1379)**:
    - `NEXT VALUE FOR`, `TO_REGCLASS`, `PG_ADVISORY_*` 락 함수, 세션 변수(`@var`), XML/UDT 메서드 오류(`@x.value(...)`), 카탈로그/DB 메타 함수 등 **상태(`s.catalog`, `cs`) 의존 분기**와
    - 문자열 리터럴(L1343), 정수/실수/불리언/NULL 리터럴(L1360-1379) 및 일반 스칼라 내장 함수 등 **무상태(stateless) 분기**가 하나의 거대한 함수 안에 혼재되어 있음.
  - **끝단 AST 폴백 (L1381~L1407)**:
    - `proc.NewParser(proc.NewLexer(trimmed))` → `p.ParseExpr()` → `proc.EvalRowExpr(astExpr, cs.EvalContextMap(), nil)`를 이미 호출하고 있으며, `ColumnRefExpr`가 아니면 평가 결과/에러를 그대로 반환함.
- **정리 방안 (Post-1.0 / 점진적 정리)**:
  - **1단계 (무상태 분기 제거)**: 이미 `proc.EvalRowExpr`가 처리하는 리터럴/일반 스칼라 함수 분기를 제거(단, `?column?` / `bool` 등 기본 컬럼명 반환 규칙 호환성 테스트 확인).
  - **2단계 (상태 의존 분기 분리)**: `s.catalog` / `cs`가 필요한 함수(`NEXT VALUE FOR`, `TO_REGCLASS`, `@var`, `PG_ADVISORY_*` 등)만 별도 `evalSessionOrCatalogScalar` 헬퍼로 분리해 `evalScalarExprCore`를 슬림화.

---

### Case 3. 표현식 평가기(Evaluator) 3중화
- **관련 파일 (합계 7,214줄)**:
  - `pkg/proc/eval.go` (2,865줄: `EvalRowExpr`, `evalRowBinaryOpWithContext`, `evalRowFunction`, `EvalCast`)
  - `pkg/proc/runtime/vm_dispatcher.go` (3,030줄: VDBE 레지스터 바이트코드 VM 디스패처)
  - `pkg/execution/eval.go` (1,319줄: `EvalTupleExprWithContext`, `evalTupleBinaryExprWithContext`)
- **코드 분석**:
  - `pkg/execution/eval.go`는 이미 일부 분기(`CastExpr` → `proc.EvalCast`, 일부 폴백 → `proc.EvalRowExpr`)를 `pkg/proc`에 위임하고 있음.
  - 그럼에도 `isNullVal`, `isTruthyVal`, `eval3VLAnd`, `isPostgresCompat`, `isArithAbortOff`, `isInt32Val` 같은 기본 헬퍼와 함께, 약 440줄 규모의 `evalTupleBinaryExprWithContext`(L832~1275) 및 `EvalTupleExprWithContext` AST 순회 로직이 `pkg/proc/eval.go`와 중복 구현되어 있음 (실질 차이는 컬럼 조회 대상이 `map[string]any`인지 `Tuple`인지뿐).
  - `vm_dispatcher.go`는 레지스터 기반 바이트코드 실행기이므로 성능상 별도 루프를 유지하되, 내장 함수/형변환/연산자 의미론(3VL, 오버플로우, PG/MSSQL 호환 모드)이 `pkg/proc/eval.go`와 어긋나지 않도록 동기화가 필요한 구조임.
- **통합 방안 (Post-1.0)**:
  - **1단계 (헬퍼·이항 연산자 통합)**: `pkg/proc/eval.go`의 `evalRowBinaryOpWithContext` 및 3VL/NULL/타입 판별 헬퍼를 공개해 `pkg/execution/eval.go`의 중복 이항 연산자/헬퍼(~500줄) 제거.
  - **2단계 (컬럼 리졸버 추상화)**: `EvalRowExpr`가 `map[string]any` 대신 경량 컬럼 조회 콜백(또는 `Tuple`/슬롯 어댑터)을 받을 수 있게 일반화해 `pkg/execution/eval.go`(1,319줄)를 얇은 `Tuple` 어댑터로 축소.
  - **3단계 (VDBE 의미론 공유)**: `vm_dispatcher.go`의 바이트코드 핫패스는 유지하되, 스칼라 내장 함수와 `EvalCast` 등 공통 규칙을 `pkg/proc`와 단일 테이블/헬퍼로 공유.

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
