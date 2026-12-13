# 소스 휴리스틱 정리 계획 (HEURISTIC_CLEANUP_PLAN)

- 작성일: 2026-12-12 (갱신: 2026-12-13)
- 마일스톤: `v0.98.0`
- 관련 규칙: `[RULE:ExplicitError]`, `[RULE:ModularAbstraction]`, `[RULE:RadicalKISS]`, Invariant 7 / 12 (Zero-Regex & Context-Blind `strings.*` SQL 파싱 금지)

## 배경 및 1~5번 전수 조사 현황 (`_test.go` 제외)

| # | 분류 | 초기 건수 | 완료 내역 | 잔여 대상 (`v0.98.0`) |
|---|---|---|---|---|
| 1 | 에러 문자열 매칭 분기 (`strings.Contains(err.Error(), ...)`) | 37 | `HEUR-ERR-SENTINEL-1` (DONE): `ErrArithmeticOverflow`, `ErrObjectAlreadyExists`, `ErrDivisionByZero` + `ClassErrorf` / `errors.Is` 적용 (78개 생성 지점, 18개 소비자) | `HEUR-ERR-SENTINEL-2`: `errorStringMatchCeiling` 잔여 19건 (`sqlexec_dml.go` `isRuntimeDMLError` 11, `sqlexec.go` 1, `sqlexec_auth.go` 2, `wire/server.go` 2, `storage/type_validator.go` 1, `storage/types_extended.go` 2) |
| 2 | 카탈로그 쿼리 판별 (`strings.Contains(upper, "SYS....")`) | 127 | - | `HEUR-CATALOG-LEXER-1`: `pkg/catalog/virtual/interceptor.go`(57), `pkg/wire/protocol.go`(20), `pkg/catalog/virtual/result.go`(14), `pkg/catalog/virtual/pg.go`(9) 등 Lexer 기반 `FROM`/`JOIN` 테이블 추출로 전환 |
| 3 | 쿼리 앞머리 경로 선택 (`strings.HasPrefix(upper, "...")`) | 99 | `HEUR-HASPREFIX-KEYWORD-1` (DONE): 순수 키워드 prefix 20건 `sqlutil.HasPrefixKeyword` / `HasAnyPrefixKeyword` 치환 및 ARCH-GUARD 등록 | `HEUR-HASPREFIX-SLICE-2`: `hasPrefixKeywordCeiling` 잔여 80건 (`sqlexec_derived.go` 19, `planner.go` 12, `sqlexec_merge.go` 11, `execution/join.go` 10 등) `sqlutil.TrimPrefixKeyword` 및 enum 상수화 |
| 4 | 정규식 행 단위 재컴파일 | 3곳 (중복) | `HEUR-REGEX-CACHE-1` (DONE): `sqlutil.CompileCachedRegex` (상한 1,024) + `MatchPOSIXRegex` 통합 및 `TestArchGuard_NoPerCallRegexpCompile` 등록 | 완료 (신규 회귀 ARCH-GUARD 차단) |
| 5 | 기타 문자열 휴리스틱 (`LastIndex(".")` / `Split(",")` / `ContainsAny`) | 51 / 25 / 20 | `TestArchGuard_Invariant12_NoNewContainsAnyOrLastIndexDot` 상한 가드 적용 | `HEUR-DOT-COMMA-SPLIT-1`: `strings.LastIndex(..., ".")`(51건 중 SQL 식별자 경로), `strings.Split(x, ",")`(25건 중 SQL 조각), `ContainsAny` allowlist 잔여분 `proc.ParseQualifiedIdent` / `sqlutil.SplitTopLevel` 전환 |

## 등록 태스크 (`v0.98.0`)

### 완료 (`DONE`)
1. `HEUR-REGEX-CACHE-1` — 정규식 컴파일 캐시 공용화 (`sqlutil.CompileCachedRegex` / `MatchPOSIXRegex`) + `TestArchGuard_NoPerCallRegexpCompile`
2. `HEUR-ERR-SENTINEL-1` — 산술/중복 객체 에러 sentinel 분류(`ClassErrorf` / `errors.Is`) + `TestArchGuard_NoNewErrorStringMatching`
3. `HEUR-HASPREFIX-KEYWORD-1` — 순수 키워드 `HasPrefix` ➔ `sqlutil.HasPrefixKeyword` 치환 + `TestArchGuard_NoNewHasPrefixKeyword`

### 잔여 (`PENDING`, `v0.98.0`)
4. `HEUR-ERR-SENTINEL-2` — `errorStringMatchCeiling` 잔여 19건(`isRuntimeDMLError` 11건 등)을 `storage`/`engine` sentinel + `errors.Is`로 전환하고 ratchet 상한을 0으로 축소
5. `HEUR-HASPREFIX-SLICE-2` — `hasPrefixKeywordCeiling` 잔여 80건(`TrimPrefixKeyword` 적용 대상 슬라이싱 및 join/command enum 정규화)을 소거하고 ratchet 상한 축소
6. `HEUR-CATALOG-LEXER-1` — 카탈로그 인터셉터(`interceptor.go`, `protocol.go`, `result.go`, `pg.go`)의 `strings.Contains(upper, ...)` 127건을 Lexer 기반 `FROM`/`JOIN` 테이블명 추출 및 `sqlutil.ContainsKeyword`로 전환
7. `HEUR-DOT-COMMA-SPLIT-1` — 잔여 `strings.LastIndex(..., ".")` (SQL 식별자), `strings.Split(..., ",")` (SQL 조각), `ContainsAny` allowlist 항목을 `proc.ParseQualifiedIdent` / `sqlutil.SplitTopLevel`로 정리

## 권장 실행 순서 (`v0.98.0`)
1. `HEUR-ERR-SENTINEL-2` (버그 위험 제거, 소규모)
2. `HEUR-HASPREFIX-SLICE-2` (기계적 치환 + enum 정규화)
3. `HEUR-DOT-COMMA-SPLIT-1` (유틸별 분리 치환)
4. `HEUR-CATALOG-LEXER-1` (범위 최대, 카탈로그 인터셉터 집중 리팩토링)
