# LionSQL v0.96.0 Release Notes (`notes/release_notes/RELEASE_NOTES_v0.96.0.md`)

> - **Initial Date**: 2026-12-06
> - **Scheduled Release Date**: 2026-12-07
> - **Release Version**: `v0.96.0` (Stability, Dialect Parity & Enterprise App Compatibility Release)
> - **Milestone Theme**: **External PG16 / MSSQL Differential Oracle Verification (Gate 6), PostgreSQL Case-Sensitive / `NO PAD` / 3VL / TLP Index Guards, WiredTiger Cursor & Snapshot Concurrency Hardening, and 10K+ Session Pooling & `O(1)` PK Lookup Acceleration**

---

## 1. Release Highlights

LionSQL `v0.96.0` focuses on **SQL dialect parity, storage/transaction concurrency stability, and enterprise application compatibility**, consolidating architectural improvements and external differential oracle verification accumulated since `v0.95.0`:

- **External PostgreSQL 16 / SQL Server (MSSQL) Differential Oracle Verification (Gate 6)**:
  - Established the Gate 6 external differential verification pipeline (`cmd/speckit_oracle`), aligning PG16 (`COLLATE "C"`) and MSSQL (CI) behavior to >99% pass rates with zero value mismatches.
  - Refined PostgreSQL dialect (`DialectPostgres`) semantics including case-sensitive string comparisons, `NO PAD` trailing space preservation, `INT32` arithmetic overflow, `25P02` transaction error recovery, and `^` exponentiation vs. `#` bitwise XOR.

- **Collation, 3VL & Planner Index Soundness (`spec_fuzz` TLP 0 Discrepancies)**:
  - Updated `SortIterator` to honor dialect-specific collation (CS vs. CI) and `NULLS FIRST` / `NULLS LAST`, and fixed 3VL folding for always-`UNKNOWN` predicates (`predicateCanBeTrue`).
  - Guarded PostgreSQL case-sensitive `VARCHAR` index scans in `pkg/planner/planner.go` (disallowing unsound CI range bounds and `IndexOnlyScan` on `VARCHAR` indexes while retaining `O(log N)` equality seeks with heap CS re-evaluation) and fixed the `>=`/`<=`/`!=` fallback bug in `pkg/planner/bounds.go`.
  - Verified 0 discrepancies across 193,940 queries and 5,577 tables in 15s 4-worker `spec_fuzz` TLP exploration.

- **WiredTiger Storage & Transaction Concurrency Hardening**:
  - Deferred cursor close in `evictCursors` during active transactions (`cb3f5bf2`).
  - Enforced WiredTiger `schemaEpoch` RWMutex commit latch (`WT-COMMIT-SCHEMA-TOCTOU-LATCH-1`), explicit `isolation=snapshot` on sessions (`0e631cef`), O(1) drop+create with `EBUSY` cursor fallback replacing `session->truncate` (`7b93f430`), and `cursor.Err()` checks across all scan loops (`499cd323`).
  - Completed Elle multi-writer temporal interval verification, 1,152-scenario 3-tier chaos matrix, and savepoint multi-DDL undo fail-closed verification.

- **High-Concurrency Session Pooling & Hot-Path Acceleration**:
  - Added bounded session pooling for 10k+ client multiplexing (`91517e2f`) and single-layer spin/yield conflict retry (`6f01a1f5`).
  - Added `O(1)` `__pk__` `GetRow` seek pushdown (`2e1b9e9b`), CoW `atomic.Pointer` catalog snapshots in `ReadOnly BeginTx` (`53b1e8fe`), and pre-resolved integer slot indices in `ProjectIterator` / `WindowIterator`.

---

## 2. Detailed Changes

### 2.1. Dialect Parity & Wire Protocols (PostgreSQL / T-SQL / Wire)
- **PostgreSQL Compatibility**:
  - Added `ILIKE`, `NOT ILIKE`, and POSIX regex operators (`~`, `!~`, `~*`, `!~*`).
  - Added `CREATE/ALTER/DROP SEQUENCE` DDL and `nextval`, `currval`, `setval`, `lastval`, plus `pg_catalog`/`information_schema` sequence metadata.
  - Enforced `INT32` arithmetic overflow, `COALESCE`/`NULLIF` type matching (`42883`), `^` exponentiation, and `PreparedPlan` dialect propagation across PGWire.
- **T-SQL / TDS Compatibility**:
  - Aligned recursive CTE delta, TVF, DCL, `UNION`/`ORDER BY`, fixed-length `CHAR(N)`/`BINARY(N)` padding, and `CONVERT` style preservation.
  - Fixed `DEFAULT VALUES`, `OUTPUT DELETED`, `SCOPE_IDENTITY`, `@@ROWCOUNT`, `COUNT_BIG`/`STDEV`/`VAR`, `TOP WITH TIES`, and `ERROR_NUMBER() = 8134`.
  - Refined TDS 7.x/8.0 `TypeBitN`/`TypeIntN` promotion and mixed `COALESCE` type precedence.

### 2.2. Query Planner & Execution
- `pkg/planner/planner.go`: Excluded CI secondary index range bounds for `VARCHAR` under `DialectPostgres`, disabled `IndexOnlyScan` on `VARCHAR` indexes under PG CS, and kept `FilterCond` CS validation.
- `pkg/planner/bounds.go`: Guarded `strings.LastIndex(cond, "=")` fallback against matching `>=`, `<=`, and `!=`.
- `pkg/execution/sort.go`, `eval.go`: Honored dialect collation / `NULLS LAST`, `NO PAD` string comparison, and `CastExpr` error propagation.

### 2.3. Storage, Transactions & Verification
- **WiredTiger**: Protected active-tx cursors in `evictCursors`, enforced `isolation=snapshot`, and vendored static WiredTiger 11.3.1 libraries for Linux amd64/arm64.
- **Verification**:
  - Full `go test -tags wiredtiger ./...` suite PASS (with PGWire/DualWire SLT dialect divergence skips).
  - Full `go test -tags wiredtiger -race ./pkg/... ./cmd/... ./tools/...` PASS (0 data races).
  - Added 12-hour WiredTiger soak test report and [`AUDIT_v0.96.0_CONSOLIDATED.ko.md`](file:///Users/maro/Projects/SQLion/notes/reports/AUDIT_v0.96.0_CONSOLIDATED.ko.md).

---

## 3. Upgrade & Release Notes
- Fully compatible with existing `v0.95.0` data directories and WiredTiger/OCC formats.
- `pkg/config/version.go` will be bumped from `0.95.0` to `0.96.0` on final release (`2026-12-07`).
