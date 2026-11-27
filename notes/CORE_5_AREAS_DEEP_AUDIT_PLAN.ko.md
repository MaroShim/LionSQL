# Architecture Plan: LionSQL 핵심 5대 영역 심층 코드 레벨 감사 (Deep Systems Audit)

> **문서 식별자**: `CORE_5_AREAS_DEEP_AUDIT_PLAN.ko.md`  
> **최초 작성일**: 2026-11-27  
> **상태**: 승인 및 실행 등록 (Approved & In-Progress)  
> **연계 규정**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:LockHierarchy]`, `[RULE:HandleHygiene]`, `[RULE:DoubleCloseSafety]`, `[RULE:CleanTeardown]`, `[RULE:DefensiveIndexing]`, `[RULE:ExplicitError]`, `[RULE:StyleIntegrity]`

---

## 1. 개요 및 배경 (Audit Rationale)

LionSQL은 Pratt/ANTLR4 이중 파서, Volcano 바이트코드 VM, 바인더 및 정적 시맨틱 유효성 검사기(Validator)의 구축을 통해 쿼리 컴파일 및 최적화 계층의 안정성을 상당 부분 확보하였습니다.

그러나 외부 LLM(ChatGPT 등)을 통한 정적 리뷰는 단일 파일 단위의 AST 유효성, 괄호 검사, null/nil 예외 처리에 집중되는 본질적 한계를 가집니다. 실제 프로덕션 OLTP 환경에서 데이터 무결성을 파괴하거나 프로세스를 중단시키는 치명적 결함은 **런타임 동시성(Race Condition), 물리 스토리지 B-Tree 경계, 트랜잭션 롤백 복원력, 비정상 소켓 단선 시 자원 누수**와 같은 시스템 심층 영역에 잠복합니다.

본 계획서는 외부 도구에 의존하지 않고, LionSQL 엔지니어링 팀이 소스코드 레벨에서 직접 파고들어 전수 검증해야 할 **핵심 5대 고위험 시스템 영역**의 검토 체크리스트, 잠재 결함 패턴, 그리고 내장 하네스를 통한 검증 방법론을 정의합니다.

---

## 2. 핵심 5대 감사 영역 및 소스코드 점검 매트릭스

### 영역 1: 트랜잭션 수명주기 및 Savepoint 부분 롤백 무결성
- **태스크 ID**: `AUDIT-TX-SAVEPOINT-ROLLBACK-INTEGRITY-1`
- **도메인**: `Tx` / `Storage`
- **대상 소스코드**:
  - `pkg/tx/manager.go`: 클라이언트 세션별 트랜잭션 직렬화, 상태 전이(`StateIdle` -> `StateActive` -> `StateInError`), 스토리지 트랜잭션 수명 관리.
  - `pkg/tx/savepoint.go`: Savepoint 스택 관리, 부분 롤백 시점의 스냅샷 복원.
  - `pkg/tx/ddl_shadow.go`: DDL Undo 로그 추적 및 트랜잭션 실패 시 스키마 복원.
  - `pkg/storage/memengine/engine.go` & `pkg/storage/wiredtiger/wt_engine.go`: Private Workspace 롤백, 행 잠금 해제.
- **주요 점검 질문 및 위험 패턴**:
  1. **Savepoint 부분 롤백 시 보조 인덱스 큐 완전 복원**:
     - `SAVEPOINT s1` 설정 후 `UPDATE` 또는 `INSERT`로 보조 인덱스를 변조하고 `ROLLBACK TO s1`을 호출했을 때, 트랜잭션 프라이빗 인덱스 큐와 언도 레코드가 온전히 원복되는가? 롤백된 키가 잔존하여 유령 인덱스 엔트리가 남지 않는가?
  2. **클라이언트 비정상 단선/타임아웃 시 자원 해제 (`[RULE:CleanTeardown]`, `[RULE:DoubleCloseSafety]`)**:
     - 쿼리 실행 도중 네트워크 단선(`ECONNRESET`), 타임아웃(`context.DeadlineExceeded`), 또는 런타임 패닉 발생 시, `Manager.Lock()` 및 `ActiveStorageTx`가 고아(Orphan) 상태로 남지 않고 안전망에서 반드시 롤백 및 세션 풀로 환원되는가?
  3. **중첩 트랜잭션(`@@TRANCOUNT`)과 에러 상태 격리**:
     - 프로시저 실행 도중 발생한 에러가 상위 트랜잭션을 올바르게 `StateInError`(PGWire 'E' 상태)로 전환시키며, 무단으로 커밋을 시도할 때 Fail-Closed로 차단되는가?

---

### 영역 2: 보조 인덱스 멀티플렉싱 커서 경계 이탈 방어 및 V2 코덱 확장성
- **태스크 ID**: `AUDIT-STORAGE-INDEX-MULTIPLEXING-BOUNDARY-1`
- **도메인**: `Storage`
- **대상 소스코드**:
  - `pkg/storage/wiredtiger/wt_engine.go`: `IndexScan`, `IndexScanDesc`, `checkUniqueIndexesLocked`.
  - `pkg/storage/tuple.go`: 단일 정규 V2 바이너리 튜플 코덱 (`TupleCodecV2`), `EncodeRowToBuffer`, `DecodeRowInto`.
  - `pkg/storage/value_codec.go`: `EncodeIndexKeyPart` 단조 정렬 직렬화.
- **주요 점검 질문 및 위험 패턴**:
  1. **단일 B-Tree 파일 멀티플렉싱 하 커서 오버런 (Invariant 15)**:
     - 모든 보조 인덱스가 `table:_idx_<Table>` 단일 B-Tree 파일에 `<IndexName>\x00` 프리픽스로 공존하므로, 정방향 스캔(`IndexScan`) 및 역방향 스캔(`IndexScanDesc`) 시 프리픽스 경계를 벗어났을 때 즉시 `storage.ErrNotFound`로 중단하는가? (다음 인덱스 키로의 스필 오버 방어).
  2. **V2 코덱의 인스턴트 `ADD COLUMN` 디코딩 안전성 (`[RULE:DefensiveIndexing]`)**:
     - `ALTER TABLE ADD COLUMN` 수행 후, 디스크에 이미 기록된 구버전 튜플(`encodedCols < N`)을 읽을 때 고정 오프셋 및 가변 길이 슬라이싱에서 경계 초과 패닉 없이 Default 값/NULL 패딩이 완벽하게 동작하는가?
  3. **NULL 고유 인덱스(Unique Index) 다중 삽입 정합성**:
     - SQL Server 표준에 부합하게 복수의 NULL 값이 인덱스에 삽입될 때, 고유 제약조건 충돌을 발생시키지 않고 안전하게 처리되는가?

---

### 영역 3: 화산 실행 엔진 조기 종료 및 디스크 Spill 파일 리소스 누수
- **태스크 ID**: `AUDIT-EXECUTION-VOLCANO-SPILL-RESOURCE-LEAK-1`
- **도메인**: `Execution`
- **대상 소스코드**:
  - `pkg/execution/sort.go`: `SortIterator`, 외부 정렬(External Sort), K-Way Merge, 임시 런 파일 생성(`spillRun`).
  - `pkg/execution/join.go`: `HashJoinIterator`, 빌드/프로브 단계의 메모리 임계치 및 스필링.
  - `pkg/execution/iterator.go`, `filter.go`, `limit.go`: 화산 모델 Iterator 인터페이스 구현체.
- **주요 점검 질문 및 위험 패턴**:
  1. **`LIMIT` 또는 에러 조기 리턴 시 Spill 파일 디스크립터 누수 (`[RULE:HandleHygiene]`)**:
     - 대용량 데이터 정렬 중 메모리 초과로 `lionsql-sort-run-*.tmp` 파일들이 생성된 상태에서, 상위의 `LimitIterator(LIMIT 1)` 또는 중간 연산자 에러로 파이프라인이 조기 종료될 때, `Close()` 호출을 통해 열린 파일 핸들(`openFiles`)과 물리 임시 파일이 100% 삭제되는가?
  2. **`sync.Pool` 튜플 슬롯 재활용과 Use-After-Free 방어**:
     - `eval.go` 및 `chunk.go`에서 가비지 컬렉션 부하를 줄이기 위해 `sync.Pool`로 버퍼를 반환할 때, 상위 연산자나 호출자가 반환된 버퍼의 메모리를 계속 참조하고 있지 않은가?
  3. **다중 스필 런 병합 시 OS 파일 디스크립터 한도(`ulimit`) 초과 방어 (`[RULE:BoundedBuffers]`)**:
     - K-Way Merge 정렬 시 생성된 스필 런이 수백 개에 달할 때, 모든 파일을 한꺼번에 열어 OS FD를 소진하지 않고 다단계(Hierarchical) 병합을 수행하는가?

---

### 영역 4: TDS/PG 와이어 프로토콜 비정상 단선 복원력 및 대용량 스트리밍 안정성
- **태스크 ID**: `AUDIT-WIRE-PROTOCOL-DISCONNECT-AND-STREAMING-1`
- **도메인**: `Wire`
- **대상 소스코드**:
  - `pkg/wire/tds/server.go`, `pkg/wire/tds/listener.go`: TDS 7.x/8.0 패킷 파서, 연결 루프, 세션 핸들러.
  - `pkg/wire/server.go`: PostgreSQL v3 Wire 프로토콜 리스너 및 쿼리 디스패처.
- **주요 점검 질문 및 위험 패턴**:
  1. **대용량 SELECT 스트리밍 도중 Broken Pipe (`ECONNRESET`) 방어**:
     - 수십만 건의 결과를 네트워크로 플러시하던 도중 클라이언트(SSMS, DBeaver) 프로세스가 강제 종료되었을 때, 서버 측 쓰기 고루틴이 소켓 블로킹에 걸리지 않고 즉시 활성 트랜잭션을 롤백하고 정상 종료하는가?
  2. **TDS 패킷 헤더 길이 위조를 통한 OOM 공격 방어 (`[RULE:BoundedBuffers]`)**:
     - 클라이언트가 변조된 TDS 패킷 헤더(`Length`)를 보냈을 때, 무작위로 거대한 버퍼(`make([]byte, len)`)를 할당하여 메모리 고갈(OOM)을 유발하지 않도록 상한치(`storage.MaxRowSize = 16MB`)로 엄격하게 방어하는가?
  3. **Context 취소 신호 전파 (`[RULE:CooperativeAbort]`)**:
     - 소켓이 닫혔을 때 생성된 세션 `context.Context`가 쿼리 실행기(`execution`)로 즉시 전파되어, 백그라운드에서 불필요하게 스토리지 I/O를 수행하는 유령 고루틴이 남지 않는가?

---

### 영역 5: 온라인 DDL 및 DML 동시성 하 카탈로그 잠금 계층 데드락 방지
- **태스크 ID**: `AUDIT-CATALOG-DDL-DML-LOCK-HIERARCHY-DEADLOCK-1`
- **도메인**: `Catalog` / `Engine`
- **대상 소스코드**:
  - `pkg/catalog/catalog.go`: 카탈로그 메타데이터 RWMutex, 테이블/인덱스/스키마 레지스트리.
  - `pkg/engine/coordinator.go`: 쿼리 실행 코디네이터, DDL 및 DML 진입점.
  - `pkg/engine/sqlexec.go`, `sqlexec_ddl.go`: DDL 실행 루틴.
- **주요 점검 질문 및 위험 패턴**:
  1. **카탈로그 락과 테이블/행 락의 획득 순서 일관성 (`[RULE:LockHierarchy]`)**:
     - 모든 DDL/DML 경로에서 `Catalog Lock -> Table Lock -> Row Lock` 순서가 엄격히 유지되는가? 어떤 코드 경로라도 `Table Lock`을 쥔 채로 `Catalog Lock`을 역순으로 요청하여 상호 데드락이 발생하지 않는가?
  2. **카탈로그 쓰기 락 구간의 최소화 (Zero Heavy I/O under Lock)**:
     - DDL 수행 시 카탈로그 배타 락(`mu.Lock()`)을 쥔 상태에서 디스크 동기화(`fsync`), 긴 대기 I/O, 또는 네트워크 통신을 수행하지 않는가?
  3. **동시 DML 실행 중 온라인 DDL 스키마 불일치 방어**:
     - 긴 `SELECT` 트랜잭션이 테이블을 스캔하는 도중에 동시에 `ALTER TABLE ADD COLUMN`이 실행될 때, 스키마 포인터가 레이스 컨디션 없이 불변(Immutable Copy-on-Write)으로 안전하게 교체되는가?

---

## 3. 검증 방법론 및 하네스 도구 연계

본 5대 영역 감사는 단순 코드 리뷰(눈대중)에 그치지 않고, LionSQL 내장 테스트 하네스를 통해 물리적으로 검증합니다:

| 검증 도구 | 실행 명령어 | 대상 영역 | 검증 목적 |
| :--- | :--- | :--- | :--- |
| **Crash Test** | `go run ./cmd/crashtest` | 영역 1, 2 | 무작위 `kill -9` 후 WAL 및 WiredTiger B-Tree 무결성 검증 |
| **Race Detector** | `go test -v -race ./pkg/tx/... ./pkg/storage/... ./pkg/execution/...` | 영역 1, 2, 3, 5 | 고동시성 상황에서의 데이터 레이스 및 락 충돌 검증 |
| **Differential Fuzzing** | `go run ./cmd/spec_fuzz -oracle all -duration 30s` | 영역 2, 3 | NoREC / TLP / PQS / DualEngine을 통한 실행 엔진 의미론 일치성 검증 |
| **Soak Test** | `go run ./cmd/soaktest` | 영역 3, 4 | 장시간 고부하 환경에서의 고루틴/메모리/FD 리소스 누수 검증 |

---

## 4. 로드맵 및 태스크 등록

본 계획서의 5대 핵심 영역은 LionSQL 공식 스프린트 DB(`.sprint.db`) 및 `TASKS.md`에 다음 식별자로 등록되어 추적 관리됩니다:
- `AUDIT-TX-SAVEPOINT-ROLLBACK-INTEGRITY-1` (Priority 1, Milestone v1.0-GA)
- `AUDIT-STORAGE-INDEX-MULTIPLEXING-BOUNDARY-1` (Priority 1, Milestone v1.0-GA)
- `AUDIT-EXECUTION-VOLCANO-SPILL-RESOURCE-LEAK-1` (Priority 1, Milestone v1.0-GA)
- `AUDIT-WIRE-PROTOCOL-DISCONNECT-AND-STREAMING-1` (Priority 1, Milestone v1.0-GA)
- `AUDIT-CATALOG-DDL-DML-LOCK-HIERARCHY-DEADLOCK-1` (Priority 1, Milestone v1.0-GA)
