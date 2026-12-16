# LionSQL Internals (`doc/INTERNALS.md`)

> - **Created**: 2026-12-07
> - **Engine Baseline**: v0.96.0+
> - **Korean**: [doc/INTERNALS.ko.md](INTERNALS.ko.md)
> - **Related**: [Architecture](ARCHITECTURE.md) | [Physical Table Format](internal/PHYSICAL_TABLE_FORMAT.ko.md) | [User Manual](USER_MANUAL.md) | [Reference Manual](REFERENCE_MANUAL.md)

This document describes the internal data structures, concurrency protocols, bytecode virtual machine, query optimizer, wire framing, and crash-recovery mechanics of the LionSQL database engine.

---

## 1. Storage Engines & Physical Data Layout (`pkg/storage`)

### 1.1. Canonical V2 Binary Tuple Codec (`Invariant 13`)

Every record stored in either `memengine` or `wiredtiger` is encoded using the **V2 4-byte aligned binary tuple format**:

```
+---------------+---------------+-------------------------------+
| Version (1B)  | Flags (1B)    | encodedCols (2B, uint16 LE)   |  <- 4-byte header
+---------------+---------------+-------------------------------+
| NullBitmap (ceil(encodedCols / 8) bytes)                      |  <- 1 bit per column
+---------------------------------------------------------------+
| Dense Non-Null Column Payloads (fixed/var-len sequential)     |
+---------------------------------------------------------------+
```

- **Fail-Fast Header Validation**: Any tuple whose initial byte is not `0x02` is immediately rejected (`ErrInvalidTupleHeader`).
- **Column & Row Bounds**: Maximum `1,024` columns per table (`storage.MaxColumnsPerTable`), `8,060` bytes inline fixed-column limit (`storage.MaxInlineRowSize`), and `16 MB` maximum logical row limit (`storage.MaxRowSize`).
- **Instant Tail DDL**:
  - `ADD COLUMN` requires zero physical data rewrites; older tuples with `encodedCols < schemaCols` are padded on read from column defaults or `NULL`.
  - `DROP COLUMN` is $O(1)$ on trailing columns; middle-column `DROP` on non-empty tables fails closed (`ErrDropColumnNotTail`) in favor of online Copy-and-Switch reorganization.

### 1.2. WiredTiger MVCC Engine (`pkg/storage/wiredtiger`)

- **Lock-Free B+Tree & Hazard Pointers**: Reads traverse B+Tree pages without 2PL shared locks under Snapshot Isolation (`isolation=snapshot`).
- **Zero-`transaction_sync` Invariant (`Invariant 10`)**: `transaction_sync` is strictly prohibited in `wiredtiger_open` to avoid WiredTiger's global C-level commit mutex. Crash durability relies on continuous WAL (`log=(enabled=true)`), WiredTiger group commit, and 1-second background log syncs.
- **64-Shard `activeWriters` Conflict Guard**: Provides immediate write-write conflict detection (`ErrSerializationFailure`) with parity to `memengine`.
- **Single-File Secondary Index Multiplexing (`Invariant 15`)**: All secondary indexes for a table share one physical file (`_idx_<Table>.wt`), namespaced by `<lower(IndexName)>\x00` using binary `WT_ITEM` keys and monotonic order-preserving scalar encodings (`EncodeIndexKeyPart`).

### 1.3. In-Memory OCC Engine (`pkg/storage/memengine`)

- **Row-Level OCC Versioning**: Monotonic `Version uint64` per record; concurrent write-write conflicts fail fast with `ErrWriteConflict`.
- **256-Shard Partitioning & Hybrid Persistence**: Shard-level partitioning eliminates single-lock bottlenecks, while durability combines periodic MessagePack snapshots (`tables.mpk`) with an Append-Only File (`wal.aof`) under configurable `FsyncEverySec`, `FsyncAlways`, or `FsyncNone`.

---

## 2. Concurrency Control & Hotspot Serialization (`pkg/storage/row_lock_queue.go`)

Under high-contention OLTP workloads (e.g., 100 workers updating 10 `warehouse` rows in TPC-C), pure optimistic concurrency control suffers repeated full-transaction rollbacks. LionSQL resolves this with a **Passive Striped FIFO `RowLockQueue` + Stripe Contention Heatmap**:

```
First Attempt (Cold) ──► HasActiveOrHot() / AcquireProactive()
                              │
         [activeLocks == 0 && lastHotNano == 0] ──► Immediate 0-alloc return (Lock-Free)
                              │
         [now >= lastHotNano] ──► CAS reset lastHotNano = 0, return (Lock-Free)
                              │
         [activeLocks > 0 || stripe.hotUntilNano > now]
                              ▼
                    FIFO Stripe Mutex Queue (16,384 FNV-1a stripes)
                              │
On Write Conflict ────► Acquire() marks stripe.hotUntilNano = now + 200ms
                              │
                              ▼
                    Zero-sleep spin/yield retry (runtime.Gosched, ShouldExtendRetry)
```

1. **Zero-Overhead Cold Path**: `AcquireIfContended` performs two atomic loads (`activeLocks`, `lastHotNano`). When no contention has occurred recently, it returns immediately with zero mutex locks and zero heap allocations.
2. **Proactive Hotspot Serialization**: When a write conflict triggers `Acquire`, the target stripe (`FNV-1a(table, pk) & 16383`) is marked hot for `DefaultRowLockHotTTL` (`200ms`). Subsequent workers entering `AcquireIfContended` proactively queue in FIFO order *before* executing and rolling back their transaction.
3. **Bounded Wait & Cancellation**: Waiters use `sync.Pool`-recycled `rowLockWaiter` channels bounded by `DefaultRowLockTimeout` (`500ms`) and `context.Context`.

---

## 3. Dual-Parser & VDBE Bytecode Virtual Machine (`pkg/proc`, `pkg/proc/runtime`)

### 3.1. Two-Tier Parser Architecture (`Invariant 1`)

- **Tier 1 (Pratt Recursive-Descent Fast-Path)**: Zero-allocation parser in `pkg/proc/lexer.go` and `parser.go` handling standard DDL/DML, control flow (`IF`, `WHILE`, `TRY...CATCH`), and transaction statements in sub-microsecond latency.
- **Tier 2 (ANTLR4 Full-Grammar Fallback)**: Automatically invoked via the `ProcedureFallbackParser` SPI on complex T-SQL/PostgreSQL syntax (`WITH RECOMPILE`, multi-part identifiers, vendor hints).

### 3.2. VDBE Bytecode VM & `PlanCache`

- **Precompiled `*proc.Program`**: Statements and stored procedures compile into flat register-based bytecode instructions (`OpLoadConst`, `OpEvalExpr`, `OpUpdateWhere`, `OpCallProc`, etc.) cached in `PlanCache`.
- **`sync.Pool` Register Recycling**: `VMFrame` slices and register arrays are pooled across calls to keep interactive stored procedure execution allocation-minimal.
- **Compile-Time `RetrySafe` Analysis**: `ComputeRetrySafety()` marks pure ambient programs free of explicit transaction control (`OpTxBegin`/`OpTxCommit`), dynamic SQL, or `OpPrint` as safe for automatic conflict retry.

---

## 4. Cost-Based Optimizer (CBO) & Volcano Execution (`pkg/planner`, `pkg/cbo`, `pkg/execution`)

- **Planner Binder & Type Inference**: `pkg/planner/binder.go` resolves column references and expression return types (`storage.DataType`), propagating `ColumnTypes` through `PreparedPlan` and `engine.QueryResult` to wire layers.
- **CBO Statistics**: 64-bucket equi-height histograms and Selinger dynamic programming join reordering (`pkg/cbo`).
- **Fast-Path Bypasses**: Single-row primary-key queries (`PlanTierPointLookup`) bypass Volcano iterator construction and execute directly against `storage.Session` (`ExecutePointLookup`).
- **Unified Collation Comparator Injection**: `SortIterator` and `WindowIterator` bind a `ValueComparator` (`NewValueComparator`) once during `SetSessionVars`, eliminating per-row dialect checks across hot sort/aggregate loops.
- **Memory Governor & Circuit Breaker**: Operators (`SortIterator`, `WindowIterator`, `HashJoin`) enforce `work_mem` (`64MB` default) with external merge sort spilling and a 75µs circuit breaker guarding 65% of physical host RAM.

---

## 5. Multi-Wire Protocol Internals (`pkg/wire`, `pkg/wire/tds`)

### 5.1. Superset SQL Dialect (`PG ∪ T-SQL`)

Both `:5433` (PGWire) and `:1433` (TDS) share the same parser and execution engine. Dialect-specific features (`LIMIT`, `ILIKE`, `||`, `::type`, `JSONB`, `TOP`, `ISNULL()`, `EXEC`, `TRY...CATCH`) work on both ports. Execution diverges **only** on 4 mutually incompatible rules:

1. `^` operator: exponentiation (`PGWire`) vs. bitwise XOR (`TDS`)
2. String collation & padding: `CS / NO PAD` (`PGWire`) vs. `CI / PAD SPACE` (`TDS`)
3. Default `ORDER BY` `NULL` ordering: `ASC NULLS LAST` (`PGWire`) vs. `ASC NULLS FIRST` (`TDS`)
4. Transaction error policy: strict `25P02` aborted transaction block (`PGWire`) vs. statement-level / `XACT_ABORT` (`TDS`)

Engine default is `sqlserver` (configurable via `-dialect-preference` / `-dialect` or `LIONSQL_DIALECT_PREFERENCE`). `:5433` auto-binds `postgres` on handshake, and any session can inspect or override its active dialect via `SHOW dialect;` and `SET DIALECT = 'postgres' | 'tsql'`. For full dialect disambiguation and boundary details, see [internal/PROTOCOL_EMULATION_BOUNDARIES.md](internal/PROTOCOL_EMULATION_BOUNDARIES.md) (Section 4.2).

### 5.2. PGWire v3 Batching & Metadata Resolution

- **32KB `bufio` Framing (`pgWireConn`)**: Each PGWire connection wraps `net.Conn` in 32KB `bufio.Reader` and `bufio.Writer`. Extended Query pipelines (`Bind` + `Describe` + `Execute` + `Sync`) are read in a single syscall and flushed once on `Sync`/`Flush`/`SimpleQuery` (or automatically before `Read` blocks on `COPY IN`), reducing syscalls per RPC from ~12 to 2.
- **Column OID Resolution (`resolveColumnOIDsWithTypes`)**: Uses `QueryResult.ColumnTypes` / `PreparedPlan.ColumnTypes` first via `typeToPgOID`, falling back to `inferExprPgOID` (supporting recursive `SUM`/`MIN`/`MAX`/`ABS` and `CASE WHEN` branch precedence) only when static types are unavailable.

### 5.3. TDS 7.x/8.0 Stream & Host Parity (`Invariant 11`)

- Packet framing uses an 8-byte header with `bytes.Buffer` token assembly (`COLMETADATA`, `NBCROW`, `ENVCHANGE`, `DONEPROC`).
- `sys.dm_os_host_info` and SSMS environment batches unconditionally report `"Windows"` (`10.0`) regardless of host OS for full SSMS/SMO compatibility.

---

## 6. Durability, Fail-Closed WAL Recovery & Verification

- **Zero-Truncate WAL Recovery (`Invariant 9`)**: `wal.go` never truncates on mid-file corruption or I/O errors (`EIO`); truncation is restricted strictly to verified partial torn frames at the physical file tail.
- **1-Writer Multi-Reader Replication**: Primary streams WAL LSN records asynchronously/semi-synchronously to read-only replicas with zero distributed 2PC overhead.
- **Differential Oracle Verification (`cmd/speckit_oracle`)**: Continuously validates LionSQL against live PostgreSQL 16 and Microsoft SQL Server instances across DQL duality pairs, DML/transaction snapshots, Prepared Statement parameter bindings (`NULL`, `DECIMAL`, `DATETIME`, `BYTEA`, UTF-8), DDL schema evolution (`FK CASCADE`, `UNIQUE`, `CHECK`), and dialect-specific buckets.
