# DML Index Seek Fast-Path 및 기본 레이턴시·고경합 격차 해소 계획

- **작성일**: 2026-12-03
- **상태**: Phase 1 (방법 1) 및 Phase 2 구현 완료 (`8e3593f0`, `61a27a97`), Phase 3는 Post-1.0 (`PERF-DML-EXPLICIT-TX-ROW-QUEUE-1`)으로 이관
- **관련 커밋**:
  - `8e3593f0` (`perf(engine): add PK and index seek fast-path for UPDATE/DELETE`)
  - `61a27a97` (`perf(engine,wire): add PreparedDMLPlan fast-path and coalesce PGWire DataRow flushes`)

---

## 1. 배경 및 문제 정의

### 1.1 `UPDATE / DELETE ... OUTPUT / RETURNING` 풀 스캔 병목 (해결 대상 - Phase 1)
- `Coordinator.execUpdate` 및 `Coordinator.execDelete` (`pkg/engine/sqlexec_dml.go`)는 `OUTPUT` 또는 `RETURNING` 절이 포함된 경우 VDBE DML fast-path(`execVBDEDML`)를 우회합니다.
- 기존에는 이 우회 경로가 `WHERE` 절의 PK/인덱스 조건 여부와 무관하게 무조건 `tx.Scan(tableName)`(풀 테이블 스캔)을 수행하여, 100행 규모 테이블에서도 건당 6~20ms의 지연이 발생했습니다.

### 1.2 Native PostgreSQL 16 대비 관찰된 2가지 성능 격차 (Phase 2~3 대상)
1. **기본 연산 레이턴시 격차 (무경합 단일 연산)**
   - Native PostgreSQL 16: P50 `640µs`
   - LionSQL (PGWire / TDS): P50 `3.37~3.57ms` (약 5배 높은 기본 왕복 비용)
   - 참고: 이번 Phase 1 테스트(`TestWiredTiger_UpdateReturning_PKSeek_5000Rows`)에서 엔진 내부(`Coordinator.ExecuteSessionSQL`) 기준 `BEGIN; UPDATE ... RETURNING *; COMMIT;` 왕복은 5,000행 WiredTiger 테이블에서도 평균 `427.4µs/tx`로 측정되었습니다. 따라서 `3.37~3.57ms`와의 차이는 주로 **Wire 프로토콜(Extended Query / `ExecuteFallback` / 파라미터 바인딩)** 및 **트랜잭션 내 매 호출 재파싱·플래닝 비용**에서 기인할 가능성이 높습니다.
2. **고경합 동시성 충돌 격차**
   - Native PostgreSQL 16: 비관적 튜플 락 큐(Tuple Lock Queue)로 충돌을 대기열에서 순차 소화하여 애플리케이션 에러/재시도 없이 처리.
   - LionSQL: WiredTiger MVCC 낙관적 동시성 제어(Invariant 3) 기반으로 동시 쓰기 충돌 시 `40001`(PGWire) / `1205`(TDS) 에러를 반환하며, 애플리케이션 레벨 롤백 및 지수 백오프 재시도 비용이 누적되어 4단계 E2E 처리량 격차가 확대됩니다.

---

## 2. Phase 1 (방법 1): DML PK / Index Seek Fast-Path [완료]

### 2.1 설계 원칙
- VDBE 우회(`!hasOutput && !hasSubquery`) 조건을 성급하게 해제하는 방식(방법 2) 대신, `execUpdate`와 `execDelete`가 직접 타는 스캔 경로에 **결정론적 PK / 보조 인덱스 Seek**를 도입하여 리스크를 최소화했습니다.
- `[RULE:ModularAbstraction]` 및 `[RULE:RadicalKISS]`에 따라 `openDMLScanCursor`를 단일 공용 헬퍼로 추출해 `execUpdate`와 `execDelete`가 공유합니다.

### 2.2 구현 상세
1. **PK 동등 조건 추출 (`pkg/planner/bounds.go`)**
   - `FindPKLookupValue(schema, whereClause)` 추가: 최상위 `OR`가 없는 절에서 단일 컬럼 PK에 대한 동등 조건(예: `WHERE item_id = 'bench_item_088' AND (quantity - reserved_quantity) >= 1`)을 추출해 해당 컬럼 타입의 `storage.Value`로 변환.
   - 복합 PK(`schema.IsCompositePK()`) 또는 비단일/OR 조건은 `false`를 반환하여 안전하게 다음 단계로 넘김.
2. **공용 커서 오픈 헬퍼 (`pkg/engine/sqlexec_dml.go`)**
   - `Coordinator.openDMLScanCursor(tx, schema, tableName, whereClause)` + `singleRecordCursor` 구현:
     - **1순위 (PK Point Seek)**: `planner.FindPKLookupValue` 매칭 시 `tx.Get(tableName, pkVal)` 호출 (`ErrKeyNotFound`는 빈 `singleRecordCursor` 반환).
     - **2순위 (Secondary / Unique Index Scan)**: `s.findIndexAndBounds(schema, whereClause)` 매칭 시 `tx.IndexScan(tableName, idx.Name, lowVal, highVal)` 호출.
     - **3순위 (Fallback)**: 매칭되는 인덱스가 없거나 `OR` 조건인 경우 기존과 동일하게 `tx.Scan(tableName)` 수행.
   - 반환된 레코드에 대해서는 기존과 동일하게 `evaluateWhereConditionWithSubqueryErr`로 전체 `WHERE` 잔여 조건을 평가하므로 정합성 손실이 없습니다.

### 2.3 검증 결과
- `TestBounds_FindPKLookupValue` (`pkg/planner/bounds_test.go`): PASS
- `TestDML_IndexAndPKSeek_UpdateDeleteReturning` (`pkg/engine/dml_index_seek_test.go`): PASS (PK Seek, 잔여 조건 불만족, 미존재 키, 보조 인덱스 Seek, `OR` 폴백, `DELETE ... RETURNING`)
- `TestWiredTiger_UpdateReturning_PKSeek_5000Rows` (`pkg/engine/dml_index_seek_wt_test.go`): 5,000행 테이블에서 `BEGIN; UPDATE ... RETURNING *; COMMIT;` 100회 총 `42.74ms`, 평균 `427.4µs/tx`
- `go test -tags wiredtiger -race -count=1 ./pkg/planner ./pkg/engine ./pkg/wire`: 전량 PASS

---

## 3. Phase 2: 기본 연산 레이턴시 격차 해소 [완료]

엔진 코어(`427µs`)와 Wire 프로토콜 E2E(`3.37~3.57ms`) 사이의 오버헤드 및 할당량을 제거하기 위해 다음 4가지 최적화를 적용했습니다 (`61a27a97`).

### 3.1 구현 내역
1. **`PreparedDMLPlan` Fast-Path (`pkg/engine/prepared_dml.go`, `pkg/wire/server.go`)**
   - PGWire Extended Query(`Parse` 단계)에서 단일 테이블 `UPDATE ... SET ... WHERE ... RETURNING ...` 쿼리를 `PrepareDMLPlan`으로 한 번만 검증·파싱(`DMLCommand`, `SET` AST, `WHERE` AST, `$N` PK 파라미터 슬롯, `RETURNING` 컬럼 메타데이터)하여 `PreparedStatement.DMLPlan`에 캐싱합니다.
   - `Execute` 단계에서는 `substituteParams` 문자열 재치환과 재파싱·재검증을 건너뛰고 `ExecutePreparedDMLPlan`으로 직접 바인딩 실행(`tx.Get` PK 포인트 룩업 포함)합니다. 스키마 변경 시 `SchemaVersion` 불일치로 자동 무효화됩니다.
2. **단일 테이블 DML AST 검증 룩업 최적화 (`pkg/engine/dml_validator.go`)**
   - 서브쿼리가 없는 단일 테이블 DML에 대해 `ValidateDMLStatementAST`가 전체 카탈로그(`ListTables` + `ListViews` + 2N `getTable`)를 순회하던 경로를 제거하고, `dmlHead`로 추출한 대상 테이블 1건만 `s.getTable`로 조회합니다.
3. **`execUpdate` 중복 `TableScope` 할당 제거 (`pkg/engine/sqlexec_dml.go`)**
   - `execUpdate` 내부에서 `updateScope`와 동일하게 중복 생성하던 `deleteScope` 할당을 제거해 `updateScope`를 재사용합니다.
4. **PGWire `DataRow` + `CommandComplete` Flush 병합 (`pkg/wire/row_encode.go`)**
   - `writePgDataRows` 말미의 중복 `Flush()`를 제거해 `handleExecute`가 `DataRow`와 `CommandComplete`를 한 번의 `bw.Flush()`로 묶어 전송하도록 개선했습니다.

### 3.2 검증 및 벤치마크 결과
- `BenchmarkPGWire_UpdateReturning_PKSeek` (`pkg/wire/pgwire_update_returning_bench_test.go`, `pgx/v5` + WiredTiger TCP 왕복 `BEGIN; UPDATE ... RETURNING *; COMMIT;`):
  - 적용 전: `211,945 ns/op` (`211.9µs`), `74,608 B/op`, `526 allocs/op`
  - 적용 후: `136,160 ns/op` (`136.2µs`), `50,993 B/op`, `242 allocs/op` (레이턴시 **36% 단축**, 할당 횟수 **54% 감소**)
- `TestPreparedDMLPlan_UpdateReturningAndInvalidation` (`pkg/engine/prepared_dml_test.go`) 및 `go test -tags wiredtiger -race -count=1 ./pkg/planner ./pkg/engine ./pkg/wire ./pkg/api` 전량 PASS (`0` data races).

---

## 4. Phase 3: 고경합 동시성 충돌 격차 해소 [Post-1.0 이관 - `PERF-DML-EXPLICIT-TX-ROW-QUEUE-1`]

### 4.1 아키텍처 제약 (`GEMINI.md` Invariant 3 준수)
- LionSQL은 Heavy 2PL과 Lock Table을 영구 제외(Spec-Out)하고, Non-Blocking Read Committed & Snapshot Isolation(In-Memory OCC / WiredTiger MVCC)을 불변식으로 유지합니다.
- 따라서 엔진 전역에 PostgreSQL식 2PL 튜플 락 매니저를 도입하지 않고, **충돌 확률 감소 + 핫 키 적응형 직렬화**로 접근합니다.

### 4.2 검토 및 적용 전략
1. **Critical Section(트랜잭션 체류 시간) 단축 (최우선)**
   - Phase 1의 Index Seek과 Phase 2의 Prepared DML 캐싱으로 트랜잭션 체류 시간을 `3.5ms` -> `~0.5ms`로 줄이면, 동일 동시 워커 수에서 동시 중첩 확률 자체가 약 7분의 1로 감소합니다.
2. **기존 Passive FIFO Row Lock Queue(`[ARCH-SAME-ROW-LOCK-QUEUE-1]`)의 명시적 트랜잭션 확장**
   - 현재 `pkg/engine/sqlexec.go`의 `s.rowLockQueue` (`AcquireIfContended` / `Acquire` / `Release`)는 단독 Autocommit DML(`cs.Tx() == nil`)에서만 동작하고, 문장 종료 즉시 `Release`합니다.
   - 이를 `ReserveInventory` 같은 `BEGIN; UPDATE ... WHERE pk = ... RETURNING *; ...; COMMIT;` 패턴에도 활용할 수 있도록 다음 규칙으로 확장을 설계합니다:
     - **락 수명 연장**: `cs.Tx() != nil`인 경우 획득한 `storage.RowLockToken` 목록을 `ClientSession`(`cs`)에 보관하고, `COMMIT` 또는 `ROLLBACK`(및 세션 종료) 시점에 일괄 `Release`합니다.
     - **대기 후 최신 스냅샷 보장**: `BEGIN` 직후 첫 번째 단일 행 PK DML이 `AcquireIfContended`에서 대기한 경우(또는 첫 문장 충돌 시 롤백 후 `Acquire` 획득), 앞 트랜잭션 커밋 이후의 최신 스냅샷으로 트랜잭션을 시작해 `40001`/`1205` 충돌 없이 순차 소화합니다.
     - **안전 가드 및 적용 경계**:
       - `BEGIN` 이후 이미 앞선 쿼리(`SELECT` 등)가 실행되어 스냅샷이 고정되고 결과가 클라이언트에 반환된 경우에는 Snapshot Isolation 정합성(Lost Update 방지)상 서버가 임의로 재시작하지 않고 기존대로 `40001`/`1205`를 반환합니다.
       - 다중 키 락 순서 역전에 의한 데드락은 기존 `storage.DefaultRowLockTimeout` 및 `queryCtx.Done()` 타임아웃 가드로 차단합니다.
       - 비경합 키에 대해서는 `HasActiveLocks()` 및 첫 충돌 기반 passive 진입을 유지하여 무경합 오버헤드를 `0`에 가깝게 유지합니다.

### 4.3 Post-1.0 이관 사유 및 재검토 조건
- Phase 1 + Phase 2 적용으로 단일 `BEGIN; UPDATE ... RETURNING *; COMMIT;` 왕복 시간이 `136.2µs`까지 단축되어, 트랜잭션 체류 시간 감소만으로도 동시 충돌 빈도가 크게 줄어듭니다.
- 반면 명시적 `BEGIN ... COMMIT`에 락 큐를 확장하면 다음 4가지 성능 저하 리스크가 존재합니다:
  1. `UPDATE` 이후 후속 쿼리·네트워크 왕복·`COMMIT`까지 락 유지 시간(Hold Time)이 늘어나 처리량이 `1 / 트랜잭션 전체 체류 시간`으로 직렬화될 위험.
  2. 다중 키 역순 업데이트 데드락 시 Fail-Fast(`40001`/`1205`) 대신 `DefaultRowLockTimeout`까지 블로킹 대기 후 타임아웃 실패.
  3. 대기 전 이미 열린 스냅샷으로 인한 "큐 대기 + `WT_ROLLBACK` 재시도" 이중 비용 위험.
  4. 전역 `HasActiveLocks()` 활성화 시 비경합 키 DML로의 미세 오버헤드 전파.
- 따라서 1.0 이후(`Post-1.0`, 태스크 ID: `PERF-DML-EXPLICIT-TX-ROW-QUEUE-1`) Phase 1+2 기준 50-worker E2E 재측정 결과를 바탕으로 핫 키 충돌이 여전히 병목일 때만 옵트인/제한적 범위로 재검토합니다.
