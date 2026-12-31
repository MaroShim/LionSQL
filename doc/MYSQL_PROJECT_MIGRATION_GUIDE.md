# MySQL / MariaDB Project to LionSQL Migration Guide (`doc/MYSQL_PROJECT_MIGRATION_GUIDE.md`)

> - **Document Version**: v0.99.2
> - **Initial Date**: 2026-12-01
> - **Last Updated**: 2026-12-31
> - **Korean Version**: [`MYSQL_PROJECT_MIGRATION_GUIDE.ko.md`](MYSQL_PROJECT_MIGRATION_GUIDE.ko.md)
> - **Target Stack**: MySQL 5.7 / 8.0, MariaDB 10.x - 11.x -> LionSQL (WiredTiger MVCC / In-Memory OCC)
> - **Related Docs**:
>   - MySQL compatibility evaluation: [`DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.md`](DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.md)
>   - SQL compatibility guide: [`SQL_COMPATIBILITY_GUIDE.md`](SQL_COMPATIBILITY_GUIDE.md)
>   - Bulk data loading: [`DATA_IMPORT_AND_MIGRATION.md`](DATA_IMPORT_AND_MIGRATION.md)
>   - Official limits and constraints: [`LIMITATIONS.md`](LIMITATIONS.md)

---

## 1. Overview and Key Decisions

LionSQL **intentionally does not implement the MySQL wire protocol (`:3306`)** (Spec-Out). It exposes **PostgreSQL v3 (`:5433`)** and **MS SQL Server TDS (`:1433`)**, while accepting common MySQL convenience functions (`IFNULL`, `CURDATE()`, `CURTIME()`, `MOD`, `TRUNCATE`, `INSTR`, and backtick identifiers) in its unified SQL superset.

Migration involves three core steps:
1. **Swap the driver** from MySQL (`mysql2`, `PyMySQL`, `go-sql-driver/mysql`) to PostgreSQL (`pgx`, `pg`, `psycopg`).
2. **Normalize dialect syntax** (`AUTO_INCREMENT`, `ON DUPLICATE KEY UPDATE`, MySQL table options). Backtick identifiers (`` `col` ``) are natively supported and do not need conversion.
3. **Apply strict types and transactions** where legacy queries relied on MySQL's non-strict implicit truncation/coercion.

---

## 2. Drivers and ORMs

| Language / Framework | Legacy MySQL Driver | Recommended LionSQL Driver |
| :--- | :--- | :--- |
| **Go** | `github.com/go-sql-driver/mysql` | `github.com/jackc/pgx/v5` (`postgres://admin:AdminPass@127.0.0.1:5433/postgres?sslmode=disable`) |
| **Node.js / TS** | `mysql2` | `pg` (`postgres://admin:AdminPass@127.0.0.1:5433/postgres`) |
| **Prisma** | `provider = "mysql"` | `provider = "postgresql"` + `:5433` URL |
| **Python** | `pymysql` / `mysqlclient` | `psycopg` / `psycopg2` + `SQLAlchemy` (`postgresql+psycopg://...`) |
| **Java / Spring** | `mysql-connector-j` | `org.postgresql:postgresql` (`jdbc:postgresql://127.0.0.1:5433/postgres`) |

- Replace raw SQL `?` placeholders with `$1, $2, ...` when switching to PostgreSQL drivers (ORMs handle this automatically).

---

## 3. Schema (DDL) and Data Type Mapping

| MySQL Type | LionSQL Mapping | Notes |
| :--- | :--- | :--- |
| `TINYINT(1)` / `BOOLEAN` | `BIT` / `BOOL` | Convert boolean-style `TINYINT(1)` to `BOOL` or `BIT` |
| `INT` / `INTEGER` / `BIGINT` | `INT` / `BIGINT` | Strip display width (e.g., `INT(11)` -> `INT`) |
| `UNSIGNED INT` / `UNSIGNED BIGINT` | `INT` / `BIGINT` | Verify signed 64-bit integer range |
| `DECIMAL(p, s)` / `FLOAT` / `DOUBLE` | `DECIMAL(p, s)` / `FLOAT` | Map `DOUBLE` to `FLOAT` |
| `VARCHAR(n)` / `CHAR(n)` / `TEXT` / `LONGTEXT` | `VARCHAR(n)` / `VARCHAR(MAX)` | UTF-8 (16 MB logical row limit) |
| `DATETIME` / `TIMESTAMP` | `DATETIME` | Clean zero dates (`0000-00-00 00:00:00`) to `NULL` or valid timestamps |
| `DATE` / `TIME` | `DATE` / `TIME` | Compatible |
| `BLOB` / `LONGBLOB` / `VARBINARY` | `VARBINARY` | 16 MB limit |
| `JSON` | `JSON` / `VARCHAR` | Use `JSON_VALUE`, `JSON_QUERY`, `OPENJSON` |
| `ENUM('a','b')` / `SET(...)` | `VARCHAR` + `CHECK` | Convert to `CHECK (col IN ('a', 'b'))` or normalized table |

### DDL Cleanup Rules
- Backtick identifiers (`` `table_name` ``) are natively supported alongside `"table_name"` and `[table_name]`.
- Replace `AUTO_INCREMENT` with `IDENTITY(1, 1)`.
- Strip `ENGINE=InnoDB`, `DEFAULT CHARSET=utf8mb4`, `COLLATE=...`, `ROW_FORMAT=...`, `COMMENT '...'`.
- Move inline `KEY idx (col)` / `INDEX idx (col)` definitions to separate `CREATE INDEX` statements.
- Respect physical limits: **1,024 columns**, **8,060 bytes** inline fixed row, **16 MB** logical row, **1,700 bytes** index key.

---

## 4. SQL Syntax Conversion

### Supported Convenience Functions
`IFNULL`, `COALESCE`, `ISNULL`, `CURDATE()`, `CURRENT_DATE`, `CURTIME()`, `CURRENT_TIME`, `MOD`, `TRUNCATE`, `INSTR`, `HEX`, `UNHEX`, `LIMIT n OFFSET m`.

### Syntax Requiring Conversion
| MySQL Construct | LionSQL Equivalent |
| :--- | :--- |
| `` `col` `` | **No change needed** (native lexer support) |
| `INSERT ... ON DUPLICATE KEY UPDATE ...` | `INSERT ... ON CONFLICT (...) DO UPDATE SET ...` |
| `REPLACE INTO tbl ...` | `INSERT ... ON CONFLICT (pk) DO UPDATE SET ...` or `DELETE` + `INSERT` |
| `GROUP_CONCAT(col SEPARATOR ',')` | `STRING_AGG(col, ',')` |
| `DATE_ADD(d, INTERVAL 1 DAY)` / `DATE_FORMAT()` | `DATEADD(day, 1, d)` and standard date/string functions |
| `JSON_EXTRACT(doc, '$.a')` | `JSON_VALUE(doc, '$.a')` / `JSON_QUERY(doc, '$.a')` |
| `SELECT ... FOR UPDATE` (pessimistic lock) | Retry explicit transactions on `SQLSTATE 40001` |
| MySQL procedures / triggers (`DELIMITER //`) | Rewrite as T-SQL `CREATE PROCEDURE` or move to app layer |
| `SHOW TABLES`, `DESCRIBE tbl` | `information_schema.tables`, `information_schema.columns` |

---

## 5. Bulk Data Migration

Export RFC 4180 CSV from MySQL (cleaning `'0000-00-00 00:00:00'` and invalid UTF-8 bytes):

```sql
SELECT id, name, created_at
FROM users
INTO OUTFILE '/tmp/users.csv'
FIELDS TERMINATED BY ',' OPTIONALLY ENCLOSED BY '"'
LINES TERMINATED BY '\n';
```

Load via PGWire (`:5433`):

```bash
psql -h 127.0.0.1 -p 5433 -U admin -d postgres -c "\copy users FROM '/tmp/users.csv' WITH (FORMAT csv, HEADER false)"
```

---

## 6. Isolation Model Differences (`REPEATABLE READ` vs Snapshot / OCC)

- MySQL InnoDB defaults to `REPEATABLE READ` with next-key/gap locks.
- LionSQL uses non-blocking Snapshot Isolation / OCC (write-write conflicts fail fast with `40001`).
- Retry hot concurrent transactions on `40001`; InnoDB-style gap-lock deadlocks do not occur.

---

## 7. Migration Checklist

1. **Audit**: Flag `ENGINE`, `AUTO_INCREMENT`, `ENUM`, `UNSIGNED`, zero dates, `ON DUPLICATE KEY UPDATE`, `GROUP_CONCAT`, `LIMIT offset, count`, and procedures/triggers.
2. **Switch Driver & Schema**: Move to PGWire (`:5433`), convert `?` -> `$1`, apply cleaned DDL.
3. **Migrate & Verify**: Load CSV via `psql \copy`, verify `COUNT(*)`/checksums, run full integration and `40001` retry tests.
4. **Cutover**: Perform final load and switch traffic.
