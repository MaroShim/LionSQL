# 집계·조인 55k~70k+ TPS 가속 3단계 계획서 (`AGG_JOIN_55K_70K_PLAN.ko.md`)

> - **Status**: DONE (Archived)
> **작성 일자**: 2026-12-02  
> **근거 프로파일**: `/tmp/aggr.txt` (`join_cpu.pprof`, 현재 집계 `46.4k TPS` / 조인 `40.7k TPS` → 목표 `55k~70k+ TPS`)  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:ConcurrencySafety]`, `[RULE:ZeroAllocation]`, `[RULE:PipelineVerification]`

---

## 1. 배경 및 목표

`Scan-Aggregate Fusion` 적용으로 그룹 집계가 `27.8k → 46.4k TPS (+66%)`까지 상승한 상태에서, 집계(`46.4k`)와 조인(`40.7k`)을 동시에 `55k~70k+ TPS` 대역으로 끌어올리기 위해 남아 있는 3개 핵심 병목 구간을 단계적으로 제거합니다.

1. **공통 앞단 오버헤드**: 일반 ReadOnly `SELECT`의 `AcquireWorker` / `TxMgr.Lock()` / `context.WithCancel` 우회
2. **공통 플래닝 오버헤드**: `ValidateSelectScope` (CPU 7.06%) 중복 파싱 제거 및 2-Way 단순 조인의 `BuildMultiJoinPlanWithStats` (CPU 10.67%) 경량화
3. **조인 실행 오버헤드**: 2-Way Index Nested Loop Join + Projection 구간의 중간 `Chunk` / `FormatRowWithSelectedCols` 박싱 생략

---

## 2. 단계별 구현 계획

### Phase 1: ReadOnly Autocommit `SELECT`의 `AcquireWorker` / `TxMgr.Lock()` 우회 (공통)
- **대상 파일**: `pkg/engine/sqlexec.go` ([L445-L490](file:///Users/maro/Projects/SQLion/pkg/engine/sqlexec.go#L445-L490))
- **현황**:
  - 현재는 `PointLookup` fast-path만 `AcquireWorker(ctx)`와 `cs.TxMgr.Lock()`을 우회하고, 일반 `SELECT`(조인·집계 포함)는 매번 워커 풀 채널, `TxMgr.Lock()`, `context.WithCancel(ctx)`, `cs.Mu.Lock()`을 거침.
- **구현 내용**:
  1. 단일 문장 `SELECT`이고, `!isNested`, `!cs.InTx()`(명시적 트랜잭션 밖 autocommit), `cs.GetQueryTimeout() == 0`이며 쓰기 부수효과(`INTO`, `nextval`/`setval`/`set_config`, 프로시저 호출 등)가 없는 읽기 전용 쿼리에 대해:
     - `s.Pool().AcquireWorker(ctx)` 및 `cs.TxMgr.Lock()` 직렬화를 우회하여 고동시성(`c=50`) 경합 제거.
  2. **안전 가드 (`[RULE:ConcurrencySafety]`)**:
     - 세션 단위 직렬화가 필요한 명시적 트랜잭션(`cs.InTx()`), DML/DDL, 다중 문장 배치, `statement_timeout > 0`인 경우는 무조건 기존 `AcquireWorker` + `TxMgr.Lock()` 경로 유지.
     - `s.metrics` / `activeQueries` 정합성 및 `BeginTx(ReadOnly: true)` 스냅샷 격리(`Invariant 3`) 준수 확인.

### Phase 2: `ValidateSelectScope` ↔ `Planner` AST 공유 및 2-Way 단순 조인 경량화 (공통)
- **대상 파일**:
  - `pkg/engine/sqlexec_select.go` ([L123, L161](file:///Users/maro/Projects/SQLion/pkg/engine/sqlexec_select.go#L123-L161))
  - `pkg/engine/sqlexec_eval.go` ([L507](file:///Users/maro/Projects/SQLion/pkg/engine/sqlexec_eval.go#L507))
  - `pkg/planner/planner.go` (`BuildMultiJoinPlanWithStats`, `FromASTWithArithAbort`)
- **현황 (`join_cpu.pprof`)**:
  - `ValidateSelectScope`(**7.06% CPU**)가 `QueryInfo`를 받은 뒤 다시 `proc.NewParser`로 조건식/프로젝션을 재파싱하며 `TableScope`를 구축함.
  - 2-테이블 단순 조인도 매번 `BuildMultiJoinPlanWithStats`(**10.67% CPU**)의 다중 조인 통계/순서 탐색기를 탐.
- **구현 내용**:
  1. **2-Way 단순 조인 경량 플랜 (`buildSimpleTwoWayJoinPlan`)**:
     - `len(qInfo.Joins) == 1 && len(qInfo.CTEs) == 0 && len(qInfo.WindowDefs) == 0 && !qInfo.HasSubquery`인 2-Way 조인은 `BuildMultiJoinPlanWithStats`의 전체 DP/통계 탐색을 건너뛰고, 좌/우 테이블 PK/인덱스 Seek 가능 여부만 O(1) 판별해 즉시 플랜 트리 생성.
  2. **`ValidateSelectScope` 중복 파싱 제거**:
     - `FromASTWithArithAbort` 단계에서 이미 파싱된 AST 표현식(`ParsedWhere`, `ParsedHaving`, `ParsedProjections`)을 `QueryInfo`에 보존해, `ValidateSelectScope`가 문자열을 다시 `proc.NewParser`로 쪼개지 않고 기존 AST 노드를 직접 검증하도록 전환.

### Phase 3: 2-Way Index Nested Loop Join + Projection 융합 (조인 특화)
- **대상 파일**: `pkg/execution/join.go`, `pkg/execution/project.go`, `pkg/execution/builder.go`, `pkg/execution/scan.go`
- **현황**:
  - 단순 2-Way Index Nested Loop 조인(`Scan(__pk__)` → `IndexNLJ` → `Projection`)에서도 단계마다 `FormatRowWithSelectedCols` → `Chunk` → `[]any` 박싱·조립이 발생함.
- **구현 내용**:
  1. 양쪽 입력이 `__pk__` (또는 단일 등가 인덱스) Seek 1건씩이고 `ProjectIterator`가 바로 위를 감싸는 단순 2-Way 조인 패턴에 대해 **Join-Project Fusion** 경로 추가.
  2. 중간 조인 `Tuple` 및 `FormatRowWithSelectedCols` 할당 없이, 좌/우 양쪽 `storage.Row`에서 프로젝션에 필요한 컬럼 인덱스만 읽어 최종 출력 `Values [][]any`(또는 `Tuple`)에 직접 채워 반환.
  3. 조건 미충족(복합 조인 조건, 다건 매칭, 서브쿼리, 표현식 계산이 복잡한 경우) 시 기존 `IndexNLJ + ProjectIterator` 경로로 안전 폴백.

---

## 3. 검증 및 성능 게이트 (`3-Stage Pipeline`)

1. **정합성 및 동시성 (`-race`)**:
   - `go test -tags wiredtiger -race ./pkg/planner/... ./pkg/execution/... ./pkg/engine/... ./pkg/wire/...` 100% PASS.
   - `test/slt` 조인·집계 스위트(`join.slt`, `join_advanced.slt`, `agg_stress.slt`, `aggregate.slt`) 100% PASS.
2. **성능 검증**:
   - `BenchmarkScanAggregateFusion_*`, 신규 2-Way 조인 벤치마크 및 동시성(`c=50`) 집계/조인 TPS 측정 (`46.4k` / `40.7k` → `55k~70k+` 달성 확인).
