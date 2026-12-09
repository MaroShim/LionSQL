# LionSQL 기반 n8n 구축 및 운영 공식 연동 가이드 (`guide/N8N_INTEGRATION_GUIDE.ko.md`)

> - **문서 버전**: v1.0.0
> - **최초 작성일**: 2026-12-08
> - **최종 업데이트**: 2026-12-09
> - **대상 릴리즈**: LionSQL `main`
> - **연동 대상**: n8n (`docker.n8n.io/n8nio/n8n:latest`, TypeORM + `pg` 드라이버 — 공식 이미지 무수정 연동)
> - **지원 유선 프로토콜**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` 또는 사용자 지정 포트 예: `:15436`)
> - **검증 스토리지 엔진**:
>   - **Compact (`compact`)** & **WiredTiger B+Tree (`wiredtiger`)** (라이브 Docker + 200+ TypeORM 마이그레이션 E2E 및 `pkg/engine/services_wt_compat_test.go` 검증 완료)
> - **English Guide**: [`guide/N8N_INTEGRATION_GUIDE.md`](N8N_INTEGRATION_GUIDE.md)

---

## 1. 개요 및 호환성 아키텍처

**n8n**은 오픈소스 워크플로우 자동화 플랫폼으로, Node.js 백엔드와 TypeORM + `node-postgres` (`pg`) 드라이버를 사용합니다. 초기 부팅 시 200개 이상의 TypeORM 마이그레이션을 순차 실행하며, `pg_catalog` / `information_schema` 메타데이터 리플렉션, 트랜잭션 내 스키마 변경, 부분 인덱스(Partial Unique Index), 중첩 `json_agg(json_build_object(...))` 컬렉션 조회, `JSONB_SET`, 트리거(`BEFORE TRUNCATE`) 등 광범위한 PostgreSQL 기능을 활용합니다.

LionSQL을 백엔드 RDBMS로 사용하면 공식 `docker.n8n.io/n8nio/n8n:latest` Docker 이미지를 소스 코드 수정 없이(Zero-Code Change) 그대로 구동할 수 있습니다.

### 주요 호환성 및 아키텍처 특징

1. **TypeORM 200+ 마이그레이션 및 인-트랜잭션 DDL+DML 정합성**:
   - 단일 트랜잭션 내부에서 `ALTER TABLE ... ADD COLUMN` / `DROP COLUMN` / `ALTER COLUMN TYPE` 직후 미커밋 로컬 행(`tx.local`)을 `UPDATE` / `Scan`할 때 최신 스키마에 맞게 자동 리매핑합니다.
   - `DROP CONSTRAINT "PK_..."`, `ADD CONSTRAINT ... PRIMARY KEY USING INDEX ...`, `COALESCE(...)`가 포함된 복합 인덱스 식, `BEFORE TRUNCATE` 트리거, `setval(seq, NULL)`을 네이티브 지원합니다.
2. **PostgreSQL `INSERT INTO ... AS <alias>` 및 키워드 별칭**:
   - TypeORM의 `insertIgnoringConflict`가 생성하는 `INSERT INTO "public"."deployment_key" AS "DeploymentKey"(...) ON CONFLICT DO NOTHING RETURNING ...` 구문과 `AS count` 같은 비인용 키워드 별칭을 지원합니다.
3. **부분 인덱스(Partial Index) 플래너 격리 및 중첩 JSON 빌더**:
   - `WHERE` 조건이 붙은 부분 유니크 인덱스(`IDX_deployment_key_data_encryption_active` 등)가 일반 `SELECT` 플래너에서 조건 불일치 행을 가리지 않도록 격리합니다.
   - `JSONB_SET(..., '{userActivated}', 'false', true)`의 JSON 불리언/숫자 리터럴 파싱과 중첩 `json_build_object(..., 'project', json_build_object(...))`의 이중 인코딩 방지, 그리고 PGWire `json(114)` / `jsonb(3802)` OID 반환을 통해 `node-postgres`와 TypeORM이 중첩 JSON 컬렉션을 네이티브 객체로 수신합니다.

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
mkdir -p ./n8n_data
./bin/lionsql \
  -dev \
  -admin-pass=lionsql_test_pass_2026 \
  -pg 0.0.0.0:15436 \
  -tds "" \
  -http 127.0.0.1:18093 \
  -dir ./n8n_data \
  -engine wiredtiger \
  -dialect postgres
```

> [!NOTE]
> - Docker 컨테이너(`lionsql-n8n`)에서 호스트의 LionSQL에 접속할 수 있도록 `-pg 0.0.0.0:15436`으로 바인딩합니다.
> - Pure-Go 빌드(`-tags wiredtiger` 미사용)에서는 `-engine compact`로 실행하십시오. 프로덕션 배포 시에는 `-dev` 플래그를 제거하십시오.

---

## 3. n8n 컨테이너 기동

공식 n8n 이미지를 PostgreSQL 모드로 실행합니다.

```bash
docker run --rm --name lionsql-n8n \
  -p 5678:5678 \
  -e DB_TYPE=postgresdb \
  -e DB_POSTGRESDB_HOST=host.docker.internal \
  -e DB_POSTGRESDB_PORT=15436 \
  -e DB_POSTGRESDB_DATABASE=lionsql \
  -e DB_POSTGRESDB_USER=admin \
  -e DB_POSTGRESDB_PASSWORD=lionsql_test_pass_2026 \
  -e N8N_SECURE_COOKIE=false \
  -e GENERIC_TIMEZONE=Asia/Seoul \
  docker.n8n.io/n8nio/n8n:latest
```

---

## 4. 접속 및 동작 검증

1. 브라우저에서 `http://localhost:5678`에 접속해 초기 Owner 계정(`Email`, `First Name`, `Last Name`, `Password`)을 설정합니다.
2. `+` -> **New workflow**에서 `Manual Trigger`와 `Edit Fields (Set)` 노드를 연결하고 문자열 필드(`message` = `hello lionsql`)를 추가합니다.
3. **Save** 후 **Execute workflow**를 실행해 출력(`message: hello lionsql`)이 정상 표시되는지 확인합니다.

---

## 5. 프로덕션 운영 튜닝 및 백업

### 5.1 앱 무수정 사후 튜닝 (`DURABILITY` / `TTL_COLUMN`)
n8n은 워크플로우가 반복 실행될수록 `execution_entity` 및 `execution_data` 테이블에 실행 이력이 빠르게 누적됩니다. n8n 소스를 수정하지 않고 LionSQL에서 직접 보존 기간(TTL)과 내구성 정책을 조정할 수 있습니다:

```sql
-- 실행 이력 테이블에 30일 자동 만료(TTL) 컬럼 추가 (기존 INSERT 무수정)
ALTER TABLE execution_entity ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '30 days');
ALTER TABLE execution_entity SET (TTL_COLUMN = 'ttl_expires_at');

-- 재시작 시 비워져도 무방한 임시/고빈도 로그 테이블인 경우 메모리 전용 모드 전환 가능
-- ALTER TABLE execution_data SET (DURABILITY = 'MEMORY_ONLY');
```

### 5.2 온라인 핫 백업
```bash
curl -X POST http://127.0.0.1:18093/api/backup \
  -H "Content-Type: application/json" \
  -d '{"target_dir": "/backup/lionsql_n8n"}'
```
4. **Executions** 탭(`ID#1`)에서 실행 이력과 출력 데이터가 LionSQL에 영구 저장되었는지 확인합니다.
