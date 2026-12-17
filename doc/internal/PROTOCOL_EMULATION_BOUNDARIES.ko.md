# LionSQL 멀티 프로토콜 에뮬레이션 경계 및 범위 (`doc/internal/PROTOCOL_EMULATION_BOUNDARIES.ko.md`)

> - **작성일**: 2026-10-10
> - **최종 수정**: 2026-10-24
> - **원문(영문)**: [`PROTOCOL_EMULATION_BOUNDARIES.md`](PROTOCOL_EMULATION_BOUNDARIES.md)


## 1. 개요 및 핵심 아키텍처 정체성

LionSQL은 단일 통합 VDBE 바이트코드 가상 머신 위에서 Microsoft T-SQL 저장 프로시저와 ANSI SQL 쿼리를 실행하는 **자율형 고동시성 임베디드 OLTP 데이터베이스 엔진**으로 설계되었습니다.

생태계 접근성을 극대화하기 위해 LionSQL은 단일 정적 실행 파일에서 여러 데이터베이스 네트워크 리스너를 동시에 노출합니다:
- **TDS 7.x/8.0 프로토콜** (기본 TCP `:1433`): 네이티브 Microsoft SQL Server 도구, SSMS, `go-mssqldb`.
- **PostgreSQL Wire Protocol v3** (기본 TCP `:5433`): `psql`, `pgx/v5`, `lib/pq`, DBeaver, Beekeeper Studio, Navicat, DataGrip, GORM, Prisma.
- **HTTP / REST & Web Studio** (기본 TCP `:8090`): 웹 대시보드, 헬스 프로브, 자동 REST API.

본 문서는 엔진 비대화, 시맨틱 충돌, 끝없는 방언 호환성 늪을 방지하기 위해 와이어 프로토콜 에뮬레이션의 **영구적인 범위 경계와 아키텍처 중단 기준(Stop Criteria)**을 정의합니다. (참고: TCP `:3306` 전용 MySQL 와이어 리스너는 `doc/SPEC_OUT_DECISIONS.ko.md` 및 `doc/DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.ko.md`에 따라 영구 Spec-Out 되었습니다.)

---

## 2. 핵심 아키텍처 불변식: 프로토콜 게이트웨이 vs 엔진 정체성

### 2.1. "생태계 게이트웨이" 원칙 (80/20 법칙)
LionSQL의 프로토콜 에뮬레이션은 단 하나의 전략적 목표를 위해 존재합니다:
> **"개발자가 전용 드라이버를 별도로 설치하거나 외부 프록시(PgBouncer, ProxySQL)를 배포하지 않고도, 기존 GUI 도구, ORM, 공식 클라이언트 SDK를 그대로 연결할 수 있게 한다."**

LionSQL을 PostgreSQL이나 MySQL의 100% 복제본으로 만드는 것은 명시적인 비목표(non-goal)입니다. 모든 내부 카탈로그 테이블, 절차적 언어, 방언 특유의 세부 동작까지 전부 모방하려는 시도는 깨지기 쉽고 유지보수 불가능한 코드베이스를 만드는 대표적인 안티패턴입니다.

### 2.2. 현대 시스템의 선례
- **ClickHouse**: 도구 연결성을 위해 MySQL(`:9004`) 및 PostgreSQL(`:9005`) 와이어 프로토콜을 수신하지만, 모든 쿼리는 ClickHouse 자체 벡터 엔진으로 컴파일하며 `PL/pgSQL`이나 MySQL 저장 루틴은 전혀 지원하지 않습니다.
- **CockroachDB**: 드라이버 핸드셰이크를 위해 PostgreSQL v3 와이어 프로토콜과 주요 `pg_catalog` 테이블을 가상화하지만, 자체 트랜잭션 엔진을 엄격히 유지하며 PostgreSQL 내부 절차적 언어는 거부합니다.
- **DuckDB**: BI 도구 연동을 위한 PostgreSQL 와이어 게이트웨이를 제공하면서도, 실제 쿼리 실행은 내부 벡터 컬럼형 커널에서만 수행합니다.

---

## 3. 4계층 프로토콜 경계 모델 (Four-Layer Protocol Boundary Model)

엔지니어링 규율을 유지하기 위해 LionSQL의 모든 와이어 프로토콜 구현은 반드시 다음 4계층 모델을 엄격히 준수해야 합니다:

```
+--------------------------------------------------------------------------+
| Layer 1: Wire Protocol & Framing (100% Fidelity)                         |
| - Handshake, Auth, Packet Encoding, Simple & Extended Query Protocol    |
+--------------------------------------------------------------------------+
                                    |
                                    v
+--------------------------------------------------------------------------+
| Layer 2: Virtual Catalog & Driver Handshake (90% Fidelity)               |
| - Handshake queries, metadata introspection, version probes              |
+--------------------------------------------------------------------------+
                                    |
                                    v
+--------------------------------------------------------------------------+
| Layer 3: Common DML & Standard Relational SQL (80% Fidelity)             |
| - SELECT, INSERT, UPDATE, DELETE, JOIN, WHERE, GROUP BY, ORDER BY        |
+--------------------------------------------------------------------------+
                                    |
                                    v
+--------------------------------------------------------------------------+
| Layer 4: Dialect-Specific Quirks & Procedures (10~20% Prudent Alias)     |
| - High-frequency scalar function aliases only                            |
| - Procedural languages: 100% T-SQL VM Invariance (PL/pgSQL & Routine Out)|
+--------------------------------------------------------------------------+
```

### Layer 1: 와이어 프로토콜 & 프레이밍 (목표 100%)
- **목표**: 클라이언트 드라이버가 소켓 끊김이나 프로토콜 오류 없이 접속, 인증, 데이터 프레임 교환을 수행할 수 있어야 합니다.
- **요구사항**:
  - 연결 수명주기 (TCP 핸드셰이크, SSL 협상 수락/거절, 인증 교환).
  - `ParameterStatus` 및 `ReadyForQuery` 패킷.
  - 텍스트 및 바이너리 튜플 인코딩 (빅엔디안 네트워크 바이트 오더).
  - Extended Query Protocol (`Parse`, `Bind`, `Execute`, `Describe`, `Sync`, `Flush`, `Close`).

### Layer 2: 가상 카탈로그 & 드라이버 핸드셰이크 (목표 90%)
- **목표**: GUI 관리 도구와 ORM이 초기 연결 핸드셰이크와 스키마 트리 조회 단계에서 실패하지 않도록 합니다.
- **요구사항**:
  - 메타데이터 쿼리를 가로채 가상 응답을 합성:
    - PostgreSQL: `pg_catalog.pg_class`, `pg_attribute`, `pg_type`, `pg_namespace`, `pg_database`, `pg_roles`, `pg_settings`, `information_schema.*`.
    - MySQL: `SELECT @@version_comment`, `SHOW VARIABLES`, `SHOW TABLES`, `SHOW COLLATION`, `SELECT DATABASE()`.
  - 디스크 저장 오버헤드 없음: 활성 메모리/B+Tree 카탈로그로부터 동적으로 응답을 합성합니다.

### Layer 3: 공통 DML & 표준 관계형 SQL (목표 80%)
- **목표**: 일상적인 애플리케이션 CRUD 쿼리를 매끄럽게 실행합니다.
- **요구사항**:
  - 표준 ANSI SQL 쿼리는 Volcano CBO 플래너 또는 네이티브 VDBE 컴파일러로 직접 라우팅됩니다.
  - 트랜잭션: `BEGIN`, `COMMIT`, `ROLLBACK`, `SAVEPOINT`는 LionSQL의 ACID 트랜잭션 관리자에 직접 매핑됩니다.

### Layer 4: 방언별 특화 기능 & 절차적 로직 (목표 10~20% 선별 지원)
- **목표**: 방언 파편화를 막으면서 실용적인 사용 편의성을 최대화합니다.
- **불변식**:
  - **단일 절차적 엔진**: LionSQL의 절차적 실행 엔진은 영구적으로 **Microsoft T-SQL VDBE 바이트코드 실행**으로 단일화됩니다. PL/pgSQL(`DO $$ ... $$`)과 MySQL 저장 루틴(`DELIMITER //`)은 명시적으로 **Spec-Out** 입니다.
  - **함수 별칭(Alias)**: `pkg/proc/builtins.go`에 존재하는 기존 내장 함수에 직접 매핑할 수 있는 고빈도 스칼라 함수 동의어 20~30개만 선별 지원합니다.

---

## 4. PostgreSQL 프로토콜 경계 명세 (`pkg/wire/`, 포트 `:5433`)

### 4.1. 현재 상태 (프로덕션 준비 완료)
- Layer 1 (와이어 프로토콜): 100% 완료. `pgx/v5`, `lib/pq`, `psql` 전반에서 Extended Query Protocol, 바이너리 포맷팅, 세션 풀 통합 검증 완료.
- Layer 2 (카탈로그 핸드셰이크): 30개 이상의 가상 시스템 테이블(`pg_class`, `pg_attribute`, `pg_namespace`, `pg_type`, `pg_index`, `pg_constraint`, `pg_proc`, `pg_stat_user_tables`) 완전 가상화.
- 검증된 클라이언트 도구: DBeaver, Beekeeper Studio, Navicat, DataGrip, DbGate, HeidiSQL.

### 4.2. 실용적 슈퍼셋 방언 & 시맨틱 전환 (`SET DIALECT`)
경직된 포트 기반 격리(Babelfish 모델)나 무분별한 방언 혼용 대신, LionSQL은 **실용적 슈퍼셋 아키텍처(Pragmatic Superset Architecture)**를 채택합니다:
1. **통합 AST 파싱**: 모든 문법 변형(`TOP`과 `LIMIT`, `#temp`와 `CREATE TEMP TABLE`, `OUTPUT`과 `RETURNING`)은 와이어 프로토콜에 따른 문법 차단 없이 단일 통합 AST로 깔끔하게 파싱됩니다.
2. **기본 방언 & 리스너 바인딩**: 엔진 기본값은 **T-SQL**(`DialectTSQL`, `DialectPreference: "sqlserver"`, 기본 DB `master`)이며, `-dialect-preference` / `-dialect` CLI 플래그, `LIONSQL_DIALECT_PREFERENCE`, 또는 서버 설정으로 변경할 수 있습니다. PG Wire(`:5433`) 연결은 핸드셰이크 시 `DialectPostgres`를 자동 바인딩(`pkg/wire/server.go`)하며, TDS(`:1433`), Web Studio(`:8090`), 임베디드 세션은 엔진 기본값(`DialectTSQL`)을 상속합니다.
3. **세션 단위 중의성 해소**: 연산자가 양립 불가능한 시맨틱 충돌을 일으킬 때, 실행 엔진은 세션의 활성 방언(`SHOW dialect;`, `SET DIALECT = 'postgres' | 'tsql'`)에 따라 분기합니다:
   - **`+` 연산자**:
     - `DialectTSQL` (기본값): `'A' + 'B'`는 `'AB'`(문자열 결합)로 평가됩니다.
     - `DialectPostgres`: `'A' + 'B'`는 `operator does not exist: text + text (use || for string concatenation)` 오류로 Fail-Closed 처리됩니다.
   - **`LIKE` 연산자**:
     - `DialectTSQL` (기본값): 대소문자 비구분(CI).
     - `DialectPostgres`: 대소문자 구분(CS), 대소문자 비구분(CI)은 `ILIKE` 사용.
   - **`^` 연산자**:
     - `DialectTSQL` (기본값): 정수 비트 XOR.
     - `DialectPostgres`: 수치 거듭제곱(`math.Pow`, `float64` 반환).
   - **32-bit `INT` 산술 오버플로**:
     - `DialectTSQL` (기본값): `int32` 오버플로 시 `Msg 8115` 오류 발생.
     - `DialectPostgres`: `int32` 오버플로 오류 없이 64비트 정수 공간에서 평가.
   - **트랜잭션 오류 시맨틱**:
     - `DialectTSQL` (기본값, `XACT_ABORT OFF`): 활성 트랜잭션 내부에서 문장 단위 오류 복구.
     - `DialectPostgres`: 오류 발생 시 `ROLLBACK` 전까지 즉시 트랜잭션 중단 상태(`25P02`) 유지.
4. **이중 경로 동등성(Dual-Path Parity)**: VDBE 바이트코드 프레임(`VMFrame.isPostgres`)과 AST 인터프리터(`varRow["__postgres_compat__"]`) 양쪽에 일관되게 주입되어 실행 엔진 대칭성을 보장합니다.

### 4.3. 구현 중단 기준 (Implementation Stopping Criteria)
아키텍처 순수성을 보존하기 위해, PostgreSQL 지원은 다음 고부가가치 편의 기능 구현까지만 허용하고 그 이상은 중단합니다:

1. **공통 함수 별칭**:
   - `REPEAT(str, n)` -> `REPLICATE` 별칭
   - `SUBSTR(str, start, len)` -> `SUBSTRING` 별칭
   - `STRPOS(str, sub)` -> `CHARINDEX(sub, str)` 별칭
   - `MD5(str)` -> `HASHBYTES('MD5', str)` 별칭
   - `OCTET_LENGTH(str)` -> 바이트 길이 계산 별칭
2. **이중 콜론 타입 캐스팅 문법**:
   - 표현식 파서에서 `col::text`, `col::int4`, `col::bigint`를 표준 `CAST(col AS type)`로 정규화.
3. **명시적 Spec-Out / 보류 항목 (구현 금지)**:
   - PL/pgSQL 절차적 문법 및 언어 확장.
   - 복잡한 기하(geometric), 네트워크(`cidr`, `inet`), 후위 배열 인덱싱/다차원 슬라이싱(`arr[1]`, `arr[1:2]`).
   - Large Objects API (`lo_create`, `lo_open`).

### 4.4. 엔진 수준 저장소 & 인코딩 경계 (T-SQL / MSSQL)
Azure SQL Edge / SQL Server 대비 차분 퍼징(`105`개 카테고리, `50,000` ops)을 통해 다음의 의도된 플랫폼 수준 저장소 경계를 확인했습니다:

1. **UTF-8 네이티브 문자열 저장 vs SQL Server UTF-16 (`DATALENGTH`)**:
   - LionSQL은 단일 바이트 코드 페이지와 UTF-16 인코딩을 별도로 유지하지 않고, 모든 문자 컬럼(`VARCHAR`, `NVARCHAR`, `CHAR`, `NCHAR`, `TEXT`, `NTEXT`, `SYSNAME`)을 `storage.TypeVarChar` 아래 UTF-8로 저장합니다.
   - `LEN()`은 SQL Server와 동일하게 문자 수를 반환하지만, `DATALENGTH()`는 UTF-16의 2바이트 단위 계산 대신 UTF-8 바이트 길이(`N'Hello'`는 `5`, `N'한글테스트'`는 `15` — `test/slt_proc/babelfish_oracle/1415_babel_datalength.slt` 오라클 기준과 일치)를 반환합니다.
2. **`DATETIMEOFFSET` UTC 정규화**:
   - `DATETIMEOFFSET` 값은 행별 타임존 오프셋을 별도로 저장하지 않고 8바이트 UTC 나노초(`storage.TypeDateTime`)로 정규화하여 영속화합니다. 따라서 `DATEPART(tzoffset, ...)`는 UTC(`0`) 기준으로 평가됩니다.

---

## 5. 요약: 향후 프로토콜 확장을 위한 아키텍처 체크리스트

새로운 와이어 프로토콜 기능이나 SQL 방언 문법을 추가하기 전에는 반드시 아래 체크리스트로 평가합니다:

1. **표준 클라이언트 드라이버나 GUI 도구의 접속을 막는 문제인가?**
   - **예** -> Layer 1 (프레이밍) 또는 Layer 2 (가상 카탈로그 핸드셰이크)에서 구현.
2. **ANSI SQL로 정규화할 수 있는 일반적인 CRUD 표현식인가?**
   - **예** -> Layer 3에서 구현하거나 `pkg/proc/builtins.go`에 함수 별칭 추가.
3. **경쟁 절차적 언어를 도입하거나 T-SQL 시맨틱과 충돌하는가?**
   - **예** -> **거부 및 Spec-Out**. T-SQL VDBE 단일 커널 불변식을 유지한다.
