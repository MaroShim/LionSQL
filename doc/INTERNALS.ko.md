# LionSQL 내부 동작 원리 (`doc/INTERNALS.ko.md`)

> - **최초 작성일**: 2026-12-07
> - **엔진 기준**: v0.96.0+
> - **English**: [doc/INTERNALS.md](INTERNALS.md)
> - **연관 문서**: [아키텍처 명세](ARCHITECTURE.ko.md) | [물리 테이블 포맷](internal/PHYSICAL_TABLE_FORMAT.ko.md) | [사용자 매뉴얼](USER_MANUAL.ko.md) | [레퍼런스 매뉴얼](REFERENCE_MANUAL.ko.md)

이 문서는 LionSQL 데이터베이스 엔진의 내부 자료구조, 동시성 제어 프로토콜, VDBE 바이트코드 가상 머신, 비용 기반 최적화기, 와이어 프로토콜 프레이밍 및 크래시 복구 메커니즘을 다룹니다.

---

## 1. 스토리지 엔진 및 물리 데이터 레이아웃 (`pkg/storage`)

### 1.1. V2 정규 바이너리 튜플 코덱 (`Invariant 13`)

`memengine`과 `wiredtiger`에 저장되는 모든 레코드는 **4바이트 정렬 V2 바이너리 튜플 포맷**으로 인코딩됩니다:

```
+---------------+---------------+-------------------------------+
| Version (1B)  | Flags (1B)    | encodedCols (2B, uint16 LE)   |  <- 4바이트 헤더
+---------------+---------------+-------------------------------+
| NullBitmap (ceil(encodedCols / 8) bytes)                      |  <- 컬럼당 1비트
+---------------------------------------------------------------+
| Dense Non-Null Column Payloads (고정/가변 길이 순차 배치)     |
+---------------------------------------------------------------+
```

- **Fail-Fast 헤더 검증**: 첫 바이트가 `0x02`가 아닌 버퍼는 즉시 `ErrInvalidTupleHeader`로 거부합니다.
- **2계층 크기 방어벽**: 테이블당 최대 `1,024`개 컬럼(`storage.MaxColumnsPerTable`), 고정 길이 인라인 합계 상한 `8,060B`(`storage.MaxInlineRowSize`), 단일 논리 레코드 최대 `16MB`(`storage.MaxRowSize`)를 강제합니다.
- **Instant Tail DDL**:
  - `ADD COLUMN`은 물리적 테이블 재작성 없이 $O(1)$으로 확장되며, 기존 구버전 튜플(`encodedCols < schemaCols`)은 읽기 시 기본값 또는 `NULL`로 패딩됩니다.
  - `DROP COLUMN`은 끝단 컬럼에서 $O(1)$로 동작하며, 비어 있지 않은 테이블의 중간 컬럼 삭제는 온라인 가용성을 위해 Fail-Closed(`ErrDropColumnNotTail`)로 차단하고 Copy-and-Switch 패턴을 사용합니다.

### 1.2. WiredTiger MVCC 엔진 (`pkg/storage/wiredtiger`)

- **락프리 B+Tree & Hazard Pointer**: 스냅샷 격리(`isolation=snapshot`) 하에서 2PL 공유 읽기 락 없이 B+Tree를 순회합니다.
- **Zero-`transaction_sync` 불변식 (`Invariant 10`)**: `wiredtiger_open` 설정에서 `transaction_sync`를 영구 금지하여 WiredTiger의 글로벌 C 커밋 뮤텍스 병목을 원천 제거합니다. 내구성은 연속 WAL(`log=(enabled=true)`), 그룹 커밋, 1초 주기 백그라운드 로그 플러시로 보장합니다.
- **64-샤드 `activeWriters` 충돌 가드**: `memengine`과 동일한 즉시 쓰기 충돌 감지(`ErrSerializationFailure`) 패리티를 제공합니다.
- **단일 파일 보조 인덱스 다중화 (`Invariant 15`)**: 테이블당 모든 보조 인덱스를 `_idx_<Table>.wt` 파일 하나에 `<lower(IndexName)>\x00` 접두사로 다중화하며, `WT_ITEM` 바이너리 포맷과 순서 보존 단조 인코딩(`EncodeIndexKeyPart`)으로 C NUL(`\0`) 절단 버그를 차단합니다.

### 1.3. In-Memory OCC 엔진 (`pkg/storage/memengine`)

- **행 단위 OCC 버저닝**: 레코드별 단조 증가 `Version uint64`를 유지하며 쓰기-쓰기 충돌 시 즉시 `ErrWriteConflict`로 롤백합니다.
- **256-샤드 분할 및 하이브리드 영속성**: 샤드 분할로 락 경합을 분산하고, 주기적 MessagePack 스냅샷(`tables.mpk`)과 Append-Only File(`wal.aof`)을 결합해 `FsyncEverySec`, `FsyncAlways`, `FsyncNone` 정책을 지원합니다.

---

## 2. 동시성 제어 및 핫스팟 직렬화 (`pkg/storage/row_lock_queue.go`)

고경합 OLTP(예: TPC-C에서 100개 워커가 10개 `warehouse` 행을 동시 갱신)에서는 순수 낙관적 동시성 제어(OCC/MVCC)만 사용하면 트랜잭션 전체 롤백이 반복됩니다. LionSQL은 **Passive Striped FIFO `RowLockQueue` + Stripe Contention Heatmap**으로 이를 해결합니다:

```
초회 진입 (Cold) ────► HasActiveOrHot() / AcquireProactive()
                              │
         [activeLocks == 0 && lastHotNano == 0] ──► 즉시 0-alloc 반환 (Lock-Free)
                              │
         [now >= lastHotNano] ──► CAS로 lastHotNano = 0 리셋 후 반환 (Lock-Free)
                              │
         [activeLocks > 0 || stripe.hotUntilNano > now]
                              ▼
                    FIFO 스트라이프 큐 (16,384개 FNV-1a 스트라이프)
                              │
쓰기 충돌 발생 ──────► Acquire()가 stripe.hotUntilNano = now + 200ms 마킹
                              │
                              ▼
                    Zero-sleep spin/yield 재시도 (runtime.Gosched, ShouldExtendRetry)
```

1. **콜드 경로 제로 오버헤드**: `AcquireIfContended`는 `activeLocks`와 `lastHotNano` 두 원자적 값만 읽고, 최근 경합이 없으면 뮤텍스나 힙 할당 없이 즉시 통과합니다.
2. **히트맵 기반 선제 직렬화**: 충돌 후 `Acquire`가 호출되면 해당 스트라이프(`FNV-1a(table, pk) & 16383`)를 `DefaultRowLockHotTTL`(`200ms`) 동안 hot으로 마킹합니다. 직후 진입하는 워커들은 트랜잭션을 돌렸다가 롤백하기 전에 `AcquireIfContended` 단계에서 선제적으로 FIFO 큐에 줄을 섭니다.
3. **유계 대기 및 취소**: 대기자 구조체는 `sync.Pool`로 재활용되며 `DefaultRowLockTimeout`(`500ms`) 및 `context.Context` 취소를 준수합니다.

---

## 3. 2-Tier 파서 & VDBE 바이트코드 가상 머신 (`pkg/proc`, `pkg/proc/runtime`)

### 3.1. 이중 파서 아키텍처 (`Invariant 1`)

- **Tier 1 (Pratt 재귀 하강 패스트패스)**: `pkg/proc/lexer.go`와 `parser.go`가 표준 DDL/DML, 제어문(`IF`, `WHILE`, `TRY...CATCH`), 트랜잭션을 제로 할당·서브마이크로초로 파싱합니다.
- **Tier 2 (ANTLR4 풀 문법 폴백)**: `WITH RECOMPILE` 등 복잡한 방언 구문에서 `ProcedureFallbackParser` SPI를 통해 자동 폴백합니다.

### 3.2. VDBE 바이트코드 VM & `PlanCache`

- **사전 컴파일 `*proc.Program`**: SQL 배치와 저장 프로시저를 레지스터 기반 바이트코드(`OpLoadConst`, `OpEvalExpr`, `OpUpdateWhere`, `OpCallProc` 등)로 컴파일해 `PlanCache`에 캐싱합니다.
- **`sync.Pool` 레지스터 재활용**: `VMFrame` 및 레지스터 슬라이스를 풀링해 고동시성 프로시저 실행 시 GC 압력을 최소화합니다.
- **컴파일 타임 `RetrySafe` 분석**: 명시적 트랜잭션 제어(`OpTxBegin`/`OpTxCommit`), 동적 SQL, `OpPrint`가 없는 순수 앰비언트 프로그램만 자동 충돌 재시도 대상으로 마킹합니다.

---

## 4. 비용 기반 최적화기(CBO) & Volcano 실행기 (`pkg/planner`, `pkg/cbo`, `pkg/execution`)

- **플래너 바인더 & 타입 전파**: `pkg/planner/binder.go`가 컬럼 참조와 식의 반환 타입(`storage.DataType`)을 해석하며, `PreparedPlan`과 `engine.QueryResult.ColumnTypes`를 통해 와이어 레이어까지 타입 메타데이터를 전달합니다.
- **CBO 통계**: 64-버킷 등높이(Equi-Height) 히스토그램과 Selinger DP 기반 다중 조인 순서 최적화를 수행합니다.
- **패스트패스 우회**: 단일 PK 등치 조회(`PlanTierPointLookup`)는 Volcano 반복자 트리를 생략하고 `ExecutePointLookup`에서 스토리지 세션을 직접 조회합니다.
- **통합 Collation 비교기 주입**: `SortIterator`와 `WindowIterator`는 `SetSessionVars` 시점에 `ValueComparator`(`NewValueComparator`)를 1회 결정해 바인딩하므로, 정렬·집계 핫 루프에서 매 행 방언 분기 조회를 반복하지 않습니다.
- **메모리 거버너 & 회로 차단기**: `work_mem`(기본 `64MB`) 초과 시 외부 병합 정렬 디스크 스필을 수행하며, 물리 RAM 65% 상한 및 75µs 회로 차단기로 OOM을 방지합니다.

---

## 5. 멀티 와이어 프로토콜 내부 (`pkg/wire`, `pkg/wire/tds`)

### 5.1. 수퍼셋 SQL 방언 모델 (`PG ∪ T-SQL`)

`:5433`(PGWire)과 `:1433`(TDS) 모두 단일 파서·실행 엔진 위에서 동작하며, 상호 충돌 없는 방언 문법(`LIMIT`, `ILIKE`, `||`, `::type`, `JSONB`, `TOP`, `ISNULL()`, `EXEC`, `TRY...CATCH`)을 프로토콜과 무관하게 허용합니다. 동일 문법에 대해 두 방언이 양립 불가능한 의미를 정의한 **4가지 경우에만** 프로토콜별로 분기합니다:

1. `^` 연산자: 거듭제곱(`PGWire`) vs 비트 XOR(`TDS`)
2. 문자열 Collation/Padding: `CS / NO PAD`(`PGWire`) vs `CI / PAD SPACE`(`TDS`)
3. `ORDER BY` 기본 `NULL` 정렬: `ASC NULLS LAST`(`PGWire`) vs `ASC NULLS FIRST`(`TDS`)
4. 트랜잭션 오류 중단 정책: `25P02` 상태 전이(`PGWire`) vs 문장 단위/`XACT_ABORT`(`TDS`)

엔진 기본값은 `sqlserver`이며 기동 시 `-dialect-preference` / `-dialect` 또는 `LIONSQL_DIALECT_PREFERENCE`로 변경할 수 있습니다. `:5433`은 핸드셰이크 시 `postgres`를 자동 바인딩하며, 모든 세션에서 `SHOW dialect;` 및 `SET DIALECT = 'postgres' | 'tsql'`로 동적 전환할 수 있습니다. 세부 방언 경계 및 분기 규칙은 [internal/PROTOCOL_EMULATION_BOUNDARIES.ko.md](internal/PROTOCOL_EMULATION_BOUNDARIES.ko.md) (4.2절)를 참고하십시오.

### 5.2. PGWire v3 버퍼링 & 메타데이터 해석

- **32KB `bufio` 배치 프레이밍 (`pgWireConn`)**: `net.Conn`을 32KB `bufio.Reader`/`bufio.Writer`로 래핑해 `Bind + Describe + Execute + Sync` 파이프라인을 단일 `read()`와 단일 `Flush()`로 처리합니다(`COPY IN` 등 읽기 대기 전에는 자동 플러시).
- **컬럼 OID 해석 (`resolveColumnOIDsWithTypes`)**: `QueryResult.ColumnTypes` / `PreparedPlan.ColumnTypes`가 있으면 즉시 `typeToPgOID`로 매핑하고, 없을 때만 `inferExprPgOID`(`SUM`/`MIN`/`MAX`/`ABS` 재귀 추론 및 `CASE WHEN` 브랜치 우선순위 포함)로 폴백합니다.

### 5.3. TDS 7.x/8.0 스트림 & Windows 호스트 패리티 (`Invariant 11`)

- 8바이트 공통 헤더와 `bytes.Buffer` 기반 토큰(`COLMETADATA`, `NBCROW`, `ENVCHANGE`, `DONEPROC`) 조립을 사용합니다.
- `sys.dm_os_host_info` 및 SSMS 환경 배치는 실제 실행 OS와 무관하게 항상 `"Windows"`(`10.0`)를 반환해 SSMS/SMO 호환성을 유지합니다.

---

## 6. 내구성, Fail-Closed WAL 복구 및 검증 게이트

- **Zero-Truncate WAL 복구 (`Invariant 9`)**: `wal.go`는 파일 중간 손상이나 OS I/O 에러(`EIO`)에서 절대 `Truncate()`를 호출하지 않으며, 물리적 파일 끝단의 불완전한 partial frame만 안전하게 정리합니다.
- **1-Writer Multi-Reader 복제**: Primary의 WAL LSN 스트림을 Read-Only Replica로 비동기/반동기 전송하여 분산 2PC 없이 읽기 확장성을 제공합니다.
- **차등 오라클 검증 (`cmd/speckit_oracle`)**: 실제 PostgreSQL 16 및 MS SQL Server와 DQL 대수적 동치 쌍, DML/트랜잭션 스냅샷, Prepared Statement 파라미터 바인딩(`NULL`, `DECIMAL`, `DATETIME`, `BYTEA`, UTF-8), DDL 스키마 진화(`FK CASCADE`, `UNIQUE`, `CHECK`), 방언 특화 버킷을 대조 검증합니다.
