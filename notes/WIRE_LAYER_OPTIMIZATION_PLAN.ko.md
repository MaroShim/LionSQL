# Wire 계층 성능 최적화 계획 (`pgwire` / `tds`)

> - **작성일**: 2026-12-10
> - **배경**: 내부 VDBE 런타임(`tpcc_runtime`)은 `memory` 37,140 TPS(1,002,110 tpmC), `wiredtiger` 30,014 TPS(810,080 tpmC)에 도달했으나, 외부 Wire 계층(`pgwire` / `tds`)을 경유할 경우 무경합 워크로드 기준 ~13,526 TPS 수준으로 네트워크/프로토콜/바인딩 오버헤드가 지배한다.

---

## 핵심 과제 4가지

### 1. [x] PGWire Extended Query `LINEAR_WRITABLE_CTE` `PreparedPlan` 캐싱 (`cdfbca25` 완료)
- **현상**: `PointLookup`, `VDBE`, `SelectPlan`, `DMLPlan`은 `PreparedPlanCache`에 캐싱되었으나, `WITH ...` Writable CTE(`Reserve` 등)만 `PlanTierFallback`으로 빠져 매 `Execute`마다 `substituteParams` 문자열 치환 + `ExecuteSessionSQL` 재파싱/재컴파일을 반복했다.
- **조치**:
  - `pkg/engine/prepared_plan.go`에 `PlanTierLinearCTE` 추가 및 `PrepareQueryPlanForDialect` 선컴파일 캐싱.
  - `ExecutePreparedNonVDBEPlan`에서 파라미터 맵을 직접 바인딩하여 `executeLoweredLinearCTEProgram`으로 직행 (`ANY(...)` 등 미지원 문법은 안전하게 `PlanTierFallback` 유지).
- **검증**: `TestPreparedPlan_LinearWritableCTE_AndNullParams`, `TestPGWire_WritableCTE_ReserveContention` 및 `./pkg/engine`, `./pkg/wire` `-race` 전체 통과.

---

### 2. [~] `ExecutePreparedSelectPlan` 매 실행 할당 제거 (단계 2-A 완료 / 2-B 보류)
- **대상**: `pkg/engine/prepared_select.go` (`ExecutePreparedSelectPlan`, lines 283-319)
- **현상**: Prepared `SELECT` 실행마다 다음 할당이 반복된다.
  1. `cs.EvalContextMap()` 호출로 세션 변수 맵 전체 복사
  2. 파라미터당 문자열 키 4개 동적 생성 (`fmt.Sprintf("p%d", i+1)`, `"@" + pName`, `strings.ToLower(clean)`, `"@" + lower`)
  3. `prep.Plan.Clone()` 호출로 플랜 트리 전체 deep-clone
- **진행 현황**:
  - **[x] 단계 2-A (무위험, 완료)**: 정적 파라미터 키 테이블(`precomputedParamKeys`)로 `fmt.Sprintf`/`"@"+pName` 할당을 제거하고, `hasNonParamSessionVars` 검사로 `@@`/세션 변수 미참조 쿼리에서는 `EvalContextMap()` 복사를 생략하도록 개선 (`BenchmarkExecutePreparedSelectPlan-8`: `16,660 ns/op, 23,450 B/op, 127 allocs/op` -> **`15,814 ns/op, 22,356 B/op, 120 allocs/op`**).
  - **[ ] 단계 2-B (보류)**: `pkg/execution/builder.go` 내 모든 연산자가 `*planner.PlanNode`를 읽기 전용으로만 사용하는지 감사·고정한 뒤 `prep.Plan.Clone()` 제거 여부를 결정한다 (`go test -race` 동시 실행 테스트 필수).

---

### 3. [ ] `runVolcanoPlan` 행별 슬라이스 할당 제거 및 Wire 직접 스트리밍 확장
- **대상**: `pkg/engine/sqlexec_select.go` (`runVolcanoPlan`, lines 297-330), `pkg/wire/server.go`, `pkg/wire/tds/`
- **현상**: `SkipRowMaps == true`인 Wire 세션에서도 `runVolcanoPlan`이 `chunk.Tuples`를 순회하며 행마다 `vals := make([]any, len(tuple.Values))`를 새로 할당해 `QueryResult.Values`에 누적한 뒤 Wire 버퍼로 직렬화한다.
- **개선 계획**:
  - 청크 단위 평탄 버퍼(`[]any` 단일 백킹 슬라이스 분할) 또는 스트리밍 콜백(`onChunk` / `onRow`)으로 `QueryResult.Values` 전체 구체화를 우회해 Wire 버퍼에 직접 직렬화한다(`BenchmarkPGWire_ZeroAllocStream_10k` 패턴의 일반 `SELECT` 확장).
  - 단, `ORDER BY` / `TOP` / `DISTINCT` / 후처리 정렬이 필요한 경우에만 버퍼링을 유지한다.
- **기대 효과**: 다건 `SELECT` 결과셋 전송 시 행 수에 비례하는 힙 할당 및 GC 스파이크 제거.

---

### 4. [x] 네트워크 파이프라이닝 및 다중 왕복(`BEGIN ... COMMIT`) 구조 최적화 (프로토콜 측 기구현 확인)
- **대상**: `pkg/wire/server.go` (PGWire Extended Query, lines 875-912), `pkg/wire/tds/`
- **현황 확인**:
  - **프로토콜 측 (`[x]` 기구현 확인)**: `pkg/wire/server.go`의 Extended Query 루프에서 `Parse('P')`, `Bind('B')`, `Describe('D')`, `Execute('E')`, `Close('C')`는 모두 `bufio.Writer`(`pgConn.bw`)에 버퍼링하고 **`Sync('S')` 또는 `Flush('H')` 수신 시점에만 `pgConn.Flush()`**를 호출하도록 이미 구현되어 있다. 따라서 `pgx.Batch` 등 파이프라인 요청 시 단일 플러시로 일괄 응답한다.
  - **워크로드/가이드 측**: 고경합 UOW 트랜잭션은 `BEGIN ... COMMIT` 왕복 대신 단일 Stored Procedure(`sp_CreateOrderAtomic`) 또는 단일 Writable CTE로 통합해 선제 `RowLockQueue`와 단일 RTT를 동시에 활용한다.

---

### 5. [ ] `PlanNode` SQL 문자열 재파싱 제거 (`BuildExecutorWithOptions` 선파싱 AST 캐싱)
- **대상**: `pkg/planner/planner.go` (`PlanNode`), `pkg/execution/` (`scan.go`, `filter.go`, `project.go`, `sort.go`, `aggregate.go`, `join.go`), `pkg/engine/prepared_select.go`
- **현상**: `BenchmarkExecutePreparedSelectPlan` (`120 allocs/op`, `22.4 KB/op`) 메모리 프로파일링 결과, 전체 할당의 `80.14%`가 `runVolcanoPlan`에서 발생하며 그중 **약 20%**(`strings.genSplit` `6.01%` + `Parser.parsePrefix` `7.26%` + `NewLexer` `2.82%` + `SplitTopLevel` `2.63%` + `SplitTopLevelTokens` `2.16%`)가 매 `Execute`마다 `PlanNode` 문자열(`FilterCond`, `Projections`, `SortKey`, `HavingCond`, `JoinCond`)을 다시 렉싱·파싱하는 데 쓰이고 있다. (`buildSubqueryExecutor` 클로저 무조건 할당 `4.09%` 포함)
- **개선 계획**:
  - `PlanNode`에 `json:"-"` 선파싱 AST 필드(`ParsedFilter proc.Expr`, `ParsedProjections []proc.Expr` 등)를 두고 `PrepareSelectPlan` 시점에 1회 파싱 및 상수 폴딩(`FoldConstants`)을 완료한다.
  - 실행 중 AST를 불변으로 취급해 `BuildExecutorWithOptions`가 `NewLexer`/`NewParser`를 건너뛰고, 서브쿼리가 없는 플랜에서는 `buildSubqueryExecutor` 할당도 생략한다.
- **기대 효과**: Prepared `SELECT` 실행 시 할당량 및 CPU ~20% 추가 절감.

---

### 6. [x] `Transaction.GetRows` 배치 PK 조회 및 `IndexScanIterator` 연동 (`6146a34f` 완료)
- **대상**: `pkg/storage/engine.go`, `pkg/storage/memengine/tx.go`, `pkg/storage/wiredtiger/wt_engine.go`, `pkg/engine/session.go`, `pkg/execution/scan.go`
- **현상**: `IndexScanIterator.NextChunk`의 `pkRangeMode` 및 `multiSeek && pkMode`가 범위 내 정수 PK마다 `tx.GetRow()`를 건별로 호출해 100행 Range Scan 시 락·테이블 조회·CGo 커서 경계를 100회 반복 왕복했다.
- **조치**:
  - `storage.Transaction`에 `GetRows(tableName string, pks []Value) ([]Row, error)`를 추가해 MemEngine / WiredTiger(`strconv.AppendInt` 스택 키 포맷 포함) / `sessionTxWrapper`에서 단일 락·커서 진입으로 배치 조회하도록 구현.
  - `IndexScanIterator`에서 재사용 버퍼(`seekBuf`)로 최대 1024개 키를 묶어 `GetRows`로 조회하도록 전환.
- **실측 효과 (100행 PK 조회 기준, Apple M1)**:
  - `MemEngine`: `15,599 ns/op (240 allocs)` → **`10,624 ns/op (161 allocs)`** (약 32% 단축)
  - `WiredTiger`: `58,815 ns/op (50,682 B/op, 647 allocs)` → **`43,213 ns/op (26,414 B/op, 450 allocs)`** (약 26.5% 단축, 메모리 할당량 48% 감소)
- **검증**: `TestMemEngine_GetRows`, `TestWT_GetRows`, `TestIndexScanIterator_PKRangeAndMultiSeek_BatchGetRows` 및 `./pkg/storage/memengine`, `./pkg/execution`, `./pkg/engine` `-race` 전체 통과.

---

## 검증 기준 (`[RULE:PipelineVerification]`)
- 각 항목 구현 시 `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
- `go test -tags wiredtiger -race -count=1 ./pkg/engine ./pkg/wire ./pkg/wire/tds` 100% 통과
- 변경 전/후 `go test -bench` 및 `pgbench` / GroveERP 실측 비교로 회귀 없음 확인
