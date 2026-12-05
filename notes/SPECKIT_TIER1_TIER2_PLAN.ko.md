# SpecKit Tier 1 / Tier 2 호환성 개선 TDD 계획

> 기준: 10분 SpecKit 차분 퍼징 (PG16 83.79%, SQL Server 69.64%)에서 도출된 핵심 결함 수정 및 퍼저 비교기 보정 계획

## 1. Tier 1: 핵심 정합성 버그 (TDD Red -> Green)

### Step 1. `[Wire]` `9999-12-31` 등 292년 초과 날짜 `t.Sub(epoch)` 클램핑 수정
- **원인**: Go `time.Time.Sub()`가 `int64` 나노초(`time.Duration`, ±292년 한계)를 반환하므로:
  - PGWire (`pkg/wire/server.go:1252, 1259, 3186, 3200`): `pgEpoch(2000-01-01)` 기준 `2292-04-10`으로 잘림.
  - TDS (`pkg/wire/tds/token.go:1099`): `epoch1900(1900-01-01)` 기준 `2192-04-10`으로 잘림.
- **수정**: `t.UnixMicro() - pgEpoch.UnixMicro()` 및 `daysSince0001(t) - daysSince0001(1900,1,1)` 정수 계산으로 전환.
- **TDD**: `pkg/wire` 및 `pkg/wire/tds`에 `9999-12-31 23:59:59` 왕복 단위 테스트 작성(RED) 후 수정(GREEN).

### Step 2. `[Execution/Planner]` `RIGHT JOIN` 미매칭 행 NULL 패딩 및 정렬 불일치 수정
- **현상**: `JoinQuery_val` (`RIGHT JOIN` 시 왼쪽 미매칭 행이 누락되거나 순서/NULL 패딩이 PG16/MSSQL과 다름).
- **원인 조사 및 TDD**: `pkg/engine/diff_regressions_test.go`에 `RIGHT JOIN` + `ORDER BY` 회귀 테스트 작성(RED) 후 `HashJoin` / `NestedLoop` / 플랜 바인딩 수정(GREEN).

### Step 3. `[Execution/Window]` `LAG`/`LEAD` 및 `DENSE_RANK` 결과 불일치 수정
- **현상**: `WindowOffset_val`(`LAG(c1) OVER (ORDER BY id ASC)`에서 일부 행 값 불일치) 및 `WindowRank_val`(`DENSE_RANK() OVER (ORDER BY c1 ASC)` 순위 불일치).
- **TDD**: 재현 쿼리를 `pkg/engine/diff_regressions_test.go`에 작성(RED) 후 윈도우 정렬/파티션/오프셋 평가 수정(GREEN).

### Step 4. `[Execution/Eval]` `BETWEEN` / 문자열 비교 Collation 및 경계 불일치 수정
- **현상**: `NoREC_Opt_val`, `TLP_True_val` (`c2 BETWEEN '' AND 'A'`, `c2 BETWEEN 'A' AND '한글_UTF8_테스트_🚀'` 등).
- **TDD**: PG(대소문자 구분) vs T-SQL(대소문자 무시) `BETWEEN` 회귀 테스트 작성(RED) 후 `BetweenExpr` 및 필터 평가 수정(GREEN).

---

## 2. Tier 2: 타입 안전성 & 오버플로우 정합성 (TDD Red -> Green)

### Step 5. `[Proc/Execution]` `INT`/`BIGINT` 산술 및 `SUM(bigint)` 오버플로우 wrap-around 차단
- **현상**: `9223372036854775807 + 9223372036854775807` `SUM` 또는 `INT32 + 3` 등이 조용히 wrap-around (`-2`, `0`).
- **수정**: `INT`/`BIGINT` 사칙연산 오버플로우 시 명시적 에러(`22003` / `Msg 8115`) 반환, `SUM(bigint)` 오버플로우 시 방언별 처리(T-SQL `Msg 8115`, PG `DECIMAL`/`NUMERIC` 승격 또는 오버플로우).
- **TDD**: `pkg/engine/diff_regressions_test.go`에 오버플로우 테스트 작성(RED -> GREEN).

### Step 6. `[Planner/Binder]` `COALESCE` / `NULLIF` 인자 타입 호환성 검증
- **현상**: `COALESCE(boolean, -999)`, `COALESCE(timestamp, -999)`, `NULLIF(timestamp, 0)` 등 비호환 타입 조합을 허용(`CoalesceNullif_err`).
- **수정**: 타입 체커/바인더에서 비호환 타입 조합 시 `42883` / `Conversion failed` 에러 반환.
- **TDD**: `pkg/engine/diff_regressions_test.go`에 회귀 테스트 작성(RED -> GREEN).

---

## 3. 퍼저 보정 & 최종 검증
- **Step 7**: `speckit_mssql_fuzz.go`에서 `go-mssqldb`의 `DECIMAL` `[]byte` ASCII 숫자 포맷을 문자열로 디코딩하도록 보정 (`0x3130...` 아티팩트 제거).
- **Step 8**: 전체 `-race` 테스트 통과, `./bin/lionsql` 재빌드, 10분(또는 단기) PG16 / MSSQL 차분 퍼징 재검증 및 커밋.
