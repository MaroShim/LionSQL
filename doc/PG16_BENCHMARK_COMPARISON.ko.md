# PostgreSQL 16 vs LionSQL 실측 성능 비교표 (`doc/PG16_BENCHMARK_COMPARISON.ko.md`)

> - **측정 일시**: 2026-12-09 (2026-12-31 `v0.99.2` 라이브 차등 퍼징 결과 부기)
> - **English Version**: [`PG16_BENCHMARK_COMPARISON.md`](PG16_BENCHMARK_COMPARISON.md)
> - **대상 빌드**: LionSQL `main` (`0d443372`+) vs PostgreSQL `16.16` (Homebrew)
> - **측정 환경**: Apple Silicon (`darwin/arm64`, 8 cores), 로컬 루프백 TCP (`127.0.0.1`), Go `pgx/v5/pgxpool` (MaxConns=32, Prepared/Extended Query)
> - **캐시 및 데이터셋**:
>   - PostgreSQL 16.16: `shared_buffers=512MB`, `fsync=on`, `synchronous_commit=on`
>   - LionSQL WiredTiger (`-engine wiredtiger`): 기본 `cache_size=500M`, `log=(enabled=true)`
>   - LionSQL Compact (`-engine compact`): In-Memory OCC
>   - 스키마/데이터: `bench_regions`(10행), `bench_cats`(100행), `bench_items`(50,000행, `id` PK + `grp` 보조 인덱스), 전 엔진 `ANALYZE` 수행

---

## 1. Point 조회 ~ 3-Way Star Join 종합 비교표

| # | 워크로드 (동시 워커 / 조건) | PostgreSQL 16.16<br>TPS (P50 / P99) | LionSQL WiredTiger<br>TPS (P50 / P99) | LionSQL Compact<br>TPS (P50 / P99) | PG 16 대비 비율<br>(WT / Compact) |
| :--- | :--- | :---: | :---: | :---: | :---: |
| **1** | **Point Lookup (PK)**<br>`WHERE id = $1` (16w) | **118,158.9**<br>(110µs / 494µs) | 107,051.5<br>(131µs / 490µs) | **115,083.3**<br>(121µs / 419µs) | 90.6% / **97.4%** |
| **2** | **Range Scan (100 rows)**<br>`WHERE id BETWEEN $1 AND $2` (8w) | **64,294.9**<br>(106µs / 366µs) | 12,220.8<br>(550µs / 2.12ms) | 9,893.4<br>(690µs / 2.84ms) | 19.0% / 15.4% |
| **3** | **Index Filter + Agg**<br>`WHERE grp = $1` (8w, ~500행) | **25,083.7**<br>(223µs / 1.19ms) | 5,700.4<br>(1.13ms / 3.78ms) | 7,906.5<br>(863µs / 2.98ms) | 22.7% / 31.5% |
| **4** | **Full Filter + GROUP BY**<br>`WHERE grp <= $1 GROUP BY grp` (4w, 50k 스캔) | **1,159.5**<br>(3.08ms / 8.21ms) | 120.0<br>(32.60ms / 45.27ms) | 180.3<br>(21.75ms / 29.74ms) | 10.3% / 15.6% |
| **5** | **2-Way PK Join**<br>`items JOIN cats ... WHERE i.id = $1` (16w) | **95,859.1**<br>(117µs / 1.07ms) | 71,379.7<br>(183µs / 962µs) | 80,134.2<br>(163µs / 852µs) | 74.5% / **83.6%** |
| **6** | **2-Way Bulk Join + GROUP BY**<br>`items(50k) JOIN cats(100) GROUP BY` (4w) | **426.8**<br>(9.23ms / 10.60ms) | 98.8<br>(37.91ms / 62.52ms) | 79.2<br>(49.40ms / 100.61ms) | 23.1% / 18.6% |
| **7** | **3-Way Star Join + GROUP BY**<br>`items JOIN cats JOIN regions GROUP BY` (4w) | **305.6**<br>(12.98ms / 15.01ms) | 69.9<br>(55.46ms / 81.97ms) | 57.2<br>(68.64ms / 94.05ms) | 22.9% / 18.7% |
| **8** | **Single-Row UPDATE (PK)**<br>`SET val = val + 1 WHERE id = $1` (16w) | 57,117.8<br>(232µs / 1.13ms) | **63,975.0**<br>(193µs / 1.16ms) | 45,384.1<br>(247µs / 1.74ms) | **112.0% (우위)** / 79.5% |

---

## 2. 측정 결과 분석 및 핵심 발견 사항

1. **단건 OLTP 영역은 PG 16과 대등하거나 우위**
   - **Point Lookup (`PK`)**: LionSQL Compact `115,083 TPS` (PG 16 대비 **97.4%**, P99 `419µs`로 오히려 더 낮음), WiredTiger `107,052 TPS` (**90.6%**).
   - **Single-Row UPDATE (`PK`)**: LionSQL WiredTiger `63,975 TPS` (P50 `193µs`)로 PG 16(`57,118 TPS`, P50 `232µs`) 대비 **+12.0% 우위**.
   - **2-Way PK Join (`WHERE i.id = $1`)**: Compact `80,134 TPS` (**83.6%**), WiredTiger `71,380 TPS` (**74.5%**).

2. **PK `BETWEEN` Range Scan (`#2`) 개선 및 남은 격차**
   - 초기 측정에서 `WHERE id BETWEEN $1 AND $2` (100행 범위 조회)가 풀 테이블 스캔(WT `255.9 TPS / 30.29ms`, Compact `83.6 TPS / 92.48ms`)으로 빠지던 문제를 **정수형 PK Range Seek Fast-Path**(`planner` `BetweenExpr` `__pk__` 인식 + `IndexScanIterator` `pkRangeMode`)로 수정하여, WiredTiger **`12,220.8 TPS (550µs, 47.8배 향상)`**, Compact **`9,893.4 TPS (690µs, 118.3배 향상)`**로 개선함.
   - 다만 LionSQL의 기본 테이블 키가 문자열 포맷(`key_format=S` / 해시맵) 기반이라 100건 개별 `GetRow` 호출이 발생하므로, 순차 B-Tree 커서 스캔을 수행하는 PG 16(`64,295 TPS / 106µs`) 대비 약 5~6배 차이는 구조적 한계로 남아 있음.

3. **대량 스캔 집계 및 벌크 조인 (#3, #4, #6, #7)**
   - 50,000행 전체 스캔이 수반되는 `GROUP BY` 및 2-Way / 3-Way 벌크 조인에서는 PG 16 대비 약 **3배 ~ 9배** 격차가 관측됨.
   - 특히 `Index Filter + Agg`(#3)는 500행 추출 집계임에도 Compact `863µs` / WiredTiger `1.13ms` vs PG 16 `223µs`로, 대량 행 디코딩 및 집계 루프 할당 최적화가 주요 Post-1.0 가속 대상임.

---

## 3. `pgbench -s 10` (100만 행) 7종 패턴 비교 (2026-12-14)

- **측정 일시**: 2026-12-14
- **대상 빌드**: LionSQL `main` (`HEAD`, `RawBatchCursor` + `GatherIterator` 슬랩 패킹 + 조인 전 부분 집계 푸시다운 + Zero-Alloc V2 정수 로컬 집계 + Prepared 병렬 플랜 라우팅 + `RawPKRangeBatcher` + 소형 조인 할당 제거 반영; 패턴 3은 `30e677d5` 동일 조건 측정치) vs PostgreSQL `16.16` (Homebrew)
- **워크로드 및 조건**: `pgbench -i -s 10` (`pgbench_accounts` 1,000,000행, `pgbench_tellers` 100행, `pgbench_branches` 10행), 양측 모두 `ANALYZE` 수행, `pgbench -n -c 4 -j 4 -M prepared -T 5`
  - PostgreSQL `16.16`: 로컬 기본 설정 (`127.0.0.1:5432`)
  - LionSQL WiredTiger: `-auth=false -engine=wiredtiger` (`127.0.0.1:15433`)

| 패턴 | 워크로드 | PostgreSQL 16.16<br>TPS (평균 지연) | LionSQL WiredTiger<br>TPS (평균 지연) | PG 16 대비 |
| :--- | :--- | :---: | :---: | :---: |
| **1** | **PK 단건 SELECT**<br>`WHERE aid = :aid` | 71,688.41 (`0.056 ms`) | 53,135.07 (`0.075 ms`) | **74.1%** |
| **2** | **범위 SELECT 100행**<br>`WHERE aid BETWEEN :aid AND :aid + 99 ORDER BY aid` | 33,003.47 (`0.121 ms`) | 10,509.89 (`0.381 ms`) | **31.8%** |
| **3** | **PK 단건 UPDATE**<br>`SET abalance = abalance + 1 WHERE aid = :aid` | 22,010.51 (`0.182 ms`) | **38,036.60 (`0.105 ms`)** | **172.8% (우위)** |
| **4a** | **소규모 JOIN + ORDER BY LIMIT 50**<br>`pgbench_tellers JOIN pgbench_branches ORDER BY t.tid LIMIT 50` | 44,440.33 (`0.090 ms`) | 14,848.93 (`0.269 ms`) | **33.4%** |
| **4b** | **대용량 JOIN + GROUP BY (100만 행)**<br>`pgbench_accounts JOIN pgbench_branches GROUP BY b.bid` | 22.47 (`177.996 ms`) | **42.04 (`95.147 ms`)** | **187.1% (우위)** |
| **5** | **대용량 전체 집계 (100만 행)**<br>`SELECT COUNT(*), SUM(abalance), AVG(abalance) FROM pgbench_accounts` | 34.10 (`117.316 ms`) | **44.86 (`89.157 ms`)** | **131.6% (우위)** |
| **6** | **대용량 GROUP BY (100만 행)**<br>`SELECT bid, COUNT(*), SUM(abalance) FROM pgbench_accounts GROUP BY bid ORDER BY bid` | 23.14 (`172.853 ms`) | **41.49 (`96.415 ms`)** | **179.3% (우위)** |

### 핵심 요약
1. **단건 OLTP**: PK 단건 `UPDATE`(패턴 3)는 LionSQL WiredTiger(`38,036.60 TPS`)가 PG 16(`22,010.51 TPS`) 대비 **1.73배(172.8%)** 우위를 기록했고, PK 단건 `SELECT`(패턴 1)는 PG 16의 **73.6%** 수준을 유지함.
2. **대용량 스캔 집계 (패턴 5, 6) 및 조인 집계 (패턴 4b) — 전 항목 PG 16 추월**:
   - Prepared Statement(`-M prepared`)에서 병렬 스캔(`Workers > 1`) 플랜을 단일 스레드 VDBE 대신 `PlanTierSelect`(`GatherIterator` + Zero-Alloc V2 정수 로컬 집계)로 라우팅하도록 개선한 결과, 패턴 5는 **`44.86 TPS (89.157 ms)`**(PG 16 대비 **131.6%**), 패턴 6은 **`41.49 TPS (96.415 ms)`**(PG 16 대비 **179.3%**)를 기록함.
   - 패턴 4b(`JOIN + GROUP BY`) 역시 **`42.04 TPS (95.147 ms)`**(PG 16 대비 **187.1%**)로 100만 행 대용량 분석/집계 3개 패턴 모두 PostgreSQL 16을 상회함.
