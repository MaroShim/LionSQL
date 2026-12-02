# Point Lookup 파서 단일 패스(Single-Pass) 0-Alloc 최적화 계획서 (`POINT_LOOKUP_PARSER_ZERO_ALLOC_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **상태**: 구현 완료 및 검증됨 (Completed & Verified)  
> **과제 식별 코드**: `PERF-POINTLOOKUP-SINGLEPASS-1`  
> **관련 규칙**: `[RULE:ZeroAllocation]`, `[RULE:LatencyBudget]`, `[RULE:RadicalKISS]`, `[RULE:PlanPersistence]`, `[Invariant 7: Zero-Regex]`, `[Invariant 12: Context-Blind strings.* Prohibition]`

---

## 1. 문제 진단 (`/tmp/scan.txt` 프로파일 & 코드 분석)

### 1.1 `BenchmarkPKLookupBypass` 프로파일 요약 (총 7.05s 샘플)
실제 스토리지 조회(`ExecutePointLookup` 및 WiredTiger CGo 호출 `4.59%`)가 아니라, **앞단 판별 함수 `ParsePointLookupCandidate`가 전체 CPU의 75.46%(5.32s)와 전체 할당 객체의 66.61%를 독식**하고 있음.

| 함수 / 병목 지점 | CPU 비중 | 할당 객체 비중 | 근본 원인 |
|---|---:|---:|---|
| `ParsePointLookupCandidate` | **75.46%** | **66.61%** | 쿼리당 문자열 25회 이상 반복 스캔 및 다수 힙 할당 |
| ├ `sqlutil.scanKeyword` | 66.81% | - | `ContainsKeyword` / `FindTopLevelKeyword` 다중 호출 |
| ├ `strings.Fields` | 7.52% | **47.57%** (502만 개) | `tablePart` 파싱용 `[]string` 매번 힙 할당 |
| └ `strings.ToUpper` | - | 다수 | 전체 쿼리 문자열 대문자 복사본 힙 할당 |
| GC (`mallocgc` + `gcBgMarkWorker`) | **~19~20%** | - | 위 임시 슬라이스/문자열 할당 회수 비용 |
| `ExecutePointLookup` | 10.92% | 30.06% | `rowMap := make(map[string]any)` 및 결과 슬라이스 |

### 1.2 호출 경로 (`pkg/engine/sqlexec_pointlookup.go:33`)
`ParsePointLookupCandidate(query string)`은 Point Lookup 여부와 무관하게 모든 진입 쿼리의 핫 패스에서 호출됨:
- `pkg/wire/server.go:1101` (PGWire Extended Protocol `Parse`)
- `pkg/wire/server.go:2475` (PGWire Simple Query)
- `pkg/engine/sqlexec.go:418` (`Coordinator.ExecuteSessionSQLContext`)

### 1.3 현행 구현의 비효율 패턴
1. `strings.ToUpper(trimmed)`로 전체 SQL 문자열 복사본 생성
2. `disallowedPointLookupKeywords` (11개 키워드) 루프마다 `sqlutil.ContainsKeyword(upper, kw, true)` 호출 ➔ **11회 전체 스캔**
3. `FindTopLevelKeyword(trimmed, "FROM")` + `FindTopLevelKeyword(afterFrom, "WHERE")` ➔ **2회 추가 스캔**
4. `disallowedWhereKeywords` (7개 키워드) 루프마다 `sqlutil.ContainsKeyword(wherePart, kw, true)` 호출 ➔ **7회 추가 스캔**
5. `FindTopLevelChar` (`<`, `>`, `!`, `=`, `=`) **5회 추가 스캔**
6. `strings.Fields(tablePart)` 및 `sqlutil.SplitTopLevel(projStr, ',')` 힙 슬라이스 할당

---

## 2. 최적화 설계 및 구현 단계

### Phase 1: `ParsePointLookupCandidate` 단일 패스(Single-Pass) 0-Alloc 스캐너 재작성
- **대상 파일**: [`pkg/engine/sqlexec_pointlookup.go`](../../pkg/engine/sqlexec_pointlookup.go)
- **핵심 설계**:
  1. **Zero `strings.ToUpper` & Zero `strings.Fields`**:
     - ASCII 비트 연산(`c | 0x20`) 기반 대소문자 무시 키워드 매칭 헬퍼(`matchASCIIKeywordFold`)로 복사본 할당 완전 제거.
     - `tablePart` 파싱 시 `strings.Fields` 대신 인덱스 기반 공백 스킵 헬퍼(`scanIdentTokens`)로 최대 3토큰(`table`, `AS`, `alias`)만 스택 변수에 슬라이싱(4번째 토큰 발견 시 즉시 `nil` 반환).
  2. **단일 선형 스캐너 (Single-Pass Context-Aware Scanner)**:
     - 문자열 리터럴(`'...'`), 인용 식별자(`"..."`, `` `...` ``, `[...]`), 주석(`--`, `/* */`), 괄호 깊이(`parenDepth`)를 추적하면서 쿼리를 **단 1회** 순회.
     - 시작부 `SELECT` 키워드 불일치 시 0-alloc 즉시 반환(`return nil`).
     - Top-level(`parenDepth == 0`)에서:
       - `FROM`, `WHERE` 위치 경계 기록
       - `FROM` 이전/전체 범위의 금지 키워드(`JOIN`, `GROUP`, `ORDER`, `HAVING`, `LIMIT`, `TOP`, `UNION`, `INTERSECT`, `EXCEPT`, `WITH`, `DISTINCT`) 감지 시 즉시 `nil` 반환 (※ `GROUP BY` / `ORDER BY`는 각각 `GROUP` / `ORDER`가 top-level에 나오면 이미 point lookup 불가이므로 단일 토큰으로 판별 가능, 단 컬럼명 collision 방지를 위해 단어 경계 및 `BY` 후속 여부 정확히 확인)
       - `FROM`~`WHERE` 구간의 `,` 또는 `(` 시작(서브쿼리) 즉시 `nil` 반환
       - `WHERE` 이후 구간의 금지 키워드(`AND`, `OR`, `LIKE`, `IN`, `BETWEEN`, `IS`, `NOT`) 및 비교 연산자(`<`, `>`, `!`), 중복 `=` 감지 시 즉시 `nil` 반환하고 단일 `=` 위치 기록
  3. **프로젝션 빠른 경로 (`SELECT *`)**:
     - `projStr == "*"`인 경우 사전 할당된 불변 슬라이스(`var starProjection = []string{"*"}`)를 재사용하거나 단일 할당으로 처리 (`SplitTopLevel` 스캔 생략).
     - 다중 컬럼 프로젝션도 단일 패스로 top-level 쉼표 분리 및 집계 함수(`proc.IsAggregateFunctionName`) 검사 수행.
  4. **규정 준수**:
     - 정규표현식 미사용 (`[Invariant 7: Zero-Regex]`), 컨텍스트(문자열/주석/괄호) 인식 스캔 유지 (`[Invariant 12]`).

### Phase 2: `ExecutePointLookup` 결과 할당 경량화 (벤치마크 연계)
- **대상 파일**: [`pkg/engine/sqlexec_pointlookup.go`](../../pkg/engine/sqlexec_pointlookup.go) (`ExecutePointLookup`)
- 프로젝션 컬럼 수에 맞춘 `rowMap := make(map[string]any, len(outCols))` 정확한 초기 용량 지정(rehash 방지) 및 불필요한 중간 슬라이스 할당 점검.
- Phase 1 완료 후 `BenchmarkPKLookupBypass` 재측정 결과를 바탕으로 추가 할당 병목이 남을 경우 정밀 튜닝.

### Phase 3: 벤치마크 및 회귀 테스트 검증
1. **단위/엣지 케이스 테스트 보강** (`pkg/engine/sqlexec_pointlookup_test.go`):
   - 문자열 리터럴/인용 식별자/주석 내부에 `JOIN`, `AND`, `FROM`, `WHERE`, `=`가 포함된 경우 오탐/미탐 방지 검증 (예: `SELECT name FROM users WHERE code = 'A AND B'`).
   - `GROUP BY`, `ORDER BY`, `LIMIT`, `DISTINCT`, `WITH`, `UNION`, `subquery` 거부 검증.
   - `SELECT *`, `SELECT id, name`, `u.id = $1`, `123 = id`, `tbl AS u` 정상 파싱 검증.
2. **성능 벤치마크 비교**:
   - `go test -bench=BenchmarkPKLookupBypass -benchmem -cpuprofile=/tmp/cpu_after.prof ./pkg/engine/...` 실행
   - **목표 지표**:
     - `ParsePointLookupCandidate` CPU 비중 `75.46%` ➔ `< 10%`
     - `ParsePointLookupCandidate` 할당량(`allocs/op`): `strings.Fields` / `ToUpper` / `ContainsKeyword` 할당 **0건**
     - `BenchmarkPKLookupBypass` 전체 처리량(ns/op) 대폭 개선
3. **3-Stage Pipeline 검증**:
   - `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -race -tags wiredtiger ./pkg/engine/...`
   - 커밋 및 푸시

---

## 3. 예상 리스크 및 완화 방안
- **키워드 경계 오판 위험**: 예컨대 컬럼명이 `order_id`이거나 `is_active`일 때 `ORDER`, `IS` 키워드로 오인하면 안 됨 ➔ 식별자 문자(`a-zA-Z0-9_`) 경계 검사(`isSQLWordChar`)를 기존 `sqlutil`과 동일하게 엄격 적용.
- **그룹핑/정렬 키워드**: `GROUP` / `ORDER` 단독 컬럼명(예: `SELECT "order" FROM t WHERE id = 1` vs `ORDER BY`)은 인용부호 내부면 스킵되므로 안전하며, 비인용 `GROUP BY` / `ORDER BY`는 2단어 룩어헤드(`followedByKeywordASCII`)로 정확히 구분.

---

## 4. 실측 검증 결과 (Apple M1, `BenchmarkPKLookupBypass-8`)

| 항목 | 최적화 전 | 최적화 후 | 개선 폭 |
|---|---:|---:|---:|
| **처리 속도 (`ns/op`)** | `8,952 ns/op` | **`1,432 ns/op`** | **6.25배 가속 (-84.0%)** |
| **메모리 사용 (`B/op`)** | `2,143 B/op` | **`1,515 B/op`** | **-29.3%** |
| **할당 횟수 (`allocs/op`)** | `51 allocs/op` | **`16 allocs/op`** | **-68.6% (-35 allocs)** |
| **회귀 가드 (`AllocsPerRun`)** | - | fast-reject `0`, `SELECT *` `<= 1`, 투영 `<= 2` | `TestParsePointLookupCandidate_AllocBudget` PASS |
