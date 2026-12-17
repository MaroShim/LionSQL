# LionSQL Unified SQL Superset Guide (`doc/UNIFIED_SQL_SUPERSET_GUIDE.md`)

> - **Created**: 2026-10-25
> - **Last Updated**: 2026-12-17
> - **Status**: Official Guide & Unified Superset Semantic Principles
> - **Korean Version**: [`UNIFIED_SQL_SUPERSET_GUIDE.ko.md`](UNIFIED_SQL_SUPERSET_GUIDE.ko.md)
> - **Summary**: Regardless of whether you connect to LionSQL via a PostgreSQL or SQL Server client, you can freely mix the idiomatic syntax of both databases. When semantic conflicts arise, LionSQL resolves them consistently via per-port default dialect binding (`:5433` PG / `:1433` T-SQL), server `dialect_preference`, and `SET DIALECT`.

---

## 1. "Different Ports, One Unified Syntax"

Traditional databases enforce strict syntax silos based on the wire protocol you connect to:
- Connect via SQL Server (TDS `:1433`), and you must write `TOP`, `GETDATE()`, `[table]`.
- Connect via PostgreSQL (PGWire `:5433`), and you must write `LIMIT`, `NOW()`, `"table"`.

LionSQL eliminates this friction completely.
Because LionSQL's SQL parser operates as a **Unified Superset**, any client — DBeaver, `psql`, SSMS, or Lion Web Studio — can use **both SQL Server and PostgreSQL syntax interchangeably** on any port.

```
       [PostgreSQL Clients (psql, DBeaver, Prisma)] ──────:5433─┐
                                                                 │
       [SQL Server Clients (SSMS, Azure Data Studio)] ────:1433─┼─▶ [LionSQL Unified Engine]
                                                                 │   (100% Unified Execution)
       [Web Browser Studio (Lion Web Studio)] ────────────:8090─┘
```

---

## 2. Superset Design Principles: 3 Categories & Per-Port Dialect Binding

When combining two SQL dialects, you inevitably encounter cases where *"the same keyword has opposite expected semantics in each ecosystem."* Rather than fragmenting the engine with separate parsers or complex translation layers (the Babelfish approach), LionSQL keeps syntax unified and resolves only the few conflicting semantics via **per-port default dialect binding and session controls**:

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                     LionSQL Pragmatic Superset Strategy                     │
├─────────────────────────────────────────────────────────────────────────────┤
│ Principle 1. Syntax is always permissive.                                   │
│              Useful features unique to one dialect are accepted everywhere. │
│                                                                             │
│ Principle 2. On semantic conflict, bind the port's default Dialect.         │
│              :5433 (PGWire) -> postgres, :1433 (TDS) -> tsql,               │
│              :8090 / embedded -> server dialect_preference (default: tsql)  │
│                                                                             │
│ Principle 3. Explicit-intent syntax is accepted immediately.                │
│              Unambiguous keywords like ILIKE and SET DIALECT work anywhere. │
└─────────────────────────────────────────────────────────────────────────────┘
```

### [Category 1] Shared Standard Syntax -> Executed Transparently
- Standard `SELECT`, `INSERT`, `UPDATE`, `DELETE`, `JOIN`, `GROUP BY`, `HAVING`, subqueries, etc.
- Since both dialects agree on meaning and behavior, these execute identically in the core engine with zero friction.

### [Category 2] Dialect-Specific Syntax -> Universal Tolerance Across All Ports
- Convenient features unique to one side:
  - PostgreSQL side: `LIMIT / OFFSET`, `RETURNING`, `ILIKE`, `::type`, `->>`, `json_build_object`
  - SQL Server side: `TOP`, `OUTPUT`, `OPENJSON`, `@session_vars`, `GETDATE()`
- **Behavior**: No syntax errors regardless of which port you connect to.
  - Using `LIMIT 10` or `ILIKE` on the TDS port (SSMS) works seamlessly.
  - Using `SELECT TOP 10` or `@var` on the PGWire port (`psql`) works seamlessly.

### [Category 3] Semantic Conflicts on Shared Keywords -> Per-Port Default Dialect + `SET DIALECT`
- When the same keyword or operator carries conflicting behavioral expectations (`+`, `LIKE`, `^`, 32-bit `INT` overflow, transaction abort policy), behavior is governed by the session's active `Dialect`:
- **Automatic Per-Port Binding**:
  - **PGWire (`:5433`)**: Automatically binds `DialectPostgres` on handshake.
  - **TDS (`:1433`)**: Automatically binds `DialectTSQL` on handshake.
  - **Web Studio (`:8090`) & Embedded Sessions**: Inherit server `dialect_preference` (default `sqlserver`, configurable via `-dialect-preference` / `LIONSQL_DIALECT_PREFERENCE`).
- **Per-Session Runtime Switching**: From any port, inspect the active dialect with `SHOW dialect;` and switch dynamically via `SET DIALECT = 'postgres' | 'tsql';`.
- **Detailed Spec**: For operator-level disambiguation (`+`, `LIKE`, `^`, 32-bit `INT`, `25P02` error policy), see [internal/PROTOCOL_EMULATION_BOUNDARIES.md](internal/PROTOCOL_EMULATION_BOUNDARIES.md) (Section 4.2).

---

## 3. Case Study in Semantic Conflict Resolution: `LIKE` vs `ILIKE`

`LIKE` is a classic example where the two ecosystems have directly opposing defaults:
- **T-SQL developers** expect `LIKE 'alice%'` to be case-insensitive (CI).
- **PostgreSQL developers** expect `LIKE 'alice%'` to be strictly case-sensitive (CS).

LionSQL resolves this cleanly using its three principles:

1. **`ILIKE` is accepted globally (Category 2)**:
   - `ILIKE` is PostgreSQL-specific syntax whose intent ("case-insensitive match") is 100% unambiguous.
   - Because it does not collide with T-SQL syntax, it is supported universally across all ports.
2. **`LIKE` follows the active session Dialect (Category 3)**:
   - On TDS (`:1433`) and default `sqlserver` sessions, `LIKE` performs case-insensitive (CI) matching to preserve T-SQL compatibility.
   - On PGWire (`:5433`) sessions, `LIKE` follows PostgreSQL semantics and performs case-sensitive (CS) matching. Use `ILIKE` or `SET DIALECT = 'tsql'` if you need CI matching over PGWire.
3. **Use standard `COLLATE` whenever strict case sensitivity is required**:
   - Instead of dialect hacks, use ANSI SQL `COLLATE` for explicit case-sensitive or binary comparisons:
     ```sql
     -- Case-sensitive collation (CS)
     SELECT * FROM users WHERE name COLLATE Latin1_General_CS_AS LIKE 'Alice%';

     -- Binary byte-for-byte comparison
     SELECT * FROM users WHERE name COLLATE Latin1_General_BIN = 'Alice';
     ```

---

## 4. Compatibility Cheat Sheet

LionSQL supports the most widely used expressions from both ecosystems **out of the box**:

| Feature | SQL Server Style | PostgreSQL Style | Behavior in LionSQL |
| :--- | :--- | :--- | :--- |
| **Result Paging** | `TOP 10` | `LIMIT 10 OFFSET 20` | **Both supported** (can be mixed) |
| **Type Casting** | `CAST(v AS INT)` | `v::int` | **Both supported** |
| **Current Timestamp** | `GETDATE()`, `SYSDATETIME()` | `NOW()`, `CURRENT_TIMESTAMP` | **Both supported** |
| **NULL Coalescing** | `ISNULL(a, b)` | `COALESCE(a, b)` | **Both supported** (`IFNULL`, `NVL` too) |
| **Case-Insensitive Search** | `LIKE '%abc%'` (CI by default on TDS/`:8090`) | `ILIKE '%abc%'` (`LIKE` is CS on `:5433`) | **Both supported** |
| **Case-Sensitive Search** | `COLLATE Latin1_General_CS_AS` | `COLLATE "C"` | **Standard `COLLATE` supported** |
| **JSON Field Extraction** | `JSON_VALUE(data, '$.name')` | `data->>'name'` | **Both supported** |
| **Identifier Quoting** | `[order details]` | `"order details"` | **Both supported** (`` `backtick` `` too) |
| **Auto-Increment PK** | `id INT IDENTITY(1,1)` | `id SERIAL` or `nextval()` | **Both supported** |
| **Transaction Start** | `BEGIN TRANSACTION` | `BEGIN` | **Both supported** |

---

## 5. Practical Examples

### 1) Paging: `TOP` and `LIMIT / OFFSET`
Fetch paginated slices using whichever syntax you prefer:

```sql
-- SQL Server style TOP
SELECT TOP 10 id, title FROM posts ORDER BY created_at DESC;

-- PostgreSQL style LIMIT / OFFSET
SELECT id, title FROM posts ORDER BY created_at DESC LIMIT 10 OFFSET 20;

-- ANSI / SQL Server FETCH NEXT is also supported
SELECT id, title FROM posts ORDER BY id OFFSET 20 ROWS FETCH NEXT 10 ROWS ONLY;
```

---

### 2) Concise Type Casting: `::type` and `CAST()`
PostgreSQL's double-colon (`::`) cast operator works everywhere:

```sql
-- Concise PostgreSQL style (::int, ::text, ::date)
SELECT '123'::int + 10 AS total, now()::date AS today;

-- Standard SQL CAST
SELECT CAST('123' AS INT) + 10 AS total;
```

---

### 3) Pattern Matching: `ILIKE` and Explicit `COLLATE`
Use `ILIKE` or default `LIKE` for case-insensitive searches, and `COLLATE` when strict case sensitivity is needed:

```sql
-- Case-insensitive search (PostgreSQL ILIKE accepted globally)
SELECT * FROM users WHERE email ILIKE '%@GMAIL.COM';

-- Classic SQL Server LIKE (case-insensitive on TDS/:1433 and default sqlserver sessions; CS on PGWire/:5433)
SELECT * FROM users WHERE status LIKE 'active';

-- Strict case-sensitive match (ANSI standard COLLATE)
SELECT * FROM users WHERE code COLLATE Latin1_General_CS_AS LIKE 'AB%';
```

---

### 4) JSON Field Extraction: `->>` Arrow Operator
Extract JSON fields with PostgreSQL's concise arrow syntax or SQL Server's `JSON_VALUE`:

```sql
-- PostgreSQL arrow operator: extract directly as text
SELECT id, metadata->>'author' AS author FROM documents;

-- SQL Server JSON_VALUE is also supported
SELECT id, JSON_VALUE(metadata, '$.author') AS author FROM documents;
```

---

### 5) Dates and NULL Handling: Use Your Familiar Functions
Keep using the functions you already know from any database:

```sql
-- All of these return the current date/timestamp
SELECT GETDATE(), NOW(), CURRENT_TIMESTAMP, CURDATE();

-- Familiar NULL-handling functions across dialects
SELECT ISNULL(phone, 'N/A') FROM users;    -- SQL Server style
SELECT COALESCE(phone, 'N/A') FROM users;  -- ANSI / PostgreSQL style
SELECT IFNULL(phone, 'N/A') FROM users;    -- MySQL style
SELECT NVL(phone, 'N/A') FROM users;       -- Oracle style
```

---

### 6) Identifier Quoting: Brackets, Double Quotes, and Backticks
Wrap reserved keywords or identifiers containing spaces using any client convention without errors:

```sql
-- SQL Server brackets
SELECT [id], [order date] FROM [orders];

-- PostgreSQL double quotes
SELECT "id", "order date" FROM "orders";

-- MySQL backticks
SELECT `id`, `order date` FROM `orders`;
```

---

## 6. Best of All: "Mix Them Inside a Single Query"

You never have to choose exclusively between dialects in LionSQL.
You can combine SQL Server and PostgreSQL expressions naturally inside the exact same query:

```sql
SELECT 
    [user_id],                                 -- SQL Server brackets
    profile->>'nickname' AS nickname,          -- PostgreSQL JSON arrow operator
    ISNULL(points, 0)::int AS points,          -- SQL Server ISNULL + PostgreSQL ::int cast
    GETDATE() AS queried_at                    -- SQL Server GETDATE()
FROM "user_accounts"                           -- PostgreSQL double-quoted table
WHERE email ILIKE '%@company.com'              -- PostgreSQL case-insensitive ILIKE
ORDER BY created_at DESC
LIMIT 10 OFFSET 0;                             -- PostgreSQL LIMIT / OFFSET
```

This single query combines `[user_id]` (SQL Server) and `"user_accounts"` (Postgres), `->>` (Postgres), `ISNULL()` (SQL Server), `::int` (Postgres), `ILIKE` (Postgres), and `LIMIT 10` (Postgres) — and LionSQL executes it **seamlessly in one pass** with zero config changes or protocol restrictions.

---

## 7. Summary: Core Values

1. **Freedom of Syntax for Developers**:
   - Write whichever syntax feels natural; LionSQL's unified parser accepts it cleanly.
   - Smooth migrations and zero friction across DBeaver, SSMS, `psql`, and ORMs.
2. **Predictable Semantics for Data**:
   - Semantic conflicts resolve consistently via per-port default dialect binding (`:5433` PG / `:1433` T-SQL), server `dialect_preference`, and `SET DIALECT`.
3. **Radical KISS in Architecture**:
   - Instead of duplicating parsers or storage engines, LionSQL runs a single unified AST/VDBE core and disambiguates only the conflicting runtime points via the active session dialect.
