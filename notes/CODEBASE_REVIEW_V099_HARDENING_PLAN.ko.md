# 전수 코드 리뷰 잔여 P1/P2 엣지 케이스 보완 계획서 (`CODEBASE_REVIEW_V099_HARDENING_PLAN.ko.md`)

> - **태스크 ID**: `HARDEN-REVIEW-V099-1` (`v0.99.0` 국소 P1/P2 수정) / `HARDEN-REVIEW-POST10-1` (`Post-1.0` 코어 락/구조 변경 이관)
> - **작성일**: 2026-12-20
> - **상태**: `COMPLETED` (`v0.99.0` 국소 하드닝 + `HARDEN-REVIEW-POST10-1` 3건 모두 반영 및 `origin/main` 푸시 완료, 2026-12-27)
> - **목표**: `v0.98.0` 릴리즈 전 전체 코드 리뷰에서 식별된 P1/P2 잔여 엣지 케이스 중 국소 버그·정밀도·인증/와이어 수정은 `v0.99.0`에서 처리하고, 코어 락/카탈로그 구조 변경(WT `ALTER` 풀 스냅샷 롤백, FK Write Skew 락, 3-Tier `db.schema.table` 전반 재정비)은 `Post-1.0`으로 이관한다.

---

## 1. 스토리지 · 트랜잭션 · 롤백 (`pkg/storage`, `pkg/tx`)

1. **[Post-1.0 이관: `HARDEN-REVIEW-POST10-1`] WiredTiger 트랜잭션 내 `ALTER` / `DROP COLUMN` 풀 스냅샷 롤백 및 `ROLLBACK TO` 정합성**
   - 대상: `pkg/storage/wiredtiger/wt_engine.go` (`AlterTableInTx`, `reencodeTableRowsLocked`, `WTTx.RollbackTo`), `pkg/tx/manager.go` (`Rollback`, `RollbackTo`), `pkg/engine/sqlexec_ddl.go`
   - 보완: `AlterTableInTx` 재인코딩 시 undo 스냅샷 보존 또는 롤백 순서(`RollbackActions` vs `StorageTx.Rollback`) 정합화로 전체 `ROLLBACK` 및 세이브포인트 `ROLLBACK TO` 시 구 스키마/데이터 복원 보장 (`v0.99.0`에서는 우선 안전 가드만 유지).
2. **[`v1.0.0-rc0` 우선 착수: `HARDEN-REVIEW-POST10-1`] WiredTiger 외래키 Write Skew 방지 (`wtLockShard` 참조 락 보완)**
   - 일정: `v0.99.0` 릴리즈 직후 바로 TDD Red-Green으로 진행 (2026-12-26 확정).
   - 대상: `pkg/storage/wiredtiger/wt_engine.go` (`checkForeignKeyFromRowLocked`), `wt_fk_adapter.go`
   - 보완: `memengine`과 동일하게 부모 행 참조 시 읽기/참조 락을 확보해 동시 부모 삭제·자식 삽입 간 Write Skew 차단.
3. **`memengine.Transaction.Commit` WAL fsync 이후 PK 유니크 충돌 & `walHook` 정지**
   - 대상: `pkg/storage/memengine/tx.go` (`insertLocked`, `updateLocked`, `verifyOCCAndConstraintsLocked`, `Commit`)
   - 보완: 트랜잭션 내부 유니크 맵 키를 `SkipList` 정규화 규칙(`Value.Compare` / trailing-space·CI)과 일치시키고, `finishWALCommitLocked` 실패 시 `skipWALHookLSN` 호출.
4. **`memengine.ApplyWALRecord` 락 & `tablesAtomic` 동기화 / `Engine.Close` 레이스**
   - 대상: `pkg/storage/memengine/persistence.go` (`applyWALRecordLocked`), `memengine.go` (`Close`)
   - 보완: WAL 리플레이 중 `td.mu`/`td.partMu` 잠금 및 종료 시 `syncTablesAtomicLocked()` 호출, `putRowAndVer` 에러 전파.
5. **기타 스토리지/세이브포인트 엣지 케이스**
   - `memengine.Transaction.RollbackTo`에서 `@tv` 테이블 변수의 `tx.deleted`/`tx.baseVers` 보존.
   - `WTTx.updateLocked` 부분 인덱스 전이 롤백 시 `u.oldKey != ""` 가드 추가.
   - `CreateIndexInTx`의 활성 `tx` 세션 기반 인덱스 빌드 및 `WTCursor` ↔ `WTTx` `sess.mu` 동기화.
   - `AddColumn`/`AddColumnInTx`의 `MaxColumnsPerTable(1024)` / `ValidateRowSize()` 검사 및 `ValidateAndNormalizeRow` 후행 `NOT NULL`/`TypeJSON` 검사.
   - `appendWALRecordBinary`의 `uint16` 길이 상한 검사 및 `remapRowToSchema` 변환 에러 전파.

---

## 2. 엔진 · 3-Tier 네임스페이스 · DDL 롤백 · Prepared Cache (`pkg/engine`, `pkg/catalog`)

1. **세션 리퍼(`ReapIdleClientSessions`) / `CloseSession` vs 쿼리 실행 레이스**
   - 대상: `pkg/engine/coordinator_impl.go`, `sqlexec.go`, `session.go`, `prepared_dml.go`, `prepared_select.go`
   - 보완: `TxMgr.Lock()` 하에서 세션 정리/롤백 수행 및 `ExecuteSessionSQLContext`/패스트패스 진입 전 `cs.closed`·`activeQueries` 보호 일원화.
2. **[Post-1.0 이관: `HARDEN-REVIEW-POST10-1`] 기본 DB에서 3-Tier `db.schema.table` 및 `USE <db>` 누락 경로 전반 재정비**
   - 대상: `pkg/engine/sqlexec_dml.go` (`execInsert`/`execUpdate`/`execDelete`), `sqlexec_pointlookup.go`, `sqlexec_merge.go`, `sqlexec_prepare.go` (`WithTableResolver`/`wrapSessionTx`), `sqlexec_sequence.go`, `sqlexec.go` (`SET IDENTITY_INSERT`), `sqlexec_select.go` (`SELECT INTO`, `OBJECT_ID`/`OBJECT_NAME`), `pkg/catalog/catalog.go` (`cleanCatalogIdent`)
   - 보완: `__db_` prefix 및 활성 논리 DB 컨텍스트를 DML/PointLookup/MERGE/Sequence/Introspection/Prepared 경로 전반에 일관 적용.
3. **`ALTER TABLE` 하위 액션 & `DROP CASCADE` / 카탈로그 DDL `ROLLBACK` 훅 추가**
   - 대상: `pkg/engine/sqlexec_ddl.go` (`execSingleAlterAction`, `dropSingleTable`, `execCreateProcedure`/`Function`/`Trigger`), `sqlexec_sequence.go`, `sqlexec_synonym.go`
4. **Prepared Plan Cache 무효화 & PG `'E'` 상태 준수 & 커서 `withoutSkipRowMaps()`**
   - 대상: `pkg/engine/prepared_plan.go` (`PlanTierPointLookup` `SchemaVersion` 검사), `pkg/wire/server.go` (`IsTxFailed` 검사), `pkg/engine/sqlexec_procs.go` (`execSpPrepare` 핸들 충돌 및 컴파일 에러 전파), `pkg/engine/sqlexec_cursor.go` (`execOpenCursor` `withoutSkipRowMaps()` 적용).

---

## 3. SQL 파서 · 플래너 · 실행기 · VDBE (`pkg/proc`, `pkg/planner`, `pkg/execution`)

1. **산술 오버플로우 및 `BIGINT` 정밀도 보존**
   - `EvalCast`/`parseDeclare`에서 `BIGINT` `Precision: 8` 보존해 허위 32-bit 오버플로우 해소 (`pkg/proc/eval.go`, `parser_stmt.go`).
   - VM `storageAdd`/`Sub`/`Mul`/`Div`/`Neg`, Row 평가기 단항 `-`, `AggregateIterator` `MaxInt64` 경계, `WindowIterator`, `builtins_math.go`, `evalDateAdd` 64-bit 경계 검사 보강.
2. **파서 · 평가기 · 실행기 정합성**
   - 비트 연산자(`&`/`|`) 우선순위를 `=`/`<>`보다 높게 조정 (`pkg/proc/parser.go`).
   - `SELECT col INTO @var WHERE ...`, `DELETE ... FROM ... JOIN ...`, `LEFT JOIN (t2 INNER JOIN t3)`, `TRIM(... FROM ...)`, `ParseCreateIndex` 다중 표현식, 미종결 `E'...'` 렉서, ANTLR 바이트/룬 오프셋 보완.
   - `JSON_OBJECTAGG`/`JSON_ARRAYAGG` 집계 등록, `decorrelateIn`의 `ORDER BY`/`LIMIT`/`TOP` 가드, `isPlanSortedOnKey` `DESC` 방향 검사, `WindowIterator` 리터럴/PG 대소문자/`RANGE` 오프셋 보완.
   - VDBE `BREAK`/`CONTINUE`/`GOTO` `TRY` 탈출 시 `OpPopCatch` 삽입, `OpExecDynamic` `ReturnVar` 슬롯 기록, `tryPointLookup` `LIMIT 0`/`OFFSET` 처리, `findMatchingIndex` `NOT BETWEEN` 가드.

---

## 4. 가상 카탈로그 · 와이어 에러 코드 · Auth 레이스 (`pkg/catalog/virtual`, `pkg/wire`, `pkg/auth`)

1. **가상 카탈로그 라우팅 & 타입 ID 정합성**
   - 단일 테이블 `sys.indexes` `pg_class` 폴백 제거, `PG_ConstraintsPrimary` 섀도잉 해소 (`interceptor.go`).
   - `sessionSource.GetTableRowCount` 논리 DB 해석, `sys.columns`/`sys.parameters` SQL Server 타입 ID 및 `object_id` 결정론적 정렬 (`mssql.go`, `mssql_single.go`), `listTargetTables` 필터 시 실제 `pg_class` OID 유지 (`pg.go`).
2. **Auth 라이브 포인터 레이스 및 TDS/PGWire 잔여 이슈**
   - `AuthService.GetLogin`/`Authenticate`/`ValidateToken`/`GetUserByID` 값 복사본 반환 및 `tds.Server.devMode` 뮤텍스 보호.
   - `WireColMeta` 스키마 변경 무효화, `writeTdsTextColumn`/`BuildError`/`BuildInfo` `uint16` 상한 보호, `readRPCValue` 128-bit `DECIMAL` / `TIME(n)` 디코드, `pgwire` `OID`/`OID[]` 바이너리 인코딩, `PGSQLSTATE`/`MSSQL` 에러 코드 매핑 세분화(`22003`, `22P02`, `26000`, `34000`, `42501`, `229`, `208`).

---

## 5. 검증 기준 (완료 조건)

- 각 섹션 수정 시 전용 회귀 테스트(Red-Green TDD) 추가
- `go test -tags wiredtiger -race -count=1 ./...` 및 `go test -tags wiredtiger -p 2 ./...` 100% PASS
- `golangci-lint run --new-from-rev=HEAD ./...` 0 issues
- `speckit-oracle` PG16 / SQL Server 10분 차등 퍼징 게이트 통과 확인
