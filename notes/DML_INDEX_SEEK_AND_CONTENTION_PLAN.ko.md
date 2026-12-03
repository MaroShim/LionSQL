# DML Index Seek Fast-Path 및 기본 레이턴시·고경합 격차 해소 계획

- **작성일**: 2026-12-03
- **상태**: Phase 1 (방법 1) 구현 완료 (`8e3593f0`), Phase 2~3 분석 및 설계 수립
- **관련 커밋**: `8e3593f0` (`perf(engine): add PK and index seek fast-path for UPDATE/DELETE`)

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

## 3. Phase 2: 기본 연산 레이턴시 격차 해소 계획 (PG 640µs vs LionSQL 3.37~3.57ms)

엔진 코어(`427µs`)와 Wire 프로토콜 E2E(`3.37~3.57ms`) 사이의 ~3ms 오버헤드를 프로파일링하고 제거하는 단계입니다.

### 3.1 주요 타겟 병목 후보
1. **PGWire Extended Query `ExecuteFallback` 경로 제거**
   - 현재 `UPDATE ... RETURNING *` 등이 PGWire의 `ExecuteFallback` 경로를 타며 문자열 재치환(`$1` -> 리터럴), `ParseDMLCommand` 재파싱, `proc.ParseExpr` AST 생성을 매 실행마다 반복하고 있는지 점검합니다.
2. **DML Prepared Plan / Parsed Template 캐싱**
   - `Coordinator`의 `PrepareSelectPlan`과 유사하게, `UPDATE` / `DELETE`의 파싱 결과(`DMLCommand`), 대상 컬럼 매핑, `SET` 대입식 AST, `WHERE` PK/인덱스 바인딩 슬롯을 쿼리 템플릿 단위로 캐싱하여 반복 실행 시 zero-parse/zero-alloc에 가깝게 단축합니다.
3. **VDBE `UPDATE / DELETE ... RETURNING` 직접 지원 (장기)**
   - `execUpdate`의 맵 할당(`record` 클론, `evalMap`, `outputRows []map[string]any`) 대신 VDBE 레지스터 기반 인플레이스 수정 및 `RETURNING` 레지스터 직송출을 지원하면 GC 압력과 할당 오버헤드를 크게 줄일 수 있습니다.

### 3.2 검증 목표
- `pprof` (CPU / Alloc) 기반으로 PGWire 및 TDS 단일 `UPDATE ... RETURNING` 왕복 비용을 분해 측정.
- 무경합 단일 `UPDATE ... RETURNING` E2E P50을 `3.4ms` -> `1.0ms` 이하로 단축.

---

## 4. Phase 3: 고경합 동시성 충돌 격차 해소 계획 (Optimistic Retry vs Tuple Queue)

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
