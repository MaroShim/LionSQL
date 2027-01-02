# PostgreSQL 프로젝트 ➔ LionSQL 마이그레이션 가이드 (`doc/POSTGRES_PROJECT_MIGRATION_GUIDE.ko.md`)

> - **문서 버전**: v0.99.2
> - **최초 작성일**: 2026-12-01
> - **최종 갱신일**: 2027-01-02
> - **English Version**: [`POSTGRES_PROJECT_MIGRATION_GUIDE.md`](POSTGRES_PROJECT_MIGRATION_GUIDE.md)
> - **대상 환경**: PostgreSQL 12 ~ 17 ➔ LionSQL (WiredTiger MVCC / In-Memory OCC)
> - **관련 문서**:
>   - 데이터 대량 적재: [`DATA_IMPORT_AND_MIGRATION.ko.md`](DATA_IMPORT_AND_MIGRATION.ko.md)
>   - SQL 호환성 가이드: [`SQL_COMPATIBILITY_GUIDE.ko.md`](SQL_COMPATIBILITY_GUIDE.ko.md)
>   - 공식 한도 및 제약사항: [`LIMITATIONS.ko.md`](LIMITATIONS.ko.md)
>   - 클라이언트 도구 연동: [`CLIENT_TOOL_INTEGRATION.ko.md`](CLIENT_TOOL_INTEGRATION.ko.md)

---

## 1. 마이그레이션 개요 및 아키텍처 변화

LionSQL은 **PostgreSQL Wire Protocol v3 (`:5433`)** 을 네이티브로 지원하므로, 기존 PostgreSQL 기반 애플리케이션은 **와이어 드라이버를 교체하지 않고** 연결 문자열과 일부 SQL/스토어드 로직만 조정하여 이전할 수 있습니다.

### 1.1. 인프라 단순화 (Zero-Sidecar)
| 구성 요소 | 기존 PostgreSQL 스택 | LionSQL 전환 후 |
|---|---|---|
| **DB 엔진** | `postgres` 데몬 + 확장 모듈 | 단일 정적 바이너리 (`lionsql -engine wiredtiger`) |
| **커넥션 풀러** | PgBouncer / pgpool-II | **불필요** (내장 SessionPool 및 다중 클라이언트 멀티플렉싱) |
| **관리 UI / API** | pgAdmin + PostgREST | **내장** (HTTP `:8090` Web Studio `/_/` 및 REST API) |
| **다중 DB 구조** | 물리적으로 분리된 Database 인스턴스 | 단일 스토리지 커널 + 논리 3계층 (`db.schema.table`, `USE <dbname>` 허용) |

### 1.2. 2단계 호환성 진단 (`lionsql check` + `-dev`)
1. **오프라인 사전 진단 (서버 기동 전)**:
   ```bash
   lionsql check -dialect postgres dump.sql
   lionsql check -dialect postgres -json -strict ./migrations/
   ```
   임시 in-memory 인스턴스로 `native`, `fallback`, `stub`, `error` 비율과 `file:line` 기준 수정 대상을 출력합니다([`OPERATIONS.ko.md`](OPERATIONS.ko.md) 9절).
2. **런타임 폴백 추적 (실제 앱 연동 테스트 중)**:
   `-dev` 옵션으로 기동해 `antlr_fallback`, `plpgsql_stub`, `pg_trigger_rewrite`, `dml_slow_fallback` 경로가 실행된 문장을 `[COMPAT-TRACE]` 로그로 확인합니다([`OPERATIONS.ko.md`](OPERATIONS.ko.md) 8.1절).

---

## 2. 애플리케이션 드라이버 및 ORM 전환

### 2.1. 연결 문자열 (Connection String)
LionSQL은 기본 PostgreSQL 와이어 포트 `:5433`을 사용하며, 로컬/사내망 TLS 미사용 시 `sslmode=disable`을 지정합니다.

```text
# 기존 PostgreSQL
postgres://app_user:secret@pg-prod.internal:5432/myapp?sslmode=require

# LionSQL (기본 PGWire :5433)
postgres://admin:AdminPass@127.0.0.1:5433/postgres?sslmode=disable
```

### 2.2. 주요 언어/ORM별 주의사항
- **Go (`pgx/v5`, `lib/pq`, `database/sql`)**:
  - `pgx/v5`의 Simple Protocol / Extended Protocol(`Parse`/`Bind`/`Execute`) 모두 지원됩니다.
  - 연결 풀 크기를 애플리케이션 서버당 과도하게 잡지 않아도 되며, 유휴 연결이 많아도 LionSQL 내부 스토리지 세션 풀에 의해 안전하게 바운딩됩니다.
- **Node.js / TypeScript (`pg`, Prisma, Drizzle, TypeORM)**:
  - Prisma(`prisma migrate` / `prisma db push`) 사용 시, `schema.prisma`의 `provider = "postgresql"`을 그대로 유지한 채 `DATABASE_URL`만 `:5433`으로 변경합니다.
  - 단, Prisma가 생성하는 마이그레이션 SQL 중 `ALTER TABLE ... DROP COLUMN`이 중간 컬럼을 대상으로 하거나, 미지원 확장(`CREATE EXTENSION ...`)이 포함된 경우 사전 검토가 필요합니다(3장 참조).
- **Python (`psycopg`, `psycopg2`, `SQLAlchemy`) / Java (`postgresql` JDBC)**:
  - 표준 드라이버를 그대로 사용하되, JDBC/ORM이 초기 핸드셰이크에서 실행하는 `SET` 파라미터나 카탈로그 조회(`pg_catalog.*`)는 대부분 호환되나 커스텀 `pg_*` 내부 뷰 직접 참조는 검증이 필요합니다.

---

## 3. 스키마(DDL) 및 데이터 타입 매핑

### 3.1. 데이터 타입 매핑표
| PostgreSQL 타입 | LionSQL 매핑 | 비고 및 주의사항 |
|---|---|---|
| `SMALLINT` / `INT2` | `SMALLINT` / `INT` | 100% 호환 |
| `INTEGER` / `INT4` / `BIGINT` / `INT8` | `INT` / `BIGINT` | 내부 64비트 정수 호환 |
| `SERIAL` / `BIGSERIAL` | `INT IDENTITY(1, 1)` | `GENERATED ALWAYS AS IDENTITY` 대신 `IDENTITY(1, 1)` 권장 |
| `VARCHAR(n)` / `CHAR(n)` / `TEXT` | `VARCHAR(n)` / `VARCHAR(MAX)` | 내부 UTF-8 통일 |
| `NUMERIC(p, s)` / `DECIMAL(p, s)` | `DECIMAL(p, s)` / `FLOAT` | 정밀 금융 연산 시 스키마 매핑 점검 |
| `BOOLEAN` / `BOOL` | `BIT` / `BOOL` | `TRUE` / `FALSE` 호환 |
| `TIMESTAMP` / `TIMESTAMPTZ` / `DATE` | `DATETIME` / `DATE` | UTC 타임스탬프 기준 정규화 |
| `UUID` | `UNIQUEIDENTIFIER` / `VARCHAR(36)` | `gen_random_uuid()` 또는 `NEWID()` 활용 |
| `BYTEA` | `VARBINARY` | `\x...` 16진수 입출력 호환 |
| `JSON` / `JSONB` | `JSON` / `VARCHAR` | `ISJSON`, `JSON_VALUE`, `JSON_QUERY`, `OPENJSON` 지원 |
| `ARRAY` (`INT[]`, `TEXT[]`), `ENUM`, `TSVECTOR` | **미지원** | 정규화 자식 테이블, `VARCHAR` + `CHECK`, 또는 JSON 배열로 전환 |

### 3.2. DDL 추출 및 변환 포인트
1. **스키마 덤프 추출**:
   ```bash
   pg_dump -h pg.example.com -U postgres -d myapp --schema-only --no-owner --no-privileges > schema_pg.sql
   ```
2. **필수 정리 항목**:
   - `CREATE EXTENSION IF NOT EXISTS ...;` 제거 (`uuid-ossp`, `pgcrypto`, `pg_trgm` 등)
   - `CREATE TYPE ... AS ENUM (...)` ➔ `VARCHAR(64)` + `CHECK (status IN (...))`로 치환
   - `SERIAL` / `NEXT VALUE FOR` 시퀀스 기본값 ➔ `IDENTITY(1, 1)` 또는 명시적 `CREATE SEQUENCE` 정리
   - `TABLESPACE`, `WITH (fillfactor=...)`, `USING gin` / `USING gist` 등 PG 전용 인덱스 옵션 제거 (표준 B-Tree 인덱스 사용)
   - **물리적 한도 준수** (`LIMITATIONS.ko.md`): 테이블당 최대 **1,024 컬럼**, 인라인 고정 크기 **8,060 Bytes**, 단일 행 **16 MB**, 인덱스 키 **1,700 Bytes**.
   - **대용량 테이블 `DROP COLUMN` 제약 (`Invariant 13`)**: 비어 있는 테이블과 소규모 테이블(`< 10,000`행)은 모든 위치의 컬럼 삭제가 허용되지만, `10,000`행 이상 테이블은 장시간 락/메모리 급증 방지를 위해 `DROP COLUMN`이 거부되므로 **Copy-and-Switch** 패턴을 사용합니다.

---

## 4. SQL 문법 및 비즈니스 로직 전환

### 4.1. 수정 없이 그대로 동작하는 핵심 구문
- `::` 타입 캐스팅 (`'123'::INT`, `now()::DATE`)
- `INSERT ... ON CONFLICT (...) DO UPDATE SET ...` / `DO NOTHING`
- `INSERT/UPDATE/DELETE ... RETURNING ...` 및 **Writable CTE** (`WITH moved AS (DELETE ... RETURNING *) INSERT INTO ... SELECT * FROM moved`)
- `COALESCE`, `IFNULL`, `NULLIF`, `CURRENT_DATE`, `CURRENT_TIME`, `MOD(n, m)`
- `ILIKE`, `DISTINCT ON (...)`, `FILTER (WHERE ...)`, `LATERAL` 조인 (PGWire v3 네이티브 지원)
- `LIMIT n OFFSET m` 페이지네이션

### 4.2. 반드시 전환이 필요한 항목
1. **PL/pgSQL 함수 및 트리거 (`CREATE FUNCTION ... LANGUAGE plpgsql`)**:
   - LionSQL은 PL/pgSQL 인터프리터를 탑재하지 않으며(Spec-Out), 프로시저 엔진은 **T-SQL VDBE VM**으로 단일화되어 있습니다.
   - **해결책 A**: T-SQL `CREATE PROCEDURE ...`로 재작성 (`BEGIN TRY ... END TRY BEGIN CATCH ... END CATCH`, `@var` 파라미터)
   - **해결책 B**: 비즈니스 로직 및 트리거 부수 효과를 애플리케이션 계층의 단일 ACID 트랜잭션(`BEGIN ... COMMIT`)으로 이관 (권장)
2. **PostgreSQL 전용 연산자/문법**:
   - `FULL OUTER JOIN` ➔ `LEFT JOIN ... UNION ... RIGHT JOIN`으로 치환
   - `JSONB` 연산자 (`@>`, `?`, `?|`) ➔ 주요 연산자는 지원되나 복합 표현식은 `JSON_VALUE`, `JSON_QUERY`, `OPENJSON` 등과 병행 검증 권장

---

## 5. 데이터 이관 절차 (Bulk Migration)

중간 디스크 파일 없이 유닉스 파이프로 스트리밍하거나 테이블별 CSV를 생성해 적재할 수 있습니다. (상세 아키텍처는 [`DATA_IMPORT_AND_MIGRATION.ko.md`](DATA_IMPORT_AND_MIGRATION.ko.md) 참조)

### 5.1. 테이블 단위 직결 파이프 이관 (권장)
```bash
psql -h pg.example.com -U postgres -d myapp -c "\copy users TO STDOUT WITH (FORMAT csv, HEADER true)" | \
psql -h 127.0.0.1 -p 5433 -U admin -d postgres -c "\copy users FROM STDIN WITH (FORMAT csv, HEADER true)"
```

### 5.2. 대량 적재 시 주의사항
- `FOREIGN KEY`가 걸린 테이블은 부모 테이블부터 순차 적재합니다.
- `IDENTITY(1, 1)` 컬럼에 기존 ID를 그대로 유지하며 적재한 경우, 적재 완료 후 시퀀스/아이덴티티 현재값을 `MAX(id)` 이후로 동기화했는지 확인합니다.
- 이관 직후 행 수(`COUNT(*)`)와 샘플 체크섬(PK 범위별 합계/해시)을 원본 DB와 대조합니다.

---

## 6. 트랜잭션 격리 및 동시성 모델 차이 대응

PostgreSQL의 기본 격리 수준인 `READ COMMITTED`에서는 동일 행을 갱신하는 두 트랜잭션이 행 락(Row Lock)을 대기한 뒤 순차 진행합니다.
반면 LionSQL(WiredTiger MVCC / In-Memory OCC)은 **비차단 Snapshot Isolation / 낙관적 동시성 제어**를 사용합니다.

- **읽기-쓰기 비경합**: 읽기가 쓰기를, 쓰기가 읽기를 절대 블로킹하지 않습니다.
- **쓰기-쓰기 충돌 (Write-Write Conflict)**: 동일 키를 동시에 수정하는 두 명시적 트랜잭션 중 나중에 커밋하는 쪽은 대기하지 않고 **즉시 `Serialization Failure` (`40001`)로 롤백**됩니다.
- **애플리케이션 필수 조치**:
  - 단일 `autocommit` DML은 엔진 내부 재시도 설정에 의해 자동 완충될 수 있으나, 명시적 `BEGIN ... COMMIT` 블록을 사용하는 코드에서는 **`SQLSTATE 40001` 수신 시 트랜잭션 전체를 재시도(Retry with jittered backoff)** 하도록 구현해야 합니다.

---

## 7. 단계별 마이그레이션 체크리스트

1. **사전 감사 (Audit)**
   - [ ] `pg_dump --schema-only`에서 미지원 타입(`ARRAY`, `ENUM`, `TSVECTOR`, PostGIS) 목록 추출
   - [ ] PL/pgSQL 함수, 트리거, `MATERIALIZED VIEW`, `LISTEN/NOTIFY` 사용처 파악
2. **스키마 변환 및 검증**
   - [ ] 변환된 DDL을 로컬 LionSQL(`-engine wiredtiger`)에 적용하여 0 에러 확인
   - [ ] 인덱스 키 길이(<= 1,700B) 및 테이블 고정 행 크기(<= 8,060B) 검증
3. **애플리케이션 및 테스트 스위트 검증**
   - [ ] 연결 문자열을 `:5433`으로 변경하고 전체 통합 테스트 실행
   - [ ] 핫스팟 동시 수정 경로에 `40001` 재시도 로직 적용 확인
4. **리허설 및 컷오버 (Cutover)**
   - [ ] 스테이징 환경에서 프로덕션 덤프 `psql \copy` 전체 이관 소요 시간 측정
   - [ ] 애플리케이션 쓰기 중지(또는 읽기 전용 전환) ➔ 최종 데이터 이관 ➔ Row Count/체크섬 검증 ➔ 트래픽 전환
