# LionSQL Architecture & Engineering Guidelines (`GEMINI.md`)

## 1. Project Overview
LionSQL is an autonomous, high-concurrency embedded OLTP database engine implemented in Go and packaged into a single standalone static executable. It provides enterprise-grade Microsoft SQL Server T-SQL stored procedure execution, ACID transactional durability, multi-wire protocol listeners, and an embedded web management studio.

- **Storage Engines**: In-Memory OCC (Optimistic Concurrency Control with WAL/AOF compaction) and WiredTiger (Lock-Free B+Tree, MVCC with Hazard Pointers).
- **Wire Protocols**:
  - PostgreSQL Wire Protocol v3 (default TCP `:5433`)
  - Microsoft SQL Server TDS 7.x/8.0 (default TCP `:1433`)
  - REST & JSON HTTP API / Web Studio (default TCP `:8090` / `/_/`)
- **Execution Engine**: SQLite VDBE-style T-SQL bytecode virtual machine with `sync.Pool` register recycling and sub-microsecond interactive execution.

---

## 2. Core Architectural Invariants

### Invariant 1: Dual-Parser Architecture & Automatic Fallback
LionSQL enforces a permanent two-tier parser architecture to achieve sub-microsecond parsing latency for high-frequency queries while guaranteeing full Microsoft T-SQL syntax compatibility:
1. **Tier 1 (Fast-Path Native Pratt Parser)** (`pkg/proc/lexer.go`, `parser.go`): Zero-allocation, sub-microsecond recursive-descent parser handling standard DDL/DML, control flow (`IF`, `WHILE`, `TRY...CATCH`), and transaction statements.
2. **Tier 2 (Full-Grammar ANTLR4 Fallback)** (`pkg/proc/parser/antlr/`): Official Microsoft T-SQL ANTLR4 grammar parser invoked automatically on syntax errors or vendor-specific clauses (`WITH RECOMPILE`, `[dbo].[Proc]`, complex hints).
3. **Pluggable Registration**: Decoupled via `ProcedureFallbackParser` SPI in `pkg/proc` with zero circular import dependencies.
4. **Permanent Invariance**: Both parsers and automatic fallback mechanisms must be continuously maintained and tested in `pkg/proc/runtime/regression_test.go`.

### Invariant 2: Instance-Based Database Isolation, Tolerant Virtual `USE` & Logical 3-Tier Composite Key
1. **Single-Storage Kernel per Process (Zero Physical Namespace Partitioning)**: Each LionSQL instance services an integrated storage engine (In-Memory OCC / WiredTiger B+Tree) per data directory (`--data-dir`). Physical namespace partitioning (multiplexing isolated B-Tree engines or separate database storage partitions within a single process) is strictly **Spec-Out** to prevent 2PC coordinator overhead, cross-db lock contention, memory fragmentation, and cache degradation.
2. **Tolerant Virtual `USE <dbname>` & Session Context**: For 100% compatibility with SSMS, DBeaver, and migration scripts, `USE <dbname>` (`USE master`, `USE [SalesDB]`) synchronizes TDS environment tokens (`0xE3 ENVCHANGE`) and virtual session contexts (`DB_NAME()`, `CURRENT_DATABASE()`) without syntax errors.
3. **Model B: Logical 3-Tier Composite Key Architecture (`Database.Schema.Table`)**:
   - LionSQL standardizes on **Model B (Logical Composite Key Hierarchy)** without physical partitioning:
     - 3-tier identifiers (`[SalesDB].[dbo].[Orders]`) are logically mapped onto the single unified catalog via composite naming (`__db_<dbname>_<schema>_<tablename>`).
     - Enables identical table names to cleanly coexist across different logical databases (`SalesDB.dbo.Users` vs `AuthDB.dbo.Users`) within the same high-performance storage engine.
     - Guarantees zero-network-overhead local cross-database joins (`SELECT ... FROM DB1.dbo.A JOIN DB2.dbo.B`) executed at sub-microsecond in-memory speed via the Volcano CBO engine, with zero 2PC distributed transactions (`ARCH-LOGICAL-NAMESPACE-1`).

### Invariant 3: Non-Blocking Read Committed & Snapshot Isolation
1. **Non-Blocking Reads**: Both storage engines eliminate traditional 2PL shared read locks. Reads never block writes, and writes never block reads.
2. **Private Workspace Isolation**: Mutations are buffered in transaction-private workspaces until commit, guaranteeing zero dirty reads or uncommitted leakages.
3. **Engine Concurrency Profiles**:
   - **In-Memory OCC (`pkg/storage/memengine`)**: Monotonic version counter (`Version uint64`). Write-write conflicts trigger immediate fast-fail rollback (`ErrWriteConflict`).
   - **WiredTiger MVCC (`pkg/storage/wiredtiger`)**: Hazard pointer-protected disk B+Tree with transaction timestamps and `WT_ROLLBACK` detection.
4. **Spec-Out**: Heavy 2PL, distributed serializable graphs (SSI), and dirty-read modes (`READ UNCOMMITTED`) are permanently excluded.

### Invariant 4: Standalone Self-Contained Binary (Zero Sidecars)
LionSQL packages the database kernel, wire listeners (:5433, :1433), HTTP engine (:8090), embedded Web Studio (`embed.FS`), connection pooler, cron scheduler, and mailer into a single executable. External daemon dependencies (PgBouncer, Redis, Nginx, ZooKeeper, etcd) are strictly **Spec-Out**.

### Invariant 5: Scale-Up First & 1-Writer Multi-Reader WAL Replication
Prioritizes vertical single-node hardware saturation (20,000+ TPS) over distributed multi-master 2PC networks:
- **Primary Node**: Handles all mutations, enforces OCC/MVCC validation, writes WAL/AOF streams.
- **Replica Nodes**: Continually stream and replay WAL records via LSN tracking to scale out read capacity (SELECT) without lock contention.
- **Spec-Out**: Multi-master distributed sharding and 2PC consensus are permanently excluded.

### Invariant 6: Benchmark & Transaction Modeling Integrity (ACID Atomicity)
1. **All-or-Nothing Boundaries**: Multi-statement business transactions (e.g. TPC-C New-Order) must execute strictly within a single atomic ACID boundary (`sess.BeginTx()` -> `tx.Commit()`). Splitting a logical transaction across autocommit loops is forbidden.
2. **VDBE VM Transaction Binding**: Multi-step stored procedures in benchmarks must share an explicit transaction handle `tx` via `exec.RunInTx(prog, params, tx, nil)`. Any mid-step failure must trigger `tx.Rollback()`.

### Invariant 7: Zero-Regex SQL Parsing in Production Paths
1. **Unfitness of Regular Expressions for Nested & Recursive SQL**:
   - Regular expressions (Type 3 regular languages) lack stack memory and are mathematically incapable of parsing Context-Free Grammars (Type 2 CFG) with balanced parentheses (Dyck language), subqueries, nested expressions, and `CASE...WHEN` branches.
   - Applying regular expressions to SQL structures containing parentheses inevitably causes greedy/non-greedy truncation, quote/comment literal contamination (e.g. `'('`), and silent condition omission leading to silent data corruption.
2. **Strict Boundary: Permitted vs. Strictly Prohibited**:
   - **Permitted (Linear & Flat Format Validation Only)**: String validation with zero grammatical context and zero nesting depth:
     - Migration file pattern verification (`^\d{14}_.+\.(up|down)\.sql$`)
     - Built-in SQL functions that natively evaluate regex expressions (`REGEXP_LIKE`, `~`, `!~`)
     - Simple linear parameter substitutions (`$1`, `$2`) or static UUID/email formatting
   - **Strictly Prohibited (Parentheses, Nesting, Recursion & SQL Clause Parsing)**: Regular expressions must NEVER be used for SQL clause parsing, DDL/DML compilation, argument extraction, or query routing:
     - Subqueries and derived tables (`FROM (SELECT ...)`, `JOIN (SELECT ...)`)
     - Functions or system property calls with parentheses (`SERVERPROPERTY(...)`, `DBCC CHECKTABLE(...)`)
     - Nested operators and IN-lists (`WHERE x IN (...)`, `WHERE x = ANY(...)`)
     - Window / OVER clauses, CTE definitions, and CBO planner join/predicate trees
3. **Mandatory Deterministic Parsers**:
   - All production SQL query routing, clause compilation, condition evaluation, and subquery branching must exclusively utilize deterministic tokenizers (`proc.Lexer`, `sqlutil.FindMatchingParen`, `sqlutil.HasPrefixKeyword`, `sqlutil.FindTopLevelKeyword`) or 2-Tier AST parsers (Pratt / ANTLR4). Deep theoretical and architectural rationales are documented in [`notes/ENGINEERING_CONTEXT.ko.md`](notes/ENGINEERING_CONTEXT.ko.md).

### Invariant 8: Proactive Modular Abstraction over Ad-Hoc Inlining (Rule of Two)
1. **Zero Ad-Hoc Heuristic Duplication**: Never copy-paste or write ad-hoc inline parsing, condition evaluation, or data transformation logic across multiple call sites.
2. **Canonical Domain Package Primacy**: Whenever a pattern or domain concept appears or is needed in 2 or more locations (e.g. SQL predicate parsing, identifier cleanup, paren extraction, data type formatting), immediately externalize and factor it into a cohesive, modular abstraction within the canonical domain package (`pkg/sqlutil`, `pkg/proc`, etc.) accompanied by isolated unit tests.
3. **KISS Call Sites through Encapsulated Complexity**: KISS and YAGNI mean simplifying caller call sites through clean, single-responsibility modules—not bloating multiple caller functions with copy-pasted inline string manipulation heuristics.

### Invariant 9: WAL Crash Recovery & Zero-Truncate Invariant (Fail-Closed Recovery)
1. **Zero Unverified Truncation**: Under no circumstances may the WAL recovery engine (`wal.go`) invoke `file.Truncate()` on I/O errors or mid-file corruption. Truncation is strictly restricted to verified partial torn frames at the physical tail of the file (`stat.Size() == validOffset + remainingBytes`).
2. **Fail-Closed on Read Failures**: Hardware or OS read errors (`syscall.EIO`, read timeouts, permission loss) must immediately halt engine startup with an explicit diagnostic error (`[RULE:ExplicitError]`), guaranteeing zero silent data loss and protecting all intact committed transactions.

### Invariant 10: WiredTiger High-Concurrency & Zero-`transaction_sync` Invariant
1. **Strict Prohibition of `transaction_sync` in `wiredtiger_open`**:
   - `transaction_sync` (including `(enabled=true,method=none)`) must **NEVER** be specified in WiredTiger connection configuration strings (`WiredTigerOpenConfig`).
   - In WiredTiger's C kernel, enabling `transaction_sync` forces all transaction commits through a single global C transaction lock/synchronization path, collapsing multi-core concurrent transaction throughput from 146,000 TPS to under 5,000 TPS (a 96% regression).
2. **Durability via Group Commit and Periodic Flushing**:
   - Durability is guaranteed through continuous write-ahead logging (`log=(enabled=true)`), WiredTiger's internal group commit, and background periodic log flushing (`startPeriodicSync` at 1s intervals).
   - Random `kill -9` crash recovery testing (`cmd/crashtest`) strictly confirms 100% durable recovery with zero transaction loss without `transaction_sync`.
3. **Multi-Layer Defensive Lockdown**:
   - Layer 1 (Runtime Panic): `wt_engine.go` panics during `Open()` if `transaction_sync` appears in the open config.
   - Layer 2 (Unit Invariant Test): `wt_engine_test.go` verifies `WiredTigerOpenConfig` omits `transaction_sync`.
   - Layer 3 (Performance Gate Test): `perf_gate_test.go` runs a concurrent transfer benchmark to ensure TPS never regresses below 50,000 TPS.
   - Layer 4 (Architecture Contract): Codified in `GEMINI.md` and `notes/ENGINEERING_CONTEXT.ko.md`.

### Invariant 11: TDS Windows Host Platform Parity Invariant (Permanent 'Windows' Emulation)
1. **Strict Prohibition of Returning 'macOS' or Host-Specific Non-Windows OS in TDS/System Views**:
   - TDS protocol (`:1433`), SSMS environment detection batches, and SQL Server system views (`sys.dm_os_host_info`) must **NEVER** inspect `runtime.GOOS` or return `"macOS"` or `"Linux"`.
   - In Microsoft SQL Server architecture, there has never existed a native macOS SQL Server engine, and client tools (SSMS, SMO, ADO.NET) have no enum or handling for `macOS`. Returning `"macOS"` causes SSMS `ObjectExplorerControl.BuildDataModel` to throw `System.InvalidOperationException: Operation is not valid due to the current state of the object`.
2. **Permanent 'Windows' Invariance for 100% Client Tool Compatibility**:
   - `sys.dm_os_host_info` must unconditionally return:
     - `host_platform`: `"Windows"`
     - `host_distribution`: `"Windows"`
     - `host_release`: `"10.0"`
   - TDS environment detection batch (`handleSsmsEnvironmentBatch`) must unconditionally return `host_platform = "Windows"`.
   - Regardless of whether LionSQL runs on macOS, Linux, or Windows, all TDS and SQL Server client tools must perceive the engine as a 100% standard Windows-hosted SQL Server.
3. **Multi-Layer Defensive Lockdown**:
   - Layer 1 (Unit Test Assertion): `pkg/wire/tds/server_test.go` (`TestTDS_SSMS_EnvironmentBatch`) asserts `host_platform` is strictly `"Windows"` and fails if `"macOS"` or `"Linux"` appears.
   - Layer 2 (Catalog Test Assertion): `pkg/engine/coordinator_test.go` (`TestCoordinator_SSMS_VirtualCatalogQueries`) asserts `sys.dm_os_host_info` returns `"Windows"`, `"Windows"`, `"10.0"`.
   - Layer 3 (Architecture Contract): Codified in `GEMINI.md` and `notes/ENGINEERING_CONTEXT.ko.md`.

### Invariant 12: Context-Blind `strings.*` SQL Parsing Prohibition & Mandatory `sqlutil` Primacy
1. **Fundamental Unfitness of Flat `strings.*` for Context-Free SQL Grammars**:
   - Go standard library `strings` package functions (`Index`, `Contains`, `ContainsAny`, `Split`, `HasPrefix`, `HasSuffix`, `LastIndex`) operate on flat byte streams with zero grammatical awareness.
   - SQL contains nested syntactic contexts: string literals (`'...'`, `"..."`), identifier brackets (`[...]`), comments (`--`, `/* */`), and parentheses (`(...)`).
   - Calling raw `strings.*` directly on SQL statements, clauses, predicates, projections, or expressions introduces 4 fatal defect categories:
     1. **Literal Contamination**: Substring matches inside string values (e.g. `'DANCING WITH THE STARS'` matched by `" WITH "`, `'A=B'` matched by `"="`).
     2. **Comment Contamination**: False positive keyword matches inside comments (`-- SELECT ...`).
     3. **Early Parenthesis Truncation**: Matching the inner closing parenthesis `)` of a function call (`CONCAT('a', ')')`) instead of the true outer clause boundary.
     4. **Partial Identifier Collision**: Substring matching inside identifiers (e.g. `$1` matching inside `$10`, `AS` matching inside `LAST_NAME`, `WITH` matching inside `WITHIN_GROUP`).
2. **Mandatory Canonical `pkg/sqlutil` Primacy**:
   - All query routing, clause compilation, keyword matching, token splitting, parameter extraction, and parenthesis balancing on SQL strings must exclusively utilize deterministic, context-aware `pkg/sqlutil` primitives:
     - Keyword detection: `sqlutil.FindTopLevelKeyword`, `sqlutil.HasPrefixKeyword`, `sqlutil.ContainsKeyword`
     - Clause/expression splitting: `sqlutil.SplitTopLevel`, `sqlutil.SplitSetClauses`, `sqlutil.SplitDeclarations`
     - Parameter handling: `sqlutil.ScanPgParams`, `sqlutil.TranslatePgParamsToAtParams`
     - Parenthesis matching: `sqlutil.FindMatchingParen`
     - Operator/character lookup: `sqlutil.FindTopLevelChar`, `sqlutil.ExtractEqualityFilter`
     - Identifier/expression classification: `proc.ParseQualifiedIdent`, `proc.NewLexer` (whitelist tokenization instead of operator-character blacklists)
3. **Strict Boundary: Permitted vs. Strictly Prohibited**:
   - **Permitted (Flat, Non-Grammatical Strings Only)**:
     - Pure leaf identifier formatting without SQL syntax (e.g. `strings.Trim(col, "[]\"'`")`)
     - Log formatting, error messages, and URL/path construction
     - Go runtime timestamps (`strings.Index(str, " m=")`)
     - Built-in SQL functions that natively execute substring search (`CHARINDEX`, `INSTR`, `POSITION`)
   - **Strictly Prohibited**:
     - Raw `strings.Index`, `strings.Contains`, `strings.ContainsAny`, `strings.Split`, `strings.HasPrefix`, or unguarded `strings.LastIndex(..., ".")` on unparsed SQL queries, DDL/DML clauses, WHERE predicates, projections, identifiers, or function argument lists.

### Invariant 13: Single Canonical V2 Binary Tuple Codec (4-Byte Aligned Header, Flags, Instant Tail DDL)
1. **4-Byte 32-Bit Aligned Fixed Header**:
   - `Byte 0`: `Version` (`0x02`, `TupleCodecVersion` / `TupleCodecV2`)
   - `Byte 1`: `Flags` (`0x00` default, reserved bits: `FLAG_NO_NULLS 0x01`, `FLAG_COMPRESSED 0x02`, `FLAG_TOAST 0x04`, `FLAG_EXTENDED 0x08`)
   - `Bytes 2..3`: `encodedCols` (`uint16` Little-Endian, $0 \sim 1,024$). **SQL Server 호환 표준 상한 (`storage.MaxColumnsPerTable = 1024`)**. `CREATE TABLE`, `ALTER TABLE ADD COLUMN`, 및 튜플 인코딩/디코딩 전반에서 1,024개 초과 시 즉시 `ErrTooManyColumns` / `ErrInvalidTupleHeader`로 Fail-Closed 차단.
   - `Bytes 4 .. 4 + ceil(encodedCols/8)`: `NullBitmap` (1-to-1 ordinal mapping to columns)
   - `Bytes 4 + ceil(encodedCols/8) .. end`: Dense sequential payloads for non-null columns
2. **Fail-Fast Firewall & Zero Legacy V1 Fallbacks**:
   - Any buffer whose initial byte is not `0x02` is rejected immediately with `ErrInvalidTupleHeader`.
   - Legacy V1 parsing branches, bitmap length guesses, and error-swallowing fallbacks (`if col.Default != ""`) are completely eradicated (`[RULE:ExplicitError]`, `[RULE:RadicalKISS]`).
3. **Row-Threshold `DROP COLUMN` & Instant `ADD COLUMN` Invariant**:
   - `ADD COLUMN`: Instant $O(1)$ schema expansion. Tuples written under older schemas have $N > \text{encodedCols}$; newly added columns are padded from default or `NULL` without buffer overflows.
   - `DROP COLUMN` (Row-Threshold Policy: `storage.MaxDropColumnReencodeRows = 10000`):
     - Empty tables ($0$ rows): allowed at any column position (metadata-only update).
     - Small tables ($1 \le \text{rows} < 10{,}000$): allowed at any column position via inline tuple re-encoding.
     - Large tables ($\text{rows} \ge 10{,}000$): strictly rejected at any column position (`storage.ErrDropColumnTooManyRows`, pre-scan fast-fail + re-encode scan guard) to prevent prolonged runtime stalls, memory spikes, and exclusive locks. Use **Copy-and-Switch** (`CREATE TABLE new AS SELECT ...` followed by atomic rename) for large-table reorganization.
4. **Two-Tier Row Size Limits & Fail-Closed Bounds (In-Row 8,060B & Logical Row 16MB)**:
   - **Layer 1 (In-Row Inline Limit: 8,060 Bytes)**: 고정 길이 컬럼의 인라인 합계 상한(`storage.MaxInlineRowSize = 8060`). SQL Server 물리적 제약(`8,060 Bytes`)과 1:1로 일치하며 WiredTiger 32KB B-Tree 리프 노드 패킹 효율(Fan-out)을 보장. 고정 컬럼 크기 합(`FixedRowSize()`)이 8,060B를 초과하면 `CREATE TABLE` / `ALTER TABLE` 시 `ErrInlineRowTooLarge`로 즉시 Fail-Closed 차단.
   - **Layer 2 (Max Logical Row Limit: 16 MB)**: LOB(`VARCHAR(MAX)`, `NVARCHAR(MAX)`, `VARBINARY(MAX)`, `JSON`, `TEXT`)를 포함한 단일 논리 레코드 최대 상한(`storage.MaxRowSize = 16 * 1024 * 1024`). 고동시성 워커 풀(32 워커)에서 비대 튜플로 인한 OOM(Out-Of-Memory)을 원천 차단하고 `work_mem = 64MB` 정합성 및 네트워크 스트리밍 안전성 보장. 16MB 초과 시 `EncodeRowToBuffer` 및 `readTupleHeader`에서 `ErrRowTooLarge`로 Fail-Closed 차단.
   - Full specification codified in [`doc/internal/PHYSICAL_TABLE_FORMAT.ko.md`](doc/internal/PHYSICAL_TABLE_FORMAT.ko.md).

### Invariant 14: Non-Destructive Seeding & Zero-Overwrite Invariant (Fresh-Instance Safety)
1. **Fresh-Instance Invariance for Sample Data**:
   - LionSQL's sample database seeding (`-seed` CLI startup flag and Web Studio `POST /api/seed`) is strictly architected for initial bootstrap on empty, fresh catalog instances (`len(tables) == 0`).
   - Sample seed scripts (`scripts/demo_seed.sql`, `pkg/seed/demo_seed.sql`) must **NEVER** contain destructive DDL statements (`DROP TABLE IF EXISTS`, `TRUNCATE`, `DROP PROCEDURE IF EXISTS`).
2. **Zero-Overwrite & Fail-Safe Protection of User Data**:
   - If `-seed` is executed against an existing data directory where tables already exist, LionSQL strictly preserves all existing user schemas and records. Under no circumstances may demo seed scripts drop, overwrite, or mutate user-created tables or records.
   - If collision occurs, the seed operation safely aborts with an explicit diagnostic warning (`table already exists`), leaving all pre-existing schemas and tuples intact (`[RULE:AtomicSaves]`, `[RULE:ExplicitError]`).
   - Re-seeding an existing instance requires manual operator intervention (clearing the data directory or executing an explicit backup/migration), preventing catastrophic automated data wipes during service restarts.

### Invariant 15: Canonical Secondary Index Key/Value Codec (Order-Preserving Binary Encoding & Single-Transaction B-Tree Parity)
1. **Physical Namespace & Binary Format Invariance (`key_format=u, value_format=u`)**:
   - All secondary indexes of a table are multiplexed into one WiredTiger B-Tree file per table (`table:_idx_<PhysicalTableName>` ➔ `_idx_<PhysicalTableName>.wt`, `ARCH-WT-FILE-LAYOUT-1`). Every entry key is namespaced by `<lower(IndexName)>\x00` (`IndexSchema.KeyPrefix`).
   - **Lazy file lifecycle**: `<Table>.wt` is created by `CREATE TABLE`; `_idx_<Table>.wt` is created only when the table first has an index (`CREATE TABLE` with indexes or the first `CREATE INDEX`) and is removed only by `DROP TABLE`. `CREATE INDEX` (after the first) and `DROP INDEX` are pure key insert/range-delete operations inside one transaction and never create or drop files (no `EBUSY`). Index cursors must stay inside their own prefix range.
   - **Startup migration**: legacy per-index files (`_idx_<Table>_<Index>.wt`) are copied into the multiplexed file and dropped at `Engine.Open` (idempotent, copy-then-drop), with no `catalog.json` change.
   - Binary format (`WT_ITEM`) is unconditionally enforced to eliminate C NUL-termination (`\0`) truncation defects across composite column separators (`\x00`), NULL representations (`\x00NULL`), and primary key suffixes.
2. **Order-Preserving Monotonic Scalar Encodings (`storage.EncodeIndexKeyPart`)**:
   - Signed integers (`TypeInt`): XOR with sign-bit `0x8000000000000000` mapped monotonically to 16-character hex strings (`00...00` to `ff...ff`).
   - Floats (`TypeFloat`): IEEE 754 sign-flipped hex string encoding.
   - Timestamps (`TypeDateTime`): ISO 8601 UTC chronological formatting.
   - Nulls (`\x00NULL`): Prepended with `0x00` ensuring NULL values consistently sort before all non-null values.
3. **Unique vs. Non-Unique Key/Value Layout**:
   - **Unique Index (`Unique == true`)**: `Key = prefix + indexKey`, `Value = pk` (string). Fast-fail duplicate key detection ($O(\log N)$) via `cursor->search`. Multiple NULL values are safely accommodated via non-unique layout without constraint collisions.
   - **Non-Unique Index (`Unique == false`)**: `Key = prefix + indexKey + "\x00" + pk`, `Value = ""` (empty). Primary key concatenation guarantees global uniqueness within the B-Tree while clustering identical index keys in primary-key order.
4. **Single-Transaction Parity & Zero Full-Scan Invariant**:
   - Primary table mutations and all associated secondary index B-Tree modifications execute strictly within the same `WT_SESSION` transaction boundary, guaranteeing atomic rollback on `tx.Rollback()`.
   - `IndexScan`, `IndexScanDesc`, and `checkUniqueIndexesLocked` must exclusively utilize direct B-Tree cursor operations (`search_near`, `search`, `prev`), permanently banning full-table sequential scans (`scanLocked`) and in-memory slice reversals.
   - Full specification codified in [`doc/internal/PHYSICAL_TABLE_FORMAT.ko.md`](doc/internal/PHYSICAL_TABLE_FORMAT.ko.md).

### Invariant 16: Zero-Tampering Oracle Test Invariant (Test Integrity & Read-Only Ground Truth)
1. **Immutable Ground Truth Primacy (`[RULE:ZeroOracleTampering]`)**:
   - All test suites and files under `test/slt/`, `test/slt_proc/`, and `test/corpora/` are strictly **READ-ONLY** canonical oracle baselines.
   - Modifying, weakening, deleting, or re-harvesting `.slt` files or test expectations to force tests to pass is strictly considered test fraud / anti-pattern and permanently forbidden.
   - If an engine query fails against an oracle test, the engine code must be fixed to satisfy the oracle, or if an authentic incompatibility or upstream bug is discovered, it must be reported to the user. Under no circumstances may an agent or script unilaterally mutate `.slt` expectation cells.
2. **Multi-Layer Defensive Lockdown**:
   - Layer 1 (OS Filesystem Permission): All `*.slt` files are set to read-only `chmod 444`.
   - Layer 2 (Pre-Commit & Release Firewall): `scripts/verify_no_slt_mutation.sh` strictly aborts commits and release pipelines if any `.slt` or `test/corpora/` changes are staged.
   - Layer 3 (Cryptographic Checksum Verification): `test/slt_proc/CHECKSUMS.sha256` verifies 100% SHA-256 hash integrity across all 1,289 test suites in `TestOracleIntegrity_ZeroTampering`.
   - Layer 4 (Architecture Contract): Codified in `GEMINI.md`.

### Invariant 17: Single Unified SQL Grammar, Zero-Protocol-Branch & Pragmatic Superset Dialects (`[RULE:ZeroProtocolBranch]`, `[RULE:PragmaticSuperset]`)
1. **Single Unified Superset Grammar (Zero Protocol Bifurcation)**:
   - LionSQL standardizes on a **Single Unified SQL Grammar (Superset Unification)** across all wire listeners and access interfaces.
   - Any valid SQL query, DDL/DML statement, function, or expression must parse into a unified AST identically whether received via TDS (`:1433`), PostgreSQL Wire Protocol v3 (`:5433`), or Web Studio / HTTP API (`:8090`).
   - The engine core acts as a single, ultra-fast database kernel combining the best ergonomics of Microsoft SQL Server T-SQL and PostgreSQL (`TOP` and `LIMIT/OFFSET`, `#temp` and `CREATE TEMP TABLE`, `OUTPUT` and `RETURNING`, `IDENTITY` and `SERIAL`).
2. **Pragmatic Superset Architecture & Runtime Dialect Switching (`SET DIALECT`)**:
   - LionSQL rejects artificial syntax rejection and protocol-based hard partitioning (e.g. Babelfish-style port-bound rigid silos). All queries are parsed into a unified AST via the fast Pratt / ANTLR4 parsers.
   - **Default Dialect & Listener Binding**: The engine default dialect is **T-SQL** (`DialectTSQL`, `DialectPreference: "sqlserver"`, default db `master`), configurable globally via `-dialect-preference` / `-dialect` CLI flags, `LIONSQL_DIALECT_PREFERENCE` environment variable, or server config (`cmd/lionsql/server.go`). Wire listeners bind their native protocol default at handshake: PG Wire (`:5433`) automatically initializes sessions to `DialectPostgres` (`pkg/wire/server.go`), while TDS (`:1433`), Web Studio (`:8090`), and embedded sessions inherit the engine default (`DialectTSQL`).
   - **Session-Scoped Dialect Control**: Clients query and modify dialect dynamically per-session via `SHOW dialect;` and `SET DIALECT = 'postgres' | 'tsql' | 'mysql' | 'sqlite'`. Dialect changes are strictly isolated to the calling session (`ClientSession.Dialect`) with zero global interference.
   - **Semantic Disambiguation on True Dialect Conflicts**: When grammar overlaps but runtime semantics are fundamentally irreconcilable, behavior cleanly branches at execution based on the active session dialect:
     - **String Concatenation (`+`)**:
       - `DialectTSQL` (Default): `'A' + 'B'` evaluates to `'AB'` (string concatenation permitted).
       - `DialectPostgres`: `'A' + 'B'` throws an explicit fail-closed error (`operator does not exist: text + text (use || for string concatenation)`).
     - **Pattern Matching (`LIKE` Case-Sensitivity)**:
       - `DialectTSQL` (Default): `LIKE` defaults to Case-Insensitive (CI) matching.
       - `DialectPostgres`: `LIKE` defaults to Case-Sensitive (CS) matching, while `ILIKE` performs Case-Insensitive (CI) matching.
     - **Caret Operator (`^`)**:
       - `DialectTSQL` (Default): `a ^ b` performs bitwise XOR on integers.
       - `DialectPostgres`: `a ^ b` performs numeric exponentiation (`math.Pow`, returning `float64`).
     - **32-bit Integer (`INT`) Arithmetic Overflow**:
       - `DialectTSQL` (Default): 32-bit `INT` arithmetic overflowing `int32` bounds raises `Msg 8115 Arithmetic overflow error`.
       - `DialectPostgres`: 32-bit `INT` arithmetic widens/executes in 64-bit integer space without `int32` overflow errors.
     - **Transaction Error Handling**:
       - `DialectTSQL` (Default, `XACT_ABORT OFF`): Statement errors roll back only the failing statement while keeping the explicit transaction active (unless `XACT_ABORT ON` or conflict/timeout).
       - `DialectPostgres`: Any error inside an active transaction immediately transitions the transaction to aborted state until `ROLLBACK`.
   - **Dual-Path Execution Parity (VDBE VM & AST Evaluator)**: Dialect flags (`__postgres_compat__`) are consistently injected into both VDBE bytecode execution frames (`VMFrame.isPostgres`) and AST interpreter variable scopes (`varRow`), guaranteeing 100% semantic parity across all execution paths.
3. **Strict Prohibition of `IsPostgres()` / `IsTDS()` Conditional Grammar Forking (`[RULE:ZeroProtocolBranch]`)**:
   - The tokenizer, lexer, AST parser, and CBO planner must **NEVER** inspect connection protocol flags (`cs.IsPostgres()`, `cs.IsTDS()`) to conditionally alter core SQL grammar parsing or clause availability.
   - Introducing split-brain grammar branches (`if cs.IsPostgres() { ... } else { ... }`) in SQL parsing paths violates `[RULE:RadicalKISS]`, inflates test matrices, causes cognitive load when copy-pasting queries across tools, and is permanently prohibited.
4. **Deterministic Syntactic Disambiguation over Wire Context**:
   - Syntactic ambiguities between T-SQL and PostgreSQL must be resolved purely through deterministic grammatical context:
     - `::` Casting vs Scope Resolution: If followed by an identifier and opening parenthesis `(`, it is parsed as a static method call (`geography::Point(...)`); otherwise, it is parsed as an expression type cast (`expr::TypeName`).
     - Array Subscripts vs Bracket Quoting: If `[` immediately follows an evaluated primary expression term without intervening tokens, it is parsed as an array/JSON subscript (`tags[1]`); if `[` initiates a token, it is parsed as a bracket-quoted identifier (`[User Name]`).
     - Unary vs Binary `~`: A leading/prefix `~` is parsed as unary bitwise NOT (`~0`, `a & ~b`); an infix `~` between two expressions is parsed as a binary regular expression match (`col ~ '^[A-Z]'`).
     - Sequences: The unified sequence catalog serves both T-SQL `NEXT VALUE FOR <seq>` and PostgreSQL `nextval('<seq>')` simultaneously without wire distinctions.
     - Schema Resolution: Unified search order resolves local tables smoothly whether instructed via `USE <dbname>` or `SET search_path = ...`.
5. **Multi-Layer Defensive Lockdown**:
   - Layer 1 (Unit Test Assertion): All grammar and dialect features have parity tests asserting identical behavior across both TDS and PGWire sessions in `pkg/engine/regression_v110_compat_test.go` and `pkg/engine/dialect_and_semantic_hardening_test.go`.
   - Layer 2 (Linter & Review Gate): Prohibits introduction of `IsPostgres()` or `IsTDS()` checks in `pkg/proc/` parser/compiler packages.
   - Layer 3 (Architecture Contract): Codified in `GEMINI.md` and `doc/internal/PROTOCOL_EMULATION_BOUNDARIES.md`.

### Invariant 18: Complex Relational Physical Plan Cache Prohibition & Parameter Sniffing Immunity (`[RULE:ZeroParameterSniffing]`)
1. **Strict Prohibition of Complex Relational Physical Plan Caching**:
   - The query planner, CBO optimizer, and execution engine must **NEVER** cache physical Volcano iterator execution plan trees (join algorithms, join orderings, index scan directions) for complex relational queries (multi-table joins, range filters, aggregations, subqueries).
   - In commercial engines (MS SQL Server, PostgreSQL), caching physical execution plans compiled from initial parameter bindings introduces catastrophic **Parameter Sniffing (Plan Regression)**: an Index Seek plan optimized for a 1-row parameter (`@status = 'CANCELLED'`) is forced upon subsequent 1,000,000-row executions (`@status = 'COMPLETED'`), causing random I/O storms and database hangs.
2. **Sub-Microsecond Pratt CBO Primacy over Fragile Caching**:
   - LionSQL's native Pratt parser and Volcano CBO compile complex relational queries in tens of microseconds ($\le 50\mu\text{s}$). Attempting to bypass this tiny overhead by maintaining a complex plan cache introduces global lock contention, cache invalidation storms on DDL/statistics changes, and fragile heuristics (`OPTIMIZE FOR UNKNOWN`, PSP), directly violating `[RULE:RadicalKISS]`.
3. **Strict Boundary: Spec-In vs. Permanently Spec-Out**:
   - **Spec-In (Fast-Path & Static Caching)**:
     - **Point Lookup Fast-Path (`WHERE pk = ?`)**: Cardinality is strictly fixed to $\le 1$ with zero data skew risk. Bypasses Volcano CBO directly to `tx.GetRow(table, pkVal)`.
     - **Stored Procedure VDBE Bytecode**: Procedural control flow (`IF`, `WHILE`, variable computation) is structurally static and safely cached in `PlanCache`.
     - **Pre-Parsed AST & Semantic Scope**: Prepared statement syntax parsing and binder scope validation may be retained at the driver statement layer.
   - **Permanently Spec-Out**:
     - Caching physical Volcano operator trees for multi-table joins, range scans, and complex analytical queries is permanently forbidden.
4. **Multi-Layer Defensive Lockdown**:
   - Layer 1 (Architecture Contract): Codified in `GEMINI.md`, `doc/ADR.md` (ADR-032), and `notes/plans/POINT_LOOKUP_FASTPATH_PLAN.ko.md`.

### Invariant 19: Protocol Thinness & Prepared Plan Parity (`[RULE:ModularAbstraction]`)
1. **Single Canonical `pkg/engine.PreparedPlan` Pipeline**:
   - All prepared-statement fast-path classification and execution (`PointLookup`, `VDBE Program`, `PreparedSelectPlan`, `PreparedDMLPlan`) must live exclusively in `pkg/engine` (`Coordinator.PrepareQueryPlan` / `Coordinator.ExecutePreparedNonVDBEPlan`).
   - Protocol servers (`pkg/wire` PGWire and `pkg/wire/tds` TDS) must remain thin wire adapters responsible only for framing, parameter decoding, and result encoding. Protocol-specific fast-path wiring or duplicate plan-tier switches inside `pkg/wire` or `pkg/wire/tds` are strictly prohibited.
2. **Protocol Parity Verification & Dual-Protocol Performance Discipline**:
   - Any new prepared fast-path or DML optimization must automatically apply to both PGWire and TDS through `engine.PreparedPlan`, and must be guarded by `TestPreparedPlan_ProtocolTierParity` (`pkg/engine`) and `TestWire_PreparedPlanParity` (`test/e2e`).
   - Performance (`perf`) changes affecting query execution must be benchmarked across both PGWire and TDS to prevent one-sided protocol regressions.

### Invariant 20: Zero Heuristic Type Guessing & Guarded `float64 -> int64` Narrowing (`[RULE:ExplicitError]`, `[RULE:DefensiveIndexing]`)
1. **Prohibition of Value-Based Type Inference (`math.Trunc` Type Guessing)**:
   - Production execution, folding, and wire layers must **NOT** infer or overwrite an expression's SQL data type from its runtime numeric value (e.g. treating a `FLOAT`/`REAL` value `1.0` or `1e+20` as `BIGINT` solely because `v == math.Trunc(v)`).
   - When values cross untyped Go boundaries (`any`), preserve and propagate explicit type hints (e.g. `anyToLiteralExprWithType` / `inferBinaryFoldHint` in `pkg/proc/fold.go`) rather than reconstructing types from scalar values.
2. **Mandatory Bounds Check on Every `float64 -> int64` Conversion**:
   - Any `float64` (or `float32`) to `int64` narrowing conversion in production code must be strictly guarded with:
     ```go
     v == math.Trunc(v) && v >= float64(math.MinInt64) && v < float64(math.MaxInt64)
     ```
     (or `>= float64(math.MinInt64) && < float64(math.MaxInt64)` when intentionally truncating, e.g. `colType == 'I'`).
   - Using unguarded `int64(v)` silently clamps out-of-range floats (`1e+20`, `NaN`, `±Inf`) to `math.MaxInt64`/`math.MinInt64` across platforms and CPU architectures, causing silent value corruption.
   - Note: `math.MaxInt64` (`2^63 - 1`) rounds up to `2^63` in IEEE 754 `float64`, so the upper bound comparison must be strict (`<`), never `<=`.
3. **Migration Policy for Legacy `math.Trunc` Sites**:
   - All existing `math.Trunc` sites must carry the `[float64(math.MinInt64), float64(math.MaxInt64))` guard immediately; new code must never introduce new value-based `float64 -> int64` type guessing.

---

## 3. Explicit Spec-Out Decisions (Engine Simplicity & KISS)
To preserve sub-microsecond latency and single-binary simplicity, the following features are permanently **Spec-Out** (detailed rationales preserved in [`notes/ENGINEERING_CONTEXT.ko.md`](notes/ENGINEERING_CONTEXT.ko.md)):

1. **Duplicate PL/pgSQL Interpreter**: Stored procedures unify on the native T-SQL VDBE VM (`pkg/proc`). PGWire serves strictly as a client protocol gateway.
2. **Legacy XML DML / XQuery**: Semi-structured processing standardizes on modern JSON functions (`ISJSON`, `JSON_VALUE`, `JSON_MODIFY`) and native Go parsers.
3. **In-Memory OCC Background Vacuum**: Workspace atomic swap/discard leaves zero dead-tuple chains; periodic full-memory vacuum threads are rejected (YAGNI).
4. **POSIX Shared Memory (Arrow IPC) Snapshots**: High OLTP serialization CPU spikes and OS portability limits (/dev/shm 64MB cap) are avoided by standardizing on CDC/WAL streams.
5. **Distributed 2PC Coordinators (XA / MS DTC)**: Rejected to preserve raw single-node throughput; distributed consistency relies on async/semi-sync WAL streams.
6. **In-Kernel OAuth2 Web Flows**: Avoids outbound HTTP calls and secret leakage by standardizing on Client-Side OIDC Token Exchange (`POST /api/auth/token-exchange`).
7. **In-Kernel Blob Storage & Image Resizing**: Prevents memory/CPU starvation by delegating file binaries to S3-compatible stores via pre-signed URLs.
8. **Immature Pure-Go Storage Engines (Pebble/bbolt)**: 1.0 production focuses exclusively on WiredTiger MVCC and In-Memory OCC (continuous monitoring).
9. **In-Kernel Real-Time Slow-Query Webhooks (`OBS-3`)**: Outbound HTTP calls inside the kernel are rejected; telemetry routes through Prometheus (`/metrics`) and OTLP.
10. **In-Kernel Wasm UDF Sandbox (`wazero`)**: Avoids binary bloat and JIT overhead; leverages zero-allocation Go Native UDF SPI (`RegisterScalarFunction`).
11. **Total Bytecode Translation for Complex Queries (`ARCH-2TIER-1`)**: Complex relational algebra (joins, window functions, CTEs) routes to the Volcano CBO engine (Tier 2); simple OLTP routes to VDBE bytecode (Tier 1).
12. **Pure Columnar Vectorization Engine Full Rewrite**: Avoids extreme code complexity and row-store I/O physical limits; standardizes on 1,024-row chunk streaming (`ChunkedIterator`) and zero-unboxing slot optimizations.
13. **MySQL-Specific DML & Legacy Tabular EXPLAIN Extensions (`ON DUPLICATE KEY UPDATE`, Comma `LIMIT offset, count`, 8-Column Tabular `EXPLAIN`) (`S-MYSQL-1-P2-P3`)**: Permanently excluded. PostgreSQL `ON CONFLICT DO UPDATE` and standard ANSI/MSSQL `MERGE` are already complete; adding MySQL DML splits OCC/MVCC conflict handling into 3 divergent paths and introduces parser grammar ambiguities. Flat 8-column tabular `EXPLAIN` flattens and destroys modern hierarchical Volcano CBO plan trees (which even MySQL 8.0 deprecated in favor of `FORMAT=TREE`) and breaks PostgreSQL GUI visualizers. LionSQL standardizes exclusively on modern indented tree text and JSON plan representations, keeping MySQL syntax support strictly at Phase 1 ergonomics (`DESC`, `SHOW TABLES`, backticks).
14. **In-Memory Varint/Bit-Packing Record Compression (Option B in `OCC-HYPER-2`)**: Permanently excluded. Bit-level variable-width compression acts like CPU-heavy zip compression, requiring sequential decoding loops (25~50ns) on every single column access and destroying the 0.5ns sub-nanosecond $O(1)$ read performance of the in-memory engine. LionSQL exclusively adopts Option A (Pointer-Free Flat Record) for zero GC overhead and instant fixed-offset reads.
15. **In-Memory Partial Column Delta Workspace (`PERF-OCC-DELTA-1`)**: Permanently Spec-Out. Maintaining on-the-fly overlay delta chains across mid-transaction reads, secondary index checks, and variable-length re-alignments introduces severe code complexity and subtle transaction anomalies for marginal write-only throughput gains. LionSQL standardizes exclusively on the atomized row-level FlatRecord workspace (`MemoryCompact`), which already delivers 83% memory reduction and sub-microsecond write latency with zero GC scan overhead.
16. **Intra-Query Parallelism (`ARCH-INTRA-QUERY-PARALLEL-1`)**: Permanently Spec-Out. Splitting a single analytical query across multiple worker goroutines/cores introduces massive Exchange/Merge synchronization complexity and starves concurrent OLTP transactions on multi-core servers. LionSQL focuses strictly on inter-query concurrency and sub-millisecond OLTP; heavy multi-core analytical OLAP workloads are explicitly delegated to specialized engines (e.g., DuckDB integration).
17. **Complex Aggregate Subquery AST Decorrelation & Mini TPC-H Suite (`BENCH-TPCH-1`)**: Permanently Replaced / Spec-Out. While Tier-1 `[NOT] EXISTS` / `IN` Semi-Join decorrelation is already complete (`pkg/planner/decorrelate.go`), Kim's Group-By Pushdown AST rewriting for aggregate correlated subqueries introduces severe Count Bug (`COUNT(*) = 0` vs `NULL`) and SQL 3VL distortion risks. Replaced permanently by a bounded per-query memoization cache (`PERF-SUBQUERY-MEMO-1`), guaranteeing 100% SQL semantic safety with up to 1,000x practical speedup.
18. **In-Memory OCC Generation/Epoch Zero-Lock Snapshot (`PERF-OCC-ZERO-LOCK-1`)**: Permanently Spec-Out. While lock-free read snapshots via Epoch/Generation tracking eliminate `shard.mu.RLock()`, deferred version reclamation forces long-running read transactions to retain old row versions, triggering severe memory bloat and CPU cacheline bouncing on global atomic epoch counters. LionSQL standardizes exclusively on 256 cacheline-padded shards and pointer-free FlatRecord (`MemoryCompact`), which already delivers 1,040,000 tpmC with sub-microsecond latency, zero GC scan overhead, and zero memory bloat risk.
19. **Partial / Delta WAL Logging (`WAL-DELTA-1`)**: Permanently Spec-Out. While logging only modified columns on UPDATE promises theoretical write-volume savings, it introduces severe architectural drawbacks: (1) crash recovery and replication replay suffer catastrophic Read-Modify-Write penalties as every record requires reading the base row before patching, drastically inflating Recovery Time Objective (RTO); (2) composite secondary indexes containing unmodified columns cannot identify previous key values without full-row lookups, risking index corruption; (3) variable-length column (VARCHAR) realignment eliminates in-memory CPU benefits; and (4) OS 4KB page caching combined with LionSQL's group commit (`wal.GroupCommit`) masks sub-block differences, rendering physical I/O gains negligible. LionSQL strictly standardizes on instant $O(1)$ Full-Row WAL logging as its verified single standard.
20. **In-Process Graceful Reboot Multi-Database Switching (`RESEARCH-INPROCESS-REBOOT-USE`)**: Permanently Spec-Out. The proposal to implement `USE <dbname>` by gracefully tearing down and rebooting the entire database kernel/engine within the process to switch storage subfolders has been definitively rejected: (1) it destroys connection multiplexing and transaction isolation across concurrent client sessions; (2) tear-down/spin-up introduces multi-second latency spikes in high-frequency queries; and (3) cross-database joins and 3-part naming (`SalesDB.dbo.Orders`) are fundamentally impossible across distinct physical process states. LionSQL standardizes permanently on **Prefix-Based Logical Database Namespaces (`__db_<dbname>_*`)** in `v1.1.0` (`ARCH-LOGICAL-NAMESPACE-1`), delivering sub-microsecond local cross-database joins and zero process restart overhead.
21. **Complex Middle Column Virtual Dropped Masking (`PERF-OCC-INSTANT-DROP-COL-1`)**: Permanently Spec-Out. Attempting instant schema tombstone masking or virtual column indirection maps introduces extreme implementation complexity, fragile verification edge cases, and degrades the 0.5ns sub-microsecond fixed-offset decoding hot path. Instead, LionSQL enforces a clean **Row-Threshold `DROP COLUMN` Policy (`MaxDropColumnReencodeRows = 10,000`)**: empty and small tables ($< 10{,}000$ rows) allow dropping columns at any position via fast inline tuple re-encoding, while large tables ($\ge 10{,}000$ rows) fail-closed with `ErrDropColumnTooManyRows` and prescribe **Copy-and-Switch** (`CREATE TABLE new AS SELECT ...` followed by atomic rename).
22. **Complex Relational Physical Plan Caching (`SPEC-OUT-COMPLEX-PLAN-CACHE-1`)**: Permanently Spec-Out. Caching physical Volcano execution plans (join orderings, join algorithms, index scan selections) for multi-table queries and range filters is permanently excluded to eliminate **Parameter Sniffing (Plan Regression)** and global cache invalidation lock contention. LionSQL relies on its sub-microsecond Pratt CBO to fresh-plan relational queries with actual parameters, confining plan fast-paths strictly to $O(1)$ single-row Point Lookups (`WHERE pk = ?`) and static stored procedure VDBE bytecode.

---

## 4. Engineering Guidelines & Development Pipeline

### Mandatory Regression Test Invariant for All Bug & Issue Fixes (`[RULE:MandatoryRegressionTest]`)
Every bug fix, issue remediation, live audit finding remedy, and behavioral patch must **unconditionally accompany dedicated, isolated regression tests** before completion:
1. **Zero-Unverified Fix Invariant**: No bug fix or remediation PR/commit may modify production engine logic without adding corresponding regression test cases in the relevant package test files (e.g. `pkg/engine/*_regression_test.go`, `pkg/proc/runtime/*_regression_test.go`).
2. **Deterministic Defect Reproduction**: Regression tests must explicitly reproduce the defect symptom before the patch and assert expected SQL Server / PostgreSQL standard behavior after the patch.
3. **Hermeticity & Flake-Free Execution (`[RULE:DeterministicTesting]`)**: Regression tests must run deterministically under `-race` with zero timing dependencies (`time.Sleep`), zero reliance on external daemons, and zero leakage of ephemeral objects (mandatory cleanups).
4. **Permanent Regression Shield**: Regression tests become an immutable shield in the test suite, preventing future refactorings from re-introducing previously resolved defects.

### 3-Stage Verification Pipeline (Build ➔ Test ➔ Commit)
All code modifications, refactorings, and feature additions must strictly pass all 3 stages in order before committing:
1. **Build**:
   ```bash
   go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql && \
   go build -tags wiredtiger -buildvcs=false -o bin/bench ./cmd/bench && \
   go build -tags wiredtiger -buildvcs=false -o bin/tpcc-runtime ./cmd/tpcc_runtime
   ```
2. **Test (Race-Free Integrity)**:
   ```bash
   go test -tags wiredtiger -count=1 -v -race ./...
   ```
   100% PASS across all packages and 0 data races required.
3. **Commit**:
   - Conventional Commits format (`feat(...)`, `fix(...)`, `refactor(...)`, `docs(...)`).
   - Zero decorative emojis in code, comments, logs, and commit messages.

> **Exception (Pure Documentation Commits)**: Markdown-only modifications (`*.md`, `*.ko.md`) without Go source code changes may bypass build and test stages and commit immediately.

### Dual-AI Pre-Release Adversarial Audit Gate (Antigravity + Claude)
Before cutting any release tag (`scripts/release.sh vX.Y.Z`), all production Go code added or modified since the previous release tag must undergo a mandatory **Dual-AI Adversarial Audit** ([`doc/RELEASE_AUDIT_PROTOCOL.ko.md`](doc/RELEASE_AUDIT_PROTOCOL.ko.md)):
1. **Diff Extraction**: Run `./scripts/audit_diff.sh $(git describe --tags --abbrev=0) HEAD` to generate the adversarial review prompt.
2. **Adversarial Audit (Claude)**: Scan for resource leaks (`time.After`, goroutine lifecycle), arithmetic overflow (`MinInt64 / -1`), interface shadowing, and fail-closed violations.
3. **Remediation & Regression Tests (Antigravity)**: Patch all identified defects and add regression tests.
4. **Verification**: Confirm 100% PASS with `-race` across all packages prior to invoking `./scripts/release.sh`.

### Build Tags & Platform Targets Cheat Sheet
To ensure `(built: ..., commit: ...)` is stamped into binary metadata across all targets:
```bash
LDFLAGS="-s -w -X 'lionsql/pkg/config.BuildDate=$(date "+%Y-%m-%d %H:%M:%S %Z")' -X 'lionsql/pkg/config.GitCommit=$(git rev-parse --short HEAD)'"
```
- **Production Unix Binary (macOS/Linux)**: `go build -tags wiredtiger -ldflags="$LDFLAGS" -buildvcs=false -o bin/lionsql ./cmd/lionsql`
- **Pure-Go In-Memory Binary (Zero CGo)**: `go build -ldflags="$LDFLAGS" -buildvcs=false -o bin/lionsql ./cmd/lionsql`
- **Windows Standalone Binaries (Zero CGo, 1ms Timer Enabled)**:
  - amd64: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="$LDFLAGS" -buildvcs=false -o bin/lionsql.exe ./cmd/lionsql`
  - arm64: `CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -ldflags="$LDFLAGS" -buildvcs=false -o bin/lionsql-arm64.exe ./cmd/lionsql`

### Version Single Source of Truth (SSOT)
When releasing or bumping versions, synchronize all three locations in lockstep:
1. `pkg/config/version.go` (`const Version = "..."`)
2. `CHANGELOG.md`
3. `README.md` and `README.ko.md`

### Continuous Backlog Discipline (Sprint DB & `TASKS.md` Dual-Sync — `TODO.md` Deprecated)
When new requirements, ADRs, or implementation plans are agreed upon in conversation, **never retain them solely in ephemeral memory or markdown notes**.
1. **Mandatory DB Registration (Sole SSOT)**: Proactively register every new task into the SQLite sprint database via `./bin/sprint add <ID> "<TITLE>" <DOMAIN> <PRIO> [PLAN_DOC]`, and mirror via `./bin/sprint backup TASKS.md` into [`TASKS.md`](TASKS.md).
2. **`TODO.md` Deprecated**: Do **NOT** read, add, or update tasks in `TODO.md`. `TODO.md` is officially deprecated as a pure redirect stub pointing to [`TASKS.md`](TASKS.md) and `./bin/sprint`.
3. **Completion Lifecycle**: Upon 3-stage verification pass, update the status via `./bin/sprint set <ID> DONE && ./bin/sprint backup TASKS.md`.

### Documentation Naming & Language Suffix Invariance (`*.ko.md`)
- **Korean Markdown Files**: Any markdown document with Korean body text must strictly use the **`*.ko.md`** extension (e.g. `notes/*_PLAN.ko.md`, `doc/*_GUIDE.ko.md`, `README.ko.md`).
- **English Markdown Files**: Reserved exclusively for pure `*.md` files.

### Unconditional `/plan` Disk-First Persistence Discipline
1. **`/plan` Direct Persistence**: When invoked with `/plan` or tasked with architectural design, the resulting plan must be **unconditionally persisted immediately to disk in `notes/`** (`notes/*_PLAN.ko.md` for Korean, `notes/*_PLAN.md` for English).
2. **Initial Creation Date Header**: Always include the initial creation date (and status metadata) at the top of the PLAN document right below the title H1 (e.g. `> - **최초 작성일**: YYYY-MM-DD` / `> - **Created**: YYYY-MM-DD`).
3. **No Memory-Only Retention**: Never leave plan specifications solely in ephemeral conversation memory or UI-only artifacts.
4. **Manual Pruning**: AI agents must never unilaterally delete plan documents; pruning and archival remain strictly at user discretion.

---

## 5. Developer & AI Handover Context Index (`notes/`)
For deep architectural context, negative knowledge, and historical postmortems, consult the persistent knowledge base:
- [`notes/ENGINEERING_CONTEXT.ko.md`](notes/ENGINEERING_CONTEXT.ko.md): Core invariants, detailed spec-out rationales, and engineering philosophies.
- [`notes/PITFALLS_AND_TRICKS.md`](notes/PITFALLS_AND_TRICKS.md): Circular import prevention, CGo tags, sandbox isolation, Decimal JSON safety.
- [`notes/TAXONOMY.ko.md`](notes/TAXONOMY.ko.md): Complete task identification taxonomy (`P1~P3`, `VPERF-1~18`, `A~D`).
- [`doc/internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md`](doc/internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md): 2-Tier query engine specification.
- [`doc/SPEC_OUT_DECISIONS.ko.md`](doc/SPEC_OUT_DECISIONS.ko.md): Explicit Spec-Out decisions catalog.
- [`doc/TSQL_COMPATIBILITY_MATRIX.ko.md`](doc/TSQL_COMPATIBILITY_MATRIX.ko.md): T-SQL syntax and function compatibility matrix.
- [`notes/IN_MEMORY_OCC_OPTIMIZATION_PLAN.ko.md`](notes/archive/IN_MEMORY_OCC_OPTIMIZATION_PLAN.ko.md): In-Memory OCC performance optimization history, WiredTiger beat roadmap, and 104k tpmC architecture.
- [`notes/WINDOWS_DAEMON_AND_BUILD_PLAN.ko.md`](notes/archive/WINDOWS_DAEMON_AND_BUILD_PLAN.ko.md): Windows daemon decoupling and 1ms timer architecture.
- [`notes/README.md`](notes/README.md) / [`notes/README.ko.md`](notes/README.ko.md): Master index of all completed architecture plans.
- [`TASKS.md`](TASKS.md): Active Single Source of Truth (SSOT) task & sprint database mirror (`TODO.md` deprecated).
- [`ROADMAP.md`](ROADMAP.md): Strategic release horizons and milestone gates.
