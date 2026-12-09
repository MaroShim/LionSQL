# LionSQL 기반 Redmine 구축 및 운영 공식 연동 가이드 (`guide/REDMINE_INTEGRATION_GUIDE.ko.md`)

> - **문서 버전**: v1.0.0
> - **최초 작성일**: 2026-12-08
> - **최종 업데이트**: 2026-12-09
> - **대상 릴리즈**: LionSQL `main` (`b34d7bc1`+)
> - **연동 대상**: Redmine `7.0.4.stable` (`redmine:latest`, Rails `8.1.4.1`, Ruby `4.0.10`, `pg-1.6.3`, Puma `8.1.4` — 공식 이미지 무수정 연동)
> - **지원 유선 프로토콜**:
>   - **PostgreSQL Wire Protocol v3** (기본 TCP `:5433`)
> - **검증 스토리지 엔진**:
>   - **In-Memory OCC (`compact` / `memory`)** & **WiredTiger B+Tree (`wiredtiger`)** (라이브 Docker + 브라우저 E2E 및 `pkg/engine/services_wt_compat_test.go` 검증 완료)
> - **English Guide**: [`guide/REDMINE_INTEGRATION_GUIDE.md`](REDMINE_INTEGRATION_GUIDE.md)

---

## 1. 개요 및 호환성 아키텍처

**Redmine**은 Ruby on Rails 기반의 대표적인 오픈소스 프로젝트 관리 및 이슈 트래킹 웹 애플리케이션입니다. ActiveRecord ORM과 `pg` 드라이버를 사용하여 데이터베이스 스키마 마이그레이션, `SchemaDumper` 인트로스펙션, 복합 연관 관계 쿼리를 수행합니다.

LionSQL을 Redmine의 백엔드 RDBMS로 사용하면 공식 `redmine:latest` Docker 이미지를 소스 코드 수정 없이(Zero-Code Change) 그대로 구동할 수 있습니다.

### 주요 호환성 및 아키텍처 특징

1. **Rails 8 ActiveRecord 마이그레이션 및 `SchemaDumper` 완벽 지원**:
   - `1 Setup`부터 `20260520164915 AddPrivateByDefaultToTrackers`까지 전체 스키마 마이그레이션과 `SchemaDumper`(`foreign_keys`, `indexes`)가 오류 없이 완료됩니다.
   - `max_identifier_length` (`63`) 읽기 전용 파라미터, `format_type(oid, typmod)` 카탈로그 함수, `pg_index` 기본 키 조회(`attname`, `indisprimary`, `::regclass`), `pg_get_indexdef` / `columns` 배열 메타데이터를 네이티브로 지원합니다.
2. **트랜잭션 및 DDL 정합성 보장**:
   - 활성 트랜잭션 외부에서의 `ROLLBACK`을 PostgreSQL 표준에 맞게 안전한 no-op으로 처리합니다.
   - 단일 트랜잭션 내 `UPDATE` + `DROP COLUMN` 조합 시 커밋 시점 스키마 재매핑(`remapRowToSchema`)으로 데이터 무결성을 보장합니다.
3. **복합 서브쿼리 및 `DISTINCT` 정렬 지원**:
   - `SELECT DISTINCT table.* ... ORDER BY table.col` 및 `IN (SELECT DISTINCT col FROM tbl)` 상관 서브쿼리 역상관화(decorrelation)를 지원합니다.

---

## 2. 사전 준비 사항

### 2.1 LionSQL 바이너리 빌드
```bash
# WiredTiger 디스크 B+Tree 엔진 포함 빌드 (권장)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go 인메모리 OCC(compact/memory) 전용 빌드 (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 공식 Redmine Docker 이미지 준비
```bash
docker pull redmine:latest
```

---

## 3. 실행 및 연동 단계

### 3.1 1단계: LionSQL 서버 구동

Docker 컨테이너에서 호스트의 LionSQL에 접근할 수 있도록 `-pg` 주소를 `0.0.0.0:5433`으로 바인딩합니다. LionSQL의 프로덕션 보안 가드에 따라 비-루프백(`0.0.0.0`) 바인딩 시 `-admin-pass` 또는 `LIONSQL_ADMIN_PASS` 설정이 필수입니다.

```bash
./bin/lionsql \
  -engine wiredtiger \
  -dir ./data_redmine \
  -pg 0.0.0.0:5433 \
  -tds "" \
  -http 127.0.0.1:8090 \
  -admin-pass=<your-admin-password> \
  -dev
```

> [!NOTE]
> - `-tds ""`는 본 가이드에서 사용하지 않는 TDS(`:1433`) 리스너를 비활성화합니다.
> - Pure-Go 빌드(`-tags wiredtiger` 미사용)에서는 `-engine compact`로 실행하십시오. 프로덕션 배포 시에는 `-dev` 플래그를 제거하십시오.
> - Linux 환경에서 `--network host`로 컨테이너를 실행할 경우에는 `-pg 127.0.0.1:5433`으로도 연동할 수 있습니다.

### 3.2 2단계: Redmine 컨테이너 구동

공식 Redmine 이미지는 `REDMINE_DB_PORT`를 지정하지 않으면 PostgreSQL 기본 포트(`5432`)로 접속하므로, LionSQL 기본 포트인 `5433`을 명시적으로 전달해야 합니다.

```bash
docker run -d \
  --name lionsql-redmine \
  -p 3000:3000 \
  -e REDMINE_DB_POSTGRES=host.docker.internal \
  -e REDMINE_DB_PORT=5433 \
  -e REDMINE_DB_DATABASE=redmine \
  -e REDMINE_DB_USERNAME=postgres \
  -e REDMINE_DB_PASSWORD=<your-admin-password> \
  -e REDMINE_SECRET_KEY_BASE=<your-secret-key-base> \
  redmine:latest
```

컨테이너 시작 로그를 확인하여 Rails 마이그레이션 완료 및 Puma 서버 기동 여부를 확인합니다:

```bash
docker logs -f lionsql-redmine
```

정상 기동 시 Puma가 `http://0.0.0.0:3000`에서 요청 수신을 시작합니다.

---

## 4. E2E 기능 및 웹 UI 검증

### 4.1 HTTP 헬스체크
```bash
curl -I http://127.0.0.1:3000/
curl -I http://127.0.0.1:3000/login
```
두 경로 모두 `HTTP/1.1 200 OK`를 반환해야 합니다.

### 4.2 브라우저 기반 초기 설정 및 이슈 생성
1. 브라우저에서 `http://127.0.0.1:3000/login`으로 접속합니다.
2. 초기 관리자 계정(`admin` / `admin`)으로 로그인한 뒤, 안내에 따라 관리자 비밀번호를 변경합니다.
3. **Administration** 메뉴에서 **Load the default configuration**을 실행하여 기본 트래커(`Bug`, `Feature`, `Support`), 이슈 상태, 역할, 우선순위를 적재합니다 (`Default configuration successfully loaded.` 확인).
4. **Projects**에서 새 프로젝트(예: `lionsql-e2e`)를 생성합니다.
5. 생성한 프로젝트의 **New issue**에서 이슈(`#1`)를 등록하고 페이지를 새로고침하여 데이터가 영속적으로 조회되는지 확인합니다.

---

## 5. 장애 대응 및 문제 해결 (Troubleshooting)

### Q1: `-pg 0.0.0.0:5433`으로 LionSQL 실행 시 비밀번호 오류로 기동이 중단되는 경우
- **원인**: LionSQL은 `0.0.0.0` 등 비-루프백 네트워크 인터페이스에 바인딩할 때 보안 가드를 적용하여 관리자 비밀번호(`-admin-pass` 또는 `LIONSQL_ADMIN_PASS`)를 필수로 요구합니다.
- **해결**: 실행 명령에 `-admin-pass=<your-admin-password>`를 추가하고, Redmine 컨테이너의 `REDMINE_DB_PASSWORD`와 동일한 값을 지정하십시오.

### Q2: Redmine 컨테이너가 `host.docker.internal:5433`에 연결하지 못하는 경우
- **원인**: LionSQL이 `-pg 127.0.0.1:5433`으로만 바인딩되어 있거나, Redmine 컨테이너에 `REDMINE_DB_PORT=5433` 환경 변수가 누락되어 기본값 `5432`로 접속을 시도한 경우입니다.
- **해결**: LionSQL을 `-pg 0.0.0.0:5433`으로 실행하고, `docker run` 옵션에 `-e REDMINE_DB_PORT=5433`이 포함되어 있는지 확인하십시오.

### Q3: 마이그레이션 중 `max_identifier_length`, `format_type`, 또는 `pg_index` 관련 오류가 발생하는 경우
- **원인**: Rails 8 ActiveRecord `SchemaDumper` 호환 패치가 포함되기 이전 버전의 LionSQL 바이너리를 사용한 경우입니다.
- **해결**: 최신 `main` 브랜치(`b34d7bc1` 이상)에서 `bin/lionsql`을 다시 빌드하여 실행하십시오.

---

## 6. 프로덕션 운영 튜닝 및 백업

### 6.1 앱 무수정 사후 튜닝 (`DURABILITY` / `TTL_COLUMN`)
Redmine의 세션·토큰 테이블(`tokens`) 등은 애플리케이션 수정 없이 LionSQL에서 자동 만료(TTL) 또는 메모리 전용 모드를 적용해 디스크 I/O와 크기를 최적화할 수 있습니다:

```sql
-- 만료된 인증/세션 토큰 자동 정리 (TTL)
ALTER TABLE tokens ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '30 days');
ALTER TABLE tokens SET (TTL_COLUMN = 'ttl_expires_at');
```

### 6.2 온라인 핫 백업
```bash
curl -X POST http://127.0.0.1:8090/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_redmine"}'
```
