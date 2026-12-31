# LionSQL Positioning Whitepaper: Combining the PostgreSQL Ecosystem with a T-SQL Engine (`doc/LIONSQL_POSITIONING_WHITEPAPER.md`)

> **Document Status**: Official Architecture and Product Strategy Whitepaper  
> **Published**: 2026-11-13  
> **Last Updated**: 2026-12-31 (`v0.99.2`)  
> **Korean Version**: [`LIONSQL_POSITIONING_WHITEPAPER.ko.md`](LIONSQL_POSITIONING_WHITEPAPER.ko.md)  
> **Audience**: Solution Architects, Engineering Leads, DBAs, CTOs  
> **Core Thesis**: Pair PostgreSQL's universal client/driver ecosystem with Microsoft SQL Server's productive T-SQL procedural model inside a single Go binary.

---

## 1. Executive Summary

Enterprise database teams have long faced a difficult trade-off:
1. **SQL Server licensing cost and lock-in**: Migrating off SQL Server often stalls because rewriting tens or hundreds of thousands of lines of T-SQL stored procedures carries high cost and defect risk.
2. **PostgreSQL ecosystem vs. PL/pgSQL friction**: PostgreSQL is the dominant open-source RDBMS and driver ecosystem, yet PL/pgSQL's verbose `$$` blocks, rigid declarations, and exception/cursor syntax slow down business-logic development compared to T-SQL.

**LionSQL** separates the wire protocol from the procedural runtime:
- **Wire Gateway**: Standard **PostgreSQL v3 (`:5433`)** and **MSSQL TDS 7.x/8.0 (`:1433`)** drivers connect without changes.
- **Unified Procedural VM**: All stored procedures and control-flow blocks run on a single native **T-SQL VDBE bytecode VM (`pkg/proc`)**.
- **Single Binary (Zero Sidecars)**: Runs as one standalone executable with pluggable In-Memory OCC (WAL/AOF) or WiredTiger MVCC (`-tags wiredtiger`) storage.

---

## 2. Market Pain Points and Opportunities

### 2.1. Lowering the SQL Server Migration Bottleneck
The hardest part of migrating off SQL Server is rarely table DDL or simple CRUD — it is accumulated **stored procedures, triggers, and functions**. LionSQL executes T-SQL procedural logic natively so teams can preserve existing logic instead of performing a risky PL/pgSQL rewrite.

### 2.2. Lighter Alternative to AWS Babelfish
AWS *Babelfish for Aurora PostgreSQL* targets the same market, but ties deployments to AWS Aurora and heavy cloud footprints. LionSQL runs anywhere (on-prem, laptops on macOS/Linux/Windows, edge devices, containers) as a single binary.

---

## 3. Core Architecture

- **PGWire Gateway (`:5433`) & TDS Gateway (`:1433`)**: Both listeners share a single SQL coordinator and storage kernel (`pg_catalog.*`, `information_schema.*`, and `sys.*` virtual catalogs emulated).
- **T-SQL VDBE Bytecode VM (`pkg/proc`)**: Register-based VM inspired by SQLite's VDBE with `sync.Pool` register recycling and sub-microsecond dispatch.
- **Dual Storage Backends**: Lock-free In-Memory OCC (256-shard) and disk-backed WiredTiger MVCC B+Tree (`-tags wiredtiger`).

### Combined PGWire + T-SQL Example
```sql
CREATE TABLE "public"."wallets" (
    id SERIAL PRIMARY KEY,
    owner_name VARCHAR(64) NOT NULL,
    balance NUMERIC(12, 2) NOT NULL DEFAULT 0.00
);

INSERT INTO "public"."wallets" (owner_name, balance)
VALUES ('Alice', 1000.00)
ON CONFLICT (id) DO UPDATE SET balance = EXCLUDED.balance
RETURNING id, balance;

CREATE PROCEDURE TransferMoney
    @from_user VARCHAR(64),
    @to_user VARCHAR(64),
    @amount NUMERIC(12, 2)
AS
BEGIN
    SET NOCOUNT ON;
    BEGIN TRANSACTION;
    BEGIN TRY
        IF (SELECT balance FROM wallets WHERE owner_name = @from_user) < @amount
        BEGIN
            ROLLBACK TRANSACTION;
            RETURN -1;
        END
        UPDATE wallets SET balance = balance - @amount WHERE owner_name = @from_user;
        UPDATE wallets SET balance = balance + @amount WHERE owner_name = @to_user;
        COMMIT TRANSACTION;
        RETURN 0;
    END TRY
    BEGIN CATCH
        ROLLBACK TRANSACTION;
        THROW;
    END CATCH
END;

EXEC TransferMoney @from_user = 'Alice', @to_user = 'Bob', @amount = 250.00;
```

---

## 4. Positioning Matrix

| Dimension | PostgreSQL | Microsoft SQL Server | AWS Babelfish | **LionSQL** |
| :--- | :--- | :--- | :--- | :--- |
| **License** | Open source | Commercial (per-core) | AWS Aurora pricing | **GPL-3.0 open source** |
| **Deployment** | Server / cluster | Heavy daemon | AWS cloud only | **Single standalone binary** |
| **Wire Protocols** | PG v3 | TDS | PG v3 + TDS | **PG v3 + TDS** |
| **Stored Procedures** | PL/pgSQL | T-SQL | T-SQL (translation layer) | **Native T-SQL VDBE VM** |
| **Embedded / Edge** | Complex | No | No | **Yes (run immediately)** |

---

## 5. Verification Standing (`v0.99.2`)

- **Gate 1-7**: All green on `v0.99.2` (`sqllogictest` 90/90 / 380,184 queries, `slt_proc` 837/1,304, `kill -9` crash recovery, `tpcc_runtime` ~980k tpmC memory / ~920k tpmC WT, live differential fuzzing PG16 99.98% / SQL Server 100.00%, and **17/17 unmodified open-source apps** passing in Gate 7).
