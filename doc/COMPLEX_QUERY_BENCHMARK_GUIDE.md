# LionSQL Complex Query Benchmark & Performance Guide (SSB Star Schema & Cross-DBMS)

> - **Created**: 2026-10-29
> - **Last Updated**: 2026-12-09
> - **Target Build**: LionSQL `main` (`7c5df564`+)
> - **Latest PG 16 Comparison**: [`doc/PG16_BENCHMARK_COMPARISON.ko.md`](PG16_BENCHMARK_COMPARISON.ko.md)
> [한국어 문서](COMPLEX_QUERY_BENCHMARK_GUIDE.ko.md)

> [!NOTE]
> This document serves as the official technical guide for LionSQL's Tier 2 Volcano CBO complex query execution engine, detailing the Star Schema Benchmark (SSB) 4-flight query specifications, standalone benchmark CLI tool (`bin/ssb`) usage, and empirical performance comparisons against leading database management systems (DuckDB, PostgreSQL, SQLite).
> 
> For in-depth engineering sprint history, task checklists, and architectural decision records (ADRs), refer to the developer sprint plan at [**`notes/COMPLEX_QUERY_OPTIMIZATION_PLAN.ko.md`**](../notes/archive/COMPLEX_QUERY_OPTIMIZATION_PLAN.ko.md).

---

## 1. Overview & 2-Tier Query Execution Engine Positioning

LionSQL adopts a **permanent 2-Tier query execution engine architecture** within a single static executable to deliver both microsecond-level OLTP throughput and complex relational algebra processing:

```
                      [ SQL Query Input ]
                               │
             ┌─────────────────┴─────────────────┐
             ▼                                   ▼
    [ Tier 1: VDBE VM ]                 [ Tier 2: Volcano CBO ]
    - Single-row point lookups          - Multi-way joins (Hash/Merge/NL Join)
    - Simple PK DML operations          - Subquery decorrelation (EXISTS, IN)
    - T-SQL stored procedures           - Window functions, CTEs, sorting/aggregation
    - TPC-C up to 1,184,000 tpmC        - Star Schema analytical queries
    - Microsecond interactive latency   - ChunkedIterator (1,024-row streaming)
```

1. **Tier 1 (OLTP Direct / VDBE Bytecode)**: Handles microsecond-level single-row point lookups, primary key mutations, forward-only cursors, and procedural T-SQL transaction loops (currently sustaining up to 1,184,000 tpmC on storage / 863,000 tpmC on VDBE, and 218,000 TPS on TransferFunds).
2. **Tier 2 (Volcano CBO / Iterator Relational Algebra Engine)**: Manages multi-way joins (Hash, Merge, Nested Loop), subquery decorrelation (`EXISTS`, `IN`), window functions, common table expressions (CTEs), sorting (`ORDER BY`), and aggregations (`GROUP BY`).

This guide details the **Star Schema Benchmark (SSB)**, adopted as the core benchmark to empirically validate the operator efficiency and scaling characteristics of the Tier 2 Volcano engine.

---

## 2. Star Schema Benchmark (SSB) Overview

While TPC-H and SSB (Star Schema Benchmark) represent global standards for evaluating complex query processing in relational databases, LionSQL selects **SSB** as its primary analytical benchmark due to its focused, rigorous measurement of multi-table joins, aggregations, and filtering operations without peripheral syntactic noise.

### 2.1. SSB Five-Table Star Schema Structure
SSB consists of 1 massive fact table (`lineorder`) surrounded by 4 dimension tables (`customer`, `supplier`, `part`, `date`):

```
                ┌──────────────┐
                │   customer   │ (Customer dimension: c_custkey PK)
                └──────┬───────┘
                       │
┌──────────────┐       ▼        ┌──────────────┐
│     date     │──► lineorder  ◄──│   supplier   │ (Supplier dimension: s_suppkey PK)
└──────────────┘ (6M*SF rows)   └──────────────┘
                       ▲
                       │
                ┌──────┴───────┐
                │     part     │ (Part dimension: p_partkey PK)
                └──────────────┘
```

* **`lineorder` (Fact)**: High-volume fact table with 17 columns recording order date, customer, supplier, part, quantity, supply cost, discount, and revenue.
* **`customer` (Dimension)**: Customer key, name, address, city, nation, and region.
* **`supplier` (Dimension)**: Supplier key, name, address, city, nation, and region.
* **`part` (Dimension)**: Part key, name, manufacturer, category, brand, and container.
* **`date` (Dimension)**: Date key, date string, day of week, month, year, year-month, and season.

---

## 3. Four Representative Flight Queries Specification

The benchmark evaluates scan efficiency, predicate pushdown, multi-way joins, and group-by aggregations across 4 flight queries:

### Flight 1: Q1.1 (Fact Filtering & Discount Loss Aggregate)
Scans the fact table to measure high-throughput multi-predicate filtering and compound arithmetic aggregation:
```sql
SELECT SUM(lo_extendedprice * lo_discount) AS revenue
FROM lineorder
JOIN date ON lo_orderdate = d_datekey
WHERE d_year = 1993 
  AND lo_discount BETWEEN 1 AND 3 
  AND lo_quantity < 25;
```

### Flight 2: Q2.1 (2-Way Join with Brand Grouping)
Evaluates a 2-way join between the fact table and two dimension tables (`part`, `supplier`), followed by category-level grouped aggregation:
```sql
SELECT SUM(lo_revenue), d_year, p_brand1
FROM lineorder
JOIN date ON lo_orderdate = d_datekey
JOIN part ON lo_partkey = p_partkey
JOIN supplier ON lo_suppkey = s_suppkey
WHERE p_category = 'MFGR#12' AND s_region = 'AMERICA'
GROUP BY d_year, p_brand1
ORDER BY d_year, p_brand1;
```

### Flight 3: Q3.1 (3-Way Multi Join Regional Trade Drilldown)
Executes a 3-way hash join across `customer`, `supplier`, and `date` with nation-level multi-column grouping and multi-key sorting:
```sql
SELECT c_nation, s_nation, d_year, SUM(lo_revenue) AS revenue
FROM lineorder
JOIN customer ON lo_custkey = c_custkey
JOIN supplier ON lo_suppkey = s_suppkey
JOIN date ON lo_orderdate = d_datekey
WHERE c_region = 'ASIA' AND s_region = 'ASIA' AND d_year >= 1992 AND d_year <= 1997
GROUP BY c_nation, s_nation, d_year
ORDER BY d_year ASC, revenue DESC;
```

### Flight 4: Q4.1 (4-Way Full Star Join with Manufacturer Profit Breakdown)
Performs a full star join across all 4 dimension tables, computing annual manufacturer profit (`revenue - supplycost`) with compound string OR filters:
```sql
SELECT d_year, c_nation, SUM(lo_revenue - lo_supplycost) AS profit
FROM lineorder
JOIN customer ON lo_custkey = c_custkey
JOIN supplier ON lo_suppkey = s_suppkey
JOIN part ON lo_partkey = p_partkey
JOIN date ON lo_orderdate = d_datekey
WHERE c_region = 'AMERICA' AND s_region = 'AMERICA' AND (p_mfgr = 'MFGR#1' OR p_mfgr = 'MFGR#2')
GROUP BY d_year, c_nation
ORDER BY d_year, c_nation;
```

---

## 4. Standalone Benchmark CLI Tool (`bin/ssb`) Guide

LionSQL provides a zero-dependency standalone CLI tool (`cmd/ssb/main.go` ➔ `bin/ssb`) for measuring complex analytical query latencies across storage backends without external infrastructure.

### 4.1. Compilation
```bash
go build -tags wiredtiger -buildvcs=false -o bin/ssb ./cmd/ssb
```

### 4.2. CLI Flags and Options
| Flag | Default | Description |
| :--- | :---: | :--- |
| `-engine` | `memory` | Storage engine backend (`memory`: In-Memory OCC, `wiredtiger`: B+Tree MVCC) |
| `-sf` | `0.001` | SSB Scale Factor (0.001 = ~6k rows, 0.005 = ~30k rows, 0.01 = ~60k rows, 1.0 = ~6M rows) |
| `-iterations` | `3` | Number of measurement iterations per query (averaged) |
| `-warmup` | `1` | Number of warmup iterations for buffer and cache priming |
| `-dir` | `data/ssb_wt` | Storage directory path for WiredTiger database |
| `-keep-dir` | `false` | Retain on-disk data directory after benchmark completion |

### 4.3. Usage Examples
* **Fast In-Memory OCC Benchmark (SF 0.001, 5 iterations)**:
  ```bash
  ./bin/ssb -sf 0.001 -engine memory -iterations 5 -warmup 2
  ```
* **WiredTiger Disk B+Tree Benchmark (SF 0.005, ~30,000 fact rows)**:
  ```bash
  ./bin/ssb -sf 0.005 -engine wiredtiger -iterations 3 -warmup 1
  ```

---

## 5. Empirical Performance Metrics & Engine Comparison (`2026-12-09`, `main`)

* **Hardware Environment**: Apple Silicon (`darwin/arm64`, 8 Cores), `-tags wiredtiger`

### 5.1. Scale Factor 0.001 (~6,000 Fact Rows, 5-run average)

| Query Flight | In-Memory OCC Engine | WiredTiger MVCC Engine | Rows Returned | Core Operator Characteristics |
| :--- | :---: | :---: | :---: | :--- |
| **Q1.1 (Fact Filter & Agg)** | 5.03 ms | **3.72 ms** | 1 row | Single-pass scan with `price * discount` arithmetic |
| **Q2.1 (2-Way Join & Group)** | 5.27 ms | **4.59 ms** | 14 rows | LineOrder × Part × Supplier 2-way hash join |
| **Q3.1 (3-Way Multi Join)** | 10.73 ms | **8.35 ms** | 23 rows | LineOrder × Customer × Supplier 3-way hash join |
| **Q4.1 (4-Way Full Star Join)**| 9.21 ms | **7.93 ms** | 19 rows | 4-way full star join + `revenue - supplycost` |
| **Total Flight Latency** | **30.25 ms** | **24.59 ms** | - | Cumulative latency across all 4 flights |

> On current `main`, cumulative WiredTiger cursor and zero-allocation scan optimizations make WiredTiger **~16% to 28% faster** than In-Memory OCC across SSB flights.

### 5.2. Scale Factor Scaling Characteristics

| Scale Factor | Fact Rows | Engine | Q1.1 Latency | Q2.1 Latency | Q3.1 Latency | Q4.1 Latency | Total Latency |
| :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **SF 0.001** | ~6,000 rows | WiredTiger | **3.72 ms** | **4.59 ms** | **8.35 ms** | **7.93 ms** | **24.59 ms** |
| **SF 0.001** | ~6,000 rows | In-Memory OCC | 5.03 ms | 5.27 ms | 10.73 ms | 9.21 ms | 30.25 ms |
| **SF 0.005** | ~30,000 rows | In-Memory OCC | 20.55 ms | 22.81 ms | 26.38 ms | 31.61 ms | 101.35 ms |
| **SF 0.010** | ~60,000 rows | **WiredTiger** | **17.82 ms** | **43.90 ms** | **50.62 ms** | **54.36 ms** | **166.71 ms** |
| **SF 0.010** | ~60,000 rows | In-Memory OCC | 40.24 ms | 48.90 ms | 71.75 ms | 80.58 ms | 241.47 ms |

---

## 6. Cross-DBMS Comparative Benchmark Reference

> [!NOTE]
> DuckDB and SQLite figures below are `v0.90.0` (`2026-10-29`) reference numbers. For the latest apples-to-apples **PostgreSQL 16.16** comparison (Point Lookup through 3-Way Join with TPS/P50/P99), see [`doc/PG16_BENCHMARK_COMPARISON.ko.md`](PG16_BENCHMARK_COMPARISON.ko.md).

### 6.1. Comparison at Scale Factor 0.010 (~60,000 Fact Rows)

| Target DBMS | Engine Architecture Type | Q1.1 (Filter+Agg) | Q2.1 (2-Way Join) | Q3.1 (3-Way Join) | Q4.1 (4-Way Join) | Total Latency | Notes |
| :--- | :--- | :---: | :---: | :---: | :---: | :---: | :--- |
| **DuckDB** *(ref)* | Embedded Columnar Vectorized (C++) | ~1.5 ms | ~2.5 ms | ~3.5 ms | ~4.5 ms | **~12 ms** | `v0.90.0` reference (columnar scan) |
| **PostgreSQL 16.16 (`2026-12-09`)** | **Row-based Process Model (Native C)** | **3.88 ms** | **5.77 ms** | **5.58 ms** | **5.34 ms** | **20.57 ms** | **Same-machine native measurement** |
| **LionSQL (`2026-12-09`)** | **Row-based WiredTiger MVCC (Go)** | 17.82 ms | 43.90 ms | 50.62 ms | 54.36 ms | **166.71 ms** | Latest `main` (~8.1× vs PG16) |
| **LionSQL (`2026-12-09`)** | **Row-based In-Memory OCC (Go)** | 40.24 ms | 48.90 ms | 71.75 ms | 80.58 ms | 241.47 ms | Latest `main` (~11.7× vs PG16) |
| **SQLite 3** *(ref)* | Row-based Single-Threaded B-Tree (C) | ~150 ms | ~280 ms | ~390 ms | ~450 ms | **~1,270 ms** | `v0.90.0` reference |

### 6.2. In-Depth Architectural Evaluation

1. **Positioning vs. Embedded Row Engines (SQLite) & Native PostgreSQL**:
   * **vs. SQLite (`v0.90.0` reference, ~5–7× faster)**:
     - Lacking native hash join iterators, SQLite degenerates into quadratic nested loop joins during complex multi-way joins without pre-existing secondary indexes.
     - LionSQL executes hash joins (`HashJoinIterator`) with linear $O(N+M)$ probing across 4-way star joins (Q4.1).
   * **vs. Native PostgreSQL 16.16 (`2026-12-09` local apples-to-apples benchmark)**:
     - Earlier `v0.90.0` PostgreSQL estimates (~390 ms, container-based) were removed to avoid understating native PostgreSQL 16 performance.
     - See [`doc/PG16_BENCHMARK_COMPARISON.ko.md`](PG16_BENCHMARK_COMPARISON.ko.md) for current native PG 16.16 comparisons (LionSQL is at parity on PK point lookups and ahead on PK single-row UPDATEs, while native PG 16 leads on bulk scans and multi-way bulk joins).

2. **Performance Delta vs. Pure Columnar Analytical Engines (DuckDB)**:
   * **Hardware Memory Bandwidth**: DuckDB scans only 2–3 required columns out of 17 using compressed, contiguous memory vectors (SIMD vectorization), yielding a 3× to 5× memory bus bandwidth advantage.
   * **Strategic Positioning**: Because LionSQL is fundamentally an ACID OLTP engine packaged as a single static binary, a total rewrite into a columnar engine is permanently rejected. Instead, LionSQL focuses on pragmatic row-store optimizations such as 1,024-row chunk streaming and flat open-addressing hash tables.

### 6.3. Hybrid Workload Positioning Summary (OLTP + OLAP, `2026-12-09`)

```
[ OLTP Single-Row TPS (16w, 50,000 rows, PGWire) - Higher is Better ]
- Point Lookup (PK): PG 16.16 (118,159 TPS) | LionSQL Compact (115,083 TPS, 97.4%) | WiredTiger (107,052 TPS, 90.6%)
- Single-Row UPDATE: LionSQL WiredTiger (63,975 TPS, +12.0% faster) | PG 16.16 (57,118 TPS) | Compact (45,384 TPS)
- 2-Way PK Join:     PG 16.16 (95,859 TPS)  | LionSQL Compact (80,134 TPS, 83.6%)  | WiredTiger (71,380 TPS, 74.5%)

[ Complex Analytical Query Latency (OLAP SSB SF 0.010, 2026-12-09) - Lower is Better ]
DuckDB (v0.90.0 ref)     █ ~12 ms (Pure analytical columnar specialization)
PostgreSQL 16.16         ██ 20.6 ms (Native C process model)
LionSQL WiredTiger       ████████ 166.7 ms (Latest main measurement)
LionSQL In-Memory OCC    ███████████ 241.5 ms (Latest main measurement)
SQLite 3 (v0.90.0 ref)   ████████████████████████████████████████ ~1,270 ms
```

> For the full 8-scenario breakdown (including Range Scan, `GROUP BY`, bulk joins, and P50/P99 latencies), refer to [`doc/PG16_BENCHMARK_COMPARISON.ko.md`](PG16_BENCHMARK_COMPARISON.ko.md).

---

## 7. Architectural Invariants & Pragmatic Optimization Roadmap

> [!IMPORTANT]
> **Permanent Architectural Invariant (Spec-Out Invariant)**:  
> A full rewrite into a **"Pure Columnar Vectorization Engine"** (such as DuckDB or ClickHouse) is **permanently Spec-Out**.

### 7.1. Spec-Out Rationale
1. **Physical Scan I/O Bound in Row-Oriented Storage**:  
   LionSQL relies on In-Memory OCC and WiredTiger row-oriented storage layouts. Even if tuples are pivoted in-memory into column vectors (Row-to-Column Pivot), the initial scan must traverse entire physical rows, eliminating the hardware I/O bandwidth savings that give columnar engines their speed advantage.
2. **Exploding Code Complexity & Violation of KISS Single-Binary Simplicity**:  
   Re-implementing vectorized type systems (`Int64Vector`, `Float64Vector`), null bitmap masks, and columnar operators violates LionSQL's foundational design as a lightweight, autonomous embedded OLTP engine (YAGNI).

### 7.2. Pragmatic High-Throughput Status & Roadmap
LionSQL accelerates complex analytical queries to sub-50ms latencies while preserving row-store simplicity through three targeted enhancements:
* **1,024-Row Vectorized Chunk Streaming (`ChunkedIterator`, `PullChunk`) [Completed]**: Already implemented across `SeqScan`, `Filter`, `HashJoin`, `Aggregate`, and `Sort` operators, reducing dynamic interface dispatch overhead by a factor of 1,024.
* **Direct Slot Index Projection (`ColumnIndexMap`, `srcIdx`) [Implemented / Complex Expr Slot Binding Roadmap]**: Bypasses string-based column name lookups during simple projections with $O(1)$ pre-resolved slice index lookups (`tuple.Values[idx]`) and operator-wide `ColumnIndexMap` binding. (Pending: pre-compiled slot binding for complex AST leaf nodes).
* **Flat Open-Addressing Hash Joins [Upcoming Roadmap]**: Replaces Go runtime maps with contiguous memory slice-backed linear open-addressing integer hash tables for CPU cache-line locality.

---

## 8. Engineering Plans & Reference Documents

* **Detailed Engineering Plan & Task Checklist**:  
  [`notes/COMPLEX_QUERY_OPTIMIZATION_PLAN.ko.md`](../notes/archive/COMPLEX_QUERY_OPTIMIZATION_PLAN.ko.md)
* **2-Tier Query Execution Engine Architecture Specification**:  
  [`doc/internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md`](internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md)
* **OLTP Transactional Benchmarks & Tuning Guide**:  
  [`doc/BENCHMARK.md`](BENCHMARK.md)
* **Official User Manual**:  
  [`doc/USER_MANUAL.ko.md`](USER_MANUAL.ko.md)
