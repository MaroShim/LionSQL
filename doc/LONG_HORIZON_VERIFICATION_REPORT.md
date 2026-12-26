# LionSQL v1.0 Long-Horizon Verification Report (24h Soak · 12h Chaos · 12h Fuzzing)

- **Date**: 2026-12-26
- **Target Release**: LionSQL v1.0.0 GA Pre-Release Verification (`v0.98.0` ~ `Unreleased`)
- **Related Documents**:
  - Verification Plan: [`notes/1_0_LONG_HORIZON_VERIFICATION_PLAN.ko.md`](../notes/1_0_LONG_HORIZON_VERIFICATION_PLAN.ko.md)
  - Changelog: [`CHANGELOG.md`](../CHANGELOG.md)
  - Release Gates Overview: [`HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.md`](HOW_RELEASE_GATES_ELEVATE_LIONSQL_VALUE.md)

---

## 1. Executive Summary

Prior to the LionSQL v1.0 GA release, we executed a total of **72 hours of continuous long-horizon verification (24h x 2 + 12h x 2)** across both storage engines (`memengine`, `wiredtiger`) and both wire protocols (`PGWire`, `TDS`). These runs validated both **survivability** (OOM, resource leaks, fragmentation) and **correctness** (data races, index-table symmetry, engine/protocol parity). All tracks completed cleanly with **zero defects**.

| Verification Track | Task ID | Tool / Target | Duration | Key Volume / Scale | Result |
| :--- | :--- | :--- | :---: | :--- | :---: |
| **In-Memory 24h Soak & Fragmentation** | `TEST-OCC-FLAT-4` | `TestCompact_VarLenUpdateFragmentationAndSoak` (`memengine`) | `86400.11s` (24h) | Variable-length `UPDATE` fragmentation & AOF compaction | **PASS** (0 errors) |
| **WiredTiger 24h Soak** | `DURA-SOAK-1` | `cmd/soaktest` (`wiredtiger`, 8 workers) | `24h` | `17,276,547` ops (`200.0 ops/s`), `9,429,987` commits | **PASS** (leak ratio `1.00`) |
| **12h `-race` Mixed Chaos Audit** | `CHAOS-INVARIANT-AUDIT-1` | `cmd/chaosaudit -engine=both` (`-race`, 4 workers) | `12h0m0.934s` | `58,546,543` ops (`mem` `47.5M` + `wt` `11.0M`), `1,440` audits | **PASS** (0 races, 0 violations) |
| **12h Differential & Protocol Fuzzing** | `FUZZ-LONG-HORIZON-PARITY-1` | `cmd/spec_fuzz -oracle=all -protocol=true` (4 workers) | `12h0m0.378s` | `468,831` tables, `11,376,837` queries (`263.4 QPS`) | **PASS** (0 discrepancies) |

---

## 2. Detailed Track Results

### 2.1. 24-Hour Continuous Stability Soak Tests (Completed 2026-12-18)

1. **In-Memory (`memengine`) — `TEST-OCC-FLAT-4`**
   - Target: `TestCompact_VarLenUpdateFragmentationAndSoak`
   - Duration: **`86400.11s`** (24 hours)
   - Scope: Long-duration variable-length `UPDATE` fragmentation and AOF compaction stability
   - Result: **0 errors, PASS**

2. **WiredTiger (`wiredtiger`) — `cmd/soaktest`**
   - Configuration: `8` workers, target load `200.0 ops/s`, `24h` continuous execution
   - Throughput:
     - Total operations: **`17,276,547` ops**
     - Acknowledged commits: **`9,429,987`**
     - Retryable conflicts: `73,119` (`SQLSTATE 40001`)
     - Errors: **`0`**
   - Accounting invariant: **`SUM(balance) = 1000000`** preserved throughout
   - Resource leak & latency stability (final / initial ratio):
     - `rss_kb`: `266,656 KB` (ratio **`1.00`**)
     - `goroutines`: `28` (ratio **`1.00`**)
     - `open_fds`: `32` (ratio **`1.00`**)
     - `p99_latency_us`: `4,232 us` (ratio **`1.00`**, `p50=1.10ms`)

---

### 2.2. 12-Hour `-race` Mixed Chaos & Global Invariant Audit (`CHAOS-INVARIANT-AUDIT-1`, Completed 2026-12-25)

- **Command**:
  ```bash
  ./bin/chaosaudit-race -engine=both -duration=12h -workers=4 -audit-interval=30s
  ```
- **Scope**:
  - 4 concurrent workers executing randomized mixes of `INSERT`, variable-length `UPDATE`, `DELETE`, nested `SAVEPOINT` (`SAVE TRANSACTION` / `ROLLBACK TO`), `ALTER TABLE ADD/DROP COLUMN`, `CREATE/DROP INDEX`, and `VACUUM`.
  - Every 30 seconds, a barrier pauses workers for a global invariant audit verifying:
    1. 1:1 symmetry between secondary index (`_idx_*`) scans and full table scans (0 orphan or missing keys).
    2. Zero tuple decode errors and zero stale plan-cache entries across concurrent DDL changes.
    3. Zero `PK`/`UNIQUE` duplicates and exact `SUM(bal)` accounting invariants.
- **Final Results (`exit code 0`)**:

| Engine | Seed | Total Ops | Audit Passes | Elapsed Time | Data Races / Violations |
| :--- | :--- | :---: | :---: | :---: | :---: |
| **`mem`** | `1798127459990883000` | **`47,499,244`** | `720` | `6h0m0.097s` | **0 / 0** |
| **`wiredtiger`** | `1798127459991883003` | **`11,047,299`** | `720` | `6h0m0.837s` | **0 / 0** |
| **Total** | - | **`58,546,543`** | **`1,440`** | **`12h0m0.934s`** | **0 / 0** |

---

### 2.3. 12-Hour Differential / Metamorphic & Wire Protocol Parity Fuzzing (`FUZZ-LONG-HORIZON-PARITY-1`, Completed 2026-12-26)

- **Command**:
  ```bash
  ./bin/spec_fuzz -duration=12h -oracle=all -protocol=true -max-discrepancies=10 -report-interval=5m -v=false
  ```
- **Scope**:
  - Randomized schemas (`TINYINT`, `DECIMAL(10,2)`, `VARCHAR(MAX)`, `BIT`, `DATETIME`), composite indexes (`DESC INCLUDE`), boundary values (`-9223372036854775808`, `9223372036854775807`, 3-valued `NULL` logic), joins, subqueries, and mutations.
  - **Dual-Engine Parity**: `memengine` vs `wiredtiger`.
  - **Logical / Metamorphic Oracles**: `NoREC`, `TLP`, and `PQS`.
  - **Wire Protocol Parity**: In-process `Coordinator.ExecuteSessionSQL` vs `PGWire(:5433)` vs `TDS(:1433)` checking row counts, `NULL` distinction, normalized values, and error parity (`22003`, `42883`, etc.).
- **Final Results (`exit code 0`)**:
  - Elapsed Time: **`12h0m0.378s`**
  - Effective Seed: **`1798170705086923000`**
  - Tables Fuzzed: **`468,831`**
  - Queries Evaluated: **`11,376,837`** (**`263.4 QPS`**)
  - Discrepancies Detected: **`0`**
  - TDD Defect Files Generated (`test/spec_defects`): **`0`**

---

## 3. Real Defects Discovered and Fixed

During long-horizon high-contention runs and CI `-race` verification, two subtle concurrency defects were discovered and permanently fixed:

### 3.1. `memengine` `txPool` Double-Rollback Reuse Causing `ErrTxClosed`
- **Discovery**: Earlier `chaosaudit-race` runs surfaced `[DELETE] execVBDEDML(explicit=false, eph=true): transaction is already closed` after 2.2M ~ 20.3M ops (`worker 3` / `worker 2` / `worker 1`).
- **Root Cause**:
  - Ephemeral transaction paths combined `defer func() { _ = tx.Rollback() }()` with explicit `_ = tx.Rollback()` on error branches.
  - The first `Rollback()` returned `*memengine.Transaction` to `eng.txPool`. Before the deferred `Rollback()` ran, another worker popped the exact same pointer from `txPool` (`inPool = false`, `closed = false`).
  - The stale deferred `Rollback()` then passed the `if tx.inPool` check and forcibly closed and wiped the other worker's live transaction. Because both workers synchronized on `tx.mu.Lock()`, Go's `-race` detector did not flag a data race.
- **Root-Cause Fix**:
  - `pkg/storage/memengine/tx.go`: Changed `txPool` to recycle only internal containers (`*txScratch`) instead of `*Transaction` pointers, detaching `tx.scratch` on `Rollback()` so stale pointers can never mutate or close a recycled transaction (`[RULE:DoubleCloseSafety]`).
  - `pkg/engine/session.go`: Added `rolledBack atomic.Bool` to `sessionTxWrapper` to make `Rollback()` idempotent.
  - Regression test: `pkg/engine/session_tx_wrapper_test.go` (`TestSessionTxWrapper_DoubleRollbackDoesNotCloseRecycledTx`, `-race` PASS).
- **Verification**: Subsequent 12-hour `chaosaudit-race` run completed **`47,499,244`** `mem` ops + **`11,047,299`** `wiredtiger` ops with **`0` `ErrTxClosed` errors**.

### 3.2. `RowLockQueue` Cold-Start 24-Worker Burst Retry Exhaustion
- **Discovery**: GitHub Actions `Dual-Engine & NoREC Differential Fuzzing` (`TestPGWire_WritableCTE_ReserveContention`, `-race`) failed on `worker 2 iter 0` with `SQLSTATE 40001`.
- **Root Cause**: When 24 workers entered `attempt == 0` simultaneously while `HasActiveOrHot()` was still `false`, the extended retry budget after acquiring `heldLock` (`maxRetries + 16 = 19`) was smaller than the number of in-flight unqueued workers (24).
- **Fix**: Increased the bounded `RowLockQueue` extended retry ceiling to `+48` across `pkg/proc/runtime/vm.go`, `pkg/engine/sqlexec_explain.go`, and `pkg/engine/prepared_dml.go` (`[RULE:BoundedBuffers]`).

---

## 4. Test Harness Improvements
- `cmd/chaosaudit/main.go`, `pkg/speckit/runner/runner.go`: Raised harness-internal `SlowThreshold` to `500ms` to reduce noise under `-race` instrumentation and concurrent DDL storms (product default `DefaultSlowQueryThreshold = 50ms` remains unchanged).
- `cmd/chaosaudit/main.go`: Added explicit SQL step tags (`[BEGIN]`, `[UPDATE]`, `[INSERT]`, `[ROLLBACK_SP]`, `[COMMIT]`, `[DELETE]`, `[DDL]`, `[VACUUM]`, `[SELECT]`) for immediate failure pinpointing.

---

## 5. Conclusion

- **Survivability (24h x 2)**: Memory, FD, goroutine, and `p99` latency leak ratios all `1.00`, accounting invariants preserved, `0` errors.
- **Concurrency Correctness (12h `-race` Chaos)**: `58,546,543` total ops across `1,440` audit passes with `0` data races and `0` invariant violations.
- **Logical & Protocol Parity (12h Fuzzing)**: `468,831` tables and `11,376,837` queries evaluated with `0` engine, oracle, or wire-protocol (`PGWire`/`TDS`) discrepancies.

All long-horizon verification tracks required for LionSQL `v1.0.0 GA` (`TEST-OCC-FLAT-4`, `CHAOS-INVARIANT-AUDIT-1`, `FUZZ-LONG-HORIZON-PARITY-1`) are now complete.
