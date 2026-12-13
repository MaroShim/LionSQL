# 소스 휴리스틱 정리 계획 (HEURISTIC_CLEANUP_PLAN)

- 작성일: 2026-12-12
- 마일스톤: v0.98.0
- 관련 규칙: `[RULE:ExplicitError]`, `[RULE:ModularAbstraction]`, `[RULE:RadicalKISS]`, Invariant 7 / 12 (Zero-Regex & Context-Blind `strings.*` SQL 파싱 금지)

## 배경
2026-12-12 grep 전수 조사(`_test.go` 제외) 결과 프로덕션 경로에 다음 휴리스틱이 남아 있음.

| 분류 | 건수 | 주요 위치 |
|---|---|---|
| 에러 문자열 매칭 분기 (`strings.Contains(err.Error(), ...)`) | 37 | `pkg/engine/sqlexec_dml.go`, `pkg/proc/runtime/vm_dispatcher.go`, `pkg/execution/aggregate.go`, `pkg/engine/sqlexec_ddl.go` |
| 카탈로그 쿼리 판별 (`strings.Contains(upper, "SYS....")`) | 127 | `pkg/catalog/virtual/interceptor.go`, `pkg/wire/protocol.go` |
| 쿼리 앞머리 경로 선택 (`strings.HasPrefix(upper, "...")`) | 99 | `pkg/engine/sqlexec_select.go`, `pkg/wire/server.go`, `pkg/planner/planner.go` |
| 정규식 행 단위 재컴파일 | 3곳 (중복) | `pkg/proc/eval.go`, `pkg/proc/evaluator.go`, `pkg/proc/runtime/vm_dispatcher.go` |

## 태스크
1. `HEUR-REGEX-CACHE-1` — 정규식 컴파일 캐시 (bounded) 공용화. `~`, `~*`, `!~`, `!~*`, `REGEXP_LIKE` 평가 경로를 단일 헬퍼로 통합.
2. `HEUR-ERR-SENTINEL-1` — 에러 문자열 매칭을 sentinel 에러 + `errors.Is`로 교체 (division by zero, overflow, already exists 등). TDD.
3. `HEUR-HASPREFIX-KEYWORD-1` — `strings.HasPrefix(upper, "KEYWORD")` 계열을 `sqlutil.HasPrefixKeyword`로 치환하고 ARCH-GUARD에 등록.
4. `HEUR-CATALOG-LEXER-1` (후속) — 카탈로그 인터셉터 판별을 Lexer 기반 FROM/JOIN 대상 추출로 전환.

## 진행 순서
1 -> 2 -> 3 은 v0.98.0 내 진행, 4는 후속.
