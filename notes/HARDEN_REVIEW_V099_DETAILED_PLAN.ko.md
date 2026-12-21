# `HARDEN-REVIEW-V099-1` 상세 구현 및 TDD 회귀 테스트 계획서 (`HARDEN_REVIEW_V099_DETAILED_PLAN.ko.md`)

> - **태스크 ID**: `HARDEN-REVIEW-V099-1` (`v0.99.0`)
> - **상위 문서**: [`notes/CODEBASE_REVIEW_V099_HARDENING_PLAN.ko.md`](CODEBASE_REVIEW_V099_HARDENING_PLAN.ko.md)
> - **작성일**: 2026-12-21
> - **원칙**:
>   1. **Red-Green TDD 필수**: 각 Batch 항목 착수 전, 현재 코드에서 실패(또는 `-race` 데이터 레이스)를 재현하는 회귀 테스트를 먼저 작성해 실패를 확인한 뒤 수정한다.
>   2. **3단계 파이프라인 준수 (`[RULE:PipelineVerification]`)**: 각 Batch 완료마다 `go build -buildvcs=false -tags wiredtiger -o bin/lionsql ./cmd/lionsql` ➔ `go test -tags wiredtiger -race -count=1 ./...` ➔ `golangci-lint run --new-from-rev=HEAD ./...` (0 issues) ➔ 커밋을 순차 통과한다.
>   3. **기반 현황 점검 결과 (2026-12-21 기준)**: 상위 계획서 항목 중 대부분은 **여전히 미해결(STILL NEEDED)**이며, `execCreateTrigger`/`execDropTrigger` 기본 훅, `persistence.go` 주 경로 `putRowAndVer` 에러 전파, `ValidateAndNormalizeRow` 일반 경로(`len(row.Values) >= 1`)는 이미 반영되어 잔여 엣지 케이스만 포함한다.

---

## Batch 1: 스토리지 · 트랜잭션 · WAL 코어 안전성 (`pkg/storage`)

### 1.1. 구현 대상
1. **`memengine.Transaction.Commit` PK/Unique 키 정규화 및 `skipWALHookLSN` 누락 방지** (`pkg/storage/memengine/tx.go`)
   - 대상: `insertLocked` (`835-899`), `updateLocked` (`1283-1302`), `verifyOCCAndConstraintsLocked` (`2682-2724`), `Transaction.Commit` (`3131-3157`)
   - 수정:
     - `localUnique`와 `seenUniqueKeys`의 키 생성 시 `SkipList`/`Value.Compare` 정규화 규칙(`TypeVarChar` 소문자 + 후행 공백 제거, `TypeUUID` 소문자, `strings.ToLower(idx.Name)`)과 일치시켜 WAL 기록 전 단계에서 중복 위반(`ErrUniqueViolation`)을 차단.
     - `appendWALFrameLocked` (`3132`) 및 `finishWALCommitLocked` (`3152`) 에러 시 `tx.engine.skipWALHookLSN(walRec.LSN)`를 호출해 후속 `pendingHooks` 영구 정지를 방지.
2. **`memengine.Transaction.RollbackTo` `@tv` 테이블 변수 보존 정합화** (`pkg/storage/memengine/tx.go:3558-3599`)
   - 수정: `RollbackTo` 시 `@tv` 테이블(`storage.IsTableVariable`)의 `tx.deleted`, `tx.baseVers`, `tx.localUnique`를 함께 보존하고, `tvLocal` 복원 시 `state.local`과의 병합 대신 교체(`tx.local[tbl] = saved`)로 삭제된 행의 부활을 방지.
3. **`memengine` WAL 리플레이 락 · 종료 레이스 · 바이너리 길이 · 리맵 에러 전파**
   - `applyWALRecordLocked` (`pkg/storage/memengine/persistence.go:61-502`): `td.mu.Lock()`/`td.partMu.Lock()`(필요 시 `*Locked` 내부 메서드 분리로 재귀 락 방지) 및 undo 클로저(`185, 321, 403, 468`)의 `putRowAndVer` 에러 로깅/전파, 인덱스 DDL/롤백 시 `syncTablesAtomicLocked()`.
   - `Engine.Close` (`pkg/storage/memengine/memengine.go:686-722`): `syncTablesAtomicLocked()` 호출 및 `e.closed` 플래그와 `bgWg.Wait()`/`wal.Close()` 간 동시성 순서 고정 (`ddl.go` 진입 시 `e.closed` 가드 포함).
   - `appendWALRecordBinary` (`pkg/storage/memengine/wal.go:229-243`): `op.Table`, `op.Key` 길이의 `math.MaxUint16`(65535) 초과 시 명시적 에러 반환.
   - `remapRowToSchema` (`pkg/storage/memengine/tx.go:3997-4029` 및 호출부): `(storage.Row, error)` 시그니처로 변경해 `ConvertValueToColumn` 변환 에러를 전파.
4. **스키마 컬럼/행 상한 및 빈 행 `NOT NULL` 검증**
   - `memengine.Engine.AddColumn` (`pkg/storage/memengine/ddl.go:694-717`) 및 `wiredtiger.Engine.AddColumnInTx` (`pkg/storage/wiredtiger/wt_engine.go:2344-2400`): `storage.MaxColumnsPerTable`(1024) 및 `trialSchema.ValidateRowSize()` 검사 추가.
   - `ValidateAndNormalizeRow` (`pkg/storage/type_validator.go:278`): `len(row.Values) == 0`이어도 후행 `NOT NULL`(기본값 없음) 컬럼 검증을 건너뛰지 않도록 수정.
5. **WiredTiger 부분 인덱스 롤백 · `CreateIndexInTx` · `sess.mu` 동기화** (`pkg/storage/wiredtiger/wt_engine.go`)
   - `WTTx.updateLocked` (`5261`): `if u.oldKey != ""` 가드 추가 (신규 부분 인덱스 진입 롤백 시 빈 키 `""` 삽입 방지).
   - `Engine.CreateIndexInTx` (`3283-3296`): 활성 `tx.sess`를 사용해 동일 트랜잭션 스냅샷 내에서 인덱스 빌드(커밋 전 행 반영 및 롤백 원자성 보장).
   - `WTTx` ↔ `WTCursor` / `wtIndexBTreeCursor`: `tx.sess.sess` C 호출(`insertRowLocked`, `updateLocked`, `deleteWithDepthLocked`, `Commit`, `Rollback` 등)에 `tx.sess.mu` 동기화 일관 적용.

### 1.2. Batch 1 TDD 회귀 테스트 계획
- `pkg/storage/memengine/tx_hardening_test.go` (신규 또는 기존 테스트 보강):
  - `TestMemTx_UniqueCaseInsensitive_PreWALReject`: AOF WAL 활성화 후 단일 트랜잭션에서 `("Foo@Bar.com")`, `("foo@bar.com ")` 삽입/수정 시 `ErrUniqueViolation` 반환 및 엔진 재오픈 시 WAL 기록 0건 검증.
  - `TestMemTx_CommitWALError_AdvancesHookLSN`: `SetWALHooks` one-shot `syncFn` 실패 주입 후 다음 트랜잭션의 `SetWALHook` 콜백이 정지 없이 호출되는지 검증.
  - `TestMemTx_RollbackTo_TableVariableDeletePreserved`: 커밋된/로컬 `@tv` 행 삭제 후 `RollbackTo("sp1")` 호출 시 삭제된 행이 `GetRow`에 부활하지 않는지 검증.
  - `TestMemPersistence_ApplyWAL_ConcurrentRead_Race` (`-race`): `ApplyWALRecord`와 `BeginTx(ReadOnly: true)` `GetRow`/`Scan`/`IndexScan`/`GetPartitions` 동시 실행 시 데이터 레이스 0건 검증.
  - `TestMemEngine_Close_ConcurrentCommit_Race` (`-race`): 낮은 `AOFThreshold`에서 `Commit`/`ListTables`와 `Engine.Close()` 동시 실행 시 WaitGroup/WAL 패닉 0건 검증.
  - `TestMemWAL_MarshalBinary_OversizedKeyError`: `65536+` 바이트 키/테이블명 전달 시 `uint16` 절삭 대신 명시적 에러 반환 검증.
  - `TestMemTx_RemapRowToSchema_IncompatibleTypeError`: 버퍼링된 행과 호환되지 않는 `ALTER TABLE` 타입 변경 후 `Commit`/`Scan` 시 변환 에러 전파 검증.
- `pkg/storage/type_validator_test.go`: `ValidateAndNormalizeRow(sch, Row{Values: nil})` 시 `NOT NULL` 위반 에러 검증.
- `pkg/storage/wiredtiger/wt_engine_test.go`:
  - `TestWT_UpdatePartialIndexRollback_NoEmptyKey`: 부분 인덱스 진입 + 후속 유니크 인덱스 충돌 롤백 후 `_idx_*.wt`에 빈 키 `""` 잔존 0건 검증.
  - `TestWT_CreateIndexInTx_UncommittedAndRollback`: 미커밋 행 포함 `CreateIndexInTx` 후 `tx.IndexScan` 가시성 및 `tx.Rollback()` 후 인덱스 고아 엔트리 0건 검증.
  - `TestWT_CursorAndTx_SessionMutex_Race` (`-race`): 동일 세션에서 `WTCursor` 순회와 `WTTx` DML/인덱스 작업 동시 실행 안전성 검증.
  - `AddColumn` 1025컬럼/`8060B` 초과 차단 테스트 (`memengine` & `wiredtiger` 공통).

---

## Batch 2: 엔진 세션 동시성 · DDL 롤백 · PlanCache / PG `'E'` 상태 (`pkg/engine`, `pkg/wire`)

### 2.1. 구현 대상
1. **세션 리퍼(`ReapIdleClientSessions`) / `CloseSession` vs 쿼리 실행 락 계층 일원화**
   - 대상: `pkg/engine/coordinator_impl.go` (`ReapIdleClientSessions:872-942`, `CloseSession:945-1038`, `acquireSessionForQuery:766-799`), `sqlexec.go` (`ExecuteSessionSQLContext:811-1015`), `session.go` (`checkAndDrainClosedLocked:158-183`, `ExecuteProgram:1442-1662`), `prepared_dml.go` (`250-602`), `prepared_select.go` (`297-436`)
   - 수정:
     - `ReapIdleClientSessions`, `CloseSession`, `checkAndDrainClosedLocked`의 `Rollback`/`SetSession(nil)` 호출을 반드시 `cs.TxMgr.Lock()` 보호 하에 실행(Lock Hierarchy 준수).
     - `ExecuteSessionSQLContext`(PointLookup/ReadOnlySelect/Main), `ExecuteProgram`, `ExecutePreparedDMLPlan`, `ExecutePreparedSelectPlan`, `acquireSessionForQuery` 진입부에 `cs.closed` 검사, `activeQueries` 카운팅, `TxMgr.Lock()` 동기화를 일관 적용.
2. **트랜잭셔널 `ALTER TABLE` 하위 액션 · `DROP CASCADE` · 카탈로그 객체 `ROLLBACK` 훅**
   - 대상: `pkg/engine/sqlexec_ddl.go`, `sqlexec_sequence.go`, `sqlexec_synonym.go`
   - 수정:
     - `execSingleAlterAction` (`1895-2697`)의 미등록 분기(`AlterDropPartition`, `AlterPartitionBy`, `AlterAddUnique`, `AlterAddForeignKey`, `AlterAddCheck`, `AlterAddPrimaryKey`, `AlterDropConstraint`, `AlterColumn*`, `AlterSetStorageParams`) 및 `AlterAddColumn` 인라인 FK / `AlterRenameTable` `DisplayName` / `AlterRenameColumn` `sch.Indexes` / `AlterDropColumn Cascade` 자식 테이블 FK 복원 훅 보강.
     - `dropSingleTable` (`635-808`): `Cascade` 자식 테이블 FK 복원 및 `SERIAL` 시퀀스 복원 훅 추가.
     - `execCreateProcedure`/`DropProcedure`, `execCreateFunction`/`DropFunction`, `execCreateSequence`/`AlterSequence`/`DropSequence`, `execCreateSynonym`/`DropSynonym`에 `cs *ClientSession` 및 `txCtx.AddRollbackAction` 추가.
     - `execCreateTrigger` (`1480-1488`) / `recordDDLRestoreDroppedTrigger` (`257-276`): 트리거 이벤트 변경 교체 롤백 시 `UnregisterTrigger` 선행 호출로 구 이벤트 잔류 제거.
3. **PlanCache 무효화 · PG `'E'` 상태 · `sp_prepare` · 커서**
   - `ExecutePreparedNonVDBEPlan` (`pkg/engine/prepared_plan.go:320-367`): `PlanTierPointLookup`에 `s.SchemaVersion() != plan.SchemaVersion` 검사 추가.
   - `pkg/wire/server.go`: `handleExecute` (`2121-2366`: `PlanTierPointLookup`/`Select`/`DML`/`BEGIN`) 및 `runAndWriteQueryWithFormats` (`2676-2684`: `isStandaloneVersionQuery`)에 `GetSessionTxStatus(sessID) == 'E'` 검사 추가.
   - `execSpPrepare` (`pkg/engine/sqlexec_procs.go:1517-1586`): 단조 증가 핸들 카운터(`cs.nextPrepHandle`)로 `sp_unprepare` 후 핸들 충돌 제거 및 실제 구문/컴파일 에러 전파(단, 정상 CBO-only SQL의 `Program == nil` 폴백은 보존).
   - `execOpenCursor` (`pkg/engine/sqlexec_cursor.go:362`): `cs.withoutSkipRowMaps()` 래핑 추가.

### 2.2. Batch 2 TDD 회귀 테스트 계획
- `pkg/engine/session_reaper_race_test.go`:
  - `TestSessionReaper_ConcurrentQueryAndPrepared_Race` (`-race`): 1ms idle timeout 상태에서 `ExecuteSessionSQLContext`/`ExecutePreparedSelectPlan`/`ExecutePreparedDMLPlan`/`ExecuteProgram`과 `ReapIdleClientSessions` 동시 반복 실행.
  - `TestCloseSession_InFlightBarrier_Race` (`-race`): `CloseSession`과 동일 세션 ID 실행 경합 시 레이스/유즈애프터프리 0건 및 깔끔한 에러 반환 검증.
- `pkg/engine/ddl_rollback_test.go`:
  - `TestTransactionalAlterTableSubActions_Rollback`: `BEGIN ... ROLLBACK` 내 `ADD UNIQUE/FK/CHECK/PK`, `DROP CONSTRAINT`, `SET/DROP DEFAULT/IDENTITY/NOT NULL`, `ALTER COLUMN TYPE`, `PARTITION BY`, `SET (TTL_COLUMN=...)`, `DROP COLUMN CASCADE` 실행 후 원본/자식 스키마 원복 검증.
  - `TestTransactionalDropCascade_Rollback`: FK + `SERIAL` 포함 테이블 `DROP TABLE parent CASCADE; ROLLBACK;` 후 테이블·자식 FK·시퀀스 원복 검증.
  - `TestTransactionalCatalogObjects_Rollback`: `PROCEDURE`, `FUNCTION`(스칼라/TVF), `SEQUENCE`, `SYNONYM`, 이벤트 변경 `CREATE OR REPLACE TRIGGER` 롤백 후 카탈로그·실행기 원복 검증.
- `pkg/engine/prepared_plan_test.go` / `sqlexec_procs_test.go` / `sqlexec_cursor_test.go`:
  - `TestPreparedPointLookup_SchemaVersionInvalidation`: `PlanTierPointLookup` 준비 후 `ALTER TABLE DROP COLUMN` 뒤 재실행 시 무효화(`false` 또는 `Msg 207`) 검증.
  - `TestSpPrepare_HandleNoCollisionAndSyntaxError`: `prepare(1), prepare(2), unprepare(1), prepare(3)` 시 핸들 `3` 발급 및 핸들 `2` 보존 검증 + 잘못된 SQL 에러 반환 검증.
  - `TestCursor_ReopenWithSkipRowMaps`: `cs.SkipRowMaps = true` 상태에서 `DECLARE -> OPEN -> FETCH -> CLOSE -> OPEN -> FETCH` 시 2차 `FETCH` 정상 반환 검증.
- `pkg/wire/server_test.go`:
  - `TestPGWire_AbortedTx_ExtendedAndVersionQueries`: `BEGIN` ➔ 에러 ➔ `Sync` 후 Extended Query(`PointLookup`, `Select`, `DML`) 및 `SELECT VERSION()`이 모두 `25P02` 에러를 반환하는지 검증.

---

## Batch 3: `BIGINT` 정밀도 · 64-bit 오버플로우 · 파서/렉서/ANTLR (`pkg/proc`, `pkg/execution`)

### 3.1. 구현 대상
1. **`BIGINT` `Precision: 8` 보존 및 64-bit 산술 오버플로우 가드**
   - `EvalCast` (`pkg/proc/eval.go:2865-2879`) & `parseDeclare` (`pkg/proc/parser_stmt.go:496-522`): `BIGINT`/`INT8`에 `Precision: 8` 보존.
   - VM 산술 (`pkg/proc/runtime/vm.go:4655-4825`, `vm_dispatcher.go:842`): `storageAdd`/`Sub`/`Mul`/`Div`의 `float64 -> int64` 변환 시 `[float64(math.MinInt64), float64(math.MaxInt64))` 범위 검사, `storageNeg`를 `TypeInt` 직접 처리(`math.MinInt64` 오버플로우 에러 반환 및 `> 2^53` 정밀도 보존)로 변경.
   - Row 평가기 단항 `-` (`pkg/proc/eval.go:403-415`, `pkg/execution/eval.go:336-355`): `TypeInt` 직접 부정 및 `MinInt64`/`MinInt32` 경계 에러 처리.
   - `AggregateIterator` (`pkg/execution/aggregate.go:2498, 2509, 2626, 2676, 2688, 2706`) & `WindowIterator` (`pkg/execution/window.go:699-703`): `<= float64(math.MaxInt64)`를 `< float64(math.MaxInt64)`로 수정하고 `MinInt64` 하한 추가.
   - `builtins_math.go` (`72-262`): `SQUARE` 64-bit 오버플로우 가드 및 `ABS`/`DIV`/`MOD`/`TRUNC`/`ROUND`/`CEILING`/`FLOOR` `float64 -> int64` 범위 검사.
   - `evalDateAdd` (`pkg/proc/builtins_date.go:256-283`): `year`/`quarter`/`week`/`day` 및 `time.Duration` 곱셈(`hour`~`nanosecond`) 64-bit 오버플로우 검사.
2. **파서 · 연산자 우선순위 · 렉서 · ANTLR 정확성**
   - 비트 연산자 우선순위 (`pkg/proc/parser.go:18-56`): `precBitwiseAnd`/`precBitwiseOr`/`precBitwiseXor`를 `precEquals`/`precLessGreater`보다 높게 배치 (`a & 4 = 4` -> `(a & 4) = 4`).
   - `SELECT col INTO @var WHERE ...` (`pkg/proc/parser_dml.go:24-53`): `FROM` 없는 `WHERE` 허용 및 다항 `WHERE` 조건식(`AND`/`OR`) 파싱 보존.
   - `DELETE ... FROM ... JOIN ...` (`pkg/proc/parser_dml.go:356-439`, `pkg/ast/ast.go`, `pkg/proc/compiler.go:1049-1076`): `FromClause`/`Joins` AST 보존 및 컴파일/실행 연결.
   - `LEFT JOIN (t2 INNER JOIN t3)` (`pkg/proc/parser_dml.go:1157-1272`): 괄호 중첩 조인의 우결합 시맨틱 보존.
   - `TRIM(... FROM ...)` (`pkg/proc/parser_expr.go:1128-1158`): 다중 토큰 cutset 표현식(`TRIM('a' || 'b' FROM col)`)에서 `FROM` 인식.
   - `ParseCreateIndex` 다중 표현식 (`pkg/proc/parser_ddl.go:2457-2479`): `isExpr` 분기 내 `,` 루프 추가.
   - 미종결 `E'...'` 렉서 (`pkg/proc/lexer.go:347-350, 830-919`): `readEscapeString()`이 `(string, bool)`을 반환해 미종결 시 `TokenIllegal` 방출.
   - ANTLR 바이트/룬 오프셋 (`pkg/proc/parser/antlr/ast_builder.go:149-153`): UTF-8 룬 오프셋과 바이트 슬라이싱 불일치 해소(`[]rune` 슬라이싱 또는 룬->바이트 변환).

### 3.2. Batch 3 TDD 회귀 테스트 계획
- `pkg/proc/hardening_batch3_test.go` & `pkg/proc/runtime/hardening_batch3_test.go`:
  - `CAST(2147483647 AS BIGINT) + 1` 및 `DECLARE @x BIGINT = 2147483647; SELECT @x + 1;` ➔ `2147483648` 검증.
  - `-(MinInt64)` 오버플로우 에러, `-(9007199254740993)` 정밀도, `1e20 + 1.0` float 유지, `SQUARE(3037000500)`, `CEILING(1e20)`, `DATEADD(hour, 10000000, ...)` 오버플로우/비랩핑 검증 (VM + Row eval).
  - `ParseExpr("a & 4 = 4")`, `ParseExpr("a | 1 <> 0")` AST 우선순위 검증.
  - `SELECT x INTO @v WHERE 1 = 0`, `SELECT bal INTO @b FROM acc WHERE id = 1 AND active = 1`, 프로시저 내 `DELETE t1 FROM t1 JOIN t2 ON ... WHERE ...`, `LEFT JOIN (t2 INNER JOIN t3)` `(1, NULL, NULL)` 결과, `TRIM('a' || 'b' FROM ...)`, `CREATE INDEX idx ON t (LOWER(name), id)`, 미종결 `E'unclosed` `TokenIllegal` 에러, 한글 주석 포함 `CREATE PROCEDURE` ANTLR AST 빌드 검증.
- `pkg/execution/aggregate_test.go` & `window_test.go`: `9223372036854775808.0` 및 `1e20` 집계/윈도우 결과가 `MinInt64`로 랩핑되지 않고 `float64`로 유지됨을 검증.

---

## Batch 4: 집계 · 플래너 · 윈도우 · VDBE 런타임 (`pkg/proc`, `pkg/planner`, `pkg/execution`, `pkg/proc/runtime`)

### 4.1. 구현 대상
1. **`JSON_OBJECTAGG` / `JSON_ARRAYAGG` 집계 등록 및 구현**
   - `pkg/proc/builtins.go:60`, `eval.go:2068-2076`, `compiler.go:1410-1422`, `builtins_json.go:433-437`: 두 함수의 집계 등록 및 스칼라 더미 스텁 정리.
   - `pkg/execution/aggregate.go`: `aggJsonObjectAgg` 추가 및 `resolveStdAggFuncType`/`extractAggFromAST`/`exprHasAgg` 연결.
2. **플래너 · 머지조인 정렬 가드**
   - `decorrelateIn` (`pkg/planner/decorrelate.go:419-423`): `ORDER BY`, `LIMIT`, `TOP`, `OFFSET`, `FETCH` 포함 서브쿼리 비상관화 차단.
   - `isPlanSortedOnKey` (`pkg/execution/builder.go:591-612`) & `createJoinPlan` (`pkg/planner/planner.go:3521-3525`): `NodeSort.SortOrder`의 `DESC` 및 `NodeIndexScan`/`NodeIndexOnlyScan`의 `IndexDesc` 검사 추가.
3. **`WindowIterator` 정합성** (`pkg/execution/window.go`)
   - PG 호환 모드 대소문자 구분(`sameSortKeysCS`, `w.valueComparator()`, 파티션 키 정규화).
   - `RANGE BETWEEN n PRECEDING AND m FOLLOWING`의 행 인덱스 오프셋 대신 `orderKeys` 값 범위 오프셋 적용.
   - `WindowIterator` 내 리터럴(`PARTITION BY 'k'`, `COUNT('a') OVER ()`) 평가 지원.
4. **VDBE 컴파일러 · 런타임 엣지 케이스**
   - `pkg/proc/compiler.go`: `tryDepth` / `loopTryDepths` / `labelTryDepths` 추적으로 `BREAK`/`CONTINUE`/`GOTO`가 `TRY` 블록을 탈출할 때 `OpPopCatch` 방출.
   - `OpExecDynamic` (`pkg/proc/runtime/vm_dispatcher.go:2762-2807`): `res.ReturnValue`를 `f.slots[inst.B]`에 기록.
   - `tryPointLookup` (`pkg/proc/runtime/vm.go:5090-5197`): `qInfo.LimitCount == 0 || qInfo.OffsetCount > 0` 가드 추가.
   - `findMatchingIndex` (`pkg/proc/runtime/vm.go:3906-3927`): `e.Not` (`NOT BETWEEN`) 시 인덱스 범위 스캔 제외.

### 4.2. Batch 4 TDD 회귀 테스트 계획
- `pkg/execution/json_agg_test.go`: `JSON_ARRAYAGG`, `JSON_OBJECTAGG` `GROUP BY` 및 `NULL` 처리 검증.
- `pkg/planner/decorrelate_test.go`: `WHERE id IN (SELECT user_id FROM orders ORDER BY amount DESC LIMIT 1)` 비상관화 차단 및 실행 정합성 검증.
- `pkg/execution/merge_join_regression_test.go`: `DESC` 정렬 `NodeSort` / `IndexDesc: true` `NodeIndexScan`에 대해 `isPlanSortedOnKey` `false` 반환 검증.
- `pkg/execution/window_test.go`: PG 대소문자 구분 `RANGE`/슬라이딩 `MIN`, 희소 키 `RANGE BETWEEN 5 PRECEDING AND 5 FOLLOWING`, 리터럴 `PARTITION BY`/집계 인자 검증.
- `pkg/proc/runtime/hardening_batch4_test.go`: `TRY` 내부 `BREAK`/`CONTINUE`/`GOTO` 탈출 후 `RAISERROR` 미포착 전파 검증, `EXEC @rc = ('RETURN 42')`, `WHERE pk = 1 LIMIT 0` / `OFFSET 1`, `DELETE FROM t WHERE idx_col NOT BETWEEN 10 AND 20` 검증.

---

## Batch 5: 가상 카탈로그 · Auth · TDS / PGWire · 에러 코드 (`pkg/catalog/virtual`, `pkg/auth`, `pkg/wire`)

### 5.1. 구현 대상
1. **가상 카탈로그 라우팅 및 타입 ID / OID 정합성**
   - `pkg/catalog/virtual/interceptor.go`: 단일 테이블 `sys.indexes` 폴백(L84-86 ➔ `pg_class` 오라우팅 제거) 및 `PG_ConstraintsPrimary`가 `PG_ConstraintsColumnIntrospection`을 가리는 순서/조건 수정 (`499-515`).
   - `(*sessionSource).GetTableRowCount` (`pkg/engine/sqlexec_virtual.go:254-259`): `coord.resolveStorageTableName(ss.cs, name)` 적용.
   - `pkg/catalog/virtual/mssql.go` & `mssql_single.go`: `sys.columns`/`sys.parameters`에 SQL Server 표준 `system_type_id`/`user_type_id` 매핑 일원화 및 `GetSortedProcedures()`/`GetSortedViews()` 사용으로 `object_id` 결정론 보장.
   - `listTargetTables` (`pkg/catalog/virtual/pg.go:126-135`): 필터링 시에도 `GetSortedTables()` 전체 인덱스를 유지해 실제 `pg_class` OID 보존.
2. **Auth 복사본 반환 · TDS 동시성/경계/디코딩**
   - `pkg/auth/rbac.go`, `auth.go`: `GetLogin`, `Authenticate`, `ValidateToken`, `GetUserByID`, `AuthenticateLogin`, `GetUser`가 내부 맵 포인터 대신 값 복사본을 반환하도록 수정.
   - `pkg/wire/tds/server.go`: `handleRPC` (`1322, 1332`)의 `s.devMode` 직접 읽기를 `s.DevMode()`로 통일.
   - `WireColMeta` 무효화 (`pkg/wire/tds/server.go:1741-1827`): `tdsCachedMetadata`에 `schemaVersion`/컬럼 타입 검증 또는 `byteCache` 스키마 무효화 적용.
   - `writeTdsTextColumn` (`pkg/wire/tds/row_stream.go:643-690`) & `BuildError`/`BuildInfo` (`pkg/wire/tds/token.go:480-530`): `uint16` 오버플로우(65534/65535 초과) 방어 및 PLP/절삭 처리.
   - `readRPCValue` (`pkg/wire/tds/server.go:2826-2842, 2978-3011`): `TypeTimeN` `scale` 반영 `"HH:MM:SS[.fffffff]"` 포맷 및 `TypeDecimalN`/`TypeNumericN` 128-bit `math/big.Int` 기반 무손실 디코드.
3. **PGWire `OID` 바이너리 및 `PGSQLSTATE` / `MSSQL` 에러 코드 세분화**
   - `OID` (26) / `OID[]` (1028) 바이너리 인코딩·디코딩·`typlen=4` (`pkg/wire/row_encode.go`, `server.go`, `protocol.go`).
   - `pkg/storage/error_codes.go`, `pkg/wire/protocol.go`, `pkg/wire/server.go`, `pkg/wire/tds/server.go`: `22003`(numeric_value_out_of_range), `22P02`(invalid_text_representation), `26000`(invalid_sql_statement_name), `34000`(invalid_cursor_name), `42501` / MSSQL `229`(permission denied), MSSQL `208`(invalid object name), `8115`(arithmetic overflow) 매핑 보완.

### 5.2. Batch 5 TDD 회귀 테스트 계획
- `pkg/catalog/virtual/virtual_hardening_test.go`:
  - `SELECT name, index_id, type_desc FROM sys.indexes` (비-`pg_class` 확인), `SELECT contype, has_auto_increment FROM pg_constraint`, `USE SalesDB` 상태 `GetTableRowCount`, `sys.columns`/`sys.parameters` SQL Server type ID 및 결정론적 `object_id`, `pg_class` 필터 시 `16385` OID 보존 검증.
- `pkg/auth/auth_race_test.go`: `GetLogin`/`Authenticate`/`ValidateToken`/`GetUserByID`와 `AlterLoginPassword`/`RevokeAllTokens` 동시 실행 (`-race`) 및 반환 구조체 변조 격리 검증.
- `pkg/wire/tds/tds_hardening_test.go`:
  - `SetDevMode` ↔ `handleRPC` `-race` 테스트.
  - `sp_executesql` `DROP TABLE`+`CREATE TABLE` (타입 변경) 후 `COLMETADATA` 갱신 검증.
  - 70,000B `writeTdsTextColumn` 및 40,000자 `BuildError`/`BuildInfo` 토큰 길이 무랩핑 검증.
  - `readRPCValue` `TypeTimeN(scale=7)` 및 128-bit `TypeDecimalN` 디코드 검증.
- `pkg/wire/wire_hardening_test.go`:
  - `OID`(26) 및 `OID[]`(1028) 바이너리 라운드트립(`[]uint32` 및 `"{16384,16385}"`) 검증.
  - `WriteError`/`WriteErrorFromErr`/`handleBind`/`handleDescribe`/`handleExecute` 및 `extractTdsErrorInfo`의 `22003`, `22P02`, `26000`, `34000`, `42501`, `229`, `208`, `8115` 매핑 검증.

---

## 최종 완료 기준 (전체 Batch 종료 후)
1. **Unit & Race**: `go test -tags wiredtiger -race -count=1 ./...` 100% PASS
2. **Lint**: `golangci-lint run --new-from-rev=HEAD ./...` 0 issues (및 repo-wide `errcheck,nilerr` 0 issues 유지)
3. **Conformance / Fuzz**: `go test -count=1 ./test/slt_proc/...` (>= 861 PASS) + `speckit-oracle` (`pg16`, `mssql`) 회귀 없음 확인
4. **Backlog Sync**: 완료 시 `./bin/sprint set HARDEN-REVIEW-V099-1 DONE && ./bin/sprint backup TASKS.md` 반영
