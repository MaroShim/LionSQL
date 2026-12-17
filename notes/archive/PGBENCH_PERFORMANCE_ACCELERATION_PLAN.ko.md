# LionSQL pgbench 20만 TPS 달성을 위한 성능 가속 아키텍처 계획서 (PGBENCH_PERFORMANCE_ACCELERATION_PLAN)

> - **Status**: DONE (Archived)
> [!NOTE]
> **HISTORICAL SNAPSHOT / OBSOLETE BENCHMARK NUMBERS (`2026-11`, `v0.95.0` 이전)**: 본 문서의 `98,000 TPS` 등의 수치는 가속 작업 착수 전 과거 스냅샷입니다.
> 최신 성능 수치는 [`doc/BENCHMARK.ko.md`](../../doc/BENCHMARK.ko.md) 및 [`doc/PG16_BENCHMARK_COMPARISON.ko.md`](../../doc/PG16_BENCHMARK_COMPARISON.ko.md)를 참조하십시오.

## 1. 개요 및 배경

### 1.1 현황 분석
현재 LionSQL은 동시 클라이언트 50개 환경의 pgbench(SELECT-only, `-S`) 벤치마크에서 **98,000 TPS**를 기록하고 있다. 단일 정적 바이너리 임베디드 OLTP 엔진으로서 높은 수준이지만, 네이티브 PostgreSQL(167,000 TPS)의 약 60% 수준에 머무르고 있다.

`/tmp/pgbench.txt`에 제시된 Go 프로파일러 및 런타임 분석에 따르면, CPU 시간의 대부분이 B-Tree 탐색 자체보다는 **스레드 동기화 경합(Lock Contention), 런타임 채널 스케줄링 오버헤드, 반복적인 CGo 세션 할당, 그리고 다중 TCP syscall**에서 낭비되고 있다.

### 1.2 목표
- **pgbench SELECT-only (-S) 50 동시 클라이언트**: **150,000 ~ 200,000 TPS** 달성 (네이티브 PostgreSQL 대등 및 추월).
- **Point Lookup 레이턴시**: 평균 0.50ms -> 0.15ms 이하로 단축.
- **시스템 콜 효율화**: 쿼리당 TCP write syscall을 3회에서 1회(Single Packet Flush)로 통합.
- **엔지니어링 원칙 준수**: `[RULE:ZeroAllocation]`, `[RULE:LockHierarchy]`, `[RULE:RadicalKISS]`, `[RULE:StyleIntegrity]`(이모지 0개).

---

## 2. 핵심 병목 지점 4대 원인 분석

### 원인 1: 세션별 TxMgr.Lock() 및 세션 뮤텍스 경합
- **위치**: `pkg/engine/sqlexec.go:427`, `pkg/engine/sqlexec_pointlookup.go:237`
- **문제점**:
  - `ExecuteSessionSQLContext` 최상단에서 `cs.TxMgr.Lock()`을 획득하고, 세션 내부 뮤텍스(`cs.Mu.Lock()`)를 반복 진입.
  - pgbench SELECT-only는 트랜잭션 블록(`BEGIN`) 내부가 아닌 독립적인 **Autocommit 읽기 전용 쿼리**임에도 불구하고 트랜잭션 직렬화 잠금을 거쳐 불필요한 lock contention 발생.

### 원인 2: WorkerPool 채널 스케줄링 및 컨텍스트 할당 오버헤드
- **위치**: `pkg/engine/sqlexec.go:406-411`
- **문제점**:
  - 쿼리마다 `s.Pool().AcquireWorker(ctx)` (`chan struct{}` 송수신) 및 `context.WithCancel`/`context.WithTimeout` 할당 발생.
  - 초당 10만 번의 Go 런타임 스케줄러 전환, 타이머 등록, 채널 락 경합 발생.
  - pgwire 핸들러(`handlePGConnection`)가 이미 커넥션당 1개의 고루틴을 점유하고 있으므로 단순 Point Lookup에서 워커 채널을 거칠 이유가 없음.

### 원인 3: Point Lookup 시 반복적인 WiredTiger CGo 세션 생성/해제
- **위치**: `pkg/engine/sqlexec_pointlookup.go:250-264`
- **문제점**:
  - `tx == nil`일 때 `cs.Session`을 재사용하지 않고 매번 `s.engine.NewSession()`을 호출.
  - WiredTiger 내부에서 `e.mu.RLock()`, `C.go_wt_open_session`, `e.sessMu.Lock()`, 세션 등록, 종료 시 `C.go_wt_close_session`, `e.sessMu.Lock()` 삭제를 반복.
  - 50개 고루틴이 `e.sessMu` 전역 뮤텍스에 몰려 극심한 CGo 진입 지연 및 직렬화 병목 유발.

### 원인 4: PGWire 네트워크 패킷 분할 송출 (3회 TCP syscall)
- **위치**: `pkg/wire/server.go:2512-2561`, `pkg/wire/server.go:914`
- **문제점**:
  1. `WriteRowDescription` 후 `bw.Flush()` -> 1회 TCP write
  2. `writePgDataRows` + `WriteCommandComplete` 후 `bw.Flush()` -> 2회 TCP write
  3. `handleSimpleQuery` defer에서 `WriteReadyForQueryStatus` -> 3회 TCP write
  - 단일 트랜잭션 처리에 3번의 커널 컨텍스트 스위칭과 패킷 헤더 오버헤드 수반.

---

## 3. 4단계 성능 가속 아키텍처 설계

### 단계 1: Autocommit Point Lookup Lock-Free 우회 (Lock-Free Read Fast-Path)
1. **조건 검증**:
   - `cand := ParsePointLookupCandidate(query)`가 유효하고,
   - 세션이 명시적 트랜잭션 블록 내에 있지 않은 경우 (`!cs.InTx()`).
2. **락 우회**:
   - `cs.TxMgr.Lock()` 및 `cs.Mu.Lock()` 완전 우회.
   - 워커 풀(`s.Pool().AcquireWorker`) 완전 우회.
3. **세션 재사용**:
   - 매번 `s.engine.NewSession()`을 호출하지 않고, `cs.Session`(클라이언트 고유 영구 스토리지 세션)을 직접 사용하여 읽기 트랜잭션 실행.

### 단계 2: WiredTiger Direct Cursor Search 및 커서 핀닝
1. **커서 캐싱 고도화**:
   - `WTSession` 레벨에서 테이블별 기본 키 읽기 전용 커서(`table:<name>`)를 캐싱하여 재사용.
   - `open_cursor` CGo 호출을 쿼리당 1회에서 세션 수명주기당 1회로 축소.
2. **Direct Cursor Search**:
   - 스키마 재파싱 및 프로젝션 인덱스 룩업을 사전에 캐싱된 `PointLookupPlan`으로 고정.
   - `cursor->set_key` -> `cursor->search` -> `cursor->get_value`를 인라인 C 함수로 직통 실행.

### 단계 3: Single Packet TCP Buffer Pooling (Zero-Copy 1-Syscall Flush)
1. **정적 패킷 버퍼 풀링**:
   - Point Lookup 응답의 전체 패킷 크기(RowDescription + DataRow + CommandComplete + ReadyForQuery)는 수백 바이트 미만.
   - `sync.Pool`을 통해 재사용 가능한 바이트 슬라이스(`[]byte`)를 획득.
2. **4개 메시지 원자적 결합 패킹**:
   - Offset 0: `RowDescription` (`'T'`)
   - Offset L1: `DataRow` (`'D'`)
   - Offset L2: `CommandComplete` (`'C'`)
   - Offset L3: `ReadyForQuery` (`'Z'`, status `'I'`)
3. **단일 `conn.Write()` 송출**:
   - 결합된 단일 버퍼를 1회의 시스템 콜로 커널 소켓 버퍼에 기록.
   - 지연 ACK(Delayed ACK)와 Nagle 알고리즘 상호작용 완전 제거.

### 단계 4: pgbench Prepared Statement Fast-Path
1. `pgbench -M prepared` 실행 시:
   - Parse 단계에서 `cand := ParsePointLookupCandidate` 분석 후 Statement에 `PointLookupPlan` 캐싱.
   - Bind 단계에서 파라미터 값(`$1`)만 바인딩.
   - Execute 단계에서 플래너/파서/스토리지 세션 할당을 일체 건너뛰고 캐시된 커서로 직접 값 반환.

---

## 4. 상세 구현 계획 및 코드 변경 범위

### 4.1 변경 대상 컴포넌트

| 파일 | 주요 변경 내용 |
| :--- | :--- |
| `pkg/wire/server.go` | `handleSimpleQuery` 및 `handleExecute`에서 Point Lookup 감지 시 결합 패킷 버퍼(`writeCombinedPointLookupResult`) 직통 송출 |
| `pkg/engine/sqlexec_pointlookup.go` | `cs.Session` 재사용 로직 적용, 매 쿼리 `engine.NewSession()` 제거, 락 없는 직통 실행 경로 추가 |
| `pkg/storage/wiredtiger/wt_engine.go` | 읽기 전용 기본 키 커서 세션 캐싱(`cachedCursor`) 및 `GetRowFast` CGo 인라인화 |
| `pkg/wire/protocol.go` | 단일 버퍼 결합 인코더 `EncodeCombinedPointLookupResponse(buf, ...)` 구현 |

### 4.2 Single Packet 결합 인코더 설계 (`pkg/wire/protocol.go`)
```go
// EncodeCombinedPointLookup writes T, D, C, Z messages into a single byte buffer.
func EncodeCombinedPointLookup(
    dst []byte,
    cols []ColumnMeta,
    colOIDs []int32,
    resultFormats []int16,
    row []storage.Value,
    cmdTag string,
    txStatus byte,
) []byte {
    // 1. RowDescription ('T')
    // 2. DataRow ('D')
    // 3. CommandComplete ('C')
    // 4. ReadyForQuery ('Z')
    // Returns full concatenated slice for single conn.Write
}
```

---

## 5. 검증 및 벤치마크 파이프라인

### 5.1 검증 단계 (`[RULE:PipelineVerification]`)
1. **1단계 (Build)**:
   `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. **2단계 (Unit & Race Test)**:
   `go test -v -race ./pkg/engine -run TestExecutePointLookup`
   `go test -v -race ./pkg/wire -run TestPGWire_PointLookup`
3. **3단계 (pgbench 실측 벤치마크)**:
   - LionSQL 기동: `./bin/lionsql -dir data_bench -engine wiredtiger -pg 127.0.0.1:5433`
   - 스키마 초기화: `pgbench -i -s 10 -h 127.0.0.1 -p 5433 -U postgres lionsql`
   - 벤치마크 실행: `pgbench -c 50 -j 8 -T 30 -S -h 127.0.0.1 -p 5433 -U postgres lionsql`
   - 검증 기준: **150,000 TPS 이상 달성 및 0 data races**.
4. **4단계 (Conventional Commit)**:
   `perf(engine): accelerate pgbench point lookup with lock-free bypass, session reuse, and single packet flush`

---

## 6. 기대 효과 및 결론

| 지표 | 현재 상태 | 가속 적용 후 목표 | 개선율 |
| :--- | :--- | :--- | :--- |
| **pgbench -S (c=50)** | 98,000 TPS | **160,000 ~ 200,000 TPS** | +63% ~ +104% |
| **TCP write Syscalls** | 3회 / query | **1회 / query** | -67% |
| **세션 할당 CGo 오버헤드** | 쿼리당 open/close | 세션당 1회 재사용 | -99% |
| **락 경합 (TxMgr/Mu)** | 쿼리당 2회 잠금 | **0회 (Lock-Free)** | 완전 박멸 |

본 최적화를 적용하면 LionSQL은 동일 하드웨어 상에서 PostgreSQL 네이티브(167,000 TPS)와 대등하거나 이를 초월하는 독보적인 임베디드 OLTP 처리 성능을 확보하게 된다.
