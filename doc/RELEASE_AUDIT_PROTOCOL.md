# LionSQL Dual-AI Adversarial Audit Protocol (`doc/RELEASE_AUDIT_PROTOCOL.md`)

> - **Initial Date**: 2026-11-10
> - **Last Updated**: 2026-12-31 (`v0.99.2`)
> - **Korean Version**: [`RELEASE_AUDIT_PROTOCOL.ko.md`](RELEASE_AUDIT_PROTOCOL.ko.md)
> - **Scope**: Mandatory gate before minor/major/patch releases (`vX.Y.Z`)
> - **Core Rules**: `[RULE:RadicalKISS]`, `[RULE:PipelineVerification]`, `[RULE:ExplicitError]`, `[RULE:ZeroOrphan]`

---

## 1. Purpose

When a single developer or single AI agent writes both implementation and tests, **confirmation bias** naturally hides edge cases such as:
- `math.MinInt64 / -1` and `% -1` overflow.
- Go interface embedding method shadowing.
- Parallel slice index drift and off-by-one bugs.
- Timer/goroutine leaks on context cancellation (`time.After` vs `time.NewTimer`).

LionSQL pairs a **Builder** pass with an independent **Adversarial Auditor** pass before cutting releases.

---

## 2. Four Audit Axes

1. **Resources & Concurrency**: Context-bound goroutines (`[RULE:ZeroOrphan]`), `time.NewTimer` cleanup, non-blocking channel sends (`[RULE:NonBlockingSink]`), lock hierarchy (`[RULE:LockHierarchy]`).
2. **Boundaries & Arithmetic**: `MinInt64 / -1`, divide-by-zero, `NaN`/`+Inf` guards, slice bounds checks (`[RULE:DefensiveIndexing]`).
3. **Failure Propagation**: No silently swallowed errors (`[RULE:ExplicitError]`), cursor/temp-table/tx cleanup on mid-step failures, fail-closed `work_mem` handling.
4. **Invariants & Interfaces**: Embedded interface method visibility and compliance with `GEMINI.md` invariants (TDS Windows parity, zero `transaction_sync`, WAL fail-closed recovery, etc.).

---

## 3. Standard Operating Procedure

1. **Extract diff**:
   ```bash
   ./scripts/audit_diff.sh $(git describe --tags --abbrev=0) HEAD
   ```
2. **Patch & add regression tests**: Fix confirmed defects atomically with dedicated `*_regression_test.go` tests.
3. **Verify 3-stage pipeline**:
   ```bash
   go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql
   go test -tags wiredtiger -race ./...
   git commit -m "fix(<domain>): remediate pre-release audit findings in ..."
   ```
4. **Run release gates** (including Gate 7 `scripts/verify_apps_gate7.py`) and cut release tag.
