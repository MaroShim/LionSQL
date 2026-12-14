# 파일 분할 없는 구조 리팩토링 계획서 (`STRUCTURAL_REFACTORING_NO_SPLIT_PLAN`)

- 작성일: 2026-12-14
- 관련 규칙: `[RULE:PlanPersistence]`, `[RULE:RadicalKISS]`, `[RULE:ModularAbstraction]`, `[RULE:ExplicitError]`
- 전제 원칙: **파일 분할(`TDS-MOD-1` 등)은 영구 제외(Spec-Out)** 하며, 오직 **논리적 중복 제거·에러 전파 일원화·실행 경로 단순화**만을 다룬다.

---

## 1. 전체 대상 3대 축

| 트랙 | 대상 | 내용 | 권장 시점 | 위험도 |
| :---: | :--- | :--- | :---: | :---: |
| **1-A** | `pkg/wire/protocol.go`, `server.go`, `copy.go` | `WriteErrorFromErr(w, err)` 도입 및 `COPY` 래핑 에러(`%w`) 전파 완료 (`[x]`) | **완료** | **하 (Low)** |
| **1-B** | `pkg/proc/eval.go` ↔ `pkg/execution/eval.go` | JSONB(`EvalJSONBinaryOp`), POSIX 정규식(`EvalPOSIXRegexOp`), `IsNullVal` 단일화 완료 (`[x]`) | **완료** | **하~중** |
| **2-A** | `REFAC-LEGACY-OVERLAP-PRUNING-1` | PK Fast-Path, 스칼라 분기, SQL 전처리 및 3중 평가기 전면 통합 | **`Post-1.0`** | **중~상** |
| **2-B** | `VDBE-VAR-SLOTS-1`, `VDBE-EVALROWEXPR-ELIM-1` | VDBE `f.vars` 문자열 맵 및 `buildRowEvalMap + EvalRowExpr` 폴백 제거 | **`Post-1.0`** | **중~상** |

---

## 2. 지금 바로 안전하게 할 수 있는 범위 (Track 1)

### 2.1 Track 1-A: `pkg/wire/protocol.go` `WriteErrorFromErr` 도입 (최우선 추천)
- **현황**: [protocol.go](../../pkg/wire/protocol.go#L515-L560)의 `WriteError(w, message string)`가 `error` 타입이 아닌 `string`만 받기 때문에 20여 개의 `strings.Contains(upper, ...)`로 PG SQLSTATE를 추정하고 있음.
- **개선 (완료)**:
  1. `[x]` `WriteErrorFromErr(w io.Writer, err error) error`를 추가하고, `pkg/wire/server.go`, `pkg/wire/copy.go`의 에러 전송 호출부에서 `err` 및 `%w` 래핑 에러를 직접 전달.
  2. `[x]` `errors.Is`로 `storage.ErrWriteConflict` (`40001`), `ErrCheckConstraintViolation` (`23514`), `ErrForeignKeyViolation` (`23503`), `ErrNullConstraintViolation` (`23502`), `ErrDivisionByZero` (`22012`), `ErrArithmeticOverflow` (`22008`), `ErrUniqueViolation` (`23505`), `ErrObjectAlreadyExists` (`42P07`), `context.DeadlineExceeded`/`Canceled` (`57014`) 등을 **1차로 정확히 매핑**.
  3. `[x]` sentinel에 해당하지 않는 일반/동적 에러만 기존 `WriteError(w, err.Error())`로 폴백해 **100% 하위 호환성 유지**.
- **기대 효과**: 메시지 문구가 바뀌거나 다국어/상세 컨텍스트가 붙어도 SQLSTATE 오분류 방지, 기존 동작 회귀 위험 0%.

### 2.2 Track 1-B: 평가기 순수 스칼라 헬퍼 공통화 (점진적 축소)
- **현황**: `pkg/proc/eval.go`, `pkg/execution/eval.go`, `pkg/proc/runtime/vm.go`에 표현식 평가 로직이 분산되어 있어, 엣지케이스(예: `JSONB` NULL 전파, POSIX 정규식) 수정 시 여러 곳을 함께 손봐야 함.
- **개선 (국소 범위, 완료)**:
  - `[x]` `pkg/proc/eval.go`에 `EvalJSONBinaryOp`, `EvalPOSIXRegexOp`, `IsNullVal`을 추출하고 `pkg/execution/eval.go`와 `pkg/proc/eval.go`가 동일 헬퍼를 공유하도록 단일화 (`isTruthy` 등 `default` 분기가 다른 헬퍼는 의미론 보존을 위해 분리 유지).
- **기대 효과**: 평가기 전면 재작성 없이도 양쪽 평가기 간 의미론 불일치(Drift) 방지.

---

## 3. `Post-1.0`으로 미루는 범위 (Track 2)

1. **`REFAC-LEGACY-OVERLAP-PRUNING-1` 전면 통합**:
   - `sqlexec_select.go` / `sqlexec_pointlookup.go`의 PK Fast-Path와 Volcano CBO 경로 통합, 3중 평가기(`EvalRowExpr` / `EvalTupleExpr` / VDBE `evalExpr`)의 완전 일원화.
   - 사유: OLTP 핫패스 TPS 및 40만+ SLT / SpecKit 회귀 영향 범위가 커서 `v1.0.0` 이후 별도 마일스톤에서 진행하는 것이 안전함.
2. **`VDBE-VAR-SLOTS-1` / `VDBE-EVALROWEXPR-ELIM-1`**:
   - 저장 프로시저 `VMFrame` 변수 슬롯 전면 바인딩 및 `EvalRowExpr` 폴백 제거.
   - 사유: T-SQL 1,289 프로시저 스위트의 동적 SQL/`TRY...CATCH`/타입 변환 의미론 검증이 필요하므로 `Post-1.0` 유지.
