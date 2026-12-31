# Architecture Decision Record: DuckDB and MySQL Compatibility Boundaries (`doc/DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.md`)

> - **Initial Date**: 2026-11-04
> - **Last Updated**: 2026-12-31 (`v0.99.2`)
> - **Korean Version**: [`DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.ko.md`](DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.ko.md)
> - **Type**: Architecture Decision Record (ADR) & Negative Knowledge Note
> - **Related Docs**:
>   - [`notes/ENGINEERING_CONTEXT.ko.md`](../notes/ENGINEERING_CONTEXT.ko.md)
>   - [`notes/POST_1.0_CANDIDATES.ko.md`](../notes/POST_1.0_CANDIDATES.ko.md)
>   - [`doc/SPEC_OUT_DECISIONS.md`](SPEC_OUT_DECISIONS.md)

---

## 1. Context

During database development, two categories of "convenience" requests appear frequently:
1. **DuckDB-style friendly SQL**: `SELECT * EXCLUDE (...)`, bare `FROM <table>;`, `GROUP BY ALL`, `SELECT * FROM 'data.csv'`.
2. **Expanding MySQL compatibility**: `ON DUPLICATE KEY UPDATE`, flat 8-column `EXPLAIN`, and MySQL wire protocol (`:3306`).

This ADR explains why LionSQL rejects DuckDB-style shorthand syntax and freezes MySQL compatibility strictly at Phase 1 ergonomics.

---

## 2. Why DuckDB-Style Friendly SQL Is Rejected

1. **Different Domain Contract**: DuckDB targets local single-analyst OLAP exploration. LionSQL targets multi-session ACID OLTP transactions.
2. **Silent Failure on Typos**: Allowing bare `FROM <table>;` turns a truncated query (missing `SELECT col1, col2`) into an unintended full-table scan returning every row and sensitive column instead of failing fast with a syntax error.
3. **Configuration Hell**: Adding `sql_mode`-style toggles or diverging Web Studio vs. wire-protocol behavior violates `[RULE:RadicalKISS]` and fragments user experience.

---

## 3. MySQL Compatibility Boundary (Frozen at Phase 1)

### Allowed (Phase 1 Ergonomics)
1. `DESC <table>`, `DESCRIBE <table>`
2. `SHOW TABLES`, `SHOW DATABASES`
3. Backtick identifier quoting (`` `identifier` ``)
4. Side-effect-free scalar helpers (`IFNULL()`, `NOW()`, `CONCAT()`, etc.)

### Permanently Rejected (Phase 2 & 3 Spec-Out)
1. **`ON DUPLICATE KEY UPDATE`**: Redundant with standard PostgreSQL `ON CONFLICT DO UPDATE` and ANSI/MSSQL `MERGE`. Adding a third conflict path increases OCC/MVCC bug surface.
2. **Flat 8-column `EXPLAIN`**: Flattens LionSQL's hierarchical Volcano CBO plan tree. Even MySQL 8.0 recommends `FORMAT=TREE`. LionSQL provides indented tree text and JSON plans.
3. **MySQL Wire Protocol (`:3306`)**: Every major language, ORM, and BI tool supports PostgreSQL (`:5433`) or TDS (`:1433`). A third wire state machine adds binary size and attack surface with little practical upside.

---

## 4. Summary Principles

- **Two Core Pillars**: T-SQL VDBE VM & TDS (`:1433`) + PostgreSQL v3 (`:5433`) & ANSI standards.
- **Strict Boundaries**: Reject friendly-SQL typo hazards; keep MySQL compatibility frozen at Phase 1 ergonomics.
- **KISS ([RULE:RadicalKISS])**: Prefer one rock-solid standard path over proliferating flags and modes.
