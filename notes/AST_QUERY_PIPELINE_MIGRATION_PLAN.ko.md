# LionSQL 문자열 재작성 기반 쿼리 파이프라인 → AST 기반 단일 파이프라인 전환 계획

> - **작성일**: 2027-01-02
> - **상태**: Draft (설계 제안)
> - **대상 범위**: `pkg/sqlutil`, `pkg/ast`, `pkg/proc`, `pkg/planner`, `pkg/engine`, `pkg/wire`
> - **관련 불변식/규칙**: `[Invariant 1: Dual-Parser]`, `[Invariant 7: Zero-Regex]`, `[Invariant 12: sqlutil Primacy]`, `[Invariant 17: Zero-Protocol-Branch]`, `[RULE:RadicalKISS]`, `[RULE:ModularInterface]`, `[RULE:PipelineVerification]`

---

## 1. 배경 및 문제 정의

현재 LionSQL은 수작업 프로덕션 코드 기준 ~21만 LOC 규모로 성장하면서, 쿼리 처리 경로 여러 지점에 **원본 SQL 문자열을 직접 분할·치환·재조립(String-Rewriting)**하는 계층이 누적되어 있습니다.

### 1.1 현황 근거

1. **`pkg/sqlutil` 비대화 (프로덕션 7,181 LOC, 전체 9,934 LOC)**:
   - `pkg/sqlutil/tokenizer.go` (3,239 LOC)
   - `pkg/sqlutil/predicate.go` (1,175 LOC)
   - `pkg/sqlutil/fts.go` (920 LOC)
   - `pkg/sqlutil/params.go` (485 LOC)
   - `pkg/sqlutil/select_clauses.go` (223 LOC)
   - `pkg/sqlutil/pagination.go` (222 LOC)
   - `pkg/sqlutil/like.go` (173 LOC), `comparator.go` (163 LOC), `casing.go` (252 LOC)
2. **핵심 문자열 재작성 지점**:
   - `pkg/planner/planner.go:623` `ParseCTEs(query string) ([]CTEInfo, string)` / `:761` `SplitProjections(s string) []string`
   - `pkg/engine/sqlexec_eval.go:1247, 1251` `rewriteViewsAsCTE` / `rewriteViewsAsCTEForSession`
   - `pkg/engine/query_utils.go:660` `RewriteSessionTempTables(query string, cs *ClientSession) string`
   - `pkg/engine/cte_lowering.go:558` `tryRewriteSelectCTEUpdate`
   - `pkg/engine/pg_trigger.go:340, 375` `buildPGAfterTriggerBody`, `rewritePGTriggerInsertValues`
   - `pkg/sqlutil/params.go:219` `SubstituteParamsSinglePass`
3. **`pkg/ast`와 `pkg/proc`의 이원화**:
   - `pkg/ast/ast.go` (~48KB) 및 `pkg/ast/token.go` (~11KB)가 이미 존재하지만, 실제 파서/평가/바인더 상당수가 `pkg/proc`(23,398 LOC)의 자체 AST 타입에 결합되어 있음.
4. **반복적으로 나타나는 실제 결함 패턴**:
   - 최근 네이티브 fuzzing(`FuzzPlannerParseSelect`)에서 `ParseCTEs`가 연속으로 패닉(`251fe126` 후행 `AS`, `7f86f1de` 잘못된 UTF-8 `strings.ToUpper` 바이트 오프셋 불일치)을 일으켰습니다.
   - 근본 원인은 **토큰 스트림/AST 노드 대신 원본 문자열 바이트 인덱스를 직접 슬라이싱**하기 때문입니다.
   - 뷰·임시테이블·트리거를 문자열로 재조립한 뒤 다시 파싱하므로 **이중 파싱 비용**, **주석/리터럴/별칭 오염 위험**, **에러 위치 정보(줄/열) 유실**이 구조적으로 발생합니다.

---

## 2. 목표 아키텍처 (Target Architecture)

### 2.1 단일 정본 파이프라인

```mermaid
flowchart LR
    A["Raw SQL / Wire Params"] --> B["Single Lexer (Token Stream)"]
    B --> C["Pratt Parser -> Canonical AST"]
    C --> D["AST Rewrite Passes<br/>(View / TempTable / Trigger / CTE)"]
    D --> E["Binder & Semantic Validator<br/>(3-Tier Name, Type, Scope)"]
    E --> F["LogicalPlan -> CBO -> PhysicalPlan"]
    F --> G["Volcano Executor / VDBE VM"]
```

### 2.2 설계 원칙

1. **문자열은 입구(Lexer)와 진단 출력(EXPLAIN/로그)에만 존재**한다.
   - 내부 변환(뷰 확장, 임시테이블 매핑, CTE 분해, 트리거 변환, 파라미터 바인딩)은 **AST 노드 또는 `LogicalPlan` 노드 치환**으로만 수행한다.
2. **빅뱅 재작성 금지 (Strangler Fig 점진 전환)**:
   - 기존 `sqlutil` 함수는 즉시 삭제하지 않고, Phase별로 **섀도 비교(AST 결과 vs 기존 결과)**와 기존 Gate 1~7(SQLLogicTest 38만 쿼리, Gate 6 오라클, Gate 7 17개 앱) 통과 후 순차 제거한다.
3. **Zero-Allocation Hot Path 유지 (`[RULE:ZeroAllocation]`)**:
   - 단일 PK Point Lookup(`WHERE pk = ?`) 및 이미 준비된 VDBE 프로시저는 AST/CBO 재계획을 타지 않도록 기존 빠른 경로를 보존한다.
4. **이중 파서 불변식 유지 (`[Invariant 1]`)**:
   - `OBS-COMPAT-TRACE-1`의 `antlr_fallback` 카운터가 실사용량을 계측한 뒤에만 ANTLR4 격리 여부를 별도로 결정한다.

---

## 3. 단계별 전환 로드맵 (Phased Migration)

### Phase 0: 측정 기준선 확보 및 계약 고정 (1~2일)
- **목표**: 리팩토링 전 회귀 기준선과 경계 인터페이스를 고정.
- **작업**:
  1. `sqlutil` 내 문자열 재작성 호출 지점을 **순수 유틸리티**(식별자 정리, `MatchLike`, `CompatTrace`, `casing`)와 **임시 레거시 파싱 헬퍼**(`tokenizer.go`, `select_clauses.go`, `predicate.go`, `params.go`)로 분류 표기.
  2. `OBS-COMPAT-TRACE-1`에 필요시 `string_rewrite_fallback` 카운터(또는 기존 4종 확장) 추가 검토.
  3. **완료 조건**: Gate 1~3 기준선 기록 + 전환 대상 함수 목록 동결.

---

### Phase 1: 파라미터 치환 제거 — `SubstituteParamsSinglePass` 대체 (중·저난이도, 효과 높음)
- **현재 문제**:
  - `pkg/sqlutil/params.go:219` `SubstituteParamsSinglePass`가 PGWire/TDS 바인딩 파라미터를 SQL 텍스트에 치환한 뒤 재파싱.
  - 이미 VDBE 슬롯 직접 바인딩(`d70f4f6b`)이 존재하지만 일반 쿼리/DML 경로에는 텍스트 치환이 잔존.
- **전환 방향**:
  1. Lexer가 `$1`, `@p1`, `?`를 **`ParamExpr{Index, Name}` AST 노드**로 일관되게 토큰화.
  2. Binder/Executor/VDBE에 `[]storage.Value` 슬롯 배열을 직접 전달.
  3. 리터럴 치환 문자열 생성은 `-dev` 디버그 로그 포맷터 전용으로 격하.
- **완료 조건**:
  - PGWire `Bind`/`Execute`, TDS `sp_executesql` 전 경로가 텍스트 치환 없이 실행.
  - `FuzzPGWireNumericAndCopyLine` 및 Gate 6 `-strict-types` `val_mismatch=0` 유지.

---

### Phase 2: `ParseCTEs` 및 `SplitProjections` AST 전환 (높은 안정성 개선)
- **현재 문제**:
  - `pkg/planner/planner.go:623` `ParseCTEs`와 `:761` `SplitProjections`가 원본 바이트 슬라이싱으로 동작해 UTF-8/주석/괄호 중첩 엣지 케이스에 취약.
- **전환 방향**:
  1. `pkg/proc`의 Pratt 파서(`parseSelectStmt` / `parseWithClause`)가 `WithClause []CTEDef`, `Projections []SelectItem` AST 노드를 직접 반환.
  2. `planner.BuildPlanFromAST(stmt)` 진입점을 추가하고, 기존 `planner.ParseSelect(sql)`은 내부에서 `Lexer -> Pratt -> BuildPlanFromAST`를 호출하는 얇은 어댑터로 축소.
  3. `findTopLevelCTEAs`, `SplitProjections`의 수동 문자열 루프를 제거.
- **완료 조건**:
  - `pkg/planner/testdata/fuzz/FuzzPlannerParseSelect/*` 전 코퍼스 PASS.
  - `planner` 내 CTE/Projection 바이트 오프셋 슬라이싱 0건.

---

### Phase 3: 뷰 확장·세션 임시테이블 매핑의 Binder/Plan 계층 이동
- **현재 문제**:
  - `rewriteViewsAsCTEForSession` (`pkg/engine/sqlexec_eval.go:1251`)
  - `RewriteSessionTempTables` (`pkg/engine/query_utils.go:660`)
  - 뷰 정의 문자열을 `WITH view_name AS (...)` 텍스트로 앞에 붙이거나 `#temp` 이름을 정규/토큰 치환 후 재파싱함.
- **전환 방향**:
  1. **뷰 확장(View Expansion)**: `Binder`가 `TableRef`를 카탈로그에서 조회할 때 `catalog.View`를 발견하면, **사전 파싱·캐시된 뷰 AST**를 서브쿼리(`DerivedTableExpr`) 또는 `LogicalPlan` 서브트리로 직접 삽입. (재귀 깊이 상한 `<= 16`으로 순환 뷰 차단, `[RULE:BoundedRecursion]`)
  2. **임시테이블 해석(Temp Table Resolution)**: `RewriteSessionTempTables` 문자열 치환을 제거하고, `Binder`의 테이블명 해소 함수(`resolveStorageTableName`)가 `#temp` → 세션 스코프 물리명으로 **O(1) 매핑**하도록 일원화.
- **완료 조건**:
  - `rewriteViewsAsCTE*` 및 `RewriteSessionTempTables` 삭제.
  - 중첩 뷰, 교차 DB 뷰, `#temp` / `##global_temp` 회귀 테스트 및 Gate 7 17/17 PASS.

---

### Phase 4: `cte_lowering` 및 `pg_trigger` AST 패스화
- **현재 문제**:
  - `tryRewriteSelectCTEUpdate` (`pkg/engine/cte_lowering.go:558`)
  - `buildPGAfterTriggerBody` / `rewritePGTriggerInsertValues` (`pkg/engine/pg_trigger.go:340, 375`)
  - PostgreSQL `AFTER` 트리거 함수 본문을 T-SQL 문자열로 합성한 뒤 다시 `proc.ParseTrigger(synth)`로 재파싱함.
- **전환 방향**:
  1. `pg_trigger.go`가 문자열 `synth`를 생성하지 않고 `proc.CreateTriggerStmt` AST를 직접 조립해 `proc.CompileTrigger(trgStmt)`로 넘김.
  2. `tryRewriteSelectCTEUpdate`는 `UpdateStmt` AST의 `With`/`From` 필드를 직접 변환.
  3. 변환 발생 시 기존 `OBS-COMPAT-TRACE-1`의 `pg_trigger_rewrite` 카운터를 그대로 유지.
- **완료 조건**:
  - `synth := fmt.Sprintf("CREATE TRIGGER ...")` 재파싱 경로 제거.
  - Gate 3 `test/slt_proc`, Gate 7 (`docmost`, `outline`, `gocd`, `n8n`) PASS.

---

### Phase 5: `pkg/ast` 통합 및 `pkg/sqlutil` 슬림화
- **현재 문제**:
  - `pkg/ast`와 `pkg/proc`의 AST 타입 중복.
  - `pkg/sqlutil`이 여전히 7,000+ LOC 유지.
- **전환 방향**:
  1. **단일 AST 패키지 정책 결정** (둘 중 택 1):
     - **안 A (권장, 변경량 최소)**: `pkg/proc`의 실제 운용 AST를 정본으로 삼고 `pkg/ast`의 중복 노드를 제거하거나 점진적으로 위임.
     - **안 B (장기 이상형)**: `pkg/ast`를 정본 순수 데이터 패키지로 승격하고 `pkg/proc`, `pkg/planner`, `pkg/execution`이 모두 `pkg/ast`만 참조.
  2. `pkg/sqlutil`에서 더 이상 외부 호출이 없는 문자열 절 분해·토크나이저 레거시를 단계적으로 삭제 (목표: 7,181 LOC → **2,000 LOC 이하**).
  3. `go/ast` 아키텍처 가드(`invariant12_arch_guard_test.go`)를 확장해 `pkg/engine`, `pkg/planner`에서 신규 `sqlutil.SplitTopLevel` / `FindTopLevelKeyword` 의존 증가를 방지.

---

## 4. 리스크 및 대응 전략

| 리스크 | 영향 | 대응 |
|---|---|---|
| **파서 전환 중 방언 엣지 케이스 누락** | Gate 3/6/7 회귀 | Phase별 독립 PR/커밋, 섀도 비교 테스트 추가 후 기존 함수 삭제 |
| **성능 저하 (할당 증가)** | Gate 5 TPC-C 하락 | Point Lookup/VDBE PlanCache 빠른 경로 유지, Phase마다 `tpcc-runtime` 벤치마크 비교 |
| **재귀 뷰/CTE 무한 확장** | 스택 오버플로 | Binder에 명시적 확장 깊이 제한(`<= 16`, `[RULE:BoundedRecursion]`) 적용 |
| **대규모 동시 변경으로 인한 리뷰 불가** | 회귀 원인 추적 난항 | 반드시 Phase 1 → 2 → 3 → 4 → 5 순으로 분리 병합 |

---

## 5. 검증 기준 (Phase별 필수 게이트 — Per-Phase Exit Criteria)

**원칙**: 어떤 Phase도 아래 검증을 전부 통과하고 커밋하기 전에는 다음 Phase로 넘어가지 않습니다. Phase 단위 전환이므로 회귀 발생 시 즉시 해당 Phase만 좁혀서 수정할 수 있습니다.

각 Phase 완료 시 반드시 아래를 모두 통과해야 합니다:
1. `go test -tags wiredtiger -race` (변경 패키지 + `pkg/engine`, `pkg/planner`, `pkg/proc`, `pkg/wire`)
2. `bash scripts/run_native_fuzz.sh 3s` (20/20 타깃 PASS)
3. Gate 3 (`sqllogictest` 90/90, `test/slt_proc`)
4. Gate 5 (`tpcc-runtime` `memory` / `wiredtiger` 성능 회귀 5% 이내)
5. Gate 6 (PG16 / MSSQL 차분 오라클 `pass >= 98.0%`, `err_mismatch <= 0.50%`)
6. Gate 7 (`python3 scripts/verify_apps_gate7.py` 17/17 PASS)

---

## 6. 호출 규모 및 권장 실행 순서

| 대상 함수 | `pkg/` 내 호출/정의 수 | 해당 Phase |
|---|---:|---|
| `RewriteSessionTempTables` | 2 | Phase 3 |
| `buildPGAfterTriggerBody` | 4 | Phase 4 |
| `SubstituteParamsSinglePass` | 5 | Phase 1 |
| `SplitProjections` | 6 | Phase 2 |
| `rewriteViewsAsCTE*` | 6 | Phase 3 |
| `ParseCTEs` | 11 | Phase 2 |

**권장 실행 순서**: **Phase 2 → Phase 4 → Phase 3 → Phase 1 → Phase 5**

- **1차 착수 추천: Phase 2 (`ParseCTEs` / `SplitProjections` AST 전환)** — `FuzzPlannerParseSelect`가 연속으로 패닉을 낸 문자열 인덱스 슬라이싱을 구조적으로 제거하며, 범위가 작아 매 Phase 검증(`-race` + fuzz 20/20 + Gate 3/5/6/7) 비용이 가장 낮습니다.
- 각 Phase 완료 후 커밋·검증 결과를 기록한 뒤 다음 Phase로 진행합니다.
