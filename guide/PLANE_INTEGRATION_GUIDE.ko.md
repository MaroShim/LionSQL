# LionSQL 기반 Plane 구축 및 운영 공식 연동 가이드 (`guide/PLANE_INTEGRATION_GUIDE.ko.md`)

> - **문서 버전**: v1.0.0
> - **최초 작성일**: 2026-12-08
> - **최종 업데이트**: 2026-12-09
> - **대상 릴리즈**: LionSQL `main` (`f4908ff2`+)
> - **연동 대상**: Plane Community Edition `0.23.1` (`makeplane/plane-backend:latest`, `makeplane/plane-frontend:latest`, `makeplane/plane-admin:latest`, Django `4.2.16` + `psycopg` — 공식 이미지 무수정 연동)
> - **지원 유선 프로토콜**:
>   - **PostgreSQL Wire Protocol v3** (TCP `:5433` 또는 사용자 지정 포트 예: `:15434`)
> - **검증 스토리지 엔진**:
>   - **Compact (`compact`)** & **WiredTiger B+Tree (`wiredtiger`)** (라이브 Docker + 브라우저 E2E 및 `pkg/engine/services_wt_compat_test.go` 검증 완료)
> - **English Guide**: [`guide/PLANE_INTEGRATION_GUIDE.md`](PLANE_INTEGRATION_GUIDE.md)

---

## 1. 개요 및 호환성 아키텍처

**Plane**은 Django(Python) 백엔드 API, Next.js 프론트엔드(`plane-frontend`), 그리고 초기 인스턴스 설정/관리자 앱(`plane-admin`, `/god-mode`)으로 구성된 오픈소스 프로젝트 및 이슈 관리 플랫폼입니다. Django ORM과 `psycopg` 3 드라이버를 통해 마이그레이션, 서버사이드 커서, 하이픈 없는 32자리 hex `::uuid` 캐스트, 복합 서브쿼리 및 `SELECT DISTINCT` 정렬 쿼리를 실행합니다.

LionSQL을 Plane의 백엔드 RDBMS로 사용하면 공식 `makeplane/plane-*` Docker 이미지를 소스 코드 수정 없이(Zero-Code Change) 그대로 구동할 수 있습니다.

### 주요 호환성 및 아키텍처 특징

1. **Django 4.2 마이그레이션 및 서버사이드 커서 지원**:
   - `42P07` 중복 객체 예외 매핑, `timestamptz` 인트로스펙션, `DROP COLUMN ... CASCADE`를 지원합니다.
   - PGWire 서버사이드 커서(`Declare`/`Describe(P)`/`pg_cursors`)를 네이티브로 처리합니다.
2. **Django `psycopg` `::uuid` 정규화 및 인덱스 탐색**:
   - `'27c0a153459d4e9fb110346c53e6ec3a'::uuid`처럼 하이픈 없는 32자리 hex UUID 리터럴을 표준 `8-4-4-4-12` 형식으로 정규화하고, `PRIMARY KEY` 및 보조 `UNIQUE INDEX`(`uq_profiles_user_id` 등) 탐색과 `INSERT ... RETURNING` 외래키(`project_identifiers.project_id`) 검증에서 정확히 매칭합니다.
3. **`INSERT ... VALUES` 스칼라 서브쿼리 및 `SELECT DISTINCT` 정렬 호환**:
   - `INSERT INTO "dashboard_widgets" ... VALUES (..., (SELECT U0."id" FROM "widgets" ...))` 형태의 `VALUES` 내 스칼라 서브쿼리를 평가합니다.
   - `SELECT DISTINCT "issues"."created_at" AS "col1", ... ORDER BY "issues"."created_at"`처럼 alias(`col1`)가 붙은 projection의 원본 표현식(`issues.created_at`)을 `42P10` 검증에서 정상 인식합니다.

---

## 2. 사전 준비 사항

### 2.1 LionSQL 바이너리 빌드
```bash
# WiredTiger 디스크 B+Tree 엔진 포함 빌드 (권장)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Pure-Go 인메모리 OCC(compact) 전용 빌드 (Zero CGo)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql
```

### 2.2 Valkey(Redis) 및 공식 Plane 이미지 준비
```bash
docker pull valkey/valkey:7.2-alpine
docker pull makeplane/plane-backend:latest
docker pull makeplane/plane-frontend:latest
docker pull makeplane/plane-admin:latest
docker pull nginx:alpine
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

Docker 컨테이너에서 호스트의 LionSQL에 접근할 수 있도록 `-pg` 주소를 `0.0.0.0:15434`(또는 `0.0.0.0:5433`)으로 바인딩하고 `-dialect postgres`를 지정합니다.

```bash
mkdir -p ./data_plane
./bin/lionsql \
  -engine wiredtiger \
  -dialect postgres \
  -dir ./data_plane \
  -pg 0.0.0.0:15434 \
  -tds "" \
  -http 127.0.0.1:18091 \
  -admin-pass=lionsql_test_pass_2026 \
  -dev
```

> [!NOTE]
> - Pure-Go 빌드(`-tags wiredtiger` 미사용)에서는 `-engine compact`로 실행하십시오.
> - 프로덕션 배포 시에는 `-dev` 플래그를 제거하고 `/api/backup` 엔드포인트로 온라인 핫 백업을 구성하십시오.

### 3.3 3단계: Plane Backend API 구동 및 마이그레이션

초기 실행 시 마이그레이션(`manage.py migrate`)을 1회 수행한 뒤 `gunicorn` API 서버를 기동합니다.

```bash
docker run --rm \
  -e DATABASE_URL=postgres://admin:lionsql_test_pass_2026@host.docker.internal:15434/lionsql \
  -e REDIS_URL=redis://host.docker.internal:6379/2 \
  -e AMQP_URL=redis://host.docker.internal:6379/2 \
  -e SECRET_KEY=test-secret-key-for-lionsql-compat-check \
  makeplane/plane-backend:latest \
  python manage.py migrate

docker run -d \
  --name lionsql-plane-api \
  -p 8000:8000 \
  -e DATABASE_URL=postgres://admin:lionsql_test_pass_2026@host.docker.internal:15434/lionsql \
  -e REDIS_URL=redis://host.docker.internal:6379/2 \
  -e AMQP_URL=redis://host.docker.internal:6379/2 \
  -e SECRET_KEY=test-secret-key-for-lionsql-compat-check \
  -e DEBUG=1 \
  -e WEB_URL=http://localhost:3002 \
  -e CORS_ALLOWED_ORIGINS=http://localhost:3002 \
  makeplane/plane-backend:latest \
  gunicorn -w 2 -b 0.0.0.0:8000 plane.wsgi:application
```

### 3.4 4단계: Plane Frontend, Admin(`/god-mode`) 및 Nginx 리버스 프록시 구동

세션 쿠키와 CSRF를 동일 origin(`http://localhost:3002`)으로 묶기 위해 Nginx 리버스 프록시를 앞단에 둡니다.

```bash
docker run -d \
  --name lionsql-plane-web \
  -p 3003:3000 \
  -e HOSTNAME=0.0.0.0 \
  -e PORT=3000 \
  -e NEXT_PUBLIC_API_BASE_URL=http://localhost:3002 \
  -e API_BASE_URL=http://host.docker.internal:8000 \
  makeplane/plane-frontend:latest \
  node web/server.js

docker run -d \
  --name lionsql-plane-admin \
  -p 3004:3000 \
  -e HOSTNAME=0.0.0.0 \
  -e PORT=3000 \
  -e NEXT_PUBLIC_API_BASE_URL=http://localhost:3002 \
  -e NEXT_PUBLIC_ADMIN_BASE_PATH=/god-mode \
  makeplane/plane-admin:latest \
  node admin/server.js
```

`/tmp/plane_nginx.conf` 작성:
```nginx
server {
    listen 3002;
    server_name localhost;
    client_max_body_size 50M;

    location /api/ {
        proxy_pass http://host.docker.internal:8000/api/;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    location /auth/ {
        proxy_pass http://host.docker.internal:8000/auth/;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    location /god-mode {
        proxy_pass http://host.docker.internal:3004/god-mode;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }

    location / {
        proxy_pass http://host.docker.internal:3003/;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }
}
```

Nginx 프록시 실행:
```bash
docker run -d \
  --name lionsql-plane-proxy \
  -p 3002:3002 \
  -v /tmp/plane_nginx.conf:/etc/nginx/conf.d/default.conf:ro \
  nginx:alpine
```

---

## 4. 동작 확인

1. **API 및 `/god-mode` 헬스체크**:
   ```bash
   curl -sS -o /dev/null -w "web=%{http_code}\n" http://localhost:3002/
   curl -sS -o /dev/null -w "god_mode=%{http_code}\n" http://localhost:3002/god-mode/
   curl -sS http://localhost:3002/api/instances/
   ```
2. **웹 UI 워크플로우 검증**:
   - `http://localhost:3002/` 접속 → **Get started** 클릭 → `/god-mode/`에서 초기 관리자 계정 생성 및 로그인.
   - 워크스페이스 생성 → 프로젝트 생성 (`projects` + `project_identifiers` + `dashboard_widgets`) → 이슈 생성 및 이슈 목록(`SELECT DISTINCT ... ORDER BY`) 조회 확인.
