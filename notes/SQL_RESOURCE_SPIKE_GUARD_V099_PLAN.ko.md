# SQL 문법 기반 리소스(메모리·스토리지·CPU·FD) 급증 방어 하드닝 계획 (`v0.99.0`)

- **Task ID**: `HARDEN-SQL-SPIKE-V099-1`
- **Target Milestone**: `v0.99.0`
- **Priority**: `P1`
- **Goal**: 작은 입력 테이블이나 단일 SQL 문장만으로도 메모리(OOM), 스택 오버플로우, 임시 디스크/FD 고갈, 스토리지 폭증을 유발할 수 있는 문법·내장함수·파서·실행기·플래너·DML 경로 전수 방어 및 회귀 테스트 구축

---

## 1. 배경 및 원칙

코드베이스 감사 결과, `REPLICATE`/`SPACE`/`LPAD`/`DECOMPRESS` 등 개별 문자열 함수에는 `storage.MaxRowSize`(16MB) 등 부분 가드가 존재하나, 조합 연산·중첩 호출·VM 루프·동적 SQL·조인 슬랩·Top-N 정렬·재귀 CTE·`MERGE`/`FOR JSON`/`work_mem` 설정 경로에 다수의 우회 및 무제한 할당 벡터가 확인되었다.

본 계획은 다음 원칙을 따른다.
1. **Fail-Closed & 명시적 에러 (`[RULE:ExplicitError]`)**: 상한 초과 시 묵묵히 잘라내거나 오버플로우로 우회하지 않고 즉시 구조화된 에러를 반환한다.
2. **단일 상한 계층 (`storage.MaxRowSize` = 16MB, `work_mem`, 세션 예산)**: 상수 폴딩(`FoldConstants`)과 런타임 평가 양쪽 모두에서 동일한 상한이 적용되도록 함수 내부에 방어를 둔다.
3. **기존 가드 우회 원천 차단**: `work_mem` 오버플로우, `SET LOCAL work_mem` 미반영, `EXPLAIN ANALYZE` 무가드 폴백, 동적 SQL `callDepth` 리셋을 함께 봉쇄한다.

---

## 2. Batch 구성 및 상세 수정 계획

### Batch 1: 내장 함수·타입 캐스팅·JSON·문자열 확장 방어 (`pkg/proc`, `pkg/sqlutil`)

1. **`FORMAT` / `TO_CHAR` 폭·소수점 상한 (`pkg/proc/builtins_string.go:148-217, 843-854, 1084-1099`)**
   - `formatNumberCustom`: `D<width>`(음수 포함 `|width|`), `N<dec>`, `C<dec>`, `P<dec>` 파싱 시 최대 폭/정밀도 상한(예: width `<= 1024`, decimals `<= 128`) 강제, 초과 시 명시적 에러 반환.
   - `FoldConstants`(`pkg/proc/fold.go`)는 동일 `EvalBuiltin`을 호출하므로 별도 중복 없이 컴파일 타임도 자동 차단됨.
2. **`CAST` 고정 길이 패딩 상한 (`pkg/proc/eval.go:2963-2970, 3070-3079`)**
   - `TypeVarChar` (`isFixed=true`) 및 `TypeBinary` (`isFixed=true`)에서 `prec`가 `storage.MaxRowSize` (또는 `CHAR`/`BINARY` 허용 상한, 예: `storage.MaxRowSize`) 초과 시 에러 반환 (`strings.Repeat` / `make([]byte, prec)` 할당 전 차단).
3. **곱셈형·지수형 문자열 확장 상한 (`pkg/proc/builtins_string.go`, `pkg/sqlutil/fts.go`, `pkg/proc/eval.go`, `pkg/proc/runtime/vm.go`)**
   - `REPLACE` (`builtins_string.go:580-590`): 예상 출력 바이트 또는 결과 길이가 `storage.MaxRowSize` 초과 시 에러 반환 (치환 전 발생 횟수 × `(len(newSub)-len(oldSub))` 사전 추정).
   - `QUOTENAME` / `QUOTE_IDENT` / `QUOTE_LITERAL` (`builtins_string.go:280-315`), `STRING_ESCAPE` (`1120-1157`), `ENCODE(..., 'hex'|'base64')` / `HEX` / `FN_VARBINTOHEXSTR` (`888-928`): 입력/출력 길이 `storage.MaxRowSize` 검증 추가로 30단계 중첩(`HEX(HEX(...))`) 지수 폭발 차단.
   - `CONCAT` (`258-265`), `CONCAT_WS` (`267-278`), `STUFF` (`631-660`), `FORMATMESSAGE` (`1215-1244`), `+`/`||` (`eval.go:1709, 1970`, `vm.go:4639`): 누적/결과 길이 `storage.MaxRowSize` 검증.
   - `ARRAY_TO_STRING` (`fts.go:743-776`), `TS_HEADLINE` (`fts.go:779-876`): 원소 수/출력 길이 상한(`storage.MaxRowSize`) 및 delimiter/tag 길이 검증.
4. **`JSON_MODIFY` / `JSON_SET` / `JSONB_SET` 및 JSON 생성자 (`pkg/proc/builtins_json.go:12-145, 354-424, 480-547`)**
   - `modifyJSONRecursive`: `depth > 128` (`[RULE:BoundedRecursion]`) 시 즉시 에러 반환.
   - JSON 생성자/수정자 출력 바이트 `> storage.MaxRowSize` 시 에러 반환.
5. **`CHARINDEX` 오프셋별 할당 제거 및 `SPLIT_PART`/`AWK`·배열 분할 상한**
   - `CHARINDEX` (`builtins_string.go:602-629`): 매 오프셋마다 `string(subRunes[i:i+len(needleRunes)])` 할당 대신 `unicode.SimpleFold` 기반 제로 할당 룬 비교 헬퍼로 교체.
   - `AWK` / `SPLIT_PART` (`builtins_string.go:731-765`), `extractArrayElements` (`eval.go:1140-1191`): 분할 원소 수 상한(예: `maxSplitElements = 100000`) 및 입력 크기 상한 적용.

---

### Batch 2: 제어문 루프·동적 SQL·파서 재귀·`sp_prepare` 누수 방어 (`pkg/proc`, `pkg/proc/runtime`)

1. **VM 루프/명령어 예산 및 컨텍스트 전파 (`pkg/proc/runtime/vm_dispatcher.go:286-301`, `vm.go:1344-1373`)**
   - `VMFrame.Execute`에 세션/기본 명령어·반복 상한(또는 취소 가능한 컨텍스트 + 안전 상한, 예: `MaxVMInstructions` 설정 가능 + 기본 타임아웃/컨텍스트 연동) 도입 및 `f.logs`/`f.resultSets` 누적 상한 가드.
   - `RunInTx` / `ExecuteInTx` / `execRelQuery` (`vm.go:2068`)에서 `context.Background()` 대신 부모 `f.ctx` 전파.
2. **동적 SQL `callDepth` 계승 (`vm_dispatcher.go:2791`, `vm.go:2604, 2661, 4410, 4596`)**
   - `ExecuteInTx` 호출 시 부모 `VMFrame`의 `callDepth + 1` 및 `ctx`를 전달해 `callDepth >= 64` 재귀 제한이 동적 SQL(`EXEC`, `sp_executesql`, `sp_execute`, `INSERT ... EXEC`)에서도 동일하게 작동하도록 수정.
3. **`sp_prepare` / `sp_unprepare` 누수 제거 (`vm.go:501-508, 2674-2680, 4422-4428`)**
   - `sp_unprepare` 시 `delete(e.prepStmts, handleStr)` 수행 및 `e.prepStmts` 최대 슬롯 상한(예: `MaxPreparedStmts = 4096`) 적용.
4. **파서 깊이 가드 통일 및 ANTLR4 폴백 입력 상한 (`pkg/proc/parser_dml.go`, `parser_stmt.go`, `parser.go`, `compiler.go`, `parser/antlr/wrapper.go`)**
   - `parseGeneralSelect`, `parseWith`, `parseStatement`(`parseTryCatch`, `parseBlock`, `parseIf`, `parseWhile`), `compileStatement`에 공통 `depth <= 128` (`[RULE:BoundedRecursion]`) 가드 적용.
   - `IN (...)` / `ALL|ANY|SOME (...)` (`parser_expr.go:133-160, 223-250, 393-416`) 및 `OpIn` 레지스터 초과 시 `vm_dispatcher.go:1078` 무음 스킵 대신 컴파일/프레임 에러 반환.
   - ANTLR4 `ParseTSql` (`wrapper.go:51-86`): 최대 SQL 입력 크기 및 파싱 깊이/예산 상한 적용.

---

### Batch 3: 조인·집계·정렬·윈도우·집합 연산 실행기 방어 (`pkg/execution`, `pkg/planner`, `pkg/engine`)

1. **`HashJoinIterator.valSlabs` 메모리 폭증 차단 (`pkg/execution/join.go:801-882, 1286-1290`)**
   - 프로브 단계에서 출력 튜플 슬랩(`valSlabs`)을 쿼리 끝까지 누적하지 않고, `Next()`/`PullChunk()` 단위로 재사용 가능한 스크래치 슬랩 또는 청크 스코프 버퍼를 사용(필터 탈락·`COUNT(*)` 소비·`SEMI`/`ANTI` 후 즉시 회수).
   - `buildMemory` 추적에 `allRightTuples`, `matchedRight`, `flatItems`, `bloomFilter` 포함.
   - `planner.go:3423-3427` (`buildSingleJoinNode`): `currentEstimatedRows * rRows` int64 오버플로우 시 `1`로 클램프되는 버그 수정(포화 연산 `math.MaxInt64` 클램핑).
2. **`SortIterator` Top-N `work_mem` 우회 및 Spill 팬인 제한 (`pkg/execution/sort.go:667-686, 1059-1096, 1224-1504`)**
   - `s.limit > 0` Top-N 힙소트에서도 힙 메모리 추정치가 `s.workMem`을 초과하면 외부 머지 정렬(spill) 경로로 전환하거나 fail-closed.
   - `spillRun`에 최대 spill 바이트/파일 수 상한 적용, N-way 머지 시 동시 오픈 run 파일 fan-in 상한(예: 64개씩 다단계 머지)으로 FD 고갈 및 `64KB * spillCount` RAM 급증 차단.
   - `hasExpr` 모드 `curMem`에 `keys []any` 및 `sortEntry` 크기 반영.
3. **`AggregateIterator` `work_mem` 연결 및 그룹 내부 누적 가드 (`pkg/execution/builder.go:272-291`, `aggregate.go:2002-2015, 3134-3576`)**
   - `AggregateIterator.SetWorkMem(opts.WorkMem)` 추가 및 `builder.go`에서 전달.
   - 단일 그룹 내 `distincts` 맵, `strLists`/`strOrders`, `values`(`PERCENTILE_*`, `APPROX_PERCENTILE` 포함) 누적 바이트를 `workMem`에 합산해 초과 시 fail-closed.
   - `GROUPING SETS` 카디널리티 상한(예: `MaxGroupingSets = 64`) 추가.
4. **`SELECT DISTINCT` / `CROSS APPLY` / `UNION` / `WindowIterator` `work_mem`·조기 중단 정비**
   - `execVolcanoSelect` (`sqlexec_select.go:185-191, 301-363`): `DISTINCT + LIMIT` 시 `deduplicateRowsAndValues`가 `offset+limit` 달성 시 조기 종료하거나 `DistinctIterator`로 스트리밍 처리하도록 개선, `DISTINCT ON`에 `SetWorkMem` 연결.
   - `execApplySelect` (`sqlexec_apply.go:16-200`): `maxApplyRows` 체크를 내부 append 루프 **안**으로 이동하고, 외부 `WHERE` 없는 `TOP`/`LIMIT` 조기 중단 및 `execSelect` 행 상한 전파.
   - `execSetOpSelect` (`sqlexec_select.go:2421-2551`, `builder.go:497-516`): `SetOpIterator` 및 `SortIterator`에 `WorkMem`, `TempDir`, `Limit` 전달, `UNION ALL` + `LIMIT` 시 브랜치 조기 절단.
   - `WindowIterator` (`window.go:83-320, 678-685`): `winValues`, `partitions` 맵/키, 추가 컬럼, `computeWindowPercentile` `vals`를 `accumMemory`에 계상.

---

### Batch 4: CTE·파생 테이블·DML·`MERGE`·`FOR JSON`·`EXPLAIN`·TVF 방어 (`pkg/engine`, `pkg/execution`, `pkg/proc`)

1. **`WITH RECURSIVE` / CTE 행·메모리 상한 (`pkg/engine/sqlexec_explain.go:1742-1981, 2246-2288`)**
   - 반복 횟수 외에 누적 행 수(예: 세션/엔진 기본 상한) 및 누적 바이트(`work_mem` 연동) 가드 추가; `OPTION (MAXRECURSION 0)`도 누적 행/메모리 상한은 우회 불가.
   - `execUpdatableCTEDML`: `WHERE pk IN (...)` 거대 SQL 문자열 재파싱 상한 검증.
2. **파생 테이블·`SELECT INTO`·`INSERT SELECT`·`MERGE` 가드 (`sqlexec_derived.go`, `sqlexec_select.go`, `sqlexec_dml.go`, `sqlexec_merge.go`)**
   - `resolveDerivedTables`, `execSelectInto`, `execInsertSelect`: 결과셋/배치 누적 메모리 및 행 수 가드(세션 컨텍스트 취소 포함) 적용.
   - `execMerge` (`sqlexec_merge.go:381-927`): `loadMergeSourceRows`에 `DefaultMergeMaxSourceRows` 상한 적용, Path A(PK 직접 조회) 및 Path B(`WHEN NOT MATCHED THEN INSERT` 후 `targetRows` append) 모두 `DefaultMergeMaxTargetRows` 초과 시 fail-closed.
3. **`FOR JSON` / `EXPLAIN` / `EXPLAIN ANALYZE` / `TOP PERCENT` / `generate_series` / 서브쿼리 해시셋**
   - `execForJSONSelect` (`sqlexec_pivot.go:1235-1346`): 출력 바이트 상한(`storage.MaxRowSize` 또는 설정 가능 상한) 적용.
   - `execExplain` (`sqlexec_explain.go:101-314`): 일반 `EXPLAIN`에서 `resolveDerivedTables` 물리 실행 제거(또는 상한/미실행 플래닝), `EXPLAIN ANALYZE`에 세션 `work_mem` + 세션 `ctx` 전달, Volcano 실패 시 `s.execSelect(..., nil)` 무가드 재실행 폴백 제거.
   - `ApplyTopLimit` (`top_limit.go:26-28, 73-80`) & `planner.go:2478`: `TOP (...) PERCENT` 부동소수/int64 오버플로우 방어 (`limitCount > 100` 또는 오버플로우 시 클램프/에러).
   - `execGenerateSeries` (`sqlexec_select.go:3697-3821`): `stopVal - startVal` int64 오버플로우 방지(big.Int 또는 사전 범위 검증)로 `makeslice` 패닉 차단.
   - `resolveSubqueriesWithSession` (`sqlexec_explain.go:990-1343`, `subquery_hashset.go:222`): `ANY`/`ALL`에도 `MaxSubqueryHashSetCapacity` 적용, 쿼리 종료 시 `UnregisterSubqueryHashSet` 정리(`defer` 등록)로 전역 `sync.Map` 누수 제거, `EXISTS` 폴백 무제한 실행 차단.

---

### Batch 5: `SET work_mem` 및 글로벌 가드 일관성 정비 (`pkg/engine`, `pkg/execution`)

1. **`SET work_mem` 상한·권한·오버플로우 방어 (`pkg/engine/sqlexec.go:2136-2160`, `pkg/execution/governor.go:76-122`)**
   - `ParseMemSize`: 오버플로우 시 `math.MaxInt64` 반환 금지 -> 명시적 에러 반환, 최대 `work_mem` 상한(예: 시스템 설정 상한 또는 `MaxAllowedWorkMem`, 기본 1GB/4GB 등) 강제.
   - `SET LOCAL work_mem`이 `execVolcanoSelect` (`sqlexec_select.go:205`) 및 `prepared_select.go:364-366`에서도 우선 읽히도록 통일.
2. **회귀 테스트 일괄 추가**
   - 각 Batch별로 단위/회귀 테스트를 작성해 `FORMAT('N999999999')`, `CAST(... CHAR(1000000000))`, `REPLACE(REPLICATE(...))`, 30단계 `HEX`, `JSON_MODIFY` 깊은 경로, 동적 SQL 재귀, `HashJoin` 4-way `CROSS JOIN`, `SortIterator` `OFFSET 1000000000`, `WITH RECURSIVE` 문자열 2배 폭탄, `generate_series` int64 오버플로우, `SET work_mem = '999999GB'`가 모두 패닉/OOM 없이 에러로 즉시 차단됨을 검증한다.

---

## 3. 검증 계획 (`[RULE:PipelineVerification]`)

각 Batch 구현 완료 후 다음 순서로 검증한다.
1. `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. `go test -tags wiredtiger -race ./pkg/proc/... ./pkg/sqlutil/... ./pkg/execution/... ./pkg/planner/... ./pkg/engine/...`
3. 전체 테스트: `go test -tags wiredtiger -p 2 ./...`
