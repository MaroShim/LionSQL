# Architecture Plan: LionSQL 핵심 5대 영역 심층 코드 레벨 감사 (Deep Systems Audit)

> **문서 식별자**: `CORE_5_AREAS_DEEP_AUDIT_PLAN.ko.md`  
> **최초 작성일**: 2026-11-27  
> **최종 갱신일**: 2026-11-27 (Dual-AI 2중 감사 프로토콜 및 전수 TDD Red-Green 원칙 반영)  
> **상태**: 승인 및 실행 등록 (Approved & In-Progress)  
> **연계 규정**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:PipelineVerification]`, `[RULE:DeterministicTesting]`, `[RULE:LockHierarchy]`, `[RULE:HandleHygiene]`, `[RULE:DoubleCloseSafety]`, `[RULE:CleanTeardown]`, `[RULE:DefensiveIndexing]`, `[RULE:ExplicitError]`, `[RULE:StyleIntegrity]`

---

## 1. 개요 및 배경 (Audit Rationale)

LionSQL은 Pratt/ANTLR4 이중 파서, Volcano 바이트코드 VM, 바인더 및 정적 시맨틱 유효성 검사기(Validator)의 구축을 통해 쿼리 컴파일 및 최적화 계층의 안정성을 상당 부분 확보하였습니다.

그러나 외부 LLM(ChatGPT 등)을 통한 정적 리뷰는 단일 파일 단위의 AST 유효성, 괄호 검사, null/nil 예외 처리에 집중되는 본질적 한계를 가집니다. 실제 프로덕션 OLTP 환경에서 데이터 무결성을 파괴하거나 프로세스를 중단시키는 치명적 결함은 **런타임 동시성(Race Condition), 물리 스토리지 B-Tree 경계, 트랜잭션 롤백 복원력, 비정상 소켓 단선 시 자원 누수**와 같은 시스템 심층 영역에 잠복합니다.

본 계획서는 LionSQL의 원천 검증 기법(정적 불변식 추적, 카오스 결함 주입, 런타임 하네스 실측)을 100% 온전히 유지한 채, **Antigravity와 Claude의 Dual-AI 2중 적대적 감사 프로토콜**을 추가 결합하고, **발견된 모든 결함에 대해 엄격한 TDD Red-Green 사이클로 완치**하는 통합 감사 및 치료 프레임워크를 규정합니다.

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

## 3. 다차원 검증 기법 (4대 감사 축 통합)

본 감사는 원래 계획된 3대 물리 검증 기법에 **Dual-AI 적대적 2중 교차 검증**을 필수 축으로 추가하여 4대 축으로 통합 실행합니다:

| 검증 축 | 기법 및 도구 | 주요 실행 내용 |
| :--- | :--- | :--- |
| **축 1: 정적 불변식 추적** | 코드 전수 분석, AST/콜그래프 추적 | 락 획득 순서 DAG, `defer Close()` 누락, 미보호 슬라이스 인덱싱 전수 정적 추적 |
| **축 2: 적대적 결함 주입** | 소켓/스택 카오스 인젝션, 퍼징 | TCP RST 강제 단선, TDS 변조 패킷, 경계 이탈 인덱스 키, 미스필 유발 조기 중단 |
| **축 3: 동적 하네스 실측** | `cmd/crashtest`, `go test -race`, `cmd/spec_fuzz`, `cmd/soaktest` | 프로세스 `kill -9` 후 B-Tree/WAL 복구 실측, 고동시성 레이스 검출, NoREC/TLP 오라클 검증, FD/고루틴 누수 계측 |
| **축 4: Dual-AI 2중 적대적 감사 (Antigravity × Claude 동시 교차 분석)** | 단일 세션 내 Antigravity 스타일(내부 아키텍처/불변식 정합성)과 Claude 스타일(적대적 침투/에지 케이스/동시성 공격)을 2중 병렬로 동시 실행하여 교차 대조 |
| **축 5: 전수 TDD Red-Green 완치** | 발견된 모든 결함에 대해 실패 테스트(Red) 우선 구현 ➔ 최소 패치(Green) ➔ Race Sweep ➔ 3-Stage Pipeline Commit |

---

## 4. 발견 결함 전수 TDD Red-Green 완치 원칙 (Strict Red-Green Invariant)

감사 과정에서 발굴된 모든 결함(P0, P1, P2)은 예외 없이 **엄격한 TDD Red-Green 4단계 사이클**로 완치하며, 프로덕션 코드를 임의로 먼저 수정하는 행위는 엄격히 금지됩니다:

1. **Step 1: Red Test 작성 (결함 100% 재현 테스트 우선 구현)**
   - 프로덕션 코드를 단 한 줄도 건드리지 않은 상태에서, 발굴된 취약점이나 엣지 케이스를 정확하게 트리거하여 실패(`t.Fatalf`, 패닉, 타임아웃, 리소스 누수)하는 단위 테스트를 먼저 작성합니다.
   - 테스트 위치: 해당 패키지의 `*_test.go` 또는 `test/spec_defects/spec_defect_<Topic>_test.go`.
   - 실행: `go test` 실행 시 명확하게 실패(Red)하는 것을 실측 확인.
2. **Step 2: Green Remediation (최소 단위 무결성 코드 패치)**
   - 실패하는 테스트를 통과시키기 위한 최소한의 프로덕션 코드 수정을 수행합니다 (`[RULE:RadicalKISS]`).
   - 불필요한 레이어나 임시방편 플래그를 추가하지 않고, 표준 라이브러리와 기존 도메인 유틸리티(`pkg/sqlutil`, `pkg/storage`)의 계약에 맞게 간결하게 패치합니다.
3. **Step 3: No-Regression & Race Sweep (회귀 방지 및 데이터 레이스 전수 검증)**
   - 수정한 패키지뿐만 아니라 영향받는 전체 패키지에 대해 `go test -v -race ./...`를 실행하여 기존 1,289개 오라클 스위트 및 회귀 테스트 100% PASS와 데이터 레이스 0건을 확인합니다 (`[RULE:DeterministicTesting]`).
4. **Step 4: 3-Stage Pipeline Commit (`[RULE:PipelineVerification]`)**
   - 1) Build: `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - 2) Test: `go test -v -race ./...`
   - 3) Commit: Conventional Commits 형식 준수, 장식용 이모지 전면 배제 (`[RULE:StyleIntegrity]`).

---

## 5. 로드맵 및 태스크 등록

본 계획서의 5대 핵심 영역은 LionSQL 공식 스프린트 DB(`.sprint.db`) 및 `TASKS.md`에 다음 식별자로 등록되어 추적 관리됩니다:
- `AUDIT-TX-SAVEPOINT-ROLLBACK-INTEGRITY-1` (Priority 1, Milestone v1.0-GA)
- `AUDIT-STORAGE-INDEX-MULTIPLEXING-BOUNDARY-1` (Priority 1, Milestone v1.0-GA)
- `AUDIT-EXECUTION-VOLCANO-SPILL-RESOURCE-LEAK-1` (Priority 1, Milestone v1.0-GA)
- `AUDIT-WIRE-PROTOCOL-DISCONNECT-AND-STREAMING-1` (Priority 1, Milestone v1.0-GA)
- `AUDIT-CATALOG-DDL-DML-LOCK-HIERARCHY-DEADLOCK-1` (Priority 1, Milestone v1.0-GA)

---

## 6. 영역별 감사 결과 및 완치 내역 (Audit Execution & Remediation Log)

### 영역 1: 트랜잭션 수명주기 및 세이브포인트 부분 롤백 (`AUDIT-TX-SAVEPOINT-ROLLBACK-INTEGRITY-1`) [완료]
- **TX-001 (P0)**: `ClientSession.BeginTx` 호출 시 기존 트랜잭션이 활성화된 상태에서 새 트랜잭션을 덮어쓰며 고아 트랜잭션 및 메모리/엔진 락 누수 발생.
  - **해결**: 활성 트랜잭션 존재 시 즉시 명시적 에러(`ErrTransactionAlreadyActive`) 반환 및 Fail-Closed 차단.
- **TX-002 (P0)**: 세이브포인트 부분 롤백 시 선행 DDL 변경 복구 액션이 역순 트리밍되지 않고 커밋 큐에 잔존하여 트랜잭션 원자성 파괴.
  - **해결**: 세이브포인트 롤백 시 해당 세이브포인트 이후 등록된 `RollbackActions` 및 `DeferredActions`를 정확하게 스택 역순으로 정밀 트리밍.
- **TX-003 (P1)**: 세션 종료(`CloseSession`) 시 트랜잭션 롤백 과정에서 발생하는 스토리지 에러 무시.
  - **해결**: `errors.Join`을 통해 세션 정리 중 발생한 모든 롤백 에러를 상위로 전파.

### 영역 2: 보조 인덱스 다중화 경계 및 V2 코덱 (`AUDIT-STORAGE-INDEX-MULTIPLEXING-BOUNDARY-1`) [완료]
- **SEC-IDX-001 / SEC-IDX-002 (P0)**: `IndexScanDesc`에서 상한키(`highKey`)가 지정되었을 때, WiredTiger 커서 탐색 키(`searchKey`)가 `prefix + highKey`로만 설정되어 `\x00 + pk` 접미사를 가진 고유/비고유 레코드 및 `NULL` 레코드가 바이트 콜레이션 상 탐색 범위를 벗어나 누락되는 결함.
  - **해결**: 상한키 바운더리를 `prefix + highKey + "\x01"`로 확장하여 동일 인덱스 키를 공유하는 모든 PK 접미사 및 NULL 엔트리를 완벽하게 포괄.

### 영역 3: 볼케이노 조기 종료 및 디스크 스필 리소스 정리 (`AUDIT-EXECUTION-VOLCANO-SPILL-RESOURCE-LEAK-1`) [완료]
- **VOLC-001 (P1)**: `SortIterator.Close()` 중복 호출 시 임시 파일 더블 클로즈 및 패닉 위험.
  - **해결**: `sync.Once` 기반 멱등 클린업 적용 (`[RULE:DoubleCloseSafety]`).
- **VOLC-002 (P0)**: `SortIterator`, `HashJoinIterator`, `MergeJoinIterator`가 `EarlyAbortable` 인터페이스를 구현하지 않아 `LIMIT` 조기 종료 시 디스크 스필 임시 파일 및 하위 워커 고루틴 누수.
  - **해결**: `EarlyAbort()` 메서드 구현 및 `EarlyAbortable` 인터페이스 충족, 임시 파일 즉시 제거 및 채널 닫기 연동.
- **VOLC-003 / VOLC-004 (P1)**: 조인 이터레이터 및 스필 런 생성 시 파일 디스크립터 Close 에러 침묵(`_ =`).
  - **해결**: `errors.Join` 및 명시적 에러 로깅/전파 적용 (`[RULE:ExplicitError]`, `[RULE:HandleHygiene]`).

### 영역 4: 와이어 프로토콜 비정상 단선 및 스트리밍 견고성 (`AUDIT-WIRE-PROTOCOL-DISCONNECT-AND-STREAMING-1`) [완료]
- **WIRE-001 (P0)**: TDS 프로토콜(`:1433`) 롱러닝 쿼리 실행 중 클라이언트 소켓이 비정상 단선(`FIN`/`RST`)될 때, `runQueryWithAttention`이 `<-errChan`을 소비하고 `nil`을 반환하여 상위 `handleConnection` 메시지 루프가 패킷 리더에서 영구 블로킹되고 커넥션 고루틴, 세션, 열린 트랜잭션이 영구 누수되는 P0 결함.
  - **해결**: `runQueryWithAttention`이 소켓 단선 여부를 명시적 불리언 플래그로 반환하고 `handleConnection`이 즉시 루프를 탈출하여 연결을 정상 종료하도록 패치.
- **WIRE-002 (P1)**: PostgreSQL 프로토콜(`:5433`) 대용량 행 스트리밍 도중 클라이언트 단선 시 `writePgDataRows` 에러가 무시되어 죽은 소켓에 수만 번 헛돌며 CPU를 낭비하는 결함.
  - **해결**: 행 쓰기 실패 시 즉시 루프 탈출 및 에러 반환.

### 영역 5: 카탈로그 DDL/DML 동시성 및 잠금 계층 데드락 방지 (`AUDIT-CATALOG-DDL-DML-LOCK-HIERARCHY-DEADLOCK-1`) [완료]
- **CAT-001 (P0)**: 트랜잭션 내에서 `ALTER VIEW` 또는 `CREATE OR REPLACE VIEW` 실행 후 `ROLLBACK` 시, `recordDDLRestoreDroppedView`가 `CreateView`를 호출하여 `ErrViewExists` 에러가 발생하고 에러가 무시되어 이전 뷰가 복구되지 않고 변조된 상태로 잔존하는 트랜잭션 원자성 파괴 결함.
  - **해결**: `CreateOrReplaceView` 메서드를 `error` 반환형으로 개편하고, 롤백 액션에서 `CreateOrReplaceView`를 호출하여 이전 정의로 완벽 복구.
- **CAT-002 (P0)**: 트랜잭션 내에서 `DROP TABLE` 실행 시 테이블에 종속된 트리거들이 롤백 등록 없이 `s.catalog` 및 `s.executor`에서 영구 삭제되어, 테이블 롤백 시 트리거가 복구되지 않는 결함.
  - **해결**: `recordDDLRestoreDroppedTrigger`를 신설하여 트랜잭션 롤백 시 카탈로그 등록 및 바이트코드 재컴파일/실행기 재등록 자동 수행.
- **CAT-003 (P1)**: `CREATE SEQUENCE`로 생성된 시퀀스 객체가 `CatalogObjects` 영속화 대상에서 누락되어 엔진 재시작 시 시퀀스 메타데이터가 영구 소실되는 결함.
  - **해결**: `CatalogObjects`에 `Sequences` 필드 추가, `RegisterSequence`/`DropSequence` 호출 시 자동 디스크 영속화 동기화.
- **CAT-004 (P1)**: `memengine`에서 `ALTER TABLE` 실행과 `tx.Commit()`의 행 인코딩이 동시에 진행될 때 `td.Schema` 슬라이스 필드에 대한 무보호 동시 접근으로 인한 Data Race 검출.
  - **해결**: `ch.table` 직접 식별자 매핑 및 `td.snapshotSchemaAndLayout()` 불변 복사본 기반 인코딩 적용으로 100% 레이스-프리 달성.

