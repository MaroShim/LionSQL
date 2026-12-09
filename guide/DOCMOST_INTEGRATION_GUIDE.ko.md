# LionSQL 기반 Docmost 구축 및 운영 공식 연동 가이드 (`guide/DOCMOST_INTEGRATION_GUIDE.ko.md`)

> - **문서 버전**: v1.0.0
> - **최초 작성일**: 2026-12-08
> - **최종 업데이트**: 2026-12-09
> - **대상 릴리즈**: LionSQL `main`
> - **연동 대상**: Docmost (`docmost/docmost:latest`, Drizzle ORM + `postgres.js`, NestJS — 공식 이미지 무수정 연동)
> - **지원 유선 프로토콜**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` 또는 사용자 지정 포트 예: `:15435`)
> - **검증 스토리지 엔진**:
>   - **Compact (`compact`)** & **WiredTiger B+Tree (`wiredtiger`)** (라이브 Docker + 브라우저 E2E 및 `pkg/engine/services_wt_compat_test.go` 검증 완료)
> - **English Guide**: [`guide/DOCMOST_INTEGRATION_GUIDE.md`](DOCMOST_INTEGRATION_GUIDE.md)

---

## 1. 개요 및 호환성 아키텍처

**Docmost**는 오픈소스 협업 위키 및 문서 관리 플랫폼으로, Node.js(NestJS) 백엔드와 Drizzle ORM + `postgres.js` 드라이버를 사용합니다. 초기 마이그레이션부터 런타임 권한 확인, 중첩 `to_json(obj)`/`json_agg(agg)` 조인, Partial Unique Index, 재귀 CTE, 그리고 `tsvector` + `ts_headline` 기반 전문 검색까지 고난도 PostgreSQL 기능을 광범위하게 활용합니다.

LionSQL을 백엔드 RDBMS로 사용하면 공식 `docmost/docmost:latest` Docker 이미지를 소스 코드 수정 없이(Zero-Code Change) 그대로 구동할 수 있습니다.

### 주요 호환성 및 아키텍처 특징

1. **초기 스키마 마이그레이션 및 PostgreSQL 함수/기본값 지원**:
   - `CREATE OR REPLACE FUNCTION f_unaccent(text) RETURNS text ...`처럼 매개변수 이름 없이 타입만 지정된 PostgreSQL 함수 선언과 `unaccent` / `f_unaccent` 내장 함수를 지원합니다.
   - `DEFAULT gen_uuid_v7()` 및 `gen_random_uuid()`의 표준 소문자 `8-4-4-4-12` UUIDv7/UUIDv4 생성을 지원하며 `RETURNING *` 및 외래 키(FK) 참조와 완벽히 정합됩니다.
2. **Partial Unique Index (`CREATE UNIQUE INDEX ... WHERE ...`)**:
   - `spaces_personal_creator_unique` (`WHERE ("is_personal" = true AND "deleted_at" IS NULL)`)처럼 조건부 유니크 인덱스를 `IndexSchema.WhereClause`로 파싱·저장하고, 3치 논리 기반으로 삽입/수정/삭제/WAL 리플레이 시 조건을 만족하는 행만 유니크 제약 및 인덱스 엔트리에 반영합니다.
3. **중첩 `to_json(obj)` / `json_agg(agg)` Row-Alias 및 PGWire JSON/Boolean OID 정합성**:
   - `(select to_json(obj) from (...) as obj)` 및 `(select coalesce(json_agg(agg), '[]') from (...) as agg)` 형태의 row-alias 직렬화를 `JSON_BUILD_OBJECT(..., '__OPT:NULL')`로 확장해 `NULL` 필드까지 보존하며, `to_json`/`to_jsonb`/`row_to_json`을 네이티브 지원합니다.
   - PGWire `Describe`/`Execute` 단계에서 `json(114)`, `jsonb(3802)`, `bool(16)` OID를 정확히 반환해 `postgres.js`가 JSON 객체/배열 및 불리언을 문자열이 아닌 네이티브 타입으로 디코딩합니다.
4. **재귀 CTE, 상관 서브쿼리 & 배열 인덱싱 (`array_agg(... ORDER BY ... NULLS LAST)[1]`)**:
   - `with recursive "all_ancestors"`, `"page_hierarchy"` 등 큰따옴표로 감싼 재귀 CTE와 `--` 주석 내 아포스트로피(`ancestor's`)가 포함된 CTE 쿼리를 안전하게 처리합니다.
   - `EXISTS (...)` 내부에 중첩된 `IN (SELECT ...)` 서브쿼리의 `subqueryDepth`를 구분해 외부 쿼리 조인으로 잘못 끌어올리지 않으며, `(array_agg(... ORDER BY ... DESC NULLS LAST))[1]` 1-based 배열 인덱싱을 지원합니다.
5. **전문 검색(`tsvector`, `ts_rank`, `ts_headline`)**:
   - `tsv @@ to_tsquery(...)`, `ts_rank(...)`, 그리고 검색 결과 하이라이트 스니펫을 추출하는 `ts_headline([config,] document, query [, options])`를 내장 지원합니다.

---

## 2. 사전 준비 사항

### 2.1 LionSQL 바이너리 빌드
```bash
# WiredTiger 디스크 B+Tree 엔진 포함 빌드 (권장)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go 인메모리 OCC(compact) 전용 빌드 (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 Redis / Valkey 및 공식 Docmost 이미지 준비
Docmost는 BullMQ 작업 큐 및 실시간 상태를 위해 Redis 호환 저장소(Valkey 7.2+ 또는 Redis 7+)를 요구합니다.

```bash
docker pull valkey/valkey:7.2-alpine
docker pull docmost/docmost:latest
```

---

## 3. 실행 및 연동 단계

### 3.1 1단계: Valkey(Redis) 컨테이너 구동
```bash
docker run -d \
  --name lionsql-valkey \
  -p 6379:6379 \
  valkey/valkey:7.2-alpine
```

### 3.2 2단계: LionSQL 서버 구동

Docker 컨테이너에서 호스트의 LionSQL에 접근할 수 있도록 `-pg` 주소를 `0.0.0.0:15435`(또는 `0.0.0.0:5433`)으로 바인딩하고 `-dialect postgres`를 지정합니다. 비-루프백 바인딩 시 `-admin-pass` 설정이 필수입니다.

```bash
mkdir -p ./data_docmost
./bin/lionsql \
  -engine wiredtiger \
  -dialect postgres \
  -dir ./data_docmost \
  -pg 0.0.0.0:15435 \
  -tds "" \
  -http 127.0.0.1:18092 \
  -admin-pass=lionsql_test_pass_2026 \
  -dev
```

> [!NOTE]
> - Pure-Go 빌드(`-tags wiredtiger` 미사용)에서는 `-engine compact`로 실행하십시오.
> - 프로덕션 배포 시에는 `-dev` 플래그를 제거하고 리버스 프록시(TLS) 뒤에서 운영하십시오.

### 3.3 3단계: Docmost 컨테이너 구동

`APP_SECRET`에는 64자리 hex 시크릿을 지정하고, `DATABASE_URL`을 LionSQL PostgreSQL 리스너(`host.docker.internal:15435`)로 연결합니다.

```bash
docker run -d \
  --name lionsql-docmost \
  -p 3005:3000 \
  -e APP_URL=http://localhost:3005 \
  -e APP_SECRET=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \
  -e DATABASE_URL=postgres://admin:lionsql_test_pass_2026@host.docker.internal:15435/lionsql \
  -e REDIS_URL=redis://host.docker.internal:6379/3 \
  -e STORAGE_DRIVER=local \
  docmost/docmost:latest
```

### 3.4 4단계: 접속 및 동작 확인
1. 로그에서 마이그레이션 완료 및 서버 기동을 확인합니다:
   ```bash
   docker logs -f lionsql-docmost
   ```
   `Nest application successfully started` 및 `Listening on http://127.0.0.1:3000 / http://localhost:3005` 출력 후 접속 가능합니다.
2. 브라우저에서 `http://localhost:3005/`로 이동해 초기 Workspace 및 관리자 계정을 생성합니다.
3. 로그인 후 Space 생성, New Page 작성/편집/새로고침 영속성, 상단 전문 검색(`<b>...</b>` 하이라이트)을 확인합니다.

---

## 4. 회귀 테스트

LionSQL 저장소에는 Docmost 연동에서 검증된 SQL/PGWire 시나리오를 보호하는 자동 회귀 테스트가 포함되어 있습니다.

```bash
go test -race -v ./pkg/engine -run TestDocmost_
go test -race -v ./pkg/wire -run TestDocmost_
```

- [`pkg/engine/docmost_compat_test.go`](../pkg/engine/docmost_compat_test.go): 무명 파라미터 함수(`f_unaccent(text)`), `DEFAULT gen_uuid_v7()` FK 연쇄 삽입, Partial Unique Index(`spaces_personal_creator_unique`), `to_json(obj)`/`coalesce(json_agg(agg), '[]')`, `favorites` 중첩 서브쿼리, `WITH RECURSIVE` 주석/큰따옴표 CTE, `(array_agg(... ORDER BY ... NULLS LAST))[1]`, `ts_headline` 검증
- [`pkg/engine/services_wt_compat_test.go`](../pkg/engine/services_wt_compat_test.go): WiredTiger B+Tree 엔진 기반 Docmost 스키마, 부분 유니크 인덱스 및 CRUD 회귀 검증
- [`pkg/wire/docmost_wire_test.go`](../pkg/wire/docmost_wire_test.go): `json(114)` / `jsonb(3802)` 스칼라 서브쿼리 OID 추론 및 `bool(16)` 컬럼 OID 보존 검증

---

## 5. 프로덕션 운영 튜닝 및 백업

### 5.1 앱 무수정 사후 튜닝 (`DURABILITY` / `TTL_COLUMN`)
Docmost가 생성한 보조 이력/세션성 테이블은 애플리케이션 코드를 수정하지 않고도 LionSQL 측에서 자동 만료(TTL)와 내구성을 조정할 수 있습니다:

```sql
-- 예: 오래된 활동/이력 테이블에 90일 자동 만료(TTL) 컬럼 추가
ALTER TABLE page_history ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '90 days');
ALTER TABLE page_history SET (TTL_COLUMN = 'ttl_expires_at');
```

### 5.2 온라인 핫 백업
```bash
curl -X POST http://127.0.0.1:18092/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_docmost"}'
```
