# Trust the Gates, Not Intuition: High-Reliability Database Engineering in the AI Era (`notes/articles/TRUST_THE_GATES_NOT_INTUITION_AI_ERA_ENGINEERING.md`)

> - **Written**: 2026-11-28
> - **Last Updated**: 2026-12-31 (`v0.99.2` — Gate 7 17-app verifier added)
> - **Korean Version**: [`TRUST_THE_GATES_NOT_INTUITION_AI_ERA_ENGINEERING.ko.md`](TRUST_THE_GATES_NOT_INTUITION_AI_ERA_ENGINEERING.ko.md)
> - **Topic**: Automated verification gates in an AI-assisted database codebase
> - **Core Principle**: Trust neither human intuition nor AI confidence — trust only ruthless automated gates.

---

## 1. The Paradox of AI-Assisted Database Engineering

Generative AI compresses weeks of parser, planner, and storage code into minutes. In mission-critical systems like a database engine, that speed creates a dangerous paradox:

> **The faster code is produced, the faster subtle cross-layer heuristic drift accumulates.**

In a database engine with a binary tuple codec, bytecode VM, CBO planner, dual wire protocols (PGWire v3 and TDS), and SQL 3VL semantics, neither a human nor an AI can hold the entire system state in mind. The only reliable defense is **uncompromising automated verification gates**.

---

## 2. A Real Butterfly Effect Caught by Parity Testing

During `v0.95.0` pre-release fuzzing, `fmt.Sprintf("%f", v.FVal)` in `pkg/storage/engine.go` was found to emit unnecessary trailing zeros (`3.141590`) and distort index keys. Changing `Value.String()` to `strconv.FormatFloat(v.FVal, 'g', -1, 64)` fixed the issue and passed storage unit tests.

Two weeks earlier, however, the zero-allocation PGWire row encoder (`pkg/wire/row_encode.go`) had hardcoded `strconv.AppendFloat(..., 'f', 6, 64)` to match the old behavior.

- Legacy encoder output: **`3.14159`** (7 bytes)
- Fast-path encoder output: **`3.141590`** (8 bytes)

No compile error. No panic. Human eyes rarely catch it in manual `SELECT` output. Yet in production it would break checksums, ORM dirty checking, and parity between Simple and Extended queries.

What caught it instantaneously was a **bit-for-bit parity test** (`TestPGWire_ZeroAllocRowEncodeParity`).

---

## 3. The Pillars of Automated Defense in LionSQL

1. **Adversarial Differential Fuzzing (`cmd/spec_fuzz`, `cmd/speckit_oracle`)**:
   - Generates SQL combinations humans never write by hand and diffs LionSQL live against PostgreSQL 16 and SQL Server (`v0.99.2`+: PG16 `99.98%`, SQL Server `100.00%`, 0 value mismatches).
2. **Bit-for-Bit Parity Gates**:
   - Any zero-alloc or fast-path optimization must match legacy output byte-for-byte (`!bytes.Equal(legacy, fast)` fails the build).
3. **7-Gate Release Verification**:
   - **Gate 1**: Auth, security, `test/spec_defects`, `test/e2e/...` (`-race`)
   - **Gate 2**: 13-domain integration smoke suite (`scripts/verify_report.sh`, `memory` & `wiredtiger`)
   - **Gate 3**: `sqllogictest` (`90/90` files, `380,184` queries), `test/slt_proc` (`837/1,304`), `spec_fuzz`
   - **Gate 4**: `TestTxRigor_`, `kill -9` crash recovery (`crashtest`), `soaktest`
   - **Gate 5**: `tpcc_runtime` & `ssb` benchmarks
   - **Gate 6**: Live differential fuzzing against PG16 & SQL Server
   - **Gate 7**: **17 unmodified open-source apps** (`scripts/verify_apps_gate7.py`, 2 parallel lanes, ~2.5 min)

---

## 4. Conclusion

In the AI era, an engineer's highest-leverage skill shifts from typing code quickly to designing **automated gates that stop subtle bugs before they ever ship**. When those gates are rigorous, AI becomes a force multiplier rather than a source of silent drift.
