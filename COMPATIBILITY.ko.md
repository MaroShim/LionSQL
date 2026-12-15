# LionSQL 호환성 사양 및 기준 매트릭스 (`COMPATIBILITY.ko.md`)

> - **최초 작성일**: 2026-11-06
> - **최종 갱신일**: 2026-12-13 (`v0.97.0` 기준)
> [English Version](COMPATIBILITY.md)

LionSQL은 Microsoft SQL Server T-SQL 생태계와 PostgreSQL 클라이언트/드라이버 생태계를 단일 정적 바이너리 엔진 내에서 완벽하게 융합 서비스합니다.  
본 문서는 개발자, DBA, 아키텍트가 프로덕션 연동 전에 즉시 파악할 수 있도록 **호환성 공식 타깃 버전, 프로토콜 사양, 시스템 식별 응답값 및 검증 매트릭스**를 제공합니다.

---

## 1. 공식 호환성 기준 (Target Baseline)

| 생태계 (Ecosystem) | 공식 호환성 기준 버전 | 지원 프로토콜 규격 | 비고 |
| :--- | :--- | :--- | :--- |
| **Microsoft SQL Server** | **SQL Server 2019 (Version 15.0)** | **TDS 7.4** (Default)<br>**TDS 8.0** (Direct TLS) | SQL Server 2012 ~ 2022 클라이언트 완전 호환 (`CI_AS` / `PAD SPACE` 정합성) |
| **PostgreSQL** | **PostgreSQL 14 ~ 16 대응** | **PostgreSQL Wire v3** | `pgx/v5` 엄격한 바이너리 포맷 100% 관통 (`COLLATE "C"` / CS / `NO PAD`) |
| **REST & BaaS API** | **OpenAPI / JSON 표준** | **HTTP/1.1 REST & SSE** | Same-Origin 내장 SPA 웹 서버 (`--app`) 지원 |

---

## 2. 시스템 버전 및 인트로스펙션 식별값

DBeaver, SSMS, Beekeeper Studio 등 주요 GUI 도구가 접속 시 질의하는 버전 핸드셰이크 응답값입니다:

```sql
-- 1. SQL Server 버전 확인
SELECT @@VERSION;
-- 응답: Microsoft SQL Server 2019 (RTM) - 15.0.2000.5 (X64) / LionSQL Embedded Engine

-- 2. SQL Server 시스템 프로퍼티
SELECT 
    SERVERPROPERTY('ProductVersion') AS ProductVersion,     -- '15.0.2000.5'
    SERVERPROPERTY('ProductMajorVersion') AS MajorVersion,  -- '15'
    SERVERPROPERTY('EngineEdition') AS EngineEdition,       -- 3 (Enterprise / Developer)
    SERVERPROPERTY('Collation') AS Collation;               -- 'SQL_Latin1_General_CP1_CI_AS'

-- 3. PostgreSQL 버전 확인 (포트 :5433)
SELECT version();
-- 응답: PostgreSQL 15.0 (LionSQL Dual-Engine OLTP)
```

---

## 3. 핵심 SQL, PostgreSQL 및 T-SQL 호환 매트릭스

### 3.1. T-SQL 및 PostgreSQL 현대 SQL 기능
* **문자열 및 정규식 함수**: `STRING_SPLIT()`, `STRING_AGG() [WITHIN GROUP]`, `TRIM()`, `CONCAT()`, `CONCAT_WS()`, `TRANSLATE()`, `FORMAT()`, `QUOTENAME()`, `ILIKE` / `NOT ILIKE`, POSIX 정규식 연산자(`~`, `!~`, `~*`, `!~*`), `REGEXP_LIKE()`, `PATINDEX()`.
* **전문 검색 (PostgreSQL FTS)**: `tsvector`, `tsquery`, `to_tsvector()`, `to_tsquery()`, `plainto_tsquery()`, `ts_rank()`, `@@` 매칭 연산자.
* **압축 및 바이너리 함수**: `COMPRESS()`, `DECOMPRESS()`, `HASHBYTES()`, `CHECKSUM()`.
* **네이티브 JSON / JSONB 함수**: `ISJSON()`, `JSON_VALUE()`, `JSON_QUERY()`, `JSON_MODIFY()`, `#>` / `#>>` 경로 연산자, JSON 함수형 표현식 인덱스.
* **날짜 및 시간 함수**: `DATEADD()`, `DATEDIFF()`, `DATEPART()`, `EOMONTH()`, `GETDATE()`, `SYSDATETIME()`, `TIMESTAMPTZ`(OID `1184`) / `TIMETZ` 보존 및 비UTC 로컬 타임존에서의 UTC 정규화.
* **시스템 세션 및 타임스탬프 변수**: `@@DATEFIRST`, `@@DBTS`, `@@ROWCOUNT`, `@@ERROR`, `@@TRANCOUNT`, `@@SPID`, `@@SERVERNAME`, `@@VERSION`, `SET DIALECT`.
* **타입 변환 및 방어 함수**: `CONVERT()`, `TRY_CONVERT()`, `CAST()`, `TRY_CAST()`, `PARSE()`.
* **윈도우 및 분석 함수**: `ROW_NUMBER()`, `RANK()`, `DENSE_RANK()`, `NTILE()`, `FIRST_VALUE()`, `LAST_VALUE()`, `OVER (PARTITION BY ... ORDER BY ...)`.
* **DML, Upsert 및 파티셔닝**: `INSERT ... ON CONFLICT DO UPDATE/NOTHING`, `RETURNING` / `OUTPUT INSERTED|DELETED`, `MERGE`, `ARRAY[...]` 리터럴 및 다중 배열 `UNNEST()` (`arr[1]` 인덱싱/`&&` 겹침 연산자는 `v1.2.0` 예정), `CREATE/ALTER/DROP SEQUENCE` (`nextval`, `currval`, `setval`, `lastval`), `RANGE` / `LIST` 선언적 파티셔닝(`ALTER TABLE ... PARTITION BY`, 최대 1,024 파티션).

### 3.2. 논리적 다중 DB 격리, 내구성 제어 및 절차적 엔진
* **Model B 논리적 3계층 네임스페이스 (`Database.Schema.Table`)**: 관용적 `USE <dbname>`, 논리 카탈로그 격리(`__db_<dbname>_<schema>_<table>`), 로컬 Cross-DB 조인, Cross-DB 외래 키 `Msg 1763` 가드.
* **테이블별 내구성 및 행 TTL**: 3단계 내구성(`SYNC_ALWAYS` / `SYNC_EVERY_SEC` / `MEMORY_ONLY`), `TTL_COLUMN` 자동 만료 스위퍼, `ALTER TABLE SET (DURABILITY, TTL_COLUMN)`, 10,000행 임계치 `DROP COLUMN` 정책.
* **제어 흐름 및 예외 처리 블록 (VDBE Bytecode Engine)**: `IF...ELSE`, `WHILE`, `BEGIN...END`, `RETURN`, `GOTO`, `BEGIN TRY ... END TRY BEGIN CATCH ... END CATCH` (`ERROR_NUMBER()`, `ERROR_MESSAGE()`, `ERROR_SEVERITY()` 완비).
* **변수, 트리거 및 커서**: 로컬 변수(`DECLARE @var`), 테이블 변수(`DECLARE @tbl TABLE`), `BEFORE` / `AFTER` 트리거, 인라인 커서(`DECLARE CURSOR FOR ... OPEN ... FETCH ... CLOSE ... DEALLOCATE`).
* **동적 쿼리 실행**: `sp_executesql` RPC 호출 (Ordinal Positional 및 Named 매핑 완전 지원).

---

## 4. 검증된 클라이언트 도구 & ORM 프레임워크

### 4.1. 공식 검증 완료 GUI 클라이언트
- **SQL Server 도구 (포트 :1433)**: SQL Server Management Studio (SSMS 18/19/20 - 개체 탐색기 하위 폴더 Columns/Keys/Indexes/Triggers/Statistics 완전 지원 및 우클릭 Select Top 1000 / Edit Top 200 3-Part 이름 정규화 완비), `sqlcmd`, DBeaver, Beekeeper Studio, DbGate.
- **PostgreSQL 도구 (포트 :5433)**: `psql` (대화형 메타 명령 `\l`, `\dt`, `\d`, `\di`, `\df`, `\dn`, `\du`, `\dx`), pgAdmin 4, DBeaver, Metabase BI.

### 4.2. 프로덕션 검증 완료 드라이버 & ORM
- **Go**: `database/sql`, `github.com/microsoft/go-mssqldb` (v1.11+), `jackc/pgx/v5`, `lib/pq`, GORM, Ent, SQLBoiler, XORM.
- **Ruby**: Rails 8 ActiveRecord (`pg` 어댑터).
- **.NET (C#)**: Entity Framework Core (EF Core 8/9), Dapper, `Microsoft.Data.SqlClient`.
- **Node.js / TypeScript**: Prisma ORM, TypeORM, Drizzle ORM, `mssql`, `pg`.
- **Rust**: Diesel ORM, SQLx.
- **Python**: SQLAlchemy, `psycopg2`, `pyodbc`.

---

## 5. 실전 애플리케이션 및 오라클 스위트 검증 통과

### 5.1. 프로덕션 오픈소스 애플리케이션 (E2E 및 듀얼 프로토콜 검증)
1. **Metabase BI** (`PGWire` & `TDS`): 듀얼 프로토콜 연동, 스키마 인트로스펙션, MBQL 비주얼 쿼리 빌더 및 집계/시계열 100% 무오류.
2. **Redmine** (`Rails 8 ActiveRecord`, `PGWire`): 48+ 테이블, ActiveRecord 스키마 마이그레이션, `NOT EXISTS` 상관 서브쿼리 및 UI E2E 검증.
3. **Vaultwarden** (`Rust Diesel`, `PGWire`): 47개 순차 마이그레이션 완주, 복합 PK Upsert 및 Bitwarden REST API 100% 통과.
4. **Apache Answer** (`Go`, `PGWire`): 35개 테이블 자동 생성, Identity 자동 발급 및 Q&A 커뮤니티 E2E 검증.
5. **Gitea** (`Go XORM`, `TDS :1433` & `PGWire :5433`): 듀얼 프로토콜 연동 및 116개 테이블 풀스택 관통.
6. **Woodpecker CI & Vikunja** (`PGWire` / `TDS`): 재귀 CTE(Recursive CTE), 복합 OR 인덱스 분기 및 DML 커맨드 태그 완비.
7. **Grafana** (`PGWire`): 785개 마이그레이션 완주, 봉투 암호화(`BYTEA`) 및 듀얼 데이터 소스 대시보드 렌더링.
8. **Casdoor** (`Go`, `TDS` & `PGWire`): 44개 테이블 자동 생성, 복합 기본키 및 OIDC/OAuth2/RBAC 실전 검증.
9. **GoCD** (`Java`, `TDS` & `PGWire`): 파이프라인/스테이지 메타데이터 질의 및 대시보드 E2E 검증.
10. **Wiki.js** (`Node.js Knex`, `PGWire`): 콘텐츠 스키마 마이그레이션 및 라이브 UI 검증.
11. **Umami** (`Prisma ORM`, `PGWire`): 웹 애널리틱스 스키마 마이그레이션 및 집계 쿼리 검증.
12. **IOTA SDK ERP** (`Go pgx/v5`, `PGWire`): 엄격한 바이너리 프로토콜 및 47개 회계 스키마 마이그레이션 순차 통과.
13. **n8n** (`TypeORM`, `PGWire`): 워크플로/실행 이력 마이그레이션, `RETURNING` 및 UI E2E 검증.
14. **Docmost, Outline & Plane** (`TypeORM` / `Prisma` / `Django`, `PGWire`): JSON/JSONB `#>`/`#>>` 경로 질의, FTS `tsvector`/`tsquery`, `BEFORE` 트리거 및 E2E 검증.
15. **단일 인스턴스 다중 서비스 DB 격리**: 단일 LionSQL 서버에서 PGWire/TDS 다중 앱 동시 접속 및 Model B 논리 DB 격리 검증(`3ec1f3d1`).
16. **DuckDB HTAP 연동**: Arrow/Parquet 기반 분석 오프로딩 연동([`DUCKDB_INTEGRATION_GUIDE.ko.md`](guide/DUCKDB_INTEGRATION_GUIDE.ko.md)).

### 5.2. 자동화 오라클 및 적합성 검증 스위트 (`v0.97.0`)
- **외부 차등 오라클 검증 (Gate 6, `cmd/speckit_oracle`)**:
  - **PostgreSQL 16**: `99.97%` (1분 Gate 6, `17,935 ops`, `val_mismatch=0`) / `99.96%` (10분 `-seed 0`, `164,296 ops`, `val_mismatch=0`).
  - **SQL Server**: `99.97%` (1분 Gate 6, `11,159 ops`, `val_mismatch=0`) / `99.77%` (10분 `-seed 0`, `107,949 ops`).
- **SQLite SQLLogicTest & 프로시저 코퍼스**: 공식 SLT(`test/slt`) 100% 통과 + 프로시저/Babelfish 1,289 스위트(`test/slt_proc`) 통과.
- **내구성 및 동시성 센티넬**: 32-Worker `-race` 카오스(`10,240 ops`), `kill -9` 크래시 복구(Memory/WiredTiger), Dual-Engine `spec_fuzz` 통과.

---

## 6. 추가 참조 문서

- 상세 시스템 규격 및 전체 CLI/설정: **[`doc/REFERENCE_MANUAL.ko.md`](doc/REFERENCE_MANUAL.ko.md)**
- TDS 프로토콜 실측 보고서: **[`notes/reports/TDS_COMPATIBILITY_REPORT.md`](notes/reports/TDS_COMPATIBILITY_REPORT.md)**
- PGWire 프로토콜 실측 보고서: **[`notes/reports/PGWIRE_COMPATIBILITY_REPORT.md`](notes/reports/PGWIRE_COMPATIBILITY_REPORT.md)**
- 실전 10대 오픈소스 연동 가이드: **[`guide/README.ko.md`](guide/README.ko.md)**
