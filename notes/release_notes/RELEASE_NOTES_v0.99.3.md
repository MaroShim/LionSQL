# LionSQL v0.99.3 Release Notes

> - **Release Date**: 2027-01-02
> - **Release Version**: `v0.99.3`
> - **Baseline Commit**: `f35720a2` (57 commits since `v0.99.2`)

---

## 1. Release Highlights

LionSQL `v0.99.3` focuses on differential oracle parity, native fuzzing resilience, adversarial audit remediation, and migration observability:

1. **Exact `DECIMAL`/`NUMERIC` & Schema-Driven Wire Type Propagation (`ADR-040`)**:
   - Implemented 128-bit TDS `TypeDecimalN`/`TypeNumericN` wire encoding and propagated schema metadata across subqueries, CTEs, views, `ABS`/`NULLIF`/`COALESCE`, and `OUTPUT` clauses (`522cd17e`, `cf92a0fc`, `5555f876`).
   - Refined PGWire OID inference for `CAST(... AS SMALLINT|BIGINT)`, `SUM`/`COALESCE`, and integer arithmetic (`1d32bf83`, `b12f0e69`).
   - Added **Invariant 20** guarding `float64`-to-`int64` narrowing casts (`8f35fe56`).
   - Matched SQL Server 2022 `Msg 8152` (truncation) for >8,000-byte implicit string-to-int coercion in `CheckTsqlNumericCoercion` (`80cdd963`).
2. **20 Native Go Fuzz Targets & Crash Fixes (`ADR-042`)**:
   - Added 20 `func Fuzz*` targets across API, auth, virtual catalog, CDC, execution, planner, Pratt/ANTLR parsers, `sqlutil`, storage codecs, WAL replay, PGWire, and TDS plus `scripts/run_native_fuzz.sh` (`b6b3a632`).
   - Fixed real fuzz-discovered bugs: `ParseFilter` infinite loop on lone `!`/`&`/`|` (`681a05f4`), `ParseCTEs` trailing `AS` panic (`251fe126`), and `ParseCTEs` invalid UTF-8 byte-offset panic (`7f86f1de`).
3. **Adversarial Audit Remediation (`v0.99.2..HEAD`)**:
   - Resolved all 18 findings across WiredTiger, engine, proc, planner, PGWire, and TDS (`df49b8e9`) with regression tests (`6072f39b`).
   - Fixed PK-move deadlocks (`99d62de5`), DDL savepoint rollback metadata handling (`5aa5a0f0`), trigger/UDF hydration on startup (`469b2a16`, `847daf64`), and `docmost` PL/pgSQL stub fallback (`44cb8835`).
4. **Opt-In Compatibility & Translation Fallback Tracing (`OBS-COMPAT-TRACE-1`, `ADR-041`)**:
   - Added zero-overhead `atomic.Bool`-gated counters (`antlr_fallback`, `plpgsql_stub`, `pg_trigger_rewrite`, `dml_slow_fallback`) and bounded `-dev` `[COMPAT-TRACE]` logging in `pkg/sqlutil/compat_trace.go` (`8394e9d1`).
5. **Architecture & Release Hygiene**:
   - Synced chronological `ADR-033` through `ADR-052` in `doc/ADR.md` and added a pre-tag ADR sync checklist step in `doc/RELEASE_AUTOMATION_GUIDE*.md` (`01088a21`).

---

## 2. Verification Summary (`93e7d144`)

- **Gate 0.2 (Zero-Tampering Oracle)**: PASS (zero `*.slt` or corpora modifications)
- **Gate 1 (Packages, E2E, `spec_defects`)**: 43/43 PASS (`1m51s`)
- **Gate 2 / 2B (Smoke & UAT)**: `memory` 13/13, `wiredtiger` 13/13, `uat_100.sh`, `uat_extended.sh` PASS
- **Gate 3 (SLT & Fuzz)**: SQLLogicTest 90/90 (`380,184` queries), `slt_proc`, DualPath, `spec_fuzz 5s` (`1,172` queries, 0 discrepancies)
- **Gate 4 (Chaos, Crash, Soak)**: `TestTxRigor_` (`-race`), `crashtest` `memory` 3/3 (`4,346` tx) & `wiredtiger` 3/3 (`4,353` tx), `soaktest 5s` (0 errors)
- **Gate 5 (TPC-C)**: `memory` `1,008,723 tpmC` / `37,401 TPS` (0 aborts), `wiredtiger` `878,805 tpmC` / `32,634 TPS` (0 aborts)
- **Gate 6 (Live PG16 & MSSQL Oracles)**: PG16 `99.97%` (`-seed -1`) / `99.73%` (`-seed 0`), MSSQL `99.97%` (`-seed -1`) / `99.99%` (`-seed 0`)
- **Gate 7 (Real-World Apps)**: 17/17 Docker apps PASS, 0 FAIL (`154.5s`)
- **Native Go Fuzzing**: 20/20 targets PASS
- **GitHub Actions**: `Nightly 6-Gate Release Verification` (`53227034022`), `Dual-Engine & NoREC`, `Static Bug Review` all `success`
