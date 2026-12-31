# LionSQL Architecture Spec-Out Decisions (`doc/SPEC_OUT_DECISIONS.md`)

> - **Initial Date**: 2026-11-06
> - **Last Updated**: 2026-12-31 (`v0.99.2`)
> - **Korean Version**: [`SPEC_OUT_DECISIONS.ko.md`](SPEC_OUT_DECISIONS.ko.md)
> - **Purpose**: Record the 26 technical features permanently excluded (Spec-Out) from LionSQL — Negative Knowledge — so engineers and AI agents do not reinvent rejected layers or regress the architecture.

---

## 1. Design Philosophy

In database engineering, deciding **what NOT to build** matters as much as deciding what to build. Unbounded feature growth degrades:
1. **Sub-microsecond latency** via extra indirection, branches, and cache-line bouncing.
2. **Concurrency integrity** by mixing incompatible transaction models and breaking `[RULE:LockHierarchy]`.
3. **Single-binary simplicity** by pulling in external daemons or heavy runtimes (`[RULE:StaticBinary]`).

Under `[RULE:RadicalKISS]`, LionSQL permanently excludes the following 26 items.

---

## 2. Permanently Spec-Out Decisions

1. **Duplicate PL/pgSQL Interpreter**: One procedural VM (`pkg/proc` T-SQL VDBE) serves both TDS and PGWire. Avoids maintaining two separate procedural engines.
2. **Legacy XML DML / XQuery**: Excluded for binary size and GC pressure. Use native JSON functions (`ISJSON`, `JSON_VALUE`, `JSON_MODIFY`, `JSON_QUERY`).
3. **In-Memory OCC Background Vacuum**: Private transaction workspaces swap atomically on commit and are discarded on rollback, leaving no dead-tuple chains.
4. **POSIX Shared Memory (`/dev/shm`) Arrow IPC Snapshots**: Fragile container limits (64MB `/dev/shm`), CPU spikes, and IPC lock contention. Use 1-writer multi-reader WAL/CDC streaming.
5. **Distributed 2PC Coordinator (XA / MS DTC)**: Blocking network failure modes conflict with LionSQL's Scale-Up First (1M+ tpmC) goal. Use WAL replication and app-level sagas.
6. **In-Kernel OAuth2 Browser Redirect Flows**: Database kernels must not make outbound Internet HTTP calls. Use client-side token exchange (`POST /api/auth/token-exchange`).
7. **In-Kernel Large BLOB Storage / Image Resizing**: Causes CPU/memory starvation on OLTP paths. Store objects in S3-compatible storage and keep URLs/metadata in LionSQL.
8. **Immature Pure-Go Storage Backends (Pebble/bbolt) as Primary Engine**: Proven WiredTiger MVCC and LionSQL's 256-shard In-Memory OCC remain the standard engines for `v1.0`.
9. **In-Kernel Real-Time Slow-Query Webhooks (`OBS-3`)**: Outbound HTTP bursts risk goroutine leaks and socket exhaustion. Export `/metrics` for Prometheus/Alertmanager pull scraping.
10. **Embedded Wasm UDF Sandbox (`wazero`)**: Adds binary bloat, JIT latency, and memory-copy overhead. Use Go native zero-alloc UDF SPI (`RegisterScalarFunction`).
11. **Forced Single-Tier Bytecode Lowering for Complex Analytical SQL (`ARCH-2TIER-1`)**: Keep the 2-tier hybrid engine: VDBE bytecode for OLTP CRUD/procedures, Volcano CBO pipeline (`OpRelQuery`) for complex relational queries.
12. **Full Columnar Vectorized Rewrite**: Hurts single-row OLTP latency. Use 1,024-row chunked streaming iterators (`ChunkedIterator`).
13. **MySQL-Specific DML & Flat 8-Column `EXPLAIN`**: Reject `ON DUPLICATE KEY UPDATE` and comma `LIMIT offset, count` in favor of `ON CONFLICT DO UPDATE` and `MERGE`; keep tree/JSON `EXPLAIN`. Accept only low-risk MySQL conveniences (`SHOW TABLES`, `DESC`, backtick identifiers).
14. **In-Memory Varint / Bit-Packed Record Compression**: Sequential decoding kills O(1) fixed-offset reads. Use pointer-free flat records (`MemoryCompact`).
15. **In-Memory Partial Column Delta Workspaces (`PERF-OCC-DELTA-1`)**: Overlay chains add anomaly risk on reads/indexes. Keep atomic row-level flat-record workspaces.
16. **Single-Query Intra-Query Parallelism (`ARCH-INTRA-QUERY-PARALLEL-1`)**: Excluded where it starves OLTP workers; heavy OLAP delegates to DuckDB via CDC.
17. **Complex Correlated Aggregate AST Decorrelation**: High risk of Count Bug and 3VL distortion. Use per-query bounded memoization (`PERF-SUBQUERY-MEMO-1`).
18. **In-Memory OCC Global Epoch Zero-Lock Snapshots**: Long reads delay reclamation and bounce cache lines. Keep 256 cache-line-padded shards with pointer-free flat records.
19. **Partial / Delta WAL Logging (`WAL-DELTA-1`)**: Forces Read-Modify-Write on recovery/replay and complicates composite index undo. Keep O(1) full-row WAL logging with group commit.
20. **In-Process Graceful Reboot on `USE <dbname>`**: Destroys active sessions and blocks cross-DB joins. Implemented **logical 3-tier composite keys (`__db_<dbname>_*`)** (`ARCH-LOGICAL-NAMESPACE-1`, Stage 1-2 DONE) instead.
21. **Virtual Tombstone Masking for Mid-Table `DROP COLUMN`**: Adds permanent decoding indirection to the hot path. Under `Invariant 13`, empty/small tables (`< 10,000` rows) allow inline re-encoding for any column position, while tables with `>= 10,000` rows fail closed (`ErrDropColumnTooManyRows`) and direct operators to Copy-and-Switch.
22. **32-Shard `PlanCache` Partitioning (`PERF-CACHE-SHARD-1`)**: `PlanCache` is ~99.9999% read-only (`~15ns` lookup). Sharding adds LRU fragmentation for zero measurable TPS gain.
23. **In-Place 8-Byte Header Slicing in `tdsStreamWriter`**: Wire allocations are already 0 allocs/op and TCP `write` (`~5us`) dominates. Keep pooled `tdsStreamWriter` + `tdsFramePool`.
24. **Splitting `QueryResult.Rows` into `LazyRows` / Flagged Paths**: Fragments contracts across REST API, Web Studio, procedures, and thousands of tests. Keep the single `QueryResult` contract; wire fast paths read positional `res.Values` directly.
25. **General-Purpose Inverted Index (`USING GIN`)**: $W$-key per-row write amplification degrades OLTP TPS and complicates dual-engine transaction parity. Use expression B+Tree indexes for JSON and precompiled streaming scan for `tsvector`/`tsquery` (delegate huge corpora to dedicated search engines like Meilisearch).
26. **Embedding DuckDB Directly Inside LionSQL Core (`ARCH-HTAP-WRAPPER-SPEC-OUT`)**: Dialect mismatches and supervisor complexity are unnecessary when decoupled Apache Arrow IPC CDC streaming (`GET /api/cdc/stream?format=arrow`) already loads 100k concurrent commits into DuckDB in `0.68s`. See [`doc/CDC_DUCKDB_INTEGRATION.md`](CDC_DUCKDB_INTEGRATION.md), [`scripts/duckdb_arrow_worker.py`](../scripts/duckdb_arrow_worker.py), and [`scripts/duckdb_pg_server.py`](../scripts/duckdb_pg_server.py).
