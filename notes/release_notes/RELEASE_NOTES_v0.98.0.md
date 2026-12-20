# LionSQL v0.98.0 Release Notes (`notes/release_notes/RELEASE_NOTES_v0.98.0.md`)

(한국어 릴리즈 노트: [RELEASE_NOTES_v0.98.0.ko.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.98.0.ko.md))

> - **Preparation Date**: 2026-12-20
> - **Target Release Date**: 2026-12-21
> - **Release Version**: `v0.98.0` (Full-System Completeness Audit, 24h Dual-Engine Soak, Directus/GUI Parity & Performance Scaling)
> - **Milestone Theme**: **24-Hour Dual-Engine Stability Soak Pass, Full-System P0/P1 Audit Remediation, Directus 12.6.0 / SSMS / Azure Data Studio / DbGate Compatibility, Phase 3 Partial `GROUP BY` & `RawBatchCursor`, and 100-Step Black-Box UAT**

---

## 1. Release Highlights

LionSQL `v0.98.0` consolidates **180+ commits** since `v0.97.0`, focusing on **production hardening, 24-hour continuous stability verification, real-world BI/admin GUI tool compatibility, and OLAP/OLTP throughput improvements**:

- **24-Hour Continuous Stability Soak Verification (Both Engines)**:
  - **In-Memory OCC (`memengine`)**: `TestCompact_VarLenUpdateFragmentationAndSoak` passed (`86,400.11s`, `0` errors).
  - **WiredTiger (`cmd/soaktest`)**: `24h` continuous run (`8` workers, `200.0 ops/s`, `17,276,547` ops, `0` errors, `9,429,987` commits, `SUM(balance)=1000000`) passed with `1.00x` flat RSS (`266,656 KB`), goroutine (`28`), FD (`32`), and p99 latency (`4.23 ms`) ratios.

- **Full-System Completeness & Security/Storage Hardening**:
  - Resolved P0/P1 defects across Tx/Savepoints, Storage, Execution, Planner, VDBE, PGWire/TDS, Auth/RBAC/RLS, Replication, Backup/PITR, CDC, Mailer, Web Studio, and JS SDK (`b3babfba`, `3bed098c`, `c50fe670`).
  - Enforced strict authentication & RLS guards across cluster replication (`Bearer` empty-token guard), PGWire `COPY` & TDS `INSERT BULK` RBAC, `CREATE USER ... FOR LOGIN ...` principal resolution, `/api/cdc/stream` & `/export` RLS filtering, and `decodeBinaryArray` OOM protection.
  - Fixed WiredTiger `TypeTime` decode (`IVal`/`TVal`), `TxReadCache` table normalization & stale pair invalidation, `GatherIterator` abort deadlock, `SortIterator` spill type preservation, `ANTI_NULL_AWARE` `MergeJoin` guard, and VDBE `SAVEPOINT`/`EXEC(@sql)`/`sp_prepare DEFAULT`/`CHARINDEX` panics.

- **Real-World Tooling, ORM & Protocol Compatibility**:
  - Added full **Directus 12.6.0** E2E compatibility on both PGWire (`:5433`) and MSSQL TDS (`:1433`), **GORM**/**`psql`**/**DBeaver** E2E validation (`test/e2e/pg_tooling_validation_test.go`), **DbGate** PGWire `pg_class` deduplication, and **Azure Data Studio / SSMS** SMO `TypeNText`/`TypeText`/`TypeImage` RPC and `sys.configurations` support.
  - Added PostgreSQL array overlap operator (`&&`) and general `ANY()` / `ALL()` array comparisons.

- **OLAP/OLTP Performance & Automated Quality Gates**:
  - Added `RawBatchCursor` / `WTCursor.NextRawBatch` C-Go batch fetch (`256x` fewer CGo round-trips), `GatherIterator` worker-local `GROUP BY` partial aggregation (`MaxWorkerLocalGroupByKeys = 8192`), automatic WiredTiger `WTCacheSize` (~35% RAM) & eviction thread scaling, online `WT_SESSION.compact`, and lock-free `tablesMapSnap` in `WTTx.getTableLocked` (`+10.0%` 10W/100C WiredTiger `tpcc-runtime` throughput to `925,930.75 tpmC`).
  - Added **Web Studio Performance & Index Advisor Wizard** (`STUDIO-PERF-WIZARD-1`), **100-Step UAT Checklist & Automated Runners** (`scripts/uat_100.sh`, `scripts/uat_extended.sh`) in Nightly Gate 2B, `ci-lint.yml` (`golangci-lint`, `govulncheck`), and strengthened `speckit-oracle` differential fuzzing (`99.93%` PG16 / `99.74%` SQL Server, 0 row/value mismatches over 10m runs).

---

## 2. Detailed Changes

### 2.1. Storage, Transactions & Durability
- **Lock-Free WiredTiger Schema Snapshot**: Added `tablesMapSnap` (`atomic.Pointer`) in `WTTx.getTableLocked` (`pkg/storage/wiredtiger/wt_engine.go`), eliminating per-transaction `TableSchema.Clone()` allocations.
- **Scale-Up & Online Compaction**: Added automatic WiredTiger cache (`~35%` RAM) & eviction thread scaling (`ResolveAutoWTCacheSize`, `ResolveAutoEvictionThreads`), `SessionPool` 60% parallel OLAP worker cap, non-WAL `AutoAnalyzer` hook, and online `WT_SESSION.compact` (`CompactTable`, `VACUUM`, `TTL` sweep).
- **Codec, Cache & Recovery Fixes**: Restored `IVal`/`TVal` in `DecodeTupleValue`/`DecodeMsgpack` for `TypeTime`, normalized `TxReadCache` keys and cleared stale paired `Row`/`Record` entries, stopped descending WiredTiger index scans at `\x00NULL` upper bounds, prevented `memengine` WAL/AOF/savepoint races and `WTTx.RollbackTo` UAF, and enforced fail-closed `archive_manifest.json` handling.

### 2.2. Query Engine, Planner, VDBE & Builtins
- **Parallel & Analytical Execution**: Implemented `RawBatchCursor` slab packing and `GatherIterator` worker-local `GROUP BY` partial aggregation; preserved `Decimal`/`DateTime`/`Binary` types across `SortIterator` disk spills; fixed `GatherIterator` worker-abort feeder deadlock, `HashJoinIterator` `ownedArena` leak & `buildSide == "LEFT"` Bloom pushdown, `ANTI_NULL_AWARE` `MergeJoin` selection, and premature `RIGHT`/`FULL` filter pushdown.
- **Expression Consolidation & Guards**: Removed the legacy 3rd AST interpreter (`pkg/proc/evaluator.go`), unified casts behind `proc.EvalCastData`, eliminated all 23 SQL `strings.LastIndex(..., ".")` and 9 `strings.Split(..., ",")` calls (`HEUR-DOT-COMMA-SPLIT-1`), and guarded VDBE `SAVEPOINT`/`EXEC(@sql)`/`sp_prepare DEFAULT` and `CHARINDEX` UTF-8 expansion panics.
- **SQL Features**: Added PG `&&` array overlap and `ANY()`/`ALL()` comparisons, `IndexOnlyScan` `LIKE` guard on `VARCHAR` indexes, and `QueryResult.ColumnTypes` propagation across derived tables and `SELECT INTO`.

### 2.3. Wire Protocols, Security, Web Studio & Operations
- **Security, Auth, RBAC & RLS**: Preserved existing admin passwords across restarts, blocked TDS RPC SQLi, enforced `DENY` precedence, fixed `Bearer` empty-token cluster replication bypass, enforced fail-closed RBAC on PGWire `COPY` & TDS `INSERT BULK`, resolved `FOR LOGIN` principals across PGWire/TDS, normalized table names in `RLSManager` & `APIKey.CheckTableAccess`, enforced RLS on `/api/cdc/stream` and `/export`, fixed `CanUpdate` case collisions & filter escaping, and checked parent directory symlinks in `validateAdminFilePath`.
- **PGWire / TDS / Error Parity**: Unified `PGSQLSTATE` & MSSQL error code mappings via `storage.LookupErrorCode`, hardened truncated PGWire/TDS frame checks (`08P01`), bounded `decodeBinaryArray` against OOM, consumed 4-byte PLP terminators on empty `VARCHAR(MAX)` bulk rows, fixed DbGate PGWire duplicates, and added Azure Data Studio/SSMS RPC & `sys.configurations` parity.
- **Web Studio, SDK & Replication**: Added Performance & Index Advisor Wizard (`authFetch`-wired), fixed FK modal jump (`loadCurrentTable`), `ForeignKeyDTO` column badges, authenticated backup/SSE, JS SDK `exec()`/`record_change`/`X-API-Key`, and `ReplicationClient.sendAck` JSON field alignment (`node_id`/`acked_lsn`).

---

## 3. Verification & Quality Gates

- **Full Go Test Suite (`go test -tags wiredtiger -p 2 ./...`)**: 100% PASS across all packages including `test/slt`, `test/slt_proc`, `test/e2e`, `test/spec_defects`, and `test/fault_injection`.
- **24-Hour Soak Tests**: Both `memengine` (`86,400.11s`) and `wiredtiger` (`17,276,547` ops) passed with zero errors and zero resource leaks.
- **Differential Oracle (`speckit-oracle`, 10m `-seed 0`)**: PG16 (`99.93%` pass, 0 row/value mismatches) and SQL Server (`99.74%` pass, 0 row/value mismatches).
- **UAT & Static Analysis**: `scripts/uat_100.sh` (`94 AUTO PASS / 6 MANUAL`), `scripts/uat_extended.sh` (`8/8 PASS`), and `golangci-lint` (`0 issues`).
