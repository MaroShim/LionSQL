# PointLookup Miss 후 단일 패스 `NewLexer` + 토큰 풀링 파이프라인 계획서 (`SINGLE_PASS_LEXER_TOKEN_POOL_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **상태**: 계획 수립 완료 (`v0.96.0`, 착수 대기)  
> **과제 식별 코드**: `PERF-SINGLE-PASS-LEXER-POOL-1`  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:ZeroAllocation]`, `[RULE:LatencyBudget]`, `[RULE:RadicalKISS]`, `[Invariant 1: Dual-Parser]`, `[Invariant 12]`

---

## 1. 배경 및 목표

현재 `ParsePointLookupCandidate`는 단일 패스 0-alloc 바이트 스캐너로 가속되었으나(`PERF-POINTLOOKUP-SINGLEPASS-1`), **Point Lookup에서 Miss된 일반 `SELECT` / `JOIN` / `GROUP BY` / `DML` 쿼리**는 여전히 여러 계층에서 중복 토크나이징·스캐닝을 수행하고 있습니다:

1. **PGWire `Parse` 경로** (`pkg/wire/server.go:1125-1130`):
   - `proc.ExtractQueryCharacteristics(queryStr)`가 `NewLexer`로 1차 전체 스캔 수행
   - 바로 아래 `compileQueryToProgram(queryStr)`가 다시 `NewLexer`로 2차 전체 스캔 수행
2. **Engine / Planner 경로** (`pkg/engine/sqlexec.go`, `sqlexec_select.go`, `pkg/planner/planner.go`):
   - 앞단 `sqlutil` 키워드/절 스캔 이후 `planner.ParseSelect` 및 표현식 파싱에서 부분 문자열을 다시 `NewLexer`로 쪼갬

**목표**:
- **Tier 0 (`ParsePointLookupCandidate`)** 는 현행 0-alloc 바이트 스캐너를 그대로 유지(변경 없음).
- **Tier 1 (Point Lookup Miss 시)** 에만 `NewLexer`를 **단 1회** 실행하여 **재사용 가능한 토큰 버퍼(`sync.Pool`) + `QueryCharacteristics` 특성 플래그**를 동시에 생성하고, 뒤단 `Parser` 및 `Planner`가 문자열 재스캔 없이 이를 직접 소비하도록 통합합니다.

---

## 2. 단계별 구현 계획

### Phase 1: `pkg/proc` 토큰 버퍼 풀링 및 단일 패스 특성 수집
- **대상 파일**: `pkg/proc/lexer.go`, `pkg/proc/characteristics.go`, `pkg/proc/parser.go`
- **구현 내용**:
  1. `Lexer`가 토큰을 순회하며 `[]Token` 슬라이스(풀링된 `sync.Pool` 버퍼)에 적재하는 동시에 `QueryCharacteristics`(`HasJoin`, `HasGroupBy`, `HasOrderBy`, `HasWindow`, `HasSubquery`, `TargetTables`, `ReferencesCatalogView` 등) 플래그를 1패스로 동시 기록하는 `TokenizeWithCharacteristics(sql string)` 구현.
  2. `NewParserFromTokens(tokens []Token)` 생성자 추가 (`Parser`가 `Lexer.NextToken()` 대신 미리 스캔된 `[]Token` 슬라이스를 인덱스 순회하도록 지원).
  3. `ExtractQueryCharacteristics(sql)` 단독 호출 시에도 기존 API 호환성 100% 유지.

### Phase 2: PGWire `Parse` / `Describe` 및 `compileQueryToProgram` 1패스 연동
- **대상 파일**: `pkg/wire/server.go`
- **구현 내용**:
  - `ParsePointLookupCandidate` Miss 이후:
    - `TokenizeWithCharacteristics(queryStr)` 1회 호출로 `qc`와 `tokens`를 동시에 획득.
    - `compileQueryToProgramFromTokens(tokens)`가 `NewParserFromTokens(tokens)`를 사용해 2차 `NewLexer` 호출 제거.
    - `defer PutTokenBuffer(tokens)`로 토큰 슬라이스 즉시 풀 반환 (`[RULE:ZeroAllocation]`).

### Phase 3: `sqlexec_select.go` / `planner` 중복 `NewLexer`·`sqlutil` 호출 제거
- **대상 파일**: `pkg/engine/sqlexec_select.go`, `pkg/planner/planner.go`
- **구현 내용**:
  - `execSelect` 및 `ParseSelect` 진입 시 이미 수집된 `tokens` / `qc` 플래그를 활용해 중복 `ContainsKeyword` / `HasPrefixKeyword` 및 부분 표현식 재렉싱 최소화.

### Phase 4: 벤치마크 및 `-race` 회귀 검증
1. `BenchmarkExtractQueryCharacteristics_SimpleSelect`, `BenchmarkExtractQueryCharacteristics_ComplexJoin` 및 PGWire `Parse` / 일반 `SELECT` 벤치마크 전후 `ns/op`, `allocs/op` 비교.
2. `go test -race -tags wiredtiger ./pkg/proc/... ./pkg/planner/... ./pkg/wire/... ./pkg/engine/...` 검증.
