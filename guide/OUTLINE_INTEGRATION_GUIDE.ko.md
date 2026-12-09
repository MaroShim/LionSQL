# LionSQL 기반 Outline 구축 및 운영 공식 연동 가이드 (`guide/OUTLINE_INTEGRATION_GUIDE.ko.md`)

> - **문서 버전**: v1.0.0
> - **최초 작성일**: 2026-12-08
> - **최종 업데이트**: 2026-12-09
> - **대상 릴리즈**: LionSQL `main` (`d7732fff`+)
> - **연동 대상**: Outline (`outlinewiki/outline:latest`, Sequelize ORM + `pg`, Node.js — 공식 이미지 무수정 연동)
> - **지원 유선 프로토콜**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` 또는 사용자 지정 포트 예: `:15433`)
> - **검증 스토리지 엔진**:
>   - **Compact (`compact`)** & **WiredTiger B+Tree (`wiredtiger`)** (라이브 Docker + 브라우저 E2E 및 `pkg/engine/services_wt_compat_test.go` 검증 완료)
> - **English Guide**: [`guide/OUTLINE_INTEGRATION_GUIDE.md`](OUTLINE_INTEGRATION_GUIDE.md)

---

## 1. 개요 및 호환성 아키텍처

**Outline**은 팀 위키 및 실시간 협업 문서 관리를 위한 대표적인 오픈소스 지식 베이스 웹 애플리케이션입니다. Node.js 기반의 Sequelize ORM과 `pg` 드라이버를 사용하며, 스키마 마이그레이션, 복잡한 다중 `LEFT OUTER JOIN` 파생 테이블 조회, JSONB 경로 연산, 그리고 PostgreSQL `tsvector` 기반 전문 검색(Full-Text Search)을 광범위하게 활용합니다.

LionSQL을 Outline의 백엔드 RDBMS로 사용하면 공식 `outlinewiki/outline:latest` Docker 이미지를 소스 코드 수정 없이(Zero-Code Change) 그대로 구동할 수 있습니다.

### 주요 호환성 및 아키텍처 특징

1. **Sequelize 마이그레이션 및 카탈로그 인트로스펙션 완벽 지원**:
   - `CREATE TYPE ... AS ENUM`, `CREATE INDEX CONCURRENTLY`, `ALTER TABLE ... VALIDATE CONSTRAINT`, `CREATE OR REPLACE FUNCTION ... RETURNS trigger ... LANGUAGE plpgsql`, `CREATE OR REPLACE TRIGGER ... EXECUTE PROCEDURE ...()` 등 전체 초기 마이그레이션을 오류 없이 수행합니다.
   - `showIndex` 카탈로그 쿼리, `pg_get_indexdef`, `array_agg(a.attname)` (`_name` OID `1003`) 배열 메타데이터를 네이티브로 지원합니다.
2. **파생 테이블, 다중 점(`.`) Alias 및 중첩 `JOIN` 정합성**:
   - Sequelize가 생성하는 `FROM (SELECT ... LIMIT ... OFFSET ...) AS "document"` 파생 테이블과 다중 `LEFT OUTER JOIN` 조합을 지원합니다.
   - `"collection->memberships"."id" AS "collection.memberships.id"`처럼 점이 2개 이상 포함된 컬럼/테이블 alias가 스키마 접두사로 오인되어 잘리지 않도록 보존합니다.
   - 중첩 괄호 `JOIN (...)`, JSON 경로 연산자 `#>` / `#>>`, `TypeJSON` OID(`3802`/`114`)를 지원합니다.
3. **경량 PostgreSQL 전문 검색(FTS) 및 `BEFORE` 트리거 지원**:
   - `tsvector @@ tsquery`(`TokenTSMatch`), `to_tsvector`, `setweight`, `tsvector || tsvector`, `to_tsquery`, `plainto_tsquery`, `phraseto_tsquery`, `websearch_to_tsquery`, `ts_rank`, `ts_rank_cd`, `numnode`, `array_to_string`을 내장 지원합니다.
   - `documents_tsvectorupdate` (`BEFORE INSERT OR UPDATE ... EXECUTE PROCEDURE documents_search_trigger()`) 등 `NEW.<col> := <expr>` 형태의 PL/pgSQL 트리거를 PGWire Extended Query 경로에서도 실행하여, 문서 생성/수정 즉시 `"searchVector"`가 동기 갱신됩니다.

---

## 2. 사전 준비 사항

### 2.1 LionSQL 바이너리 빌드
```bash
# WiredTiger 디스크 B+Tree 엔진 포함 빌드 (권장)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go 인메모리 OCC(compact) 전용 빌드 (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 Redis / Valkey 및 공식 Outline 이미지 준비
Outline은 세션 및 작업 큐를 위해 Redis 호환 저장소(Valkey 7.2+ 또는 Redis 7+)를 필수로 요구합니다.

```bash
docker pull valkey/valkey:7.2-alpine
docker pull outlinewiki/outline:latest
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

Docker 컨테이너에서 호스트의 LionSQL에 접근할 수 있도록 `-pg` 주소를 `0.0.0.0:15433`(또는 `0.0.0.0:5433`)으로 바인딩하고 `-dialect postgres`를 지정합니다. 비-루프백 바인딩 시 `-admin-pass` 설정이 필수입니다.

```bash
mkdir -p ./data_outline
./bin/lionsql \
  -engine wiredtiger \
  -dialect postgres \
  -dir ./data_outline \
  -pg 0.0.0.0:15433 \
  -tds "" \
  -http 127.0.0.1:18090 \
  -admin-pass=lionsql_test_pass_2026 \
  -dev
```

> [!NOTE]
> - `-tds ""`는 본 가이드에서 사용하지 않는 TDS(`:1433`) 리스너를 비활성화합니다.
> - Pure-Go 빌드(`-tags wiredtiger` 미사용)에서는 `-engine compact`로 실행하십시오. 프로덕션 배포 시에는 `-dev` 플래그를 제거하십시오.
> - Linux 환경에서 `--network host`로 컨테이너를 실행할 경우에는 `-pg 127.0.0.1:15433`으로도 연동할 수 있습니다.

### 3.3 3단계: Outline 컨테이너 구동

로컬 HTTP(`http://localhost:3001`) 환경에서 테스트할 때는 `PGSSLMODE=disable`과 `FORCE_HTTPS=false`를 명시하고, `SECRET_KEY` 및 `UTILS_SECRET`은 64자리 hex 문자열을 지정해야 합니다.

```bash
docker run -d \
  --name lionsql-outline \
  -p 3001:3001 \
  -e DATABASE_URL=postgres://admin:lionsql_test_pass_2026@host.docker.internal:15433/lionsql \
  -e PGSSLMODE=disable \
  -e FORCE_HTTPS=false \
  -e REDIS_URL=redis://host.docker.internal:6379/1 \
  -e SECRET_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \
  -e UTILS_SECRET=abcdef0123456789abcdef0123456789abcdef0123456789abcdef01234567 \
  -e URL=http://localhost:3001 \
  -e PORT=3001 \
  -e NODE_ENV=production \
  -e FILE_STORAGE=local \
  -e FILE_STORAGE_LOCAL_ROOT_DIR=/tmp/outline-data \
  outlinewiki/outline:latest
```

---

## 4. 동작 확인

1. **마이그레이션 및 서버 기동 로그 확인**:
   ```bash
   docker logs -f lionsql-outline
   ```
   Sequelize 마이그레이션 완료 후 `Listening on http://localhost:3001` 메시지가 출력되면 준비 완료입니다.
2. **웹 UI 접속 및 기능 검증**:
   - 브라우저에서 `http://localhost:3001`로 접속하여 초기 관리자 계정으로 로그인/팀 생성을 진행합니다.
   - 새 문서 생성(`New doc`), 제목 및 본문 편집, 사이드바 내비게이션 열람을 확인합니다.
   - 상단 검색창에서 작성한 문서의 제목/본문 단어로 전문 검색(`documents.search`)이 즉시 결과를 반환하는지 확인합니다.

---

## 5. 프로덕션 운영 튜닝 및 백업

### 5.1 앱 무수정 사후 튜닝 (`DURABILITY` / `TTL_COLUMN`)
감사 로그(`events`)나 일시적 인증 토큰 테이블이 장기 누적되는 것을 방지하려면, Outline 소스 수정 없이 LionSQL에서 TTL을 설정할 수 있습니다:

```sql
-- 감사 이벤트 테이블에 90일 자동 만료(TTL) 적용
ALTER TABLE events ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '90 days');
ALTER TABLE events SET (TTL_COLUMN = 'ttl_expires_at');
```

### 5.2 온라인 핫 백업
```bash
curl -X POST http://127.0.0.1:18090/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_outline"}'
```
