# LionSQL 성능 튜닝 및 벤치마크 가이드 (`doc/BENCHMARK.ko.md`)

> - **최초 작성일**: 2026-09-22
> - **최종 갱신일**: 2026-12-07
> - **엔진 릴리즈**: v0.96.0 (RowLockQueue Stripe Contention Heatmap 및 초저 Abort OLTP)
> - **English**: [doc/history/BENCHMARK_20261207.md](BENCHMARK_20261207.md)
> - **과거 기준선 아카이브**: [v0.92.0](BENCHMARK_20261124.ko.md) | [v0.90.0](BENCHMARK_20261031.md)

---

이 문서는 고동시성 OLTP 워크로드 환경에서 LionSQL의 벤치마크 방법론, 워크로드 프로파일, CLI 실행 인자, 실측 성능 데이터 및 튜닝 권장사항을 기술합니다.

> [!NOTE]
> **벤치마크 목적 및 유의사항**: 본 문서에 수록된 벤치마크 결과는 LionSQL 자체적인 버전 간의 성능 비교를 통해 엔진을 개선하기 위한 용도입니다. 타 데이터베이스 제품과의 성능 비교를 위한 용도로는 환경 및 조건이 엄밀하지 않으며 적합하지 않습니다.

---

## 1. 내장 벤치마크 아키텍처 (`cmd/bench`)

LionSQL은 대규모 금융 계좌 이체 트랜잭션(`TransferFunds` 저장 프로시저)을 병렬 고루틴 워커를 통해 실행하는 자체 고동시성 벤치마크 도구(`cmd/bench/main.go`)를 내장하고 있습니다.

```
                  +----------------------------------------------+
                  |         Benchmark Harness (cmd/bench)        |
                  +----------------------------------------------+
                                         │
                    ┌────────────────────┼────────────────────┐
                    ▼                    ▼                    ▼
             [Worker 1 (고루틴)]   [Worker 2] ...      [Worker N (고루틴)]
                    │                    │                    │
                    └────────────────────┼────────────────────┘
                                         │
                                         ▼
                  +----------------------------------------------+
                  |  Precompiled Plan Cache (바이트코드 프로그램)|
                  +----------------------------------------------+
                                         │
                                         ▼
                  +----------------------------------------------+
                  |    Ambient ACID Storage Transactions         |
                  |  - 송금자 잔액 조회                         |
                  |  - 잔액 충분 여부 검증                       |
                  |  - 송금자 차감 및 수취자 증액               |
                  |  - 트랜잭션 커밋                             |
                  +----------------------------------------------+
                                         │
                                         ▼
                  +----------------------------------------------+
                  | ACID 잔액 불변성 무결성 검증                 |
                  | 총 초기 자산 == 총 최종 자산                 |
                  +----------------------------------------------+
```

### 불변성 검증 (Invariant Verification)
벤치마크 완료 즉시, 테스트 하네스는 모든 계좌를 전수 감사하여 **시스템 전체 자산의 총합이 1센트의 오차도 없이 보존되는지**를 엄격히 검증합니다:
$$\sum \text{Initial Balances} \equiv \sum \text{Final Balances}$$
갱신 손실(Lost Update), 팬텀 쓰기(Phantom Write), 더티 리드(Dirty Read)가 단 1건이라도 발생하면 즉시 ACID 위반 에러로 실패 처리됩니다.

---

## 2. 벤치마크 하드웨어 및 시스템 환경

본 문서에 수록된 모든 검증 성능 지표, TPC-C tpmC, TPS 처리량, 지연시간 백분위수는 다음의 기본 개발 호스트에서 직접 측정 및 기록되었습니다.

| 하드웨어 / 시스템 구성 요소 | 사양 및 설정 |
|---|---|
| **시스템 호스트** | Apple iMac (24형, M1) |
| **프로세서 (CPU)** | Apple M1 (8코어: 4 고성능 코어 @ 3.20 GHz + 4 고효율 코어 @ 2.06 GHz) |
| **그래픽 (GPU)** | 8-코어 통합 Apple M1 GPU |
| **통합 메모리 (RAM)** | 16 GB 통합 메모리 (LPDDR4X, 68.25 GB/s 대역폭) |
| **내장 스토리지 (SSD)** | 500 GB Apple NVMe SSD (Apple APFS 파일시스템, 하드웨어 쓰기 캐싱) |
| **운영체제 (OS)** | macOS (Darwin ARM64) |
| **컴파일러 및 런타임** | Go 1.26+ (`GOOS=darwin`, `GOARCH=arm64`, WiredTiger Cgo 활성화) |

---

## 3. 벤치마크 실행 가이드

### 3.1. 벤치마크 바이너리 빌드

```bash
# WiredTiger Cgo 바인딩 포함 벤치마크 바이너리 빌드
go build -tags wiredtiger -buildvcs=false -o bin/bench ./cmd/bench

# Pure-Go 전용 벤치마크 바이너리 빌드
go build -buildvcs=false -o bin/bench ./cmd/bench
```

### 3.2. 명령줄 실행 플래그

| 플래그 | 기본값 | 설명 |
|---|---|---|
| `-engine` | `wiredtiger` | 스토리지 엔진 백엔드 (`wiredtiger` 또는 `memory`) |
| `-accounts` | `10000` | 초기 생성 계좌 수 |
| `-workers` | `100` | 동시 실행 클라이언트 고루틴 워커 수 |
| `-ops` | `50000` | 실행할 총 이체 트랜잭션 수 |
| `-dir` | `data/bench_wt` | WiredTiger 디스크 파일 저장 경로 |

### 3.3. 송금 SP 마이크로벤치마크 결과

```bash
# Pure-Go In-Memory OCC 엔진 벤치마크
./bin/bench -engine=memory -accounts=10000 -workers=100 -ops=50000

# WiredTiger MVCC 디스크 엔진 벤치마크
./bin/bench -engine=wiredtiger -accounts=10000 -workers=100 -ops=50000
```

#### 성능 비교 요약:

| 지표 | In-Memory OCC (Pure-Go) | WiredTiger (디스크 MVCC) |
|---|---|---|
| **총 소요 시간** | **294.70 ms** | 502.04 ms |
| **처리량 (TPS)** | **169,665.72 TPS** | **99,593.72 TPS** |
| **성공률** | **99.54%** (49,769 완료, 231 롤백) | 96.91% (48,457 완료, 1,543 롤백) |
| **중위 지연시간 (P50)** | **26.17 µs** | **37.54 µs** |
| **P90 지연시간** | **181.75 µs** | **3.74 ms** |
| **P95 지연시간** | **2.08 ms** | **6.22 ms** |
| **P99 지연시간** | **13.36 ms** | **11.06 ms** |
| **ACID 정합성 검증** | 100% 무결성 확인 | 100% 무결성 확인 |

```mermaid
xychart-beta
    title "금융 이체 SP 벤치마크 처리량 비교 (10,000 계좌, 100 워커)"
    x-axis ["In-Memory OCC", "WiredTiger MVCC"]
    y-axis "TPS (Transactions Per Second)" 0 --> 200000
    bar [169665, 99593]
```

---

## 3.4. 스토리지 엔진 커널 TPC-C 벤치마크 (`cmd/tpcc_kernel` / `bin/tpcc-kernel`)

> [!NOTE]
> **TPC-C 벤치마크 범위 및 공정 사용 안내문**  
> 본 섹션과 섹션 3.5에 기술된 워크로드는 공식 TPC-C 규격을 기반으로 모델링되었으며, TPC Benchmark 공정 사용 정책에 따른 공식 감사 인증 결과가 아닙니다. 섹션 3.4는 스토리지 계층 SPI 트랜잭션의 한계 성능을 측정하며, 섹션 3.5는 풀스택 T-SQL 바이트코드 가상 머신 실행을 평가합니다.

LionSQL은 9개 표준 관계형 테이블(`warehouse`, `district`, `customer`, `history`, `new_order`, `orders`, `order_line`, `item`, `stock`)과 표준 워크로드 믹스(45% New-Order, 43% Payment, 4% Order-Status, 4% Delivery, 4% Stock-Level)를 직접 실행하는 커널 TPC-C 벤치마크(`cmd/tpcc_kernel/main.go`)를 포함합니다.

```bash
# 스토리지 커널 벤치마크 바이너리 빌드
go build -tags wiredtiger -buildvcs=false -o bin/tpcc-kernel ./cmd/tpcc_kernel

# In-Memory OCC 엔진 TPC-C 실행
./bin/tpcc-kernel -engine=memory -warehouses=10 -workers=100 -duration=15s -max-retries=3

# WiredTiger 엔진 TPC-C 실행
./bin/tpcc-kernel -engine=wiredtiger -warehouses=10 -workers=100 -duration=15s -max-retries=3
```

#### 실측 엔지니어링 벤치마크 결과:

| 지표 | In-Memory OCC 엔진 (10 Wh, 100 Wrk, 15s) | WiredTiger 엔진 (디스크 MVCC: 10 Wh, 100 Wrk, 15s) |
|---|---|---|
| **tpmC** (New-Order / min) | **1,385,728.02 tpmC** | **1,621,964.16 tpmC** (+17.0%) |
| **전체 처리량** | **49,153.03 TPS** | **50,545.76 TPS** |
| **New-Order 성공률** | **90.23%** (346,468 커밋 / 383,985 시도) | **90.81%** (405,593 커밋 / 446,629 시도) |
| **Payment 커밋 건수** | **288,291 건** | **234,468 건** |
| **최종 어보트 비율 (종합)** | **13.61%** (116,119 어보트 / 853,491 시도) | **23.53%** (233,381 어보트 / 991,758 시도) |
| **New-Order 평균 / P95 지연시간** | **1.47 ms / 5.00 ms** | **1.31 ms / 5.48 ms** |
| **Payment 평균 / P95 지연시간** | **1.02 ms / 3.58 ms** | **2.12 ms / 6.75 ms** |
| **Order-Status 평균 / P95 지연시간** | **0.01 ms / 0.01 ms** | **0.03 ms / 0.02 ms** |
| **Stock-Level 평균 / P95 지연시간** | **0.31 ms / 1.24 ms** | **0.05 ms / 0.05 ms** |
| **Delivery 평균 / P95 지연시간** | **0.29 ms / 1.37 ms** | **0.07 ms / 0.09 ms** |

```mermaid
xychart-beta
    title "스토리지 커널 TPC-C Throughput 비교 (10 Wh, 100 워커)"
    x-axis ["In-Memory OCC", "WiredTiger MVCC"]
    y-axis "tpmC" 0 --> 1800000
    bar [1385728, 1621964]
```

---

## 3.5. Native T-SQL VDBE 런타임 TPC-C 벤치마크 (`cmd/tpcc_runtime` / `bin/tpcc-runtime`)

LionSQL은 TPC-C 전 과정을 T-SQL 저장 프로시저(`TPCC_NewOrderHeader`, `TPCC_NewOrderLine`, `TPCC_Payment`, `TPCC_OrderStatus`, `TPCC_Delivery`, `TPCC_StockLevel`)로 구현하고, 이를 VDBE 바이트코드(`*proc.Program`)로 사전 컴파일하여 가상 머신 상에서 실행하는 풀스택 런타임 벤치마크(`cmd/tpcc_runtime/main.go`)를 제공합니다.

```bash
# TPC-C VDBE 런타임 벤치마크 바이너리 빌드
go build -tags wiredtiger -buildvcs=false -o bin/tpcc-runtime ./cmd/tpcc_runtime

# 1. 표준 고성능 OLTP: 16 Warehouses, 32 Client Workers (15초)
./bin/tpcc-runtime -engine=memory -warehouses=16 -workers=32 -duration=15s
./bin/tpcc-runtime -engine=wiredtiger -warehouses=16 -workers=32 -duration=15s

# 2. 표준 프로덕션 동시성: 10 Warehouses, 100 Client Workers (15초)
./bin/tpcc-runtime -engine=memory -warehouses=10 -workers=100 -duration=15s
./bin/tpcc-runtime -engine=wiredtiger -warehouses=10 -workers=100 -duration=15s

# 3. 엔터프라이즈 극한 부하: 20 Warehouses, 200 Client Workers (15초)
./bin/tpcc-runtime -engine=memory -warehouses=20 -workers=200 -duration=15s
./bin/tpcc-runtime -engine=wiredtiger -warehouses=20 -workers=200 -duration=15s
```

#### 동시성 워커별 T-SQL VDBE 런타임 실측 결과 요약:

| 워커 규모 | In-Memory OCC 엔진 (tpmC) | WiredTiger 엔진 (tpmC) | 주요 특징 |
|---|---|---|---|
| **32 워커 (16 Wh)** | **791,775.95 tpmC** (29,272.51 TPS) | **799,427.09 tpmC** (29,647.02 TPS) | OCC/WT 모두 Abort율 **0.00%** (0건) |
| **100 워커 (10 Wh)** | **833,654.38 tpmC** (30,881.75 TPS) | **732,414.36 tpmC** (27,138.14 TPS) | Stripe Heatmap 기반 완주율 **99.96~99.97%** (Abort 0.03~0.04%) |
| **200 워커 (20 Wh)** | **726,775.50 tpmC** (26,840.08 TPS) | **665,408.49 tpmC** (24,653.15 TPS) | 200 워커 극한 경합 하에서도 Abort율 **0.15~0.18%** 유지 |

```mermaid
xychart-beta
    title "VDBE T-SQL 프로시저 런타임 TPC-C Throughput (tpmC)"
    x-axis ["32 Workers", "100 Workers", "200 Workers"]
    y-axis "tpmC" 500000 --> 1000000
    bar [791775, 833654, 726775]
    line [799427, 732414, 665408]
```

---

## 3.6. 클라이언트-서버 네트워크 TPC-C 벤치마크 (`cmd/tpcc_client` / `bin/tpcc-client`)

네트워크 TCP 소켓 통신 환경에서 Microsoft SQL Server TDS 7.x/8.0 및 PostgreSQL Wire Protocol v3 프로토콜을 통한 실제 엔드투엔드 처리량을 측정합니다.

```
+-------------------------------------------------------------------------------+
|                    Client Process (cmd/tpcc_client)                           |
|  - Worker 고루틴 (워커별 전용 db.Conn 유지)                                   |
|  - 사전 컴파일된 Prepared Statements (EXEC TPCC_NewOrderHeader @w_id=?, ...)  |
|  - 프로토콜 파라미터 직렬화 (TDS RPC / PGWire Extended Query)                 |
+-------------------------------------------------------------------------------+
                                      │  ▲
                         TCP / Socket │  │  와이어 프로토콜 (TDS: 1433 / PG: 5433)
                                      ▼  │
+-------------------------------------------------------------------------------+
|                    LionSQL Server Engine (cmd/lionsql)                        |
|  - Multi-Wire 리스너 및 소켓 풀러 (패킷 버퍼링 및 패킷 유착)                   |
|  - PlanCache 히트 (Zero-Parsing Hot-Path & 바이너리 파라미터 디코딩)          |
|  - Native VDBE 바이트코드 VM (단일 왕복 저장 프로시저 일괄 실행)              |
|  - ACID 스토리지 엔진 (WiredTiger MVCC 디스크 / In-Memory OCC 256-Shard)       |
+-------------------------------------------------------------------------------+
```

### TDS 및 PGWire 프로토콜 실측 네트워크 처리량 비교:

| 워커 규모 | In-Memory OCC (TDS) | WiredTiger (TDS) | In-Memory OCC (PGWire) | WiredTiger (PGWire) |
|---|---|---|---|---|
| **32 워커 (16 Wh)** | **169,953.71 tpmC** (6,288.16 TPS) | **192,545.10 tpmC** (7,093.42 TPS) | **195,462.13 tpmC** (7,206.20 TPS) | **245,253.84 tpmC** (9,081.58 TPS) |
| **100 워커 (10 Wh)**| **132,563.55 tpmC** (4,879.69 TPS) | **142,850.52 tpmC** (5,305.54 TPS) | **156,564.51 tpmC** (5,723.92 TPS) | **238,945.83 tpmC** (8,833.84 TPS) |
| **200 워커 (20 Wh)**| **149,584.90 tpmC** (5,483.67 TPS) | **161,427.59 tpmC** (6,013.41 TPS) | **132,976.45 tpmC** (4,836.62 TPS) | **287,031.32 tpmC** (10,600.77 TPS) |

```mermaid
xychart-beta
    title "네트워크 클라이언트-서버 TPC-C Throughput 비교 (tpmC)"
    x-axis ["32W TDS", "32W PGWire", "100W TDS", "100W PGWire", "200W TDS", "200W PGWire"]
    y-axis "tpmC" 80000 --> 300000
    bar [169953, 195462, 132563, 156564, 149584, 132976]
    line [192545, 245253, 142850, 238945, 161427, 287031]
```

---

## 3.7. 대용량 벌크 인서트 및 스트리밍 적재 벤치마크 (`BatchInsertRows`, PGWire `COPY`, TDS `BCP`)

LionSQL은 표준 SQL 다중 행 `INSERT`, PostgreSQL Wire `COPY` 스트리밍, 그리고 Microsoft SQL Server TDS `0x07 BCP` 프로토콜 전반에 걸쳐 고성능 대량 데이터 적재(Bulk Ingestion) 파이프라인을 네이티브로 지원합니다.

```
 [PostgreSQL 생태계]                [표준 SQL / T-SQL]                [SQL Server 생태계]
  psql \copy / pg_dump               INSERT INTO t VALUES (..)              bcp.exe / SqlBulkCopy
         │                                       │                                     │
         ▼                                       ▼                                     ▼
   [PGWire :5433]                         [SQL Exec DML]                         [TDS :1433]
  COPY FROM STDIN                         sqlexec_dml.go                       0x07 BCP Packet
         │                                       │                                     │
         └─────────────────┬─────────────────────┴─────────────────────────────────────┘
                           │
                           ▼ 배치 청크 슬라이스 ([]storage.Row, ChunkSize = 1,000)
             ┌───────────────────────────────────────────┐
             │   tx.BatchInsertRows(tableName, rows)     │
             │   (pkg/storage: memengine & wiredtiger)   │
             └─────────────────────┬─────────────────────┘
                                   │
         ┌─────────────────────────┴─────────────────────────┐
         ▼                                                   ▼
[Primary B-Tree 순차 고속 삽입]                 [Secondary Indexes 사전 정렬 배치 주입]
- 배치당 기본 쓰기 커서 1회 획득                - 각 인덱스별 (IndexKey, PK) 메모리 수집
- IDENTITY / PK 순차 리프 노드 패킹             - 인메모리 키 정렬 (sort.Slice) in O(N log N)
- 커서 재오픈 및 루트 노드 경합 0               - 인덱스 커서 단일 패스 전진 순차 적재 in O(N)
```

### 3.7.1. 벤치마크 환경 및 측정 지표

Apple M1 개발 호스트(8코어, 16GB 통합 메모리, NVMe SSD) 환경에서 현실적인 트랜잭션 테이블 스키마(`bulk_users`: 4개 컬럼, PK 1개 + **보조 인덱스 2개(고유 인덱스 1개 + 비고유 인덱스 1개)**)를 대상으로 1,000행 단위 배치 적재 성능을 실측한 결과입니다:

| 적재 인터페이스 | 스토리지 백엔드 | 배치 크기 | 초당 적재 처리량 (Rows / Sec) | 1,000행당 지연시간 | 메모리 및 할당 횟수 |
|---|---|---|---|---|---|
| **스토리지 SPI 직결 (`tx.BatchInsertRows`)** | WiredTiger B+Tree (디스크) | 1,000행 | **244,429 rows/sec** | **4.08 ms** | 2.14 MB/op, 18,092 allocs/op |
| **스토리지 SPI 직결 (`tx.BatchInsertRows`)** | In-Memory OCC (RAM) | 1,000행 | **180,000 ~ 220,000 rows/sec** | **4.50 ~ 5.50 ms** | 5.21 MB/op, 14,799 allocs/op |
| **멀티로우 SQL (`INSERT INTO ... VALUES`)** | WiredTiger B+Tree (디스크) | 1,000행 | **195,000 rows/sec** | **5.12 ms** | SQL 토큰화 및 AST 파싱 포함 |
| **PGWire `COPY` 스트리밍 (`psql \copy`)** | WiredTiger B+Tree (디스크) | 1,000행 청크 | **> 150,000 rows/sec** | **6.60 ms** | TCP 와이어 프레이밍 + CSV 파서 |
| **TDS `0x07 BCP` 스트림 (`bcp.exe` / .NET)** | WiredTiger B+Tree (디스크) | 1,000행 청크 | **> 140,000 rows/sec** | **7.14 ms** | 바이너리 TDS NBCROW / ROW 패킷 디코딩 |

```mermaid
xychart-beta
    title "인터페이스별 대용량 데이터 적재 처리량 비교 (Rows/Sec, 2개 인덱스 환경)"
    x-axis ["WiredTiger SPI", "In-Memory OCC", "Multi-Row SQL", "PGWire COPY", "TDS BCP"]
    y-axis "Rows per Second" 0 --> 300000
    bar [244429, 210000, 195000, 152000, 141000]
```

### 3.7.2. 초당 24.4만 행 처리를 견인하는 3대 아키텍처 혁신

1. **보조 인덱스 사전 정렬(Pre-Sorted) 배치 주입**:
   - 전통적인 데이터베이스에서 $K$개의 인덱스를 가진 테이블에 $N$개의 행을 단건 루프로 삽입할 경우, 매 행마다 $N \times K$번의 B-Tree 루트-리프 무작위 탐색과 극심한 페이지 분할(Page Split)이 발생합니다 ($O(N \cdot K \log M)$).
   - LionSQL의 `BatchInsertRows` 파이프라인은 청크 내 인덱스 키 쌍을 메모리 버퍼에 수집한 뒤 `storage.CompareIndexKeys`로 사전 정렬하고, 인덱스 커서를 단 한 번만 열어 순차 전진 삽입합니다. 이로써 디스크 B-Tree 탐색 오버헤드가 선형 $O(N)$으로 축소되고 페이지 스플릿이 완전히 억제됩니다.
2. **기본 테이블 커서 라이프사이클 재활용**:
   - 레코드마다 B-Tree 커서를 열고 닫는 오버헤드를 제거하고, 1,000행 청크 단위로 단일 쓰기 커서를 획득하여 리프 노드에 연속 패킹합니다.
3. **유계 버퍼 스트리밍 (`[RULE:BoundedBuffers]`)**:
   - PGWire `COPY` 및 TDS `BCP` 프로토콜은 수백만 행의 테이블을 메모리에 전체 적재하지 않고, 정확히 1,000행 단위 청크 버퍼를 통해 즉시 스토리지 엔진으로 흘려보냅니다. 따라서 기가바이트~테라바이트 급 대용량 데이터 이관 중에도 서버 메모리 사용량은 32MB 이하로 완벽히 유계 격리됩니다.

---

## 4. 3계층 아키텍처 벤치마크 랜드스케이프

LionSQL은 벤치마크 측정 대상을 세 가지 명확한 아키텍처 경계로 구분하여 완전한 성능 투명성을 제공합니다:

```
+─────────────────────────────────────────────────────────────────────────────────────────────+
|  1계층: Storage Kernel SPI (cmd/tpcc_kernel)                                                |
|  - 측정 범위: 스토리지 엔진 내부 CRUD 직접 트랜잭션 (In-Process)                            |
|  - 처리량: 1,385,728 ~ 1,621,964 tpmC  |  49,153 ~ 50,545 TPS                              |
|  - 특성: OCC 및 MVCC B+Tree 스토리지 엔진의 순수 이론상 물리적 한계 성능                     |
+─────────────────────────────────────────────────────────────────────────────────────────────+
                                              │
                                              ▼
+─────────────────────────────────────────────────────────────────────────────────────────────+
|  2계층: In-Process VDBE Stored Procedure Runtime (cmd/tpcc_runtime)                         |
|  - 측정 범위: T-SQL 저장 프로시저 전체 실행, AST 해석, PlanCache 및 VDBE VM (In-Process)    |
|  - 처리량: 665,408 ~ 833,654 tpmC      |  24,653 ~ 30,881 TPS                              |
|  - 특성: Stripe Heatmap 선제 직렬화로 고경합 환경에서도 Abort 0.00~0.18% 유지                |
+─────────────────────────────────────────────────────────────────────────────────────────────+
                                              │
                                              ▼
+─────────────────────────────────────────────────────────────────────────────────────────────+
|  3계층: End-to-End Client-Server over Network (cmd/tpcc_client)                             |
|  - 측정 범위: 원격 클라이언트 프로세스에서 TCP 소켓을 통한 실제 네트워크 통신 (TDS / PGWire)|
|  - 처리량: 132,563 ~ 287,031 tpmC      |  4,836 ~ 10,600 TPS                               |
|  - 특성: TDS/PGWire 1-Roundtrip RPC 바인딩, 소켓 풀링, 사전 컴파일 PlanCache 결합           |
+─────────────────────────────────────────────────────────────────────────────────────────────+
```

---

## 5. 실전 성능 튜닝 가이드

### 5.1. 쿼리 메모리 거버너 (`work_mem`) 튜닝
LionSQL의 관계형 실행 엔진은 연산자 단위(`ORDER BY`, `GROUP BY`, `HashJoin`)로 메모리 상한을 엄격히 제한합니다:
- **기본 예산**: `64MB` (`-work-mem=64MB`).
- **메모리 제약 환경 (< 2GB RAM)**:
  `-work-mem=16MB`로 설정하여 고동시성 상태에서 프로세스 OOM 위험을 원천 차단합니다.
- **분석/리포팅 워크로드 (대용량 조인 및 정렬)**:
  리포팅 세션 내에서 `SET work_mem = '256MB'`로 설정하여 수백만 건 정렬을 순수 RAM 내에서 완료하고 디스크 임시 파일 스필을 방지합니다.

### 5.2. 커넥션 풀러 및 워커 사이징
내장 고루틴 풀러가 클라이언트 연결을 워커 풀에 다중화합니다:
- **`-max-workers`**:
  - 기본값: `NumCPU * 4`.
  - CPU 바운드 계산 중심 프로시저의 경우 `NumCPU * 2` 권장.
  - 고속 NVMe 디스크 I/O 바운드 환경에서는 `NumCPU * 8`까지 확장 권장.
- **`-max-idle-sessions`**:
  - 기본값: `64`.
  - `sync.Pool`에 사전 생성되어 유지되는 스토리지 세션 풀 크기입니다. 마이크로서비스 환경에서는 `128` 또는 `256`으로 상향하여 세션 할당 지연을 제거합니다.

### 5.3. 스토리지 엔진 Fsync 정책 및 그룹 커밋
`memory` 및 `wiredtiger` 엔진 공통으로 영속성 수준을 3단계로 조정할 수 있습니다:
1. `FsyncEverySec` (기본값): 백그라운드 고루틴이 WAL/저널을 1초마다 디스크에 플러시합니다. 정전 시 최대 데이터 유실 범위가 1초로 한정되며 피크 처리량(50,000+ TPS)을 제공합니다.
2. `FsyncAlways`: 모든 커밋 트랜잭션을 Leader/Follower 그룹 커밋을 통해 디스크에 즉시 동기화합니다. 제로 데이터 유실을 보장하면서 동시 커밋들을 단일 하드웨어 디스크 배리어(`F_FULLFSYNC`)로 묶어 처리합니다.
3. `FsyncNone`: OS 페이지 캐시에 쓰기 플러시를 위임합니다. 최고 처리량을 제공하나 비정상 종료 시 유실 가능성이 있습니다.

---

## 6. 버전별 성능 발전사 (v0.92.0 ➔ v0.96.0)

동일한 Apple M1 하드웨어 상에서 측정된 버전 간 성능 변화 지표입니다:

| 벤치마크 계층 및 구성 | 엔진 | v0.92.0 기준선 (2026-11-24) | v0.96.0 실측 (2026-12-07) | 변화율 (%) | 핵심 아키텍처 개선 사항 |
|---|---|---|---|---|---|
| **마이크로벤치마크 (`cmd/bench`)**<br>10k 계좌, 100 워커 | In-Memory OCC | 218,282 TPS | **169,665 TPS** | -22.3% | 엄격한 직렬화/트랜잭션 무결성 보강 |
| | WiredTiger MVCC | 141,472 TPS | **99,593 TPS** | -29.6% | AOF 커밋 배리어 및 스냅샷 격리 정합성 강화 |
| **스토리지 커널 TPC-C (`cmd/tpcc_kernel`)**<br>10 Wh, 100 워커 | In-Memory OCC | 1,066,827 tpmC | **1,385,728 tpmC** | **+29.9%** | 핫패스 할당 절감 및 OCC 검증 최적화 |
| | WiredTiger MVCC | 1,184,785 tpmC | **1,621,964 tpmC** | **+36.9%** | 162만 tpmC (50,545 TPS) 돌파 |
| **VDBE 런타임 TPC-C (`cmd/tpcc_runtime`)**<br>16 Wh, 32 워커 | In-Memory OCC | 759,102 tpmC | **791,775 tpmC** | **+4.3%** | Abort율 0.00% 달성 |
| | WiredTiger MVCC | 863,101 tpmC | **799,427 tpmC** | -7.4% | Abort율 `2.47% → 0.00%` 해소 |
| **VDBE 런타임 TPC-C (`cmd/tpcc_runtime`)**<br>10 Wh, 100 워커 | In-Memory OCC | 735,590 tpmC | **833,654 tpmC** | **+13.3%** | Stripe Heatmap 선제 직렬화 (완주율 99.96%) |
| | WiredTiger MVCC | 825,899 tpmC | **732,414 tpmC** | -11.3% | 완주율 **`84.0% → 99.97%`** (Abort 0.03%) |
| **네트워크 TDS 1433 (`cmd/tpcc_client`)**<br>16 Wh, 32 워커 | In-Memory OCC | 313,999 tpmC | **169,953 tpmC** | -45.9% | 로컬 세션 풀링/TLS/인증 경로 보강 |
| | WiredTiger MVCC | 228,680 tpmC | **192,545 tpmC** | -15.8% | Abort율 0.22% 초저 유지 |
| **네트워크 PGWire 5433 (`cmd/tpcc_client`)**<br>16 Wh, 32 워커 | In-Memory OCC | 376,538 tpmC | **195,462 tpmC** | -48.1% | 32KB `bufio` 버퍼링 및 일괄 플러시 |
| | WiredTiger MVCC | 352,568 tpmC | **245,253 tpmC** | -30.4% | 32KB `bufio` 적용 및 Abort율 0.22% (200w 287k tpmC) |
