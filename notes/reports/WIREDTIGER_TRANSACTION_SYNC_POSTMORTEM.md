# Postmortem: WiredTiger `transaction_sync` 96% TPS Collapse & 4-Layer Lockdown (`notes/reports/WIREDTIGER_TRANSACTION_SYNC_POSTMORTEM.md`)

> - **Initial Date**: 2026-11-08
> - **Last Updated**: 2026-12-31 (`v0.99.2`)
> - **Korean Version**: [`WIREDTIGER_TRANSACTION_SYNC_POSTMORTEM.ko.md`](WIREDTIGER_TRANSACTION_SYNC_POSTMORTEM.ko.md)
> - **Related Tasks**: `WT-LOCKDOWN-1`, `PERF-REGRESSION-RECOVERY-1`
> - **Invariant**: `GEMINI.md` [Invariant 10]

---

## 1. Summary

Enabling `transaction_sync=(enabled=true)` (even with `method=none`) in WiredTiger's `wiredtiger_open` config caused a **96.7% throughput collapse (146,000 TPS -> 4,800 TPS)**. Over 8 days, it was accidentally re-introduced **five times** under the guise of "durability hardening" before being permanently sealed with a 4-layer lockdown.

---

## 2. Why `method=none` Still Destroyed Concurrency

A common misconception is that `transaction_sync=(enabled=true,method=none)` is free because it skips `fsync`.

In WiredTiger's C kernel (`src/txn/txn.c`, `src/log/log.c`):
- **Without `transaction_sync` (`log=(enabled=true)` only)**: Workers reserve log buffer slots atomically and commit concurrently without global mutex contention.
- **With `transaction_sync=(enabled=true,method=none)`**: `__wt_txn_commit` acquires the **global transaction sync mutex/condition variable (`WT_TXN_GLOBAL::sync_cond` / `txn_sync_lock`)**, forcing all 100 concurrent workers into a single-file queue even when no `fsync` runs.

This matches MongoDB's documented WiredTiger architecture (`SERVER-16527`, `WT-2041`): keep `transaction_sync` off globally and rely on `log=(enabled=true)` + background periodic flush (`startPeriodicSync` at 1s intervals) + group commit (`syncUpTo`).

---

## 3. Crash Recovery Verification (`kill -9`)

Running `./bin/crashtest -rounds 10 -workers 4 -engine wiredtiger` (repeated unannounced `SIGKILL` during active transfers):
- **Result**: `10/10 PASS` in `11.192s`
- **Acknowledged transactions preserved**: `19,684` (0 lost, 0 corrupted)

`transaction_sync` was completely unnecessary for durable crash recovery.

---

## 4. The 4-Layer Lockdown

1. **Layer 1 (Runtime Panic)**: `wt_engine.go` panics in `Open()` if `transaction_sync` appears in `WiredTigerOpenConfig`.
2. **Layer 2 (Unit Invariant Test)**: `TestWiredTiger_ConfigInvariant_NoTransactionSync` fails CI if `transaction_sync` is present or `log=(enabled=true)` is missing.
3. **Layer 3 (Performance Gate)**: `TestWiredTiger_TransferFundsPerfGate` (8 workers, 1,000 ACID transfers) fails if throughput regresses below threshold.
4. **Layer 4 (Architecture Contract)**: Codified in `GEMINI.md` [Invariant 10].

---

## 5. Recovery Numbers

| Benchmark | With `transaction_sync` | Restored (`v0.92.0`) | Improvement |
| :--- | :---: | :---: | :---: |
| Banking SP (100 workers) | 4,800 - 5,704 TPS | **127,732.56 TPS** | **26.6x** |
| Banking SP P50 latency | ~17.5 ms | **27.5 us** | **636x faster** |
| TPC-C Kernel (20 workers) | unusable (lock contention) | **783,155.56 tpmC (27,385 TPS)** | Restored |
| TPC-C VDBE Runtime (20 workers) | unusable | **682,725.64 tpmC (24,691 TPS)** | Restored |

### Key Lesson
Encode negative knowledge in **executable tests and runtime guards**, not only in markdown notes.
