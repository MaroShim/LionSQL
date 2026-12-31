# Postmortem: Gitea / XORM Integration Bugs & Synthetic Test Blind Spots (`notes/reports/ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.md`)

> - **Initial Date**: 2026-10-29
> - **Last Updated**: 2026-12-31 (`v0.99.2` — linked to Gate 7 17-app harness)
> - **Korean Version**: [`ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.ko.md`](ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.ko.md)
> - **Scope**: Parser (`pkg/proc`), Planner (`pkg/planner`), Execution (`pkg/execution`), Virtual Catalog (`pkg/catalog/virtual`), PGWire (`pkg/wire`)

---

## 1. Overview

Even after passing TPC-C, SSB, and thousands of unit tests, connecting **Gitea (v1.27.3 / XORM)** live over both **MSSQL TDS (`:1433`)** and **PostgreSQL v3 (`:5433`)** exposed a cluster of subtle kernel bugs caused by the gap between **hand-written human SQL** and **machine-generated ORM SQL**.

---

## 2. TDS (`:1433`) Bugs Caught by Gitea / XORM

1. **`UPDATE ... FROM <table> WHERE ...` on single-table updates**: XORM mechanically appends `FROM [issue]` even for single-table updates. LionSQL's ANSI-only `UPDATE` path returned `RowsAffected = 0`, triggering Gitea's optimistic lock failure (`the issue is already changed`).
2. **Table-qualified wildcard (`SELECT repository.*`) column collision**: Treating `*` as `isSelectAll = true` allowed `user.name` to overwrite `repository.name` on join output, breaking Git repo paths on disk.
3. **Keyword aliases (`SELECT count(*) AS count`)**: Lexing `count` as `TokenCount` instead of allowing contextual keywords after `AS` skipped the `FROM` clause completely (`table "" not found`).
4. **`strings.Trim(s, "()")` corrupting sibling parens**: On `(repo_id=9) AND (name='main')`, `strings.Trim` stripped the outer `(` and `)`, producing unbalanced `repo_id=9) AND (name='main'`, breaking composite index bounds.
5. **Virtual catalog interceptor false match**: A `FROM sys.columns` query with nested index subqueries got misrouted to the `sys.indexes` interceptor, causing NULL scan errors on `collation_name`.

---

## 3. PGWire (`:5433`) Bugs Caught by Gitea / XORM

1. **`$5` substitution inside PBKDF2 password hash string**: Sequential `strings.ReplaceAll` corrupted `'pbkdf2$50000$50'` into `'pbkdf2'false'0000'false'0'`, crashing Gitea login with a nil dereference. Fixed with a single-pass quote/comment-aware scanner.
2. **Untyped parameter (`OID 0`) turning integers into `0`**: `lib/pq` sends `OID 0`, which was wrapped as quoted strings (`'1'`). `ParseLiteralDefault` returned `StringValue` even when `targetType == TypeInt`, storing zeroed `IVal`s for org `type=1` and timestamps. Fixed in both `decodeTextParamValue` and `ParseLiteralDefault`.
3. **`RETURNING` vs `Describe` mismatch**: PGWire answered `NoData` on `INSERT ... RETURNING "id"`, causing `sql: expected 0 destination arguments in Scan, not 1`. Fixed by emitting `RowDescription` when `RETURNING` is present.

---

## 4. Human SQL vs. ORM-Generated SQL

| Dimension | Hand-Written Tests | ORM-Generated SQL |
| :--- | :--- | :--- |
| Identifiers | `users`, `orders` | `[user]`, `[order]` (everything quoted) |
| `UPDATE` shape | `UPDATE t SET a = 1 WHERE id = 2` | `UPDATE [t] SET [a] = ? FROM [t] WHERE ([id] = ?)` |
| Parentheses | Minimal | `WHERE ((([a] = ?) AND ([b] = ?)))` |
| Wildcards | `SELECT *` / explicit columns | `SELECT repository.*` with overlapping column names |
| Aliases | `AS cnt`, `AS total` | `AS count`, `AS user`, `AS order` |
| String literals | Plain text/numbers | PBKDF2 hashes containing `$5`, `$10`, quotes |

---

## 5. Long-Term Prevention

- Never use context-blind `strings.Trim`/`strings.Split`/`strings.Index` on SQL clauses (`GEMINI.md` Invariant 12 — use `pkg/sqlutil`).
- Run real unmodified open-source apps continuously as part of **Gate 7 (`scripts/verify_apps_gate7.py`, 17/17 apps passing in ~2.5 minutes)**.
