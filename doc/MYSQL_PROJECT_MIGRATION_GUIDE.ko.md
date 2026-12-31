# MySQL / MariaDB 프로젝트 ➔ LionSQL 마이그레이션 가이드 (`doc/MYSQL_PROJECT_MIGRATION_GUIDE.ko.md`)

> - **문서 버전**: v0.99.2
> - **최초 작성일**: 2026-12-01
> - **최종 갱신일**: 2026-12-31
> - **English Version**: [`MYSQL_PROJECT_MIGRATION_GUIDE.md`](MYSQL_PROJECT_MIGRATION_GUIDE.md)
> - **대상 환경**: MySQL 5.7 / 8.0, MariaDB 10.x ~ 11.x ➔ LionSQL (WiredTiger MVCC / In-Memory OCC)
> - **관련 문서**:
>   - MySQL 호환성 평가 및 경계: [`DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.ko.md`](DUCKDB_AND_MYSQL_COMPATIBILITY_EVALUATION.ko.md)
>   - SQL 호환성 가이드: [`SQL_COMPATIBILITY_GUIDE.ko.md`](SQL_COMPATIBILITY_GUIDE.ko.md)
>   - 데이터 대량 적재: [`DATA_IMPORT_AND_MIGRATION.ko.md`](DATA_IMPORT_AND_MIGRATION.ko.md)
>   - 공식 한도 및 제약사항: [`LIMITATIONS.ko.md`](LIMITATIONS.ko.md)

---

## 1. 마이그레이션 개요 및 핵심 결정사항

LionSQL은 **MySQL Wire Protocol (`:3306`)을 의도적으로 지원하지 않습니다(Spec-Out)**.
대신 LionSQL은 **PostgreSQL Wire Protocol v3 (`:5433`)** 과 **MS SQL Server TDS (`:1433`)** 를 공식 프로토콜로 제공하며, SQL 문법 차원에서 MySQL 개발자에게 친숙한 일부 핵심 편의 함수(`IFNULL`, `CURDATE()`, `CURTIME()`, `MOD`, `TRUNCATE`, `INSTR` 등)를 단일 통합 슈퍼셋으로 수용합니다.

따라서 MySQL/MariaDB 프로젝트 마이그레이션의 핵심은 다음 3가지입니다.
1. **드라이버 교체**: MySQL 클라이언트 드라이버(`mysql2`, `PyMySQL`, `go-sql-driver/mysql`)를 **PostgreSQL 드라이버(`pgx`, `pg`, `psycopg`)** 로 교체 (권장).
2. **방언 정규화**: `AUTO_INCREMENT`, `ON DUPLICATE KEY UPDATE`, MySQL 전용 DDL 옵션을 표준 SQL / PG-T-SQL 슈퍼셋 문법으로 변환 (백틱 `` ` `` 식별자는 LionSQL이 네이티브로 지원하므로 그대로 유지 가능).
3. **엄격한 트랜잭션 및 타입 규율 적용**: MySQL의 비엄격 모드(`sql_mode` 암묵적 형변환/잘림 허용)에 의존하던 쿼리를 명시적 타입과 표준 트랜잭션으로 정리.

---

## 2. 애플리케이션 드라이버 및 ORM 전환

### 2.1. 드라이버 및 연결 문자열 교체
MySQL `:3306` 드라이버 대신 **PGWire `:5433`** 드라이버로 전환하는 것이 가장 빠르고 안정적입니다.

| 언어 / 프레임워크 | 기존 MySQL 드라이버 | LionSQL 권장 드라이버 & 연결 예시 |
|---|---|---|
| **Go** | `github.com/go-sql-driver/mysql` | `github.com/jackc/pgx/v5` (`postgres://admin:AdminPass@127.0.0.1:5433/postgres?sslmode=disable`) |
| **Node.js / TS** | `mysql2` | `pg` (`postgres://admin:AdminPass@127.0.0.1:5433/postgres`) |
| **Prisma** | `provider = "mysql"` | `provider = "postgresql"` + `:5433` URL |
| **Python** | `pymysql` / `mysqlclient` | `psycopg` / `psycopg2` + `SQLAlchemy` (`postgresql+psycopg://...`) |
| **Java / Spring** | `mysql-connector-j` | `org.postgresql:postgresql` (`jdbc:postgresql://127.0.0.1:5433/postgres`) |

### 2.2. 파라미터 바인딩 (`?` ➔ `$1, $2, ...`)
- MySQL 드라이버는 위치 지정 플레이스홀더로 `?`를 사용하지만, PostgreSQL 드라이버는 `$1, $2, ...`를 사용합니다.
- ORM(Prisma, TypeORM, SQLAlchemy, Hibernate)을 사용하는 경우 드라이버/프로바이더 변경만으로 플레이스홀더가 자동 변환됩니다.
- Raw SQL을 직접 조립하는 레거시 코드에서는 `?` 플레이스홀더를 `$1, $2, ...`로 치환해야 합니다.

---

## 3. 스키마(DDL) 및 데이터 타입 매핑

### 3.1. 데이터 타입 매핑표
| MySQL 타입 | LionSQL 매핑 | 비고 및 주의사항 |
|---|---|---|
| `TINYINT(1)` / `BOOLEAN` | `BIT` / `BOOL` | MySQL에서 불리언 대용으로 쓰던 `TINYINT(1)`은 `BOOL` 또는 `BIT`로 정리 |
| `INT` / `INTEGER` / `BIGINT` | `INT` / `BIGINT` | `INT(11)` 등 표시 너비 지정은 제거하고 `INT` 사용 |
| `UNSIGNED INT` / `UNSIGNED BIGINT` | `INT` / `BIGINT` | 부호 있는 64비트 정수 범위 확인 필요 |
| `DECIMAL(p, s)` / `FLOAT` / `DOUBLE` | `DECIMAL(p, s)` / `FLOAT` | `DOUBLE` ➔ `FLOAT` 매핑 |
| `VARCHAR(n)` / `CHAR(n)` / `TEXT` / `LONGTEXT` | `VARCHAR(n)` / `VARCHAR(MAX)` | UTF-8 기준 (단일 레코드 총 크기 상한 16 MB) |
| `DATETIME` / `TIMESTAMP` | `DATETIME` | `0000-00-00 00:00:00` 같은 제로 날짜는 `NULL` 또는 유효 날짜로 정제 필수 |
| `DATE` / `TIME` | `DATE` / `TIME` | 호환 |
| `BLOB` / `LONGBLOB` / `VARBINARY` | `VARBINARY` | 상한 16 MB |
| `JSON` | `JSON` / `VARCHAR` | `JSON_VALUE`, `JSON_QUERY`, `OPENJSON` 등으로 전환 |
| `ENUM('a','b')` / `SET(...)` | `VARCHAR` + `CHECK` | `CHECK (col IN ('a', 'b'))` 또는 정규화 테이블로 변환 |

### 3.2. MySQL DDL 변환 필수 규칙
1. **식별자 인용부호**: 백틱(`` `table_name` ``)은 LionSQL 렉서(`pkg/proc`)와 `pkg/sqlutil`에서 **네이티브로 지원**되므로 기존 쿼리나 DDL의 백틱을 굳이 제거하거나 바꿀 필요가 없습니다. (표준 `"table_name"` 및 T-SQL `[table_name]`도 동일하게 혼용 가능)
2. **자동 증가 컬럼**: `id BIGINT NOT NULL AUTO_INCREMENT` ➔ `id BIGINT IDENTITY(1, 1) PRIMARY KEY`로 변환.
3. **테이블/컬럼 메타 옵션 제거**:
   - `ENGINE=InnoDB`, `DEFAULT CHARSET=utf8mb4`, `COLLATE=utf8mb4_unicode_ci`, `ROW_FORMAT=DYNAMIC`, `COMMENT '...'` 제거.
4. **인라인 인덱스 정의 분리**:
   - `CREATE TABLE` 내부의 `KEY idx_name (col)`, `INDEX idx_name (col)`은 별도의 `CREATE INDEX idx_name ON tbl (col);` 구문으로 분리하는 것이 가장 안전합니다.
5. **물리적 한도 준수**:
   - 테이블당 최대 **1,024 컬럼**, 인라인 고정 행 **8,060 Bytes**, 단일 행 **16 MB**, 인덱스 키 **1,700 Bytes**.

---

## 4. SQL 문법 및 비즈니스 로직 전환

### 4.1. 그대로 호환되는 주요 편의 함수
LionSQL은 다중 방언 마이그레이션 편의를 위해 다음 함수를 네이티브로 지원합니다:
- `IFNULL(a, b)` (및 `COALESCE`, `ISNULL`)
- `CURDATE()`, `CURRENT_DATE`, `CURTIME()`, `CURRENT_TIME`
- `MOD(n, m)`, `TRUNCATE(x, d)`, `INSTR(str, sub)`, `HEX(str)`, `UNHEX(hex)`
- `LIMIT n OFFSET m` (단, MySQL 스타일 `LIMIT offset, count` 대신 표준 `LIMIT count OFFSET offset` 사용 권장)

### 4.2. 반드시 수정이 필요한 MySQL 전용 문법
| MySQL 구문 | LionSQL 전환 방안 |
|---|---|
| `` `col` `` (백틱 식별자) | **수정 불필요** (LionSQL 렉서가 백틱 식별자를 네이티브 지원) |
| `INSERT ... ON DUPLICATE KEY UPDATE ...` | **`INSERT ... ON CONFLICT (...) DO UPDATE SET ...`** (표준 PG Upsert 문법 지원) |
| `REPLACE INTO tbl ...` | `INSERT ... ON CONFLICT (pk) DO UPDATE SET ...` 또는 `DELETE` + `INSERT` |
| `GROUP_CONCAT(col SEPARATOR ',')` | `STRING_AGG(col, ',')` |
| `DATE_ADD(d, INTERVAL 1 DAY)` / `DATE_FORMAT()` | T-SQL `DATEADD(day, 1, d)` 및 표준 날짜/문자열 함수로 전환 |
| `JSON_EXTRACT(doc, '$.a')` / `doc->>'$.a'` | `JSON_VALUE(doc, '$.a')` / `JSON_QUERY(doc, '$.a')` |
| `SELECT ... FOR UPDATE` (비관적 행 잠금) | LionSQL은 비차단 Snapshot/OCC 모델이므로 `40001` 충돌 시 **애플리케이션 재시도 패턴**으로 전환 |
| MySQL 스토어드 프로시저 / 트리거 (`DELIMITER //`) | T-SQL `CREATE PROCEDURE`로 재작성하거나 **애플리케이션 서비스 계층 트랜잭션으로 이관** |
| `SHOW TABLES`, `DESCRIBE tbl` | `information_schema.tables`, `information_schema.columns` 표준 카탈로그 조회 사용 |

---

## 5. 데이터 이관 절차 (Bulk Migration)

MySQL에서 데이터를 정제된 CSV로 추출한 뒤 LionSQL의 PGWire(`:5433`) `COPY` 파이프라인으로 고속 적재합니다.

### 5.1. MySQL에서 CSV 추출
`mysqldump --tab` 또는 `SELECT ... INTO OUTFILE` (또는 Python/Go 스트리밍 추출기)을 사용하여 RFC 4180 호환 CSV를 생성합니다.
```sql
-- MySQL 서버 로컬 추출 예시 (NULL은 빈 값 또는 명시적 NULL 문자열로 통일)
SELECT id, name, created_at
FROM users
INTO OUTFILE '/tmp/users.csv'
FIELDS TERMINATED BY ',' OPTIONALLY ENCLOSED BY '"'
LINES TERMINATED BY '\n';
```
> **주의**: MySQL의 `'0000-00-00 00:00:00'` 제로 날짜나 비UTF-8 깨진 문자열은 추출 단계에서 반드시 `NULL` 또는 유효한 UTF-8/ISO-8601 값으로 정제해야 합니다.

### 5.2. LionSQL로 고속 적재
```bash
psql -h 127.0.0.1 -p 5433 -U admin -d postgres -c "\copy users FROM '/tmp/users.csv' WITH (FORMAT csv, HEADER false)"
```

---

## 6. 트랜잭션 격리 수준 차이 (`REPEATABLE READ` vs Snapshot / OCC)

- **MySQL InnoDB 기본값**: `REPEATABLE READ` + Next-Key Lock / 갭 락(Gap Lock) 기반의 비관적 동시성 제어.
- **LionSQL**: 비차단 Snapshot Isolation / OCC (`Write-Write Conflict` 시 즉시 `40001` 반환).
- **체크포인트**:
  - 기존 코드가 `SELECT ... FOR UPDATE`로 직렬화를 보장하던 재고 차감/잔액 갱신 로직은, LionSQL에서 **동일 행 동시 갱신 시 `40001` 예외를 잡아 트랜잭션을 재시도**하도록 변경해야 안전합니다.
  - 반대로 InnoDB에서 빈번하던 **Gap Lock 데드락(Deadlock)** 은 LionSQL에서 구조적으로 발생하지 않습니다.

---

## 7. 단계별 마이그레이션 체크리스트

1. **사전 감사 (Audit)**
   - [ ] `ENGINE`, `AUTO_INCREMENT`, `ENUM`, `UNSIGNED`, 제로 날짜(`0000-00-00`) 사용 컬럼 전수 조사
   - [ ] `ON DUPLICATE KEY UPDATE`, `GROUP_CONCAT`, `LIMIT offset, count`, `SHOW` 구문 위치 파악
   - [ ] MySQL 프로시저/트리거/이벤트 스케줄러 목록화
2. **드라이버 및 스키마 전환**
   - [ ] 앱 드라이버를 PGWire(`:5433`) 드라이버로 교체 및 `?` ➔ `$1` 바인딩 전환
   - [ ] 정제된 DDL을 LionSQL에 적용하고 인덱스/제약조건 검증
3. **데이터 정제 이관 및 테스트**
   - [ ] CSV 추출 ➔ `psql \copy` 적재 및 `COUNT(*)` / 체크섬 대조
   - [ ] 전체 통합 테스트 및 동시성(`40001` 재시도) 테스트 통과 확인
4. **컷오버 (Cutover)**
   - [ ] 최종 델타/전체 이관 및 트래픽 전환
