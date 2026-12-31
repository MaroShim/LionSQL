# SQLLogicTest (SLT) Industry Practices and Recommended Scope (`doc/SQLLOGICTEST_INDUSTRY_PRACTICES_AND_SCOPE.md`)

> - **Initial Date**: 2026-11-01
> - **Last Updated**: 2026-12-31 (`v0.99.2` — currently `90/90` files, `380,184` queries 100% passing)
> - **Korean Version**: [`SQLLOGICTEST_INDUSTRY_PRACTICES_AND_SCOPE.ko.md`](SQLLOGICTEST_INDUSTRY_PRACTICES_AND_SCOPE.ko.md)
> - **Status**: Reference Standard

---

## 1. Background

SQLLogicTest (SLT) was created in 2008 by D. Richard Hipp (SQLite) for differential testing across SQLite, PostgreSQL, MySQL, SQL Server, and Oracle. Modern engines including DuckDB, CockroachDB, TiDB, Materialize, RisingWave, and Apache DataFusion maintain SLT runners as core conformance suites because SLT provides:
- Proven ground-truth hashes/results.
- A language-independent plaintext DSL (`statement ok`, `query <type> <sort>`, `----`).
- Combinatorial coverage of 3VL (`NULL`), operator precedence, correlated subqueries, and chained set operations.

---

## 2. Industry Tiering Strategy (No One Runs All 6M Queries per PR)

The full upstream SQLite SLT corpus contains **6M+ queries** (`select1..5`, `evidence/`, `index/`, and `random/`). Modern DBMS teams split it into three tiers:

- **Tier 1 (Every PR / CI Gate)**: ~3,000 - 10,000 queries (`1s - 30s`) — `select1..4`, core engine `.slt` suites.
- **Tier 2 (Nightly / RC Gate)**: ~50,000 - 100,000 queries (`3m - 15m`) — `select5`, `index/`, sampled `random/expr/` & `random/groupby/`.
- **Tier 3 (Deep Fuzzing / Major Releases)**: 1M - 6M queries — full `random/` matrix across parallel workers.

---

## 3. Handling Dialect Differences

- **Integer division & strict types**: Engines document where ANSI/PG/T-SQL semantics differ from SQLite type affinity.
- **Sorting modes**: `nosort`, `rowsort`, and `valuesort` (flat value sort / hash comparison) separate result correctness from physical scan order.
- **Set-op precedence**: `INTERSECT` binds tighter than `UNION` / `EXCEPT`; `UNION` / `UNION ALL` / `EXCEPT` associate left-to-right.
- **Correlated subqueries**: Static analysis (`IsCorrelatedSubquery()`) keeps correlated subqueries evaluated per outer row while allowing uncorrelated subqueries to evaluate once.

---

## 4. LionSQL Status (`v0.99.2`)

- **Core + official `select1` - `select5` + extended `random/` suites**: **90/90 files, 380,184 queries, 0 mismatches (100% PASS)**.
- **Stored procedure / dialect suite (`test/slt_proc`)**: **837/1,304 suites passing** (separate from ANSI SLT; tracks Babelfish/sqlglot/tedious T-SQL oracle suites).
