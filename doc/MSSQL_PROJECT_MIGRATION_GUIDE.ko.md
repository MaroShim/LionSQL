# Microsoft SQL Server 프로젝트 ➔ LionSQL 마이그레이션 가이드 (`doc/MSSQL_PROJECT_MIGRATION_GUIDE.ko.md`)

> - **문서 버전**: v0.99.2
> - **최초 작성일**: 2026-12-01
> - **최종 갱신일**: 2027-01-02
> - **English Version**: [`MSSQL_PROJECT_MIGRATION_GUIDE.md`](MSSQL_PROJECT_MIGRATION_GUIDE.md)
> - **대상 환경**: Microsoft SQL Server 2016 ~ 2022 ➔ LionSQL (WiredTiger MVCC / In-Memory OCC)
> - **관련 문서**:
>   - T-SQL 실무 체크리스트: [`MSSQL_MIGRATION_CHECKLIST.ko.md`](MSSQL_MIGRATION_CHECKLIST.ko.md)
>   - 데이터 대량 적재: [`DATA_IMPORT_AND_MIGRATION.ko.md`](DATA_IMPORT_AND_MIGRATION.ko.md)
>   - T-SQL 호환 매트릭스: [`TSQL_COMPATIBILITY_MATRIX.ko.md`](TSQL_COMPATIBILITY_MATRIX.ko.md)
>   - 공식 한도 및 제약사항: [`LIMITATIONS.ko.md`](LIMITATIONS.ko.md)

---

## 1. 마이그레이션 개요 및 아키텍처 변화

LionSQL은 **Microsoft SQL Server TDS 7.x/8.0 프로토콜 (`:1433`)** 과 **T-SQL VDBE 바이트코드 실행 엔진**을 코어로 내장하고 있습니다. 기존 SQL Server 프로젝트는 저장 프로시저(`CREATE PROCEDURE`), `#temp` 임시 테이블, `@tbl` 테이블 변수, `TRY...CATCH`, 커서 등 핵심 자산을 최소한의 수정으로 이전할 수 있습니다.

### 1.1. 인프라 및 논리 DB 모델 변화
| 구성 요소 | 기존 SQL Server | LionSQL 전환 후 |
|---|---|---|
| **엔진 및 라이선스** | Windows/Linux SQL Server 인스턴스 | 단일 정적 Go 바이너리 (외부 데몬/라이선스 불필요) |
| **다중 DB (`USE <db>`)** | 물리적으로 분리된 `.mdf`/`.ldf` 파일 | **단일 스토리지 커널 + 논리 3계층 (`db.schema.table`)** |
| **호스트 에뮬레이션** | Windows / Linux | TDS 및 `sys.dm_os_host_info`는 SSMS/SMO 호환을 위해 항상 Windows 10.0으로 응답 |
| **로컬 크로스 DB 조인** | 인스턴스 내 크로스 DB 쿼리 | 2PC 없이 단일 엔진 내 서브마이크로초 로컬 조인 지원 |

> **참고**: `USE [SalesDB]` 구문은 오류 없이 세션 컨텍스트를 전환하므로 기존 SSMS 스크립트나 마이그레이션 도구의 `USE` 문을 제거할 필요가 없습니다. 단, 물리적 파일그룹(`ON [PRIMARY]`, `TEXTIMAGE_ON`) 지정은 무시되거나 정리가 필요합니다.

### 1.2. 2단계 호환성 진단 (`lionsql check` + `-dev`)
1. **오프라인 사전 진단 (서버 기동 전)**:
   ```bash
   lionsql check -dialect tsql dump.sql
   lionsql check -dialect tsql -json -strict ./migrations/
   ```
   임시 in-memory 인스턴스로 `native`, `fallback`, `stub`, `error` 비율과 `file:line` 기준 수정 대상을 출력합니다([`OPERATIONS.ko.md`](OPERATIONS.ko.md) 9절).
2. **런타임 폴백 추적 (실제 앱 연동 테스트 중)**:
   `-dev` 옵션으로 기동해 `antlr_fallback`, `plpgsql_stub`, `pg_trigger_rewrite`, `dml_slow_fallback` 경로가 실행된 문장을 `[COMPAT-TRACE]` 로그로 확인합니다([`OPERATIONS.ko.md`](OPERATIONS.ko.md) 8.1절).

---

## 2. 애플리케이션 드라이버 및 클라이언트 도구 전환

### 2.1. 연결 문자열 (Connection String)
기존 TDS(`:1433`) 드라이버를 그대로 사용하거나, 신규 서비스/고속 벌크 적재에는 PGWire(`:5433`)를 병행할 수 있습니다.

| 스택 / 드라이버 | LionSQL 연결 문자열 예시 | 주의사항 |
|---|---|---|
| **.NET (`Microsoft.Data.SqlClient`)** | `Server=127.0.0.1,1433;Database=master;User Id=sa;Password=AdminPass;Encrypt=False;TrustServerCertificate=True;` | 로컬/비TLS 환경에서는 `Encrypt=False` 명시 권장 |
| **Go (`go-mssqldb`)** | `sqlserver://sa:AdminPass@127.0.0.1:1433?database=master&encrypt=disable` | 신규 Go 서비스라면 `pgx/v5` (`:5433`) 전환도 검토 가능 |
| **Node.js (`mssql` / `tedious`)** | `options: { encrypt: false, trustServerCertificate: true }` | TDS 7.4 기본 협상 호환 |
| **JDBC (`mssql-jdbc`)** | `jdbc:sqlserver://127.0.0.1:1433;databaseName=master;encrypt=false;trustServerCertificate=true;` | 연결 검증 쿼리 `SELECT 1` 사용 |
| **SSMS / DBeaver** | 서버: `127.0.0.1,1433` / 암호화: 선택(Optional) | Object Explorer 기본 메타데이터 뷰 에뮬레이션 지원 |

---

## 3. 스키마(DDL) 및 데이터 타입 매핑

세부 타입 표는 [`MSSQL_MIGRATION_CHECKLIST.ko.md`](MSSQL_MIGRATION_CHECKLIST.ko.md)를 참고하되, 프로젝트 이관 시 자주 마주치는 변환 포인트는 다음과 같습니다.

### 3.1. 지원되는 핵심 요소 (그대로 유지)
- `INT`, `BIGINT`, `SMALLINT`, `TINYINT`, `BIT`, `DECIMAL(p,s)`, `FLOAT`, `VARCHAR`, `NVARCHAR`, `DATETIME`, `DATETIME2`, `DATE`, `TIME`, `VARBINARY`, `UNIQUEIDENTIFIER`
- `IDENTITY(1, 1)` + `@@IDENTITY` / `SCOPE_IDENTITY()`
- `PRIMARY KEY`, `UNIQUE`, `FOREIGN KEY ... ON DELETE CASCADE`, `DEFAULT` 제약조건

### 3.2. 변환 및 제거가 필요한 DDL 구문
- **미지원 타입**:
  - `XML` ➔ `JSON` / `VARCHAR(MAX)`로 전환 (`FOR JSON`, `JSON_VALUE`, `OPENJSON` 활용)
  - `GEOGRAPHY` / `GEOMETRY` / `HIERARCHYID` ➔ 위도·경도 `FLOAT` 컬럼 또는 경로 문자열(`VARCHAR`)로 정규화
- **SQL Server 물리 스토리지 옵션**:
  - `CLUSTERED` / `NONCLUSTERED` 키워드, `PAD_INDEX`, `FILLFACTOR`, `ON [PRIMARY]` 등 스토리지 물리 힌트는 파싱 호환성 점검 후 단순화하는 것이 안전합니다.
- **물리적 한도 (`Invariant 13`)**:
  - SQL Server와 동일한 **테이블당 최대 1,024 컬럼**, **인라인 고정 행 최대 8,060 Bytes**, **단일 레코드 최대 16 MB** 규칙을 따릅니다.
  - `10,000`행 이상 테이블에서의 `ALTER TABLE ... DROP COLUMN`은 Fail-Closed로 차단되므로, 대용량 스키마 리팩토링 시 **Copy-and-Switch** 방식을 사용합니다 (`< 10,000`행 테이블은 인라인 재인코딩으로 모든 위치 삭제 허용).

---

## 4. T-SQL 저장 프로시저, 뷰 및 트리거 전환

### 4.1. 높은 호환성 영역 (대부분 무수정 실행)
- 변수 선언(`DECLARE @x INT = 1; SET @x = @x + 1;`)
- 제어 흐름(`IF ... ELSE`, `WHILE ... BREAK/CONTINUE`)
- 예외 처리(`BEGIN TRY ... END TRY BEGIN CATCH ... END CATCH`, `THROW`, `RAISERROR`)
- 트랜잭션(`BEGIN TRAN`, `COMMIT TRAN`, `ROLLBACK TRAN`, `SAVE TRAN`, `@@TRANCOUNT`)
- `#temp` 로컬 임시 테이블 및 `@tbl` 테이블 변수 (디스크 I/O 없이 고속 처리)
- `FORWARD_ONLY` / `FAST_FORWARD` 커서 (`DECLARE ... CURSOR`, `OPEN`, `FETCH NEXT`, `@@FETCH_STATUS`, `CLOSE`, `DEALLOCATE`)

### 4.2. 리팩토링 및 주의가 필요한 T-SQL 패턴
1. **레거시 XML (`FOR XML PATH`, `.nodes()`, `.value()`)**:
   - LionSQL은 XML DML을 영구 기각(Spec-Out)했습니다. 문자열 집계 목적의 `FOR XML PATH('')` 패턴은 `STRING_AGG()`로, 구조화 데이터는 `FOR JSON PATH` / `OPENJSON`으로 전환합니다.
2. **복잡한 `MERGE` 및 윈도우 프레이밍**:
   - 다중 조건부 `WHEN MATCHED AND ...` 분기가 많은 `MERGE` 문은 명시적 `UPDATE` + `INSERT`로 분리하는 것이 안전하며 동시성 충돌 제어도 명확해집니다.
   - `ROWS BETWEEN ...` 세부 프레이밍은 기본 누적/파티션 범위로 평가되므로 집계 정확도를 테스트로 검증해야 합니다.
3. **`FULL OUTER JOIN`**:
   - 현재 미지원이므로 `LEFT OUTER JOIN ... UNION ... RIGHT OUTER JOIN`으로 재작성합니다.
4. **CLR 프로시저 / `xp_cmdshell` / Linked Server (`EXEC AT`) / SQL Agent Job**:
   - 외부 Linked Server 및 CLR은 지원되지 않으며, 스케줄 작업은 LionSQL 내장 크론 스케줄러(`doc/CRON_AND_MAILER.md`) 또는 외부 워커로 이관합니다.
5. **잠금 힌트 (`WITH (NOLOCK)`, `UPDLOCK`, `ROWLOCK`)**:
   - LionSQL은 2PL 락 대신 비차단 MVCC/OCC를 사용하므로 `NOLOCK`이나 `UPDLOCK` 힌트에 의존한 동시성 제어(특히 비관적 행 잠금을 가정한 재고 차감 등)는 **낙관적 충돌 재시도(40001 / Write Conflict Retry)** 로직으로 검증해야 합니다.

---

## 5. 데이터 이관 절차 (Bulk Migration)

### 5.1. `bcp` 추출 ➔ `psql \copy` 초고속 적재 (권장)
1. **SQL Server에서 CSV 추출**:
   ```bash
   bcp "SalesDB.dbo.Orders" out "orders.csv" -c -t"," -r"\n" -S mssql-host -U sa -P YourPassword
   ```
   *(참고: 문자열 내 쉼표/개행이 포함된 데이터는 `bcp` 구분자 충돌을 피하기 위해 파이썬/전용 추출 스크립트로 RFC 4180 CSV 인코딩으로 추출하는 것을 권장합니다.)*
2. **LionSQL PGWire(`:5433`)로 고속 병렬 청크 적재**:
   ```bash
   psql -h 127.0.0.1 -p 5433 -U admin -d master -c "\copy orders FROM 'orders.csv' WITH (FORMAT csv, HEADER false)"
   ```
3. **TDS `0x07 BCP` 프로토콜**:
   - .NET `SqlBulkCopy` 등 TDS 벌크 패킷 역시 LionSQL의 `BatchInsertRows` 파이프라인과 직결됩니다.

---

## 6. 단계별 마이그레이션 체크리스트

1. **인벤토리 및 호환성 스캔**
   - [ ] SSMS 또는 `sys.sql_modules`에서 저장 프로시저/뷰/트리거 전체 추출
   - [ ] `XML`, `FOR XML`, `FULL OUTER JOIN`, `NOLOCK`/`UPDLOCK`, Linked Server 사용 쿼리 태깅
2. **스키마 및 프로시저 컴파일 검증**
   - [ ] LionSQL 인스턴스(`:1433`)에 DDL 및 `CREATE PROCEDURE` 일괄 실행, Tier-1/Tier-2 파서 오류 여부 전수 확인
   - [ ] 프로시저 단위 테스트 및 커서 루프 성능 점검
3. **동시성 및 격리 수준 검증**
   - [ ] 기존 `READ COMMITTED` / `UPDLOCK` 기반 핫스팟 로직에 `WriteConflict` 재시도 정책 반영
   - [ ] `SET XACT_ABORT ON` 동작 및 `TRY...CATCH` 롤백 시나리오 테스트
4. **데이터 이관 및 컷오버**
   - [ ] 데이터 이관 후 테이블별 행 수, `SUM`/`CHECKSUM`, `IDENTITY` 시드값 검증
   - [ ] 연결 문자열 전환 및 모니터링(`/_/`, Prometheus 메트릭) 확인
