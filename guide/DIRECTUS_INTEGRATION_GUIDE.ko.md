# LionSQL 기반 Directus 구축 및 운영 공식 연동 가이드 (`guide/DIRECTUS_INTEGRATION_GUIDE.ko.md`)

> - **문서 버전**: v1.0.0
> - **최초 작성일**: 2026-12-15
> - **최종 업데이트**: 2026-12-15
> - **대상 릴리즈**: LionSQL `main`
> - **연동 대상**: Directus (`directus/directus:latest` 12.6.0, Knex + `@directus/schema` + `pg` / `tedious` MSSQL 드라이버 — 공식 이미지 무수정 연동)
> - **지원 유선 프로토콜**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` 또는 사용자 지정 포트 예: `:15433`)
>   - **Microsoft SQL Server TDS 7.x/8.0** (TCP `:1433` 또는 사용자 지정 포트 예: `:11433`, `DB_CLIENT=mssql`)
> - **검증 스토리지 엔진**:
>   - **Compact (`compact`)** (PGWire 및 MSSQL TDS 양쪽 프로토콜 모두 라이브 Docker `bootstrap` 111+ 마이그레이션 + Data Studio 로그인/컬렉션 생성/필드 추가/아이템 CRUD E2E 검증 완료; `WiredTiger` 엔진도 동일 와이어·가상 카탈로그·SQL 계층 공유)
> - **English Guide**: [`guide/DIRECTUS_INTEGRATION_GUIDE.md`](DIRECTUS_INTEGRATION_GUIDE.md)

---

## 1. 개요 및 호환성 아키텍처

**Directus**는 SQL 데이터베이스를 감싸 즉시 사용 가능한 REST/GraphQL API와 Data Studio 관리 UI를 제공하는 오픈소스 Headless CMS 및 데이터 플랫폼입니다. 초기 부트스트랩 시 110개 이상의 Knex 스키마 마이그레이션을 실행하고, `@directus/schema` 인스펙터를 통해 `information_schema` 및 `pg_catalog` 메타데이터를 실시간으로 리플렉션합니다.

LionSQL을 백엔드 RDBMS로 사용하면 공식 `directus/directus:latest` Docker 이미지를 소스 코드 수정 없이(Zero-Code Change) 그대로 부트스트랩하고 Data Studio를 운영할 수 있습니다.

### 주요 호환성 및 아키텍처 특징

1. **Knex 110+ 마이그레이션 및 스키마 변경 지원**:
   - 시스템 테이블(`directus_collections`, `directus_fields`, `directus_relations`, `directus_policies`, `directus_users` 등) 생성, `ALTER TABLE ... ADD/DROP CONSTRAINT`, `ADD/DROP COLUMN`, `SERIAL` 시퀀스 및 기본값 정의를 네이티브 지원합니다.
2. **`@directus/schema` 메타데이터 인트로스펙션 완전 호환**:
   - `information_schema.columns` LEFT JOIN `information_schema.tables`(`column_default`, `is_identity`, `table_type = 'BASE TABLE'`) 조회 지원
   - `pg_attribute` + `pg_class` + `pg_attrdef` + `LEFT JOIN LATERAL (... FROM pg_index ...)` 조회 및 `pg_get_expr(ad.adbin, ad.adrelid)` 기본값 평가 지원
   - `pg_constraint` 컬럼별 PK/FK/Unique 및 `has_auto_increment` 판별, `pg_index` 단일 PK(`indnatts = 1`) 조회 지원
   - `::regnamespace` (`'public'::regnamespace`, `rel.relnamespace::regnamespace::text`) 및 `::regtype` (`att.atttypid::regtype::text`) 양방향 캐스팅 지원
3. **파생 테이블 예약어 별칭 및 PG 시스템 함수**:
   - `FROM (SELECT ... ) AS "inner"` 형태의 따옴표 인용 예약어 별칭 및 `pg_database_size` 등 PostgreSQL 크기 조회 함수를 지원합니다.
4. **MSSQL TDS (`DB_CLIENT=mssql` / `tedious`) 완전 호환**:
   - `sys.columns` + `sys.types` + `sys.default_constraints` + `sys.index_columns` 조인 인트로스펙션 및 `OBJECT_ID('tempdb..##...')` 검사 지원
   - `SELECT ... INTO ##IndexInfo FROM sys.index_columns ...` 글로벌 임시 테이블 구체화 및 Knex `returning` 패턴(`SELECT TOP(0) ... INTO #out; INSERT ... OUTPUT INSERTED.[id] INTO #out; DROP TABLE #out;`) 트랜잭션 내 반복 실행 지원
   - `uniqueidentifier`(`TypeUUID`) 컬럼의 `TypeGuid`(`0x24`) 일관 인코딩 및 대소문자 무관 canonical lowercase 비교/조회 지원

---

## 2. 사전 준비 사항

### 2.1 LionSQL 바이너리 빌드
```bash
# WiredTiger 디스크 B+Tree 엔진 포함 빌드 (권장)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go 인메모리 OCC(compact) 전용 빌드 (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 LionSQL 서버 기동 (PostgreSQL Wire)
```bash
mkdir -p ./directus_data
./bin/lionsql \
  -admin-pass=DirectusStrongPass!2026 \
  -pg 0.0.0.0:15433 \
  -tds "" \
  -http 127.0.0.1:18090 \
  -dir ./directus_data \
  -engine compact
```

> [!NOTE]
> - Docker 컨테이너(`lionsql-directus`)에서 호스트의 LionSQL에 접속할 수 있도록 `-pg 0.0.0.0:15433`으로 바인딩합니다. 외부 바인딩 시 `-admin-pass` 지정이 필수입니다.
> - WiredTiger 빌드를 사용하는 경우 `-engine wiredtiger`로 실행할 수 있습니다. 디버깅이 필요할 때만 `-dev` 플래그를 추가하십시오.

### 2.3 (선택) LionSQL 서버 기동 (MSSQL TDS Wire)
MSSQL 클라이언트(`DB_CLIENT=mssql`)로 연동하려면 `-tds` 리스너를 바인딩합니다:
```bash
mkdir -p ./directus_tds_data
./bin/lionsql \
  -admin-pass=DirectusStrongPass!2026 \
  -tds 0.0.0.0:11433 \
  -pg "" \
  -http 127.0.0.1:18090 \
  -dir ./directus_tds_data \
  -engine compact
```

---

## 3. Directus 부트스트랩 및 컨테이너 기동

공식 `directus/directus:latest` 이미지는 `node cli.js bootstrap`으로 시스템 테이블·초기 관리자 계정을 생성한 뒤 `node cli.js start`로 서버를 기동합니다.

```bash
docker run --rm --name lionsql-directus \
  -p 8055:8055 \
  --entrypoint sh \
  -e DB_CLIENT=pg \
  -e DB_HOST=host.docker.internal \
  -e DB_PORT=15433 \
  -e DB_DATABASE=master \
  -e DB_USER=postgres \
  -e DB_PASSWORD="DirectusStrongPass!2026" \
  -e SECRET="replace-with-a-long-random-secret-key-at-least-32-chars" \
  -e ADMIN_EMAIL=admin@example.com \
  -e ADMIN_PASSWORD=admin \
  directus/directus:latest \
  -c "node cli.js bootstrap && node cli.js start"
```

> [!TIP]
> 이미 부트스트랩을 마친 데이터 디렉터리를 재사용해 재기동할 때는 `-c "node cli.js start"`(또는 이미지 기본 엔트리포인트)만 실행하면 됩니다.

### 3.1 (선택) MSSQL TDS 모드로 Directus 기동
```bash
docker run --rm --name lionsql-directus-tds \
  -p 8055:8055 \
  -e DB_CLIENT=mssql \
  -e DB_HOST=host.docker.internal \
  -e DB_PORT=11433 \
  -e DB_DATABASE=lionsql \
  -e DB_USER=sa \
  -e DB_PASSWORD="DirectusStrongPass!2026" \
  -e DB_OPTIONS__ENCRYPT=false \
  -e DB_OPTIONS__TRUST_SERVER_CERTIFICATE=true \
  -e KEY=replace-with-random-key \
  -e SECRET="replace-with-a-long-random-secret-key-at-least-32-chars" \
  -e ADMIN_EMAIL=admin@example.com \
  -e ADMIN_PASSWORD=admin \
  directus/directus:latest
```

---

## 4. 접속 및 동작 검증

1. 브라우저에서 `http://localhost:8055`에 접속해 `admin@example.com` / `admin`으로 로그인합니다.
2. **Create Collection**에서 컬렉션 이름(예: `articles`)을 입력하고 기본 Primary Key(`id`, Auto-Incremented Integer)로 컬렉션을 생성합니다.
3. **Settings -> Data Model -> `articles` -> Create Field**에서 **Input** 필드(`title`, String)를 추가하고 저장합니다.
4. **Content -> `articles`**로 이동해 아이템(`title: Hello LionSQL`)을 생성·조회한 뒤 `Updated LionSQL`로 수정하고, 최종 삭제(`No Items` 복귀)까지 정상 동작하는지 확인합니다.

---

## 5. 프로덕션 운영 및 백업

### 5.1 온라인 핫 백업
```bash
curl -X POST http://127.0.0.1:18090/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_directus"}'
```
