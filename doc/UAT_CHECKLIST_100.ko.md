# LionSQL 사용자 인수 테스트(UAT) 100단계 체크리스트

이 문서는 **LionSQL**을 실제 사용자(DBA, 백엔드 개발자, 운영자) 관점에서 처음부터 끝까지 검증하기 위한 **100단계 인수 테스트(User Acceptance Test, UAT)** 기준서입니다.

- **영문 버전**: [UAT_CHECKLIST_100.md](./UAT_CHECKLIST_100.md)
- **실행 스크립트**: [`scripts/uat_100.sh`](../scripts/uat_100.sh)
- **검증 방식 구분**:
  - `[AUTO]`: `scripts/uat_100.sh`에서 자동 실행 및 검증
  - `[MANUAL]`: GUI 클라이언트(SSMS, DBeaver, DbGate, Beekeeper Studio), 다중 노드 물리 환경 또는 장시간(24h) 소크 테스트 등 수동/별도 환경 검증 항목

---

## 1. 설치, 기동 및 기본 설정 (1~10)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 1 | 단일 바이너리 실행 | 외부 데몬/사이드카 없이 단일 `lionsql` 실행 파일만으로 기동됨 | `[AUTO]` |
| 2 | 빈 데이터 디렉터리 초기화 | 새 `-data-dir` 지정 시 카탈로그와 스토리지 파일이 자동 생성됨 | `[AUTO]` |
| 3 | 스토리지 엔진 선택 기동 | `-engine=wiredtiger` 및 `-engine=compact` 모드로 각각 정상 기동됨 | `[AUTO]` |
| 4 | 기본 포트 리스닝 확인 | 기동 후 PGWire(`:5433`), TDS(`:1433`), HTTP/Web Studio(`:8090`)가 정상 바인딩됨 | `[AUTO]` |
| 5 | 커스텀 설정 및 `-init-config` | `-init-config`로 설정 파일 생성 및 CLI 플래그 우선순위 적용 확인 | `[AUTO]` |
| 6 | 최초 샘플 시딩(`-seed`) | 빈 DB에서 `-seed` 옵션으로 기동 시 데모 테이블과 데이터가 정상 적재됨 | `[AUTO]` |
| 7 | 기존 데이터 보존 시딩 안전성 | 이미 테이블이 있는 디렉터리에서 `-seed` 재실행 시 기존 데이터가 덮어쓰기/삭제되지 않음 | `[AUTO]` |
| 8 | 우아한 종료(Graceful Shutdown) | `SIGTERM` 전송 시 진행 중인 작업을 정리하고 정상 종료(exit 0)됨 | `[AUTO]` |
| 9 | 정상 재기동 영속성 | 종료 후 재기동했을 때 직전 커밋된 스키마와 데이터가 100% 유지됨 | `[AUTO]` |
| 10 | 자가 진단(`-doctor`) 및 오류 처리 | `-doctor` 정상 동작 및 잘못된 인자/경로 입력 시 명확한 에러 출력 후 안전 종료 | `[AUTO]` |

---

## 2. 인증, 계정 및 접근 제어 (11~20)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 11 | 초기 관리자 로그인 | 기본/초기 관리자 계정(`admin@lionsql.local`)으로 `/api/auth/login` 로그인 및 JWT 발급 성공 | `[AUTO]` |
| 12 | 잘못된 비밀번호 차단 | 틀린 비밀번호로 접속 시도 시 HTTP `401 Unauthorized` 반환 | `[AUTO]` |
| 13 | **관리자(`admin`) 비밀번호 변경 및 재기동 영속성 (P0)** | 비밀번호 변경 후 이전 비밀번호는 즉시 차단되고, **서버 재기동 후에도 변경된 비밀번호가 유지**됨 | `[AUTO]` |
| 14 | 일반 사용자 생성 및 삭제 | 일반 SQL 사용자 생성, 로그인 확인 및 `DROP USER` 후 접속 차단 확인 | `[AUTO]` |
| 15 | API 키 발급 및 폐기 | `/api/keys`로 API 키 생성, 인증 사용, 폐기(`DELETE /api/keys/{id}`) 후 차단 확인 | `[AUTO]` |
| 16 | 역할/권한 분리 | 읽기 전용 API 키(`read`)로 쓰기 API 호출 시 `403 Forbidden` 반환 확인 | `[AUTO]` |
| 17 | SQL 인젝션 방어 | 로그인 및 파라미터 바인딩 쿼리에 `' OR '1'='1` 입력 시 우회되지 않음 | `[AUTO]` |
| 18 | 무인증 보호 엔드포인트 차단 | 토큰 없이 `/api/sql`, `/api/tables` 등 보호 API 호출 시 `401 Unauthorized` 반환 | `[AUTO]` |
| 19 | 유휴/비정상 연결 정리 | 클라이언트 비정상 종료(TCP 소켓 40개 연속 개폐) 후 서버 FD 누수 없음 | `[AUTO]` |
| 20 | 민감 정보 노출 방지 | 서버 로그 및 에러 응답에 평문 비밀번호나 시크릿이 노출되지 않음 | `[AUTO]` |

---

## 3. DDL 및 스키마 관리 (21~30)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 21 | 기본 테이블 생성 | `INT`, `BIGINT`, `VARCHAR`, `NVARCHAR`, `DECIMAL`, `FLOAT`, `BIT`, `DATETIME` 등 생성 확인 | `[AUTO]` |
| 22 | 대용량/LOB 컬럼 생성 | `VARCHAR(MAX)`, `NVARCHAR(MAX)`, `JSON`, `TEXT` 컬럼 생성 및 저장 확인 | `[AUTO]` |
| 23 | 인라인/로우 크기 상한 검증 | 고정 컬럼 합계(8,060B) 초과 `CREATE TABLE` 시 에러로 안전 차단(Fail-Closed) | `[AUTO]` |
| 24 | 가상 데이터베이스 컨텍스트(`USE`) | `USE SalesDB`, `USE [master]` 실행 시 에러 없이 세션 컨텍스트와 `DB_NAME()` 전환 | `[AUTO]` |
| 25 | 3-Tier 네임스페이스 테이블 | `DB1.dbo.Users`와 `DB2.dbo.Users`가 동일 엔진 내 충돌 없이 공존 | `[AUTO]` |
| 26 | 인스턴트 `ALTER TABLE ADD COLUMN` | 기존 데이터가 있는 테이블에 컬럼 추가 시 즉시 반영되고 기존 행 조회 정상 | `[AUTO]` |
| 27 | `ALTER TABLE DROP COLUMN` 정책 | 소형 테이블(<10,000행) 컬럼 삭제 성공 및 대형 테이블(>=10,000행) 안전 차단 | `[AUTO]` |
| 28 | 보조 인덱스 생성 및 삭제 | `CREATE INDEX`, `CREATE UNIQUE INDEX`, `DROP INDEX` 정상 동작 | `[AUTO]` |
| 29 | 복합 인덱스 및 NULL 정렬 | 복합 인덱스 생성 후 NULL 포함 데이터 조회 시 정렬 및 검색 정확 | `[AUTO]` |
| 30 | `DROP TABLE` 및 재생성 | 테이블 삭제 시 연관 인덱스까지 제거되고 동일 이름으로 즉시 재생성 가능 | `[AUTO]` |

---

## 4. 기본 DML 및 트랜잭션 ACID (31~40)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 31 | 단건 및 다건 `INSERT` | `INSERT INTO ... VALUES (...), (...)` 및 `INSERT INTO ... SELECT` 정상 동작 | `[AUTO]` |
| 32 | 컬럼 생략 `INSERT` 및 `DEFAULT` | 일부 컬럼만 지정해 삽입 시 `DEFAULT` 값과 `NULL`이 정확히 채워짐 | `[AUTO]` |
| 33 | 조건부 `UPDATE` 및 산술 갱신 | `WHERE` 조건 수정 및 `SET bal = bal + 100` 정확성 확인 | `[AUTO]` |
| 34 | 조건부 `DELETE` 및 `TRUNCATE` | 특정 행 삭제 및 `TRUNCATE TABLE` 초기화 동작 확인 | `[AUTO]` |
| 35 | 명시적 `COMMIT` 영속성 | `BEGIN TRANSACTION` -> 다중 DML -> `COMMIT` 후 즉시 조회 가능 | `[AUTO]` |
| 36 | 명시적 `ROLLBACK` 원자성 | `BEGIN TRANSACTION` -> `INSERT/UPDATE/DELETE` -> `ROLLBACK` 후 원상 복구 확인 | `[AUTO]` |
| 37 | 더티 리드(Dirty Read) 방지 | 미커밋 트랜잭션의 변경 내용을 다른 세션에서 읽을 수 없음 | `[AUTO]` |
| 38 | 읽기-쓰기 비차단 동시성 | 16병렬 워커가 동시 `SELECT`/`INSERT` 수행 시 블로킹/오류 없음 | `[AUTO]` |
| 39 | 동시 쓰기 충돌 감지(OCC/MVCC) | 두 세션이 동일 행을 동시 수정 시 충돌을 감지하고 안전하게 롤백 처리 | `[AUTO]` |
| 40 | 무결성 제약조건 검증 | `PRIMARY KEY`, `UNIQUE`, `NOT NULL`, `CHECK` 위반 시 즉시 에러 반환 | `[AUTO]` |

---

## 5. 고급 SQL 쿼리 및 옵티마이저(CBO) (41~50)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 41 | 다양한 `JOIN` 수행 | `INNER JOIN`, `LEFT OUTER JOIN`, `CROSS JOIN`, 셀프 조인 결과 정확 | `[AUTO]` |
| 42 | 논리 DB 간 교차 조인 | `SELECT ... FROM DB1.dbo.A JOIN DB2.dbo.B ON ...` 정상 실행 | `[AUTO]` |
| 43 | 집계 및 그룹화 | `COUNT`, `SUM`, `AVG`, `MIN`, `MAX` + `GROUP BY`, `HAVING` 정확 | `[AUTO]` |
| 44 | 서브쿼리 및 파생 테이블 | `WHERE IN (SELECT ...)`, `EXISTS (...)`, `FROM (SELECT ...) AS sub` 동작 | `[AUTO]` |
| 45 | CTE (`WITH` 절) | 단일/다중 `WITH` CTE 쿼리 정상 실행 | `[AUTO]` |
| 46 | 윈도우 함수 | `ROW_NUMBER() OVER (PARTITION BY ... ORDER BY ...)`, `RANK()` 등 정상 동작 | `[AUTO]` |
| 47 | 정렬 및 페이징 | `ORDER BY`, `TOP N`, `OFFSET n ROWS FETCH NEXT m ROWS ONLY` 동작 | `[AUTO]` |
| 48 | 집합 연산자 | `UNION`, `UNION ALL`, `INTERSECT`, `EXCEPT` 정확성 확인 | `[AUTO]` |
| 49 | `CASE WHEN` 및 `COALESCE`/`ISNULL` | 조건 분기 및 NULL 대체 함수 결과 정확 | `[AUTO]` |
| 50 | 인덱스 스캔 vs 풀 스캔 정합성 | 인덱스 생성 전후 `WHERE` 범위 검색(`>`, `<`, `BETWEEN`, `LIKE`) 결과 동일 | `[AUTO]` |

---

## 6. T-SQL 저장 프로시저(VDBE VM) 및 함수 (51~60)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 51 | 저장 프로시저 생성 및 실행 | `CREATE PROCEDURE` 후 `EXEC proc_name` 정상 실행 | `[AUTO]` |
| 52 | 입출력 파라미터 전달 | `@param` 입력 및 `OUTPUT` 파라미터 반환 정확 | `[AUTO]` |
| 53 | 제어 흐름(`IF...ELSE`, `WHILE`) | 프로시저 내 조건 분기와 반복문 동작 확인 | `[AUTO]` |
| 54 | 예외 처리(`TRY...CATCH`) | 프로시저 내 런타임 에러 발생 시 `CATCH` 블록으로 정상 제어 이동 | `[AUTO]` |
| 55 | 프로시저 내 원자적 트랜잭션 | 프로시저 내부 `BEGIN TRAN` / `ROLLBACK` / `COMMIT` 원자성 확인 | `[AUTO]` |
| 56 | 다중 결과셋 반환 프로시저 | 하나의 프로시저에서 복수 `SELECT` 실행 시 모든 결과셋 반환 | `[AUTO]` |
| 57 | 대괄호 식별자 및 힌트 파싱 | `[dbo].[MyProc]`, `WITH RECOMPILE` 등 벤더 확장 문법 파싱(ANTLR4 폴백 포함) | `[AUTO]` |
| 58 | 스칼라 문자열/날짜/수학 함수 | `LEN`, `SUBSTRING`, `CHARINDEX`, `UPPER`, `GETDATE()`, `ROUND` 결과 확인 | `[AUTO]` |
| 59 | 저장 프로시저 수정 및 삭제 | `ALTER PROCEDURE` / `DROP PROCEDURE` 정상 동작 | `[AUTO]` |
| 60 | 트리거(Trigger) 동작 | `AFTER INSERT/UPDATE/DELETE` 트리거 자동 실행 확인 | `[AUTO]` |

---

## 7. PostgreSQL 와이어 프로토콜(`:5433`) 호환성 (61~70)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 61 | `psql` CLI 접속 및 기본 쿼리 | `psql` 접속 후 `SELECT version();` 및 CRUD 실행 확인(`psql` 설치 시 자동) | `[AUTO]` |
| 62 | Go `pgx` / `database/sql` 연동 | 표준 `pgx` 드라이버 연결 및 CRUD 확인 | `[AUTO]` |
| 63 | Prepared Statement (`$1`, `$2`) | 파라미터 바인딩 쿼리 반복 실행 시 타입 추론 및 결과 정확 | `[AUTO]` |
| 64 | 데이터 타입 OID 매핑 | 정수, 실수, 불리언, 문자열, 타임스탬프 디코딩 정확 | `[AUTO]` |
| 65 | 대량 행 스트리밍 | 500건 이상 `SELECT` 스트리밍 조회 시 누락 없이 정상 수신 | `[AUTO]` |
| 66 | 트랜잭션 블록(`BEGIN`/`ROLLBACK`) | 드라이버/CLI 트랜잭션 블록 원자성 확인 | `[AUTO]` |
| 67 | 에러 코드(`SQLSTATE`) 반환 | 문법 오류/존재하지 않는 테이블 시 표준 에러 반환 | `[AUTO]` |
| 68 | `NULL` vs 빈 문자열 `''` 구분 | `NULL`과 `''` 명확히 구분 | `[AUTO]` |
| 69 | 유니코드/한글 처리 | UTF-8 한글 삽입·조회·LIKE 검색 깨짐 없음 | `[AUTO]` |
| 70 | DBeaver(PostgreSQL) 연동 | GUI 툴에서 테이블 목록, 컬럼 메타데이터, 데이터 그리드 정상 조회 | `[MANUAL]` |

---

## 8. MS SQL Server TDS 프로토콜(`:1433`) 및 도구 호환성 (71~80)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 71 | TDS 포트 및 핸드셰이크 응답 | `:1433` 포트 리스닝 및 드라이버(`go-mssqldb`/ODBC/JDBC) 접속 가능 | `[AUTO]` |
| 72 | SSMS 연결 및 Object Explorer | SSMS 접속 시 Object Explorer 트리가 오류 없이 확장됨 | `[MANUAL]` |
| 73 | 호스트 플랫폼 Windows 에뮬레이션 | `sys.dm_os_host_info`가 `host_platform = 'Windows'` 반환 | `[AUTO]` |
| 74 | `sp_executesql` 파라미터 실행 | `@_msparam_0` 등 명명된 파라미터 포함 `sp_executesql` 실행 | `[AUTO]` |
| 75 | RPC vs SQL Batch 경로 대칭성 | 동일 프로시저의 Batch/RPC 호출 결과 일치 | `[AUTO]` |
| 76 | 다중 ResultSet 네비게이션 | `rows.NextResultSet()`으로 복수 결과셋 순차 수신 | `[AUTO]` |
| 77 | 시스템 카탈로그 뷰 조회 | `sys.tables`, `sys.columns`, `sys.types`, `sys.indexes`, `sys.databases` 조회 | `[AUTO]` |
| 78 | `SERVERPROPERTY` 및 전역 변수 | `@@VERSION`, `@@ROWCOUNT`, `SERVERPROPERTY('EngineEdition')` 확인 | `[AUTO]` |
| 79 | DBeaver / DbGate / Beekeeper 연동 | 서드파티 GUI 툴에서 스키마 탐색 및 `OFFSET FETCH`, `TOP N` 정상 동작 | `[MANUAL]` |
| 80 | 배치 중간 오류 전파 | `SELECT 1; SELECT * FROM 없는테이블;` 시 정상 결과 + 오류 전파 | `[AUTO]` |

---

## 9. Web Studio(`:8090`) 및 REST/내장 기능 (81~90)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 81 | Web Studio(`/_/`) 및 헬스체크 | `GET /_/`, `GET /api/health`, `GET /metrics` 정상 `200 OK` 응답 | `[AUTO]` |
| 82 | HTTP SQL API(`/api/sql`) | REST로 SQL 실행 시 JSON 결과, 컬럼, 행 수 정상 반환 | `[AUTO]` |
| 83 | 테이블 목록 및 스키마 API | `GET /api/tables`, `GET /api/tables/{name}/schema` 정상 동작 | `[AUTO]` |
| 84 | Web Studio 시드 API 안전성 | 기존 테이블 존재 시 `POST /api/seed`가 기존 데이터를 덮어쓰지 않고 안전 중단 | `[AUTO]` |
| 85 | REST 레코드 CRUD API | `/api/tables/{name}/records` POST/GET/PATCH/DELETE 왕복 확인 | `[AUTO]` |
| 86 | 개요 메트릭(`/api/overview`) | 대시보드 통계 API 정상 응답 확인 | `[AUTO]` |
| 87 | 임베디드 SDK 서빙(`/sdk/lionsql.js`) | JS/TS SDK 정적 파일 정상 서빙 확인 | `[AUTO]` |
| 88 | 내장 Cron 스케줄러 API | `/api/crons` 등록 및 목록 조회 정상 동작 | `[AUTO]` |
| 89 | 내장 Mailer 설정 API | `/api/settings/mail` 조회 및 설정 유효성 확인 | `[AUTO]` |
| 90 | 브라우저 Web Studio UI 수동 점검 | 브라우저에서 SQL 에디터, 테이블 뷰, 다크모드/페이징 등 UI 동작 확인 | `[MANUAL]` |

---

## 10. 장애 복구, 백업/복원, 복제 및 고부하 운영 (91~100)

| No | 항목 | 검증 내용 및 합격 기준 | 방식 |
|---:|---|---|---|
| 91 | **강제 종료(`kill -9`) 크래시 복구** | 쓰기 직후 `kill -9` 강제 종료 후 재기동 시 커밋 데이터 100% 복구 확인 | `[AUTO]` |
| 92 | WAL 손상/부분 기록 방어 | WAL 끝부분 torn frame 존재 시 정상 트랜잭션 유실 없이 안전 복구 | `[MANUAL]` |
| 93 | 온라인/오프라인 백업 생성 | `-backup` 및 `POST /api/backup`으로 일관된 백업 아카이브 생성 | `[AUTO]` |
| 94 | 백업 복원 검증 | 새 데이터 디렉터리에 `-restore` 복원 후 원본 데이터와 100% 일치 | `[AUTO]` |
| 95 | Primary-Replica WAL 복제 | `-replica-of`로 Replica 기동 시 Primary 변경분 실시간 반영 | `[AUTO]` |
| 96 | Replica 읽기 분산 및 쓰기 차단 | Replica에서 `SELECT` 정상 및 쓰기 시도 차단 확인 | `[AUTO]` |
| 97 | 다중 클라이언트 동시성 스트레스 | 16+ 동시 워커 혼합 부하 시 데이터 레이스·데드락·패닉 0건 | `[AUTO]` |
| 98 | 장기 실행(24h) 리소스 누수 검사 | 24시간 소크 테스트 동안 RSS 메모리/FD 무한 증가 없음 (2026-12-18 통과: `memengine` 86,400.11s PASS; `wiredtiger` 17,276,547 ops, 0 errors, RSS/Goroutine/FD/p99 비율 모두 `1.00`) | `[MANUAL]` |
| 99 | 스키마 덤프(`-schema`) 일관성 | `-schema` 출력 DDL을 새 DB에 적용 시 동일 스키마 재구성 가능 | `[AUTO]` |
| 100 | 데이터 마이그레이션 왕복 체크섬 | 복원 후 테이블 건수 및 합계 체크섬 일치 | `[AUTO]` |
