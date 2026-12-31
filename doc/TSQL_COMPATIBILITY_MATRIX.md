# LionSQL T-SQL Compatibility Matrix (`doc/TSQL_COMPATIBILITY_MATRIX.md`)

> - **Initial Date**: 2026-11-10
> - **Last Updated**: 2026-12-31 (`v0.99.2`)
> - **Korean Version**: [`TSQL_COMPATIBILITY_MATRIX.ko.md`](TSQL_COMPATIBILITY_MATRIX.ko.md)
> - **Target Baseline**: Microsoft SQL Server 2019 / 2022 compatibility
> - **Reference Sources**: `pkg/proc/parser/antlr/TSqlParser.g4`, `pkg/proc/lexer.go`, `pkg/proc/builtins_*.go`, `pkg/proc/compiler.go`, `pkg/engine/sqlexec_*.go`

---

## 1. Overview

LionSQL embeds a two-tier T-SQL parser (Tier 1 native Pratt parser + Tier 2 ANTLR4 full-grammar fallback) and a register-based VDBE bytecode VM for stored procedure execution.

Features are classified into four statuses:
1. **Supported**: Works end-to-end in the native parser and VDBE VM/executor with tests.
2. **Partial**: Accepted by the parser with a documented subset or virtualized behavior.
3. **Candidate**: Standard SQL Server feature not yet implemented (roadmap item).
4. **Permanently Spec-Out**: Intentionally excluded under LionSQL's architecture invariants (single binary, sub-microsecond latency, KISS).

---

## 2. Operators

| Category | T-SQL Operators | Status | Notes |
| :--- | :--- | :--- | :--- |
| Arithmetic | `+`, `-`, `*`, `/`, `%` | **Supported** | Overflow and divide-by-zero checks |
| Bitwise | `&`, `\|`, `^`, `~` | **Supported** | VDBE opcodes (`OpBitAnd`/`OpBitOr`/`OpBitXor`/`OpBitNot`) |
| Bit shift functions | `LEFT_SHIFT`, `RIGHT_SHIFT`, `BIT_COUNT`, `GET_BIT`, `SET_BIT` | **Supported** | SQL Server 2022 bitwise scalar functions |
| Comparison | `=`, `<>`, `!=`, `<`, `<=`, `>`, `>=` | **Supported** | Index range seek and VM branch integration |
| Legacy comparison | `!<`, `!>` | **Supported** | Parse-time desugaring (including spaced `! <`, `! >`, `! =`) |
| Compound assignment | `+=`, `-=`, `*=`, `/=`, `%=`, `&=`, `^=`, `\|=` | **Supported** | Supported in `SET` and `UPDATE` |
| String concatenation | `+` | **Supported** | Implicit concatenation when either operand is string |
| Logical | `AND`, `OR`, `NOT` | **Supported** | Short-circuit evaluation |
| Set / Membership | `IN (...)`, `BETWEEN ... AND ...`, `LIKE`, `EXISTS` | **Supported** | Index scan and subquery materialization |
| Quantified | `ALL`, `ANY`, `SOME` | **Supported** | Parser, VDBE VM, predicate rewriter, vacuous truth on empty set |
| Cast | `::` | **Supported** | PostgreSQL-style cast syntax |

---

## 3. Control Flow

| Category | Syntax | Status | Notes |
| :--- | :--- | :--- | :--- |
| Variables | `DECLARE @x INT [= default];`, `SET @x = expr;`, `SELECT @x = col FROM tbl;` | **Supported** | Multi-variable and query assignment |
| Branching | `IF ... ELSE ...` | **Supported** | Nested blocks, `OpJumpIfFalse` |
| Loops | `WHILE ... BEGIN ... BREAK ... CONTINUE ... END` | **Supported** | Full loop control |
| Blocks | `BEGIN ... END` | **Supported** | Procedure and anonymous block routing |
| Error handling | `BEGIN TRY ... END TRY BEGIN CATCH ... END CATCH`, `THROW`, `RAISERROR` | **Supported** | Runtime VM error trap and rethrow |
| Branching | `GOTO label; label:` | **Supported** | Forward/backward labels (GOTO into TRY/CATCH blocked) |
| Return | `RETURN [expr];` | **Supported** | Integer return status propagation |
| Dynamic SQL | `EXEC sp_executesql`, `EXEC(@sql)` | **Supported** | Parameterized SQL, OUTPUT params, session isolation |
| Delay | `WAITFOR DELAY` / `WAITFOR TIME` | **Supported** | Cooperative context cancellation (`OpWaitfor`) |
| OUTPUT params | `CREATE PROC ... (@out INT OUTPUT)` | **Supported** | Back-propagated to caller variables |

---

## 4. Cursors

| Command | Status | Notes |
| :--- | :--- | :--- |
| `DECLARE cur CURSOR [FORWARD_ONLY] FOR SELECT ...` | **Supported** | Forward-only streaming cursor |
| `OPEN`, `FETCH NEXT INTO`, `CLOSE`, `DEALLOCATE` | **Supported** | Full lifecycle |
| `@@FETCH_STATUS`, `@@CURSOR_ROWS` | **Supported** | `0`/`-1`/`-2` and live row count |
| Scrollable (`PRIOR`, `FIRST`, `LAST`, `ABSOLUTE`, `RELATIVE`) | **Permanently Spec-Out** | Forward-only only |

---

## 5. Variables, Temp Tables, Types, and Namespaces

| Construct | Status | Notes |
| :--- | :--- | :--- |
| Local variables (`@x`) | **Supported** | All core SQL data types |
| Local temp tables (`#temp`) | **Supported** | Session-scoped `__temp_<sess>_<name>`, in-memory bypass in WiredTiger mode |
| Global temp tables (`##gtemp`) | **Partial** | Shared `__gtemp_<name>` in-memory across active sessions; cleared on restart |
| Table variables (`@tbl`) | **Supported** | Full DML/JOIN support, in-memory bypass in WiredTiger mode |
| `CREATE DATABASE` / `USE <dbname>` | **Supported** (Stage 1-2) | Logical 3-tier composite keys (`__db_<db>_<schema>_<table>`); tolerant `USE` for SSMS/scripts; cross-DB FK (Stage 3) pending |
| `COLLATE <name>` | **Supported** (Hybrid) | Parsed 100%; zero-overhead default CI mode + `proc.RegisterCollation` SPI; TOML extension in `v1.99.0` |
| `CREATE TYPE ... AS TABLE` / TVP | **Candidate** (`v1.6.0`) | Use `@tbl` or `#temp` in `v1.0` |
| Table-Valued Functions (TVF) | **Partial** | Inline TVFs (`RETURNS TABLE AS RETURN ...`) fully supported; multi-statement TVFs in `v1.6.0` |

---

## 6. Built-in Functions Summary

- **String & Binary (42 supported)**: `LEN`, `DATALENGTH`, `SUBSTRING`, `CHARINDEX`, `PATINDEX`, `REPLACE`, `REVERSE`, `LEFT`, `RIGHT`, `UPPER`, `LOWER`, `TRIM`, `LTRIM`, `RTRIM`, `CONCAT`, `CONCAT_WS`, `QUOTENAME`, `STUFF`, `SPACE`, `REPLICATE`, `PARSENAME`, `STRING_ESCAPE`, `FORMATMESSAGE`, `ASCII`, `CHAR`, `UNICODE`, `NCHAR`, `SOUNDEX`, `DIFFERENCE`, `TRANSLATE`, `FORMAT`, `LPAD`, `RPAD`, `INITCAP`, `TO_CHAR`, `SPLIT_PART`, `STRING_SPLIT`, `COMPRESS`, `DECOMPRESS`, `HEX`, `UNHEX`, `OCTET_LENGTH`. (Extended `TRIM(LEADING|TRAILING|BOTH ... FROM ...)` planned for `v1.1.0`.)
- **Date & Time (28 supported)**: `GETDATE`, `GETUTCDATE`, `SYSDATETIME`, `SYSUTCDATETIME`, `SYSDATETIMEOFFSET`, `YEAR`, `MONTH`, `DAY`, `DATEPART`, `DATENAME`, `DATEDIFF`, `DATEDIFF_BIG`, `DATEADD`, `EOMONTH`, `ISDATE`, `DATEFROMPARTS`, `TIMEFROMPARTS`, `DATETIMEFROMPARTS`, `SMALLDATETIMEFROMPARTS`, `DATETRUNC`, `DATE_BUCKET`, `SWITCHOFFSET`, `TODATETIMEOFFSET`, `CURRENT_TIMESTAMP`, `NOW`, `CURDATE`, `CURTIME`. (`AT TIME ZONE` / `CURRENT_TIMEZONE()` planned for `v1.1.0`.)
- **Math (28 supported)**: `ABS`, `ROUND`, `CEILING`, `FLOOR`, `POWER`, `SQRT`, `SQUARE`, `SIGN`, `PI`, `EXP`, `LOG`, `LOG10`, `SIN`, `COS`, `TAN`, `COT`, `ASIN`, `ACOS`, `ATAN`, `ATN2`, `DEGREES`, `RADIANS`, `RAND`, `MOD`, `TRUNC`, `BIT_COUNT`, `GET_BIT`, `SET_BIT`.
- **Conditional & Conversion (12+ supported)**: `ISNULL`, `COALESCE`, `NULLIF`, `IIF`, `CHOOSE`, `CAST`, `CONVERT`, `TRY_CAST`, `TRY_CONVERT`, `CASE WHEN`, `GREATEST`, `LEAST`, `ISNUMERIC`. (`PARSE`/`TRY_PARSE` planned for `v1.1.0`.)
- **System / Security / Error (43+ supported)**: `DB_NAME`, `DB_ID`, `SCHEMA_NAME`, `SCHEMA_ID`, `OBJECT_ID`, `OBJECT_NAME`, `OBJECT_SCHEMA_NAME`, `COL_NAME`, `COL_LENGTH`, `TYPE_ID`, `TYPE_NAME`, `SERVERPROPERTY`, `CONNECTIONPROPERTY`, `COLLATIONPROPERTY`, `DATABASEPROPERTYEX`, `OBJECTPROPERTY`, `COLUMNPROPERTY`, `INDEXPROPERTY`, `FILEPROPERTY`, `FILEGROUPPROPERTY`, `FULLTEXTSERVICEPROPERTY`, `IDENT_CURRENT`, `SCOPE_IDENTITY`, `HOST_NAME`, `HOST_ID`, `CURRENT_USER`, `USER_NAME`, `SUSER_NAME`, `SUSER_SNAME`, `USER_ID`, `SUSER_ID`, `ORIGINAL_LOGIN`, `SYSTEM_USER`, `APP_NAME`, `HASHBYTES`, `CHECKSUM`, `BINARY_CHECKSUM`, `NEWID`, `NEWID7`, `IS_SRVROLEMEMBER`, `IS_MEMBER`, `HAS_PERMS_BY_NAME`, `PWDENCRYPT`, `PWDCOMPARE`, plus `ERROR_NUMBER()`, `ERROR_MESSAGE()`, `ERROR_LINE()`, `ERROR_SEVERITY()`, `ERROR_STATE()`, `ERROR_PROCEDURE()`.

---

## 7. System Variables and Transaction Options

- **System variables (supported)**: `@@ROWCOUNT`, `@@ERROR`, `@@TRANCOUNT`, `@@FETCH_STATUS`, `@@SPID`, `@@SERVERNAME`, `@@VERSION`, `@@CURSOR_ROWS`, `@@DATEFIRST`, `@@DBTS`, `@@LOCK_TIMEOUT`, `@@OPTIONS`, `@@NESTLEVEL`, `@@MAX_CONNECTIONS`, `@@LANGUAGE`, `@@MICROSOFTVERSION`, `@@CPU_BUSY`, `@@IO_BUSY`, `@@IDLE`. (`@@IDENTITY` is Partial: matches `SCOPE_IDENTITY()` without nested triggers.)
- **Transactions / SET**: `BEGIN TRAN`, `COMMIT TRAN`, `ROLLBACK TRAN`, `SAVE TRAN`, `XACT_STATE()`, `SET NOCOUNT ON/OFF`, `SET ANSI_NULLS`, `SET QUOTED_IDENTIFIER` (**Supported**); `SET XACT_ABORT ON/OFF` (**Partial** — bitmask tracked and transitions to `XACT_STATE() = -1` on severe errors).

---

## 8. Compatibility Boundaries and Deferred Items (`v1.0` / `v1.1+`)

### 8.1. Permanently Spec-Out
- Physical multi-DB storage partitioning inside one process (logical 3-tier composite keys only).
- 2PC distributed transactions and multi-master sharding (1-writer, multi-reader WAL replication only).
- `READ UNCOMMITTED` dirty reads and 2PL shared read locks.
- Scrollable cursors (`FETCH PRIOR`, `FIRST`, `LAST`, `ABSOLUTE`, `RELATIVE`).

### 8.2. Deferred to `v1.1+`
- **SQL & Schema**: extended collations/locales, cross-DB `FOREIGN KEY` (Stage 3), TVPs (`TSQL-TVP-TYPE-1`), multi-statement TVFs (`TSQL-MULTI-TVF-1`), `AT TIME ZONE`, `PARSE`/`TRY_PARSE`.
- **Security & Auth** (use TLS and trusted networks in `v1.0`): PGWire `SCRAM-SHA-256` (`v0.99.2` uses stdlib `PBKDF2-HMAC-SHA-256`, 4,096 iterations, with transparent auto-upgrade from legacy `salt:sha256`), webhook SSRF hardening (`AllowPrivateNetworks`), `validateAdminFilePath` confinement, reducing URL query-token endpoints, restricting unauthenticated TDS `default:` responses.
- **Catalog & Isolation**: DB/schema-scoped maps in `pkg/catalog`, blocking direct queries against internal `__db_*` physical table names.
- **Defensive Edge Cases**: `EncodeIndexKeyPart` `\x00` / empty `SVal` / `TypeDate`/`TypeUUID` casing, `proc.PlanCache` `PutByName` cap, `parseCTEs`, ANTLR `GetText()`, and minor `sqlutil` cases.

### 8.3. Live SQL Server Built-in Function Parity (`146/158`, `92.41%`)
All 12 differences against live SQL Server (`127.0.0.1:11434`, `test/e2e/mssql_function_parity_test.go`) are intentional with zero calculation bugs:
- **`ROUND` trailing zeros (5)**: Identical numeric value; LionSQL trims trailing zeros like PostgreSQL (`123.46`, `3`). Use `CAST(ROUND(...) AS DECIMAL(p, s))` for fixed scale.
- **`DATALENGTH(N'한글')` (1)**: SQL Server returns `4` (UTF-16LE); LionSQL returns `6` (UTF-8 internal encoding).
- **`SQRT(-1)`, `ASIN(2)`, `ACOS(-2)` (3)**: Containerized SQL Server on Linux returns `NaN`; LionSQL matches Windows SQL Server docs by raising `Msg 3623`.
- **`GREATEST`, `LEAST` (2)**: SQL Server 2022+ / PG16 standard functions returning `5`, `1` instead of legacy `Msg 195`.
- **`COALESCE(NULL, NULL)` (1)**: Returns `NULL` for PG/ANSI compatibility instead of `Msg 4127`.
