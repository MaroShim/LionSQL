# LionSQL v0.99.1 Release Notes (`notes/release_notes/RELEASE_NOTES_v0.99.1.md`)

(한국어 릴리즈 노트: [RELEASE_NOTES_v0.99.1.ko.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.99.1.ko.md))

> - **Release Date**: 2026-12-27
> - **Release Version**: `v0.99.1` (Patch Release: Data Safety, FK Concurrency & 3-Tier Namespace Consistency)
> - **Breaking Changes**: None

---

## 1. Summary

LionSQL `v0.99.1` is a patch release completing all three remaining `HARDEN-REVIEW-POST10-1` structural correctness items identified prior to `v1.0.0`:

1. **WiredTiger `ALTER TABLE` / `DROP COLUMN` Snapshot Rollback & `ROLLBACK TO` Integrity (`e61cd139`)**
   - `reencodeTableRowsLocked` now saves pre-alter raw byte snapshots (`oldData`) as `OpUpdate` undo records in `activeWTTx.undoLog` and invalidates `readCache`.
   - Added `RestoreTableSchema` / `RestoreTableSchemaInTx` and `restoreTableSchemaOnRollback` so DDL rollback actions restore schema metadata only after WiredTiger's `Rollback()` / `RollbackTo()` has reverted raw row bytes, fixing silent data corruption when rolling back `DROP COLUMN`.

2. **WiredTiger Foreign Key Write Skew Prevention (`1bfecab1`)**
   - Added 1024-way sharded shared FK reference locks (`wtLockShard.activeReaders`, `acquiredRefLocks`, `spRefLocks`) with deterministic shard-sorted release on commit, rollback, and savepoint rollback.
   - `checkRefLockOnParentUpdateLocked` reads lock-free `tablesMapSnap.Load()` (avoiding `sess.mu -> eng.mu` lock inversion and hot-path contention), and `cursorCurrentPK` avoids redundant `GetRow()` reentry on index FK scans.
   - Preserves full throughput: WiredTiger TPC-C `932,097.69 tpmC` (`34,489.70 TPS`, `0.00%` abort rate, 2W / 10 workers / 5s).

3. **3-Tier Composite Key Mapping (`db.schema.table`) Consistency (`52a7499a`)**
   - Unified logical DB resolution (`__db_<db>_<schema>_<table>`) across DDL, DML, views (`execCreateView`, `execDropView`, `rewriteViewsAsCTEForSession`), and system catalog views (`sys.views`, `sys.objects`, `sp_tables` returning `v.LogicalName()`).
   - Updated `preserveQualifiedOrCleanTableName` to use `sqlutil.FindTopLevelChar` + `sqlutil.SplitTopLevel` so omitted-segment names (`..t`, `master..t`) preserve legacy `CleanSchemaPrefix` behavior.

---

## 2. Verification Results

- **Regression Tests (`a6bd02da`, `-race`)**: Added and verified `TestAuthService_ValueCopySafety_Race`, `TestWT_FK_WriteSkew_ConcurrentStress_ZeroOrphans`, `TestWT_SQL_AlterTable_DropColumn_SavepointWithDMLAndNested`, and `TestWT_ThreeTier_Persistence_Reopen_And_AlterRollback` (5/5 PASS).
- **WiredTiger Crash Recovery (`cmd/crashtest`)**: `10/10 PASS` (`12,784` acknowledged transactions durable across `SIGKILL`, `SIGKILL+DOUBLE_KILL`, `SIGTERM`, and concurrent DDL).
- **Dual-Oracle Differential Fuzzing (`cmd/speckit_oracle`, 10m total)**:
  - **SQL Server (`:11434`, 5m)**: `99.99%` pass rate (`96,577` ops, `0` row/value mismatches, `12` `INT`/`BIGINT` short-circuit order differences).
  - **PostgreSQL 16 (`:5432`, 5m)**: `99.98%` pass rate (`98,897` ops, `0` row/value mismatches, `18` `INT`/`BIGINT` short-circuit order differences).
- **Live SQL Server Builtin Function Parity**: `146/158` (`92.41%`) exact string match, `0` calculation/logic bugs.
- **Compatibility Documentation (`e6afd206`)**: Documented v1.0 Spec-Out boundaries, Post-1.0 roadmap items, and intentional builtin differences in `README.md`, `README.ko.md`, and `doc/TSQL_COMPATIBILITY_MATRIX.ko.md`.
- **CI**: `Static` and `Dual-Engine` workflows green on `a6bd02da`.
