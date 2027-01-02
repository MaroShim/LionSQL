# LionSQL

LionSQL은 **PostgreSQL과 Microsoft SQL Server T-SQL의 통합 SQL 수퍼셋(`PostgreSQL ∪ T-SQL`)**을 구현한 OLTP 데이터베이스 엔진으로, 네이티브 T-SQL(저장 프로시저 포함), PostgreSQL 호환성, 듀얼 스토리지 엔진, 서브마이크로초 쿼리 실행을 사이드카 없는 단일 정적 바이너리 하나로 제공합니다.

[![Version](https://img.shields.io/badge/version-v0.99.3-blue.svg)](CHANGELOG.md)
[![Go Version](https://img.shields.io/badge/Go-1.26%2B-00ADD8.svg?logo=go&logoColor=white)](go.mod)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-green.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey.svg)](README.ko.md)
[![Architecture](https://img.shields.io/badge/Architecture-PGWire%20%7C%20T--SQL%20%7C%20VDBE-blueviolet)](doc/ARCHITECTURE.md)
[![Website](https://img.shields.io/badge/Website-lionsql.com-1b5e20)](https://lionsql.com)
[![Compatibility: MSSQL 2019 & PG 15](https://img.shields.io/badge/compatibility-MSSQL%202019%20%7C%20PG%20Wire-orange.svg)](COMPATIBILITY.ko.md)

(English documentation is available at [README.md](README.md), and compatibility specifications at [COMPATIBILITY.md](COMPATIBILITY.md).)

---

## 1. 개요 (Overview)

LionSQL은 **PostgreSQL과 Microsoft SQL Server T-SQL의 통합 수퍼셋(`PostgreSQL ∪ T-SQL`)**으로 동작하는 고성능 임베디드 OLTP 데이터베이스 엔진입니다. 네이티브 VDBE 가상 머신에서 T-SQL 저장 프로시저와 복잡한 비즈니스 로직을 서브마이크로초 단위로 실행하면서 **PGWire v3(`:5433`)**와 **MSSQL TDS 7.x/8.0(`:1433`)**을 동시에 지원하므로, 어떤 프로토콜로 접속하든 PostgreSQL과 T-SQL 문법을 함께 사용할 수 있습니다. 시스템 모니터링과 데이터 조작을 위한 실시간 웹 관리 어드민(Web Studio), Nginx 없이 단일 바이너리로 프론트엔드 웹 앱(SPA)을 직접 서빙하는 자체 웹 서버(`--app`), 그리고 수만 개 동시 연결을 감당하는 커넥션 풀러까지 내장하고 있어, 추가 소프트웨어 없이도 완전한 풀스택 데이터베이스 및 웹 운영 환경을 갖출 수 있습니다. 이 모든 엔터프라이즈 기능을 100MB 미만(약 50MB)의 극히 가벼운 단일 독립 정적 바이너리 하나에 집약하여, 초당 수만 건의 빠른 트랜잭션을 비차단 스냅샷 격리와 예측 가능한 초저지연으로 처리합니다.

> [!NOTE]
> **공식 지원 운영체제 (OS)**: LionSQL은 **macOS**, **Linux**, **Windows** (`x86_64` 및 `arm64`) 환경을 전면 공식 지원합니다. 단독 정적 바이너리(`bin/lionsql` / `bin/lionsql.exe`)는 모든 플랫폼에서 WiredTiger MVCC 디스크 B+Tree 스토리지(Windows 환경에서는 `wiredtiger.dll` 자동 런타임 동적 로딩 지원)와 초고속 순수 Go 인메모리 OCC 엔진을 기본 탑재하고 있습니다.


```
                    ------------------------------------------
                                     LionSQL
                       (단일 독립 실행형 정적 Go 바이너리)
                    ------------------------------------------
                                         │
        ┌────────────────────────────────┼────────────────────────────────┐
        ▼                                ▼                                ▼
[Postgres Wire v3]             [MSSQL TDS 7.x/8.0]             [Web Studio & SPA Web Server]
  포트 :5433                      포트 :1433                      포트 :8090 (/_/, /)
 (psql, DBeaver,                  (sqlcmd, VS Code mssql,        (브라우저 어드민, SPA 호스팅,
  GORM, Prisma)                    Beekeeper Studio)               REST API, 실시간 SSE,
                                                                   웹훅, RLS, 크론, JS SDK)
        └────────────────────────────────┬────────────────────────────────┘
                                         │
                                         ▼
                    ------------------------------------------
                              Goroutine 커넥션 풀러
                        (PgBouncer 대체, 10,000+ 동시 연결)
                    ------------------------------------------
                                         │
                                         ▼
                    ------------------------------------------
                         이중 파서 & 비용 기반 최적화기(CBO)
                      (Native Pratt + ANTLR4 Fallback + CBO)
                    ------------------------------------------
                                         │
                                         ▼
                    ------------------------------------------
                           통합 네이티브 VDBE 바이트코드 VM
                       - 대화형 DQL & DML (SELECT, DML)
                       - T-SQL 프로시저, 트리거, UDF, TVF
                       - sync.Pool 레지스터 및 앰비언트 트랜잭션
                    ------------------------------------------
                                         │
                    ┌────────────────────┴────────────────────┐
                    ▼                                         ▼
      [Volcano 관계형 실행 파이프라인]          [인덱스 및 스토리지 직접 연산]
      (Hash Join, work_mem 외부 정렬,           (OpIndexScan SkipList/B+Tree,
       집계 연산, OpRelQuery 반복자)             OpInsert, OpUpdate, OpDelete)
                    └────────────────────┬────────────────────┘
                                         │
                                         ▼
                    ------------------------------------------
                                통합 스토리지 엔진
                      (WiredTiger MVCC & 순수 Go 인메모리 OCC)
                    ------------------------------------------
```

---

## 2. 핵심 기능 (Key Features)

LionSQL의 핵심 기능은 5대 아키텍처 축으로 체계화되어 있습니다:

### 2.1. 다중 와이어 프로토콜 & 연결 관리
- **동시 다중 와이어 프로토콜**:
  - **PostgreSQL v3 프로토콜 (포트 5433)**: `psql`, DBeaver, GORM, Prisma, pgx 등 표준 PostgreSQL 도구 및 ORM과 완벽 호환되며, SSL/TLS 보안 연결과 파라미터 바인딩을 지원합니다.
  - **Microsoft SQL Server TDS 프로토콜 (포트 1433)**: VS Code SQL Server (`mssql`) 확장, `sqlcmd`, DBeaver, SSMS 등 표준 MSSQL 생태계 도구와 즉시 연동되며, RPC 프리페어드 파이프라인을 지원합니다.
- **내장 Goroutine 커넥션 풀러**:
  경량 Go 고루틴 기반으로 10,000개 이상의 동시 클라이언트 연결을 효율적으로 처리하여 외부 커넥션 풀러 없이도 연결 병목을 해소합니다.
- **수퍼셋 SQL 방언 모델 (PostgreSQL ∪ T-SQL)**:
  LionSQL의 SQL 엔진은 **PostgreSQL과 Microsoft SQL Server T-SQL의 수퍼셋(Superset)**으로 동작합니다. 한쪽 방언에서만 유효한 구문과 기능(예: `LIMIT`/`OFFSET`, `ILIKE`, `||`, `TOP`, `ISNULL()`, `EXEC`, `TRY...CATCH`)은 접속한 와이어 프로토콜(`:5433` 또는 `:1433`)과 무관하게 양쪽 모두에서 동작합니다. 실행 동작이 와이어 프로토콜에 따라 달라지는 경우는 **동일한 구문에 대해 두 방언이 서로 양립 불가능한 유효 결과를 기대할 때로만 한정**됩니다:
  - `^` 연산자: PGWire(`:5433`)에서는 거듭제곱 vs. TDS(`:1433`)에서는 비트 XOR
  - 문자열 정렬/비교 및 공백 처리: PGWire(`CS` / `NO PAD`) vs. TDS(`CI` / `PAD SPACE`)
  - `ORDER BY` 기본 `NULL` 정렬 위치: PGWire(`ASC` 시 `NULLS LAST`) vs. TDS(`ASC` 시 `NULLS FIRST`)
  - 정수 오버플로 범위 및 트랜잭션 에러 중단 정책: PGWire(`INT32` 엄격 검사 및 `25P02` 트랜잭션 중단 상태) vs. TDS(구문 단위 / `XACT_ABORT` 시맨틱)

> [!TIP]
> **프로토콜 선택: 애플리케이션이 필요로 하는 SQL 의미론에 맞춰 고르세요**
> 두 프로토콜은 같은 엔진과 같은 VDBE 바이트코드 런타임 위에서 동작하며, 둘 다 T-SQL 저장 프로시저(`EXEC sp_name @p1=$1;`)를 실행할 수 있습니다. 위에 정리한 것처럼 프로토콜별 의미론이 다르므로, 처리 속도보다 애플리케이션의 SQL 방언에 맞는 쪽을 선택하는 것이 좋습니다.
> - **PGWire (`:5433`)**: PostgreSQL 의미론. Go(`pgx`, `lib/pq`), Node.js, Python, Java, Rust 등 성숙한 드라이버와 `psql`, DBeaver, DbGate를 사용합니다.
> - **TDS (`:1433`)**: T-SQL / SQL Server 의미론. VS Code SQL Server (`mssql`) 확장, DBeaver, Beekeeper Studio, DbGate, .NET `SqlClient`, SSMS(Windows)를 사용합니다.
>
> **둘 중 하나를 자유롭게 선택할 수 있는 신규 연동 상황이라면 `PGWire (:5433)`를 권장합니다.** 프리페어드 슬롯 직결 경로와 바이너리 프로토콜 덕분에 네트워크 TPC-C(`tpcc-client`, WiredTiger) 기준으로도 PGWire가 TDS 대비 약 40% 높은 처리량(`360,000+ tpmC` vs `255,000+ tpmC`)을 제공하며, PGWire에서도 T-SQL 저장 프로시저(`EXEC ...`)를 그대로 호출할 수 있습니다. 기존 SQL Server 앱·VS Code `mssql`·SSMS·`.NET SqlClient` 호환이 목적일 때는 `TDS (:1433)`를 사용하세요([doc/BENCHMARK.ko.md](doc/BENCHMARK.ko.md) 참고).

### 2.2. 엔터프라이즈 T-SQL 절차적 런타임
- **저장 프로시저, 함수 및 트리거**:
  `CREATE PROCEDURE`, 스칼라 및 테이블 반환 함수(TVF), `AFTER` 및 `INSTEAD OF` 트리거를 지원합니다.
- **제어 흐름문 & 변수**:
  조건문(`IF...ELSE`), 반복문(`WHILE`), 예외 처리(`TRY...CATCH`), 로컬 변수(`@var`), 테이블 변수, 세션 변수, 커서(Cursor)를 폭넓게 지원합니다.
- **풍부한 SQL 확장 기능**:
  윈도우 함수(`ROW_NUMBER`, `RANK` 등), JSON 추출 함수, 외래키 및 CASCADE 연쇄 동작, `TRUNCATE TABLE`, `SELECT ... INTO`를 완벽 지원합니다.

### 2.3. 코어 엔진 & 쿼리 가상 머신
- **통합 VDBE 가상 머신 아키텍처**:
  단순 쿼리(`SELECT`, `INSERT`, `UPDATE`, `DELETE`)와 복잡한 저장 프로시저를 동일한 레지스터 기반 VDBE 가상 머신에서 통합 실행합니다. 쿼리 실행 계획 디스어셈블러(`EXPLAIN BYTECODE`)를 지원합니다.
- **프리페어드 스테이트먼트 바이트코드 캐싱**:
  파라미터화된 쿼리를 준비 단계에서 바이트코드로 직접 컴파일 및 캐싱하여, 반복 실행 시 쿼리 재파싱 오버헤드를 완전히 제거합니다.
- **이중 파서 아키텍처 및 자동 폴백**:
  - **초고속 경로**: 고빈도 쿼리를 위한 마이크로초 미만 지연의 자체 Pratt 파서
  - **전체 스펙 폴백**: 대괄호 이스케이프, 벤더 확장 옵션 등 복잡한 구문 인입 시 공식 Microsoft T-SQL 파서로 자동 폴백하여 완벽한 호환성을 보장
- **Volcano 관계형 파이프라인 & 메모리 거버너**:
  Hash Join, Index Scan, GroupBy 등 조합 가능한 반복자 파이프라인과 스트리밍 배치를 제공하며, 대용량 정렬 시 메모리 한도를 초과하면 외부 머지 소트로 안전하게 디스크에 스필합니다.
- **비용 기반 최적화기 (CBO)**:
  테이블 통계(카디널리티, 고유값 수, 히스토그램)와 다중 컬럼 확장 통계를 기반으로 다중 테이블 조인 순서를 최적화하여 가장 효율적인 실행 계획을 수립합니다.

### 2.4. 고성능 스토리지 & ACID 트랜잭션
- **이중 스토리지 백엔드**:
  - **In-Memory OCC 엔진**: 동시성 SkipList 인덱스와 낙관적 동시성 제어(OCC)를 기반으로 계좌 이체(TransferFunds SP) **285,000+ TPS**, 스토리지 커널 TPC-C **2,048,000+ tpmC**, T-SQL VDBE 런타임 **905,000~981,000+ tpmC**, 네트워크 유선(`PGWire`/`TDS`) **185,000~203,000+ tpmC** (0.00%~0.16% 초저 Abort율)을 처리합니다.
  - **WiredTiger MVCC 디스크 엔진**: 락프리 B+Tree 구조로 완전한 ACID 내구성을 보장하며 계좌 이체 **98,700+ TPS**, 스토리지 커널 TPC-C **1,850,000+ tpmC**, T-SQL VDBE 런타임 **869,000~925,000+ tpmC**, 네트워크 유선(`TDS`/`PGWire`) **255,000~360,000+ tpmC**을 안정적으로 처리합니다.
- **테이블 팽창 없는 무중단 MVCC**:
  다중 버전 업데이트 체인을 메모리에서 관리하여 최신 커밋 버전만 디스크에 기록하므로, 별도의 Vacuum 프로세스나 테이블 팽창(Bloat)으로 인한 성능 저하가 발생하지 않습니다.
- **비차단 스냅샷 격리 (Snapshot Isolation)**:
  읽기와 쓰기가 서로를 차단하지 않아, 장시간 소요되는 분석 쿼리나 백업 작업 중에도 온라인 트랜잭션 쓰기가 중단 없이 처리됩니다.
- **비차단 온라인 스냅샷 핫 백업**:
  활성 트랜잭션을 중단하지 않고 실시간 압축 백업 아카이브를 생성합니다. CLI, REST API, 웹 어드민에서 원클릭으로 지원됩니다.
- **고가용성 복제 (HA Replication)**:
  Primary 노드에서 복제본으로의 실시간 WAL 스트리밍 복제 및 무중단 장애 조치(Failover)를 지원합니다.

### 2.5. 웹 관리 스튜디오 & 개발자 환경
- **단일 독립 실행형 바이너리**:
  DB 엔진, 프로토콜 리스너, REST API, 웹 관리 도구가 단 하나의 정적 파일로 빌드되어 외부 런타임 의존성이 전혀 없습니다 (공식 지원 OS: macOS, Linux).
- **내장 웹 관리 스튜디오 (포트 8090)**:
  브라우저 대시보드(`/_/`), 테이블 스키마 탐색기, 데이터 그리드 편집기, SQL 쿼리 콘솔, 실시간 스트림 뷰어, 요청 활동 로그를 기본 제공합니다.
- **단일 바이너리 내장 SPA 웹 앱 호스팅 (`--app`)**:
  Nginx나 Caddy 없이 단일 HTML 파일 또는 Flat 정적 웹 에셋 폴더를 동일 포트(`:8090`)에서 직접 서비스하며, Same-Origin 환경에서 CORS 없이 DB API를 즉시 활용할 수 있습니다 ([가이드](doc/WEB_APP_HOSTING_GUIDE.ko.md)).
- **자동 생성 RESTful CRUD API**:
  테이블 생성 즉시 REST API 엔드포인트가 자동 활성화되며, 불리언 필터링, 정렬, 페이지네이션을 지원합니다.
- **JavaScript & TypeScript 클라이언트 SDK**:
  서버 바이너리에서 직접 제공하는 경량 SDK를 통해 브라우저, Node.js, Bun, Deno 등에서 간편하게 연동할 수 있습니다.
- **행 수준 보안 (RLS) & 자동화 도구**:
  사용자 인증 기반 데이터 접근 제어(RLS), 이벤트 웹훅, 크론 자동화 스케줄러, SMTP 이메일 발송 기능을 내장합니다.

### 2.7. 자가 치유형 6대 쌍대성(Duality) 교차 검증 체계 (`ARCH-DUALITY-CROSS-VERIFICATION-1`)
LionSQL은 외부 DB에 의존하는 오라클 문제를 완전히 극복하기 위해, 상반된 구현체 간의 차분을 전수 검증하는 6대 쌍대성(Duality) 자가 치유형 오라클 체계를 탑재하고 있습니다 ([명세서](doc/internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.ko.md)):
- **Scenario A (Dual-Wire 대칭성)**: PGWire(`:5433`)와 TDS(`:1433`) 와이어 프로토콜 간 10,706개 코어 SQLLogicTest 쿼리 바이트 단위 결과셋 100% 대칭 검증 (`pkg/slt/wire_duality_test.go`).
- **Scenario B (Dual-Storage 트윈 엔진)**: In-Memory OCC 엔진과 WiredTiger MVCC 디스크 B+Tree 엔진 간 21,412개 쿼리 트윈 실행 결과 일치율 100% 검증 (`pkg/slt/storage_duality_test.go`).
- **Scenario C (Dual-Parser 2-Tier 파서)**: 서브마이크로초 네이티브 Pratt 파서와 공식 ANTLR4 T-SQL 파서 간 64개 쿼리/프로시저 스위트 100% AST 파리티 검증 (`pkg/proc/parser_duality_test.go`).
- **Scenario D (T-SQL 프로시저 와이어 대칭성)**: 30개 핵심 저장 프로시저 스위트에 대한 TDS 네트워크 와이어 vs 인프로세스 실행 100% 정합성 검증 (`test/slt_proc/proc_wire_duality_test.go`).
- **Scenario E (프로토콜 내부 듀얼 경로 대칭성)**: PGWire Simple('Q') vs Extended('PBE') 경로 및 TDS SQL Batch vs RPC `sp_executesql` 경로 간 파라미터 바인딩 대칭성 검증 (`pkg/slt/dualpath_duality_test.go`).
- **Scenario F (PlanCache 뮤테이션 안전성)**: 콜드 컴파일(Cold)과 핫 플랜 캐시(Hot) 재실행 간의 실행 결과 일치 및 0 데이터 레이스(Zero Cache Mutation) 검증 (`pkg/slt/plancache_duality_test.go`).

---

## 3. 빠른 시작 가이드 (Quick Start Guide)

### 3.0. 사전 빌드 패키지 설치 (Debian/Ubuntu `.deb` & macOS Homebrew)

- **Debian / Ubuntu (GitHub Releases `.deb`)**:
  ```bash
  curl -LO https://github.com/MaroShim/LionSQL/releases/download/v0.98.0/lionsql_0.98.0_amd64.deb
  sudo dpkg -i lionsql_0.98.0_amd64.deb
  sudo systemctl enable --now lionsql
  ```
- **macOS / Linux (Homebrew Tap)**:
  ```bash
  brew install MaroShim/tap/lionsql
  brew services start lionsql
  ```
  *(저장소 내 [`Formula/lionsql.rb`](Formula/lionsql.rb)로 직접 설치할 수도 있습니다: `brew install --formula ./Formula/lionsql.rb`)*

### 3.1. 소스코드 빌드

#### 사전 요구 사항
- **지원 운영체제 (OS)**: **macOS**, **Linux** (공식 지원), **Windows** (단독 바이너리 빌드 지원)
- Go 1.26 이상 (Go 1.26+)
- (WiredTiger 백엔드 사용 시 선택 사항) `wiredtiger` 개발 헤더 및 라이브러리:
  - macOS: `brew install wiredtiger`
  - Linux (Ubuntu/Debian): `sudo apt-get install libwiredtiger-dev`

#### 빌드 커맨드

```bash
# WiredTiger 스토리지를 지원하는 프로덕션 단일 바이너리 빌드 (macOS / Linux)
go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql

# 순수 Go 인메모리 엔진 전용 단일 바이너리 빌드 (Cgo 의존성 제로, 어디서나 실행 가능)
go build -buildvcs=false -o bin/lionsql ./cmd/lionsql

# Windows 독립 바이너리 빌드 (WiredTiger 포함, MinGW/Windows Cgo + wiredtiger.dll 필요)
CGO_ENABLED=1 GOOS=windows GOARCH=amd64 go build -tags wiredtiger -buildvcs=false -o bin/lionsql.exe ./cmd/lionsql
```

### 3.2. 서버 기동

```bash
# 기본 설정(포트 5433, 1433, 8090)으로 포그라운드 기동 ('data' 디렉터리 자동 생성)
./bin/lionsql

# 또는 순수 Go 인메모리 엔진으로 기동 (Cgo 라이브러리 불필요)
./bin/lionsql -engine=memory

# 또는 실시간 로깅 지원 백그라운드 데몬으로 기동
./bin/lionsql start -dev

# 데몬 상태 확인, 재기동 또는 정상 종료
./bin/lionsql status
./bin/lionsql restart -dev
./bin/lionsql stop
```

### 3. 도커(Docker)로 실행

GitHub Container Registry에서 공식 멀티 아키텍처 컨테이너(`linux/amd64`, `linux/arm64`)를 즉시 실행할 수 있습니다:

```bash
docker run -d \
  --name lionsql \
  -p 5433:5433 \
  -p 1433:1433 \
  -p 8090:8090 \
  -e LIONSQL_ADMIN_PASS="YourSecurePassword123!" \
  -v lionsql_data:/data \
  ghcr.io/maroshim/lionsql:latest
```

서버 기동 시 콘솔에 접속 엔드포인트 정보가 출력됩니다:

```text
--------------------------------------------------------------------------------
 LionSQL - Single binary High-Concurrency OLTP Database Server with T-SQL & Stored Procedure (v0.98.0)
 (built: 2026-11-30 07:30:00 KST, commit: cce29b5, go1.26 darwin/arm64) [tags: wiredtiger]
--------------------------------------------------------------------------------
 [Configuration]  Zero-Config (Built-in Defaults)
 [Web Dashboard]  http://127.0.0.1:8090/_/
 [HTTP API]       http://127.0.0.1:8090/api/health
 [CDC Stream]     http://127.0.0.1:8090/api/cdc/stream (NDJSON / SSE)
 [Superuser Auth] admin@lionsql.local (JWT Auth: false)
 [Supported GUI]  DBeaver / Beekeeper Studio / DbGate / VS Code (mssql) / SSMS
 [Postgres Wire]  psql -h 127.0.0.1 -p 5433 (PostgreSQL v3 protocol, psql / pgx)
 [TDS / MSSQL]    sqlcmd -S 127.0.0.1,1433 (TDS 7.x/8.0 protocol, sqlcmd / SSMS)
 [Data Directory] data
 [Storage Engine] Disk: wiredtiger | Memory: compact
 [Session Pooler] Max Workers: 32, Max Idle Sessions: 64 (No PgBouncer required)
 [Memory Governor] max_memory: 2867MB (Go runtime GC soft limit)
                   work_mem:   64MB (External Merge Sort & HashJoin guard)
 [Replication]    Role: PRIMARY, Node: node-1 (HistoryCap: 10000)
--------------------------------------------------------------------------------
Press Ctrl+C to stop server
```

### 3.3. 웹 스튜디오 접속

웹 브라우저를 열고 다음 주소로 이동합니다:
```text
http://127.0.0.1:8090/_/
```
웹 스튜디오를 통해 테이블 스키마 시각적 조회, 실시간 쿼리 실행, 저장 프로시저 디스어셈블리 검증, 원클릭 데이터베이스 백업/복원을 즉각 수행할 수 있습니다. 자세한 사용법은 [웹 스튜디오 사용 설명서](doc/WEB_STUDIO_GUIDE.ko.md)를 참고하십시오.

---

## 4. 클라이언트 도구 접속 방법 (Client Connectivity)

### `psql` (PostgreSQL 공식 클라이언트) 접속

LionSQL은 PostgreSQL Wire Protocol v3(포트 `:5433`)를 기본 내장하고 있으므로, macOS 및 Linux 환경에서 별도의 Microsoft SQL Server 도구(`sqlcmd`, SSMS)를 설치하지 않아도 기존에 설치된 표준 `psql` CLI로 즉시 접속할 수 있습니다:

```bash
# 기본 접속 파라미터 지정 방식
psql -h 127.0.0.1 -p 5433 -U admin -d postgres

# 또는 단일 Connection URI 방식
psql "postgres://admin@127.0.0.1:5433/postgres?sslmode=disable"
```

> [!TIP]
> **단일 통합 슈퍼셋 지원**: LionSQL은 단일 융합 방언 슈퍼셋으로 동작합니다. `psql` 세션 안에서도 PostgreSQL 문법(`LIMIT`, `ILIKE`, `::type`, `->>`)뿐만 아니라 SQL Server 문법(`TOP`, `ISNULL()`, `@세션변수`, T-SQL 저장 프로시저 호출)을 아무런 제약 없이 혼용할 수 있습니다. 자세한 내용은 [단일 통합 슈퍼셋 SQL 가이드](doc/UNIFIED_SQL_SUPERSET_GUIDE.ko.md)를 참고하십시오.

```sql
-- 1. psql 기본 메타 커맨드로 테이블 및 스키마 검사
\dt
\d accounts

-- 2. 서브-밀리초 쿼리 실행 시간 측정 활성화
\timing

-- 3. 통합 슈퍼셋 쿼리 실행 (Postgres LIMIT과 SQL Server TOP 혼용 가능)
SELECT * FROM accounts LIMIT 5;
SELECT TOP 5 id, balance FROM accounts ORDER BY balance DESC;

-- 4. 대소문자 무시 검색 (ILIKE) 및 JSON 화살표 연산자 (->>)
SELECT id, username FROM users WHERE email ILIKE '%@gmail.com';
SELECT id, profile->>'role' AS role FROM users WHERE profile->>'role' = 'admin';

-- 5. 실행 계획 및 세션 쿼리 메모리 예산 설정
EXPLAIN ANALYZE SELECT * FROM accounts WHERE balance > 600 ORDER BY balance DESC;
SET work_mem = '128MB';
SHOW work_mem;
```

### `sqlcmd` (Microsoft SQL Server 클라이언트) 접속

```bash
sqlcmd -S 127.0.0.1,1433 -U admin -d master
```

```sql
-- T-SQL 저장 프로시저 호출
EXEC TransferFunds @from = 1, @to = 2, @amount = 100;
GO
```

### `psql \copy`를 통한 대용량 스트리밍 복사

```bash
-- CSV 파일로 초고속 데이터 내보내기 (Export)
psql -h 127.0.0.1 -p 5433 -d postgres -c "\copy accounts to 'accounts.csv' with (format csv, header)"

-- CSV 파일에서 초고속 데이터 가져오기 (Import)
psql -h 127.0.0.1 -p 5433 -d postgres -c "\copy accounts from 'accounts.csv' with (format csv, header)"
```

---

## 5. 프로그래밍 언어 및 ORM 연동 가이드

### Go (`pgx` / `database/sql`)

```go
package main

import (
	"database/sql"
	"fmt"
	"log"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func main() {
	dsn := "postgres://admin:1234567890@127.0.0.1:5433/postgres?sslmode=disable"
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	rows, err := db.Query("SELECT id, holder, balance FROM accounts")
	if err != nil {
		log.Fatal(err)
	}
	defer rows.Close()

	for rows.Next() {
		var id int
		var holder string
		var balance int
		if err := rows.Scan(&id, &holder, &balance); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Account: %d | %s | %d\n", id, holder, balance)
	}
}
```

### JavaScript / TypeScript (공식 범용 SDK)

```javascript
import LionSQL from './sdk/lionsql.js';

const client = new LionSQL('http://127.0.0.1:8090', { auth: 'YOUR_API_KEY' });

// 1. 선언적 필터링 및 정렬을 통한 레코드 조회
const res = await client.collection('accounts').getList(1, 20, {
  filter: 'balance > 500',
  sort: '-balance'
});
console.log(res.items);

// 2. 실시간 SSE 데이터 변경 스트림 구독
const unsubscribe = client.collection('accounts').subscribe((event) => {
  console.log('Account mutated:', event.action, event.record);
});

// 3. T-SQL 저장 프로시저 호출
await client.exec('TransferFunds', { from: 1, to: 2, amount: 50 });
```

### Python (`psycopg2` / `SQLAlchemy`)

```python
import psycopg2

conn = psycopg2.connect(
    host="127.0.0.1",
    port=5433,
    user="admin",
    password="",
    dbname="lionsql"
)

with conn.cursor() as cur:
    cur.execute("SELECT holder, balance FROM accounts WHERE balance > %s", (500,))
    for row in cur.fetchall():
        print(f"Holder: {row[0]}, Balance: {row[1]}")

conn.close()
```

### Node.js (`pg` / `Prisma`)

```javascript
const { Client } = require('pg');

const client = new Client({
  host: '127.0.0.1',
  port: 5433,
  user: 'admin',
  database: 'lionsql',
});

async function run() {
  await client.connect();
  const res = await client.query('SELECT * FROM accounts');
  console.log(res.rows);
  await client.end();
}

run();
```

---

## 6. CLI 및 운영 레퍼런스 (CLI Reference)

### 서버 구동 옵션 플래그

| 플래그 | 기본값 | 설명 |
|---|---|---|
| `-http` | `127.0.0.1:8090` | HTTP 서비스 및 내장 Web Studio 바인딩 주소 |
| `-pg` | `127.0.0.1:5433` | PostgreSQL 와이어 프로토콜 리스닝 주소 |
| `-tds` | `127.0.0.1:1433` | Microsoft SQL Server TDS 프로토콜 리스닝 주소 |
| `-dir` | `data` | 데이터베이스 파일 저장 디렉터리 경로 |
| `-engine` | `wiredtiger` | 스토리지 엔진 백엔드 선택 (`wiredtiger` 또는 `memory`) |
| `-ephemeral` | `false` | 인메모리 엔진의 디스크 WAL/AOF 영속성 비활성화 (순수 RAM 모드) |
| `-replica-of` | `""` | WAL을 스트리밍받을 Primary 노드 URL (읽기 전용 복제본 모드) |
| `-node-id` | `"node-1"` | 복제 추적을 위한 고유 클러스터 노드 식별자 |
| `-work-mem` | `64MB` | 연산자 단위 디스크 스필 기준 메모리 상한선 |
| `-max-workers` | `NumCPU * 4` | 최대 동시 쿼리 실행 워커 스레드 수 |
| `-max-idle-sessions` | `64` | 풀에 유지할 최대 유휴 스토리지 세션 수 |
| `-auth` | `true` | 보호된 REST 엔드포인트에 대한 JWT 인증 강제 여부 |
| `-seed` | `false` | 기동 시 데모 계좌 데이터 및 `TransferFunds` 프로시저 시드 생성 |

### 통합 CLI 및 백그라운드 데몬 제어

LionSQL은 일급 라이프사이클 서브커맨드를 지원하는 현대적 통합 CLI를 제공합니다:

```bash
# 기본 포그라운드 서버 실행 (기본 동작 - 인자 없음)
./bin/lionsql                   # ./data 디렉터리를 사용하여 즉시 서버 실행
./bin/lionsql serve -dir=./data # 명시적 서버 실행 서브커맨드

# 오프라인 단건 / 배치 SQL 실행 (데몬 정지 상태에서 로컬 데이터 직접 접근)
./bin/lionsql sql "SELECT 1;"      # 단건 SQL 쿼리 실행
./bin/lionsql sql -f script.sql    # SQL 배치 스크립트 실행

# 백그라운드 데몬 관리
./bin/lionsql start -dev        # 백그라운드 데몬 기동 (lionsql.pid 및 lionsql.log 자동 생성)
./bin/lionsql status            # 데몬 구동 상태 및 PID 확인
./bin/lionsql restart -dev      # 데몬 무중단 재기동
./bin/lionsql stop              # 데몬 정상 종료 (Graceful Shutdown)

# 운영 및 진단 서브커맨드
./bin/lionsql version           # 엔진 버전 및 빌드 태그 확인
./bin/lionsql doctor            # 환경, 네트워크 포트, 디렉터리 권한 사전 진단
./bin/lionsql init-config       # 기본 lionsql.json 설정 템플릿 생성
./bin/lionsql sql "SELECT 1"    # 오프라인 단건 쿼리 실행 (데몬 정지 상태)
./bin/lionsql get [key]         # 실행 중인 인스턴스의 런타임 설정 파라미터 조회
./bin/lionsql set <key> <val>   # 실행 중인 인스턴스의 설정 동적 변경 (sudo 스타일 암호 인증)
```

### 오프라인 SQL 실행기 (`lionsql sql`)

데몬이 정지된 상태에서 단일 바이너리만으로 로컬 데이터 디렉터리에 직접 인라인 쿼리나 스크립트 파일(`-f`)을 실행할 수 있습니다. 실행 중인 데몬(`lionsql.pid`)이 감지되면 데이터 손상 방지를 위해 즉시 차단되며, 실행 중인 서버에 접속할 때는 `psql -h 127.0.0.1 -p 5433 -U admin -d lionsql`, `sqlcmd`, 또는 Web Studio(`http://127.0.0.1:8090/_/`)를 사용합니다.

| 옵션 / 플래그 | 별칭 (Aliases) | 기본값 | 설명 |
| :--- | :--- | :--- | :--- |
| `"<sql>"` | - | `""` | 인라인 SQL/T-SQL 문장을 헤드리스로 즉시 실행하고 표 형식으로 결과 출력 |
| `-f <path>` | `--file` | `""` | 지정된 `.sql` 배치 스크립트 파일을 읽어 실행 |
| `-dir <path>` | `-data`, `-data-dir` | `data` | 대상 데이터베이스 데이터 디렉터리 경로 |
| `-engine <type>` | `--engine` | `wiredtiger` | 스토리지 엔진 백엔드 선택 (`wiredtiger` 또는 `memory`) |
| `-disk <type>` | `--disk` | 플랫폼 기본값 | 디스크 영속성 포맷 지정 (`wiredtiger` 또는 `compact`) |
| `-memory <mode>` | `--memory` | `compact` | 인메모리 튜플 레이아웃 모드 (`compact` 권장) |

```bash
# 1. 오프라인 단건 쿼리 실행
./bin/lionsql sql "SELECT 1 + 1 AS result, @@VERSION AS version;"
./bin/lionsql sql -dir=./data "CREATE TABLE items (id INT PRIMARY KEY, name VARCHAR(50)); INSERT INTO items VALUES (1, 'LionSQL'); SELECT * FROM items;"

# 2. SQL 스크립트 파일 일괄 실행
./bin/lionsql sql -dir=./data -f ./migrations/init_schema.sql
```

### 스키마 마이그레이션 CLI (`lionsql migrate`)

```bash
# 새로운 타임스탬프 마이그레이션 파일 쌍 생성 (.up.sql / .down.sql)
./bin/lionsql migrate new create_users_table

# 대기 중인 모든 마이그레이션 원자적 적용
./bin/lionsql migrate up -data=./data

# 가장 최근 마이그레이션 1단계 롤백
./bin/lionsql migrate down -steps=1 -data=./data

# 마이그레이션 배포 상태 테이블 조회
./bin/lionsql migrate status -data=./data
```

### 백업 및 복원 작업

```bash
# 지정된 아카이브 파일로 오프라인/CLI 스냅샷 핫 백업 수행
./bin/lionsql backup -dir=data -target=/backups/lionsql-snapshot.tar.gz

# 아카이브로부터 데이터베이스 복원
./bin/lionsql restore -dir=data -source=/backups/lionsql-snapshot.tar.gz

# 서버 기동 중 curl 명령어를 통한 온라인 라이브 백업 스트림 다운로드
curl -OJ http://127.0.0.1:8090/api/backup

# 전체 데이터베이스 스키마 SQL DDL 추출 (오프라인 CLI / 온라인 HTTP API)
./bin/lionsql schema schema.sql -dir=data
curl -s http://127.0.0.1:8090/api/schema -o schema.sql

# HTTP POST multipart 업로드를 통한 온라인 라이브 복원
curl -X POST -F "backup=@/backups/lionsql-snapshot.tar.gz" http://127.0.0.1:8090/api/restore
```

---

## 7. HTTP REST API 엔드포인트 요약

LionSQL은 `:8090` 포트를 통해 완전한 RESTful API를 제공합니다:

| HTTP 메서드 | 엔드포인트 | 설명 |
|---|---|---|
| `GET` | `/api/health` | 서비스 헬스체크 및 버전 확인 |
| `GET` | `/api/pool/stats` | 실시간 워커 풀 및 커넥션 풀러 지표 조회 |
| `GET` | `/api/realtime` | Server-Sent Events (SSE) 실시간 데이터 변경 스트림 |
| `POST` | `/api/sql` | SQL/T-SQL 구문 직접 실행 (`{"sql": "..."}`) |
| `GET` | `/api/tables` | 전체 테이블 및 스키마 목록 조회 |
| `POST` | `/api/tables` | 신규 테이블 생성 |
| `GET` | `/api/tables/{name}/records` | 페이지네이션, 정렬, 검색 조건을 통한 레코드 목록 조회 |
| `POST` | `/api/tables/{name}/records` | 신규 레코드 삽입 |
| `PATCH` | `/api/tables/{name}/records/{pk}` | 기본키 기반 레코드 수정 |
| `DELETE` | `/api/tables/{name}/records/{pk}` | 기본키 기반 레코드 삭제 |
| `GET` | `/api/procs` | 등록된 전체 저장 프로시저 목록 조회 |
| `POST` | `/api/procs` | 신규 저장 프로시저 등록 |
| `POST` | `/api/procs/{name}/exec` | JSON 파라미터를 통한 저장 프로시저 실행 |
| `GET` | `/api/backup` | 실시간 `.tar.gz` 스냅샷 핫 백업 다운로드 스트리밍 |
| `POST` | `/api/backup` | 서버 로컬 경로에 백업 파일 생성 (`{"target": "path"}`) |
| `POST` | `/api/restore` | 아카이브 파일 경로 또는 업로드를 통한 복원 |
| `GET` | `/api/replication/status` | 노드 복제 역할, LSN, 지연 시간, 복제본 목록 조회 |
| `GET` | `/api/replication/stream` | 연결된 복제본으로 청크 분할된 WAL 프레임 스트리밍 |
| `POST` | `/api/replication/ack` | 복제본 하트비트 보고 및 재생 완료 LSN 동기화 |
| `POST` | `/api/replication/promote` | 복제본을 활성 Primary 노드로 승격 |
| `POST` | `/api/replication/demote` | Primary 노드를 신규 Primary 하위의 복제본으로 강등 |

---

## 8. 기술 문서 전체 모음 (Documentation Suite)

LionSQL은 아키텍처 청사진, 내부 엔진 구현 명세서, 사용자 가이드를 포괄하는 방대한 기술 문서 스위트를 제공합니다:

### [기술 문서 전체 색인 디렉터리 (doc/README.ko.md)](doc/README.ko.md)
LionSQL의 모든 내부 문서, 아키텍처 결정 기록(ADR), 프로토콜 명세서에 대한 주제별 통합 색인입니다.

### [공식 오픈소스 앱 연동 가이드 디렉터리 (guide/README.ko.md)](guide/README.ko.md)
10대 실전 서비스(`Gitea`, `Grafana`, `Metabase`, `Vaultwarden`, `Casdoor`, `Umami`, `Apache Answer`, `Woodpecker CI`, `Vikunja`, `IOTA-SDK ERP`) 무수정 구축 및 운영 가이드 모음입니다.

### 아키텍처 및 핵심 엔진 명세서
- **[초기 설계 결정 및 아키텍처 철학](doc/FOUNDATIONAL_DESIGN_DECISIONS.md)**: WiredTiger MVCC, Go 언어 선택, T-SQL VDBE 가상 머신, PGWire 호환성, Antigravity AI 협업 방법론의 기술적 배경.
- **[Zero-Allocation 메모리 아키텍처](doc/internal/ZERO_ALLOCATION_ARCHITECTURE.md)**: 20k~218k+ TPS를 견인하는 무할당 버퍼 풀링, TDS 프레임 풀링, CGO 커서 재사용, 가상 카탈로그 인터셉터 최적화.
- **[시스템 아키텍처 종합 명세서](doc/ARCHITECTURE.md)**: Volcano 실행기, 이중 파서 디커플링, 이중 스토리지 백엔드 종합 설계.
- **[아키텍처 결정 기록 (ADR)](doc/ADR.md)**: 프로젝트의 22대 핵심 아키텍처 결정 기록 (ADR-001 ~ ADR-022).
- **[VDBE 바이트코드 가상 머신 내부 구조](doc/internal/VDBE.md)**: 레지스터 할당, ISA 명령어 셋, 절차적 런타임 실행 메커니즘.
- **[스토리지 엔진 내부 구조 (WiredTiger & Memory OCC)](doc/internal/STORAGE.md)**: 락프리 B+Tree, 해저드 포인터, OCC 검증, AOF 로그 압축.
- **[비용 기반 최적화기 (CBO) & Volcano 파이프라인](doc/internal/CBO_VOLCANO.md)**: 균등 깊이 히스토그램, 비용 모델, 외부 머지 소트.
- **[다중 와이어 프로토콜 내부 구조](doc/internal/WIRE_PROTOCOLS.md)**: PostgreSQL v3, TDS 7.x/8.0 바이너리 프레이밍 및 고루틴 커넥션 풀러.
- **[4계층 아키텍처적 이중성의 자가 정답지화 및 6대 쌍대성 교차 검증 공식 명세서](doc/internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.ko.md)** ([English](doc/internal/DUALITY_DRIVEN_CROSS_VERIFICATION_SPEC.md)): Dual-Wire, Dual-Storage, Dual-Parser, T-SQL Wire, Protocol Dual-Path, PlanCache Mutation Safety 6대 전수 검증 하네스.
- **[가상 시스템 카탈로그 및 데이터 딕셔너리](doc/DATA_DICTIONARY.md)**: 시스템 뷰(`sys.*`, `information_schema.*`), 데이터 타입, 클라이언트 도구 인터셉터.
- **[고가용성 및 재해 복구 아키텍처](doc/HIGH_AVAILABILITY.md)**: 1-Writer 다중 리더 WAL 스트리밍, 장애 조치(Failover) 및 복구 SLA.

### BaaS 및 개발자 API
- **[공식 Web SDK 및 HTML 임베딩 가이드](doc/WEB_SDK.md)**: 웹 브라우저, Node.js, Bun, Deno 환경을 위한 무의존성 범용 SDK 가이드.
- **[자동 생성 RESTful CRUD API](doc/REST_API_RECORDS_GUIDE.md)**: 풍부한 불리언 필터 표현식을 지원하는 `/api/tables/:table/records` 명세.
- **[웹훅 및 행 수준 보안 (RLS)](doc/WEBHOOKS_AND_RLS.md)**: 비차단 웹훅 디스패처, HMAC 서명, 선언적 `@auth` 보안 규칙.
- **[크론 잡 스케줄러 및 SMTP 메일러](doc/CRON_AND_MAILER.md)**: 5필드 크론 자동화 및 HTML 이메일 발송 엔진.
- **[HTTP REST API 및 실시간 SSE 명세서](doc/REST_API_REFERENCE.md)**: OpenAPI 스타일의 전체 엔드포인트 명세 및 SSE 예제.

### 운영 및 사용자 가이드
- **[공식 사용자 매뉴얼](doc/USER_MANUAL.ko.md)**: 설치, 기동, 클라이언트 연동, 개발 및 운영 전 과정을 안내하는 공식 사용자 매뉴얼.
- **[공식 레퍼런스 매뉴얼](doc/REFERENCE_MANUAL.ko.md)**: CLI 플래그, 설정 파일, SQL 문법, 함수, API 전체를 총망라한 레퍼런스 매뉴얼.
- **[선언적 스키마 마이그레이션 CLI 가이드](doc/SCHEMA_MIGRATION_GUIDE.md)**: `lionsql migrate` 명령어, 버전 관리 규약, CI/CD 및 쿠버네티스 패턴.
- **[엔터프라이즈 인증 SPI 및 디렉터리 연동](doc/ENTERPRISE_AUTHENTICATION_SPI.md)**: `AuthProvider` SPI, LDAP/Active Directory 연동, 경계 보안 아키텍처.
- **[불변 감사 로그 아키텍처 및 구현 계획](notes/archive/IMMUTABLE_AUDIT_LOG_PLAN.md)**: PCI-DSS v4.0, SOC 2 Type II 대응 SHA-256 해시 체이닝 감사 로그.
- **[T-SQL 및 SQL 구문 레퍼런스 가이드](doc/TSQL_REFERENCE.md)**: 프로시저, 함수, 트리거, 제어 흐름문 전체 언어 레퍼런스.
- **[클라이언트 도구 연동 가이드](doc/CLIENT_TOOL_INTEGRATION.md)**: VS Code (`mssql`), DBeaver, Beekeeper, DbGate, SSMS, JDBC, ODBC 연동 가이드.
- **[성능 튜닝 및 벤치마크 가이드](doc/BENCHMARK.md)**: 고동시성 뱅킹 벤치마크, TPS 측정치, 메모리 튜닝 가이드.
- **[데이터 임포트 및 마이그레이션 가이드](doc/DATA_IMPORT_AND_MIGRATION.md)**: PostgreSQL, Microsoft SQL Server, SQLite, MySQL로부터의 데이터 이전 절차.
- **[보안 정책 및 위협 모델](doc/SECURITY.md)**: RBAC 접근 제어, SQL 인젝션 방어, 취약점 대응 정책.
- **[프로덕션 운영 및 배포 런북](doc/OPERATIONS.md)**: Systemd 서비스 등록, Docker 배포, 고가용성 복제 운용.
- **[모니터링 및 메트릭 가이드](doc/METRICS.md)**: Prometheus 시계열 메트릭, 슬로우 쿼리 추적, Grafana 대시보드 연동.
- **[문제 해결 및 에러 진단 FAQ](doc/TROUBLESHOOTING.md)**: 포트 충돌, 직렬화 충돌, 성능 지연 튜닝.
- **[엔지니어링 로드맵 (ROADMAP.md)](ROADMAP.md)**: 단일 노드 OLTP부터 Always On HA 및 HTAP 분리 분석까지의 마일스톤.
- **[엔지니어링 백로그 (TASKS.md)](TASKS.md)**: `./bin/sprint` SQLite 백로그와 동기화되는 활성 과제 레지스터.
- **[변경 이력 (CHANGELOG.md)](CHANGELOG.md)**: Keep a Changelog 표준을 준수하는 버전별 릴리스 노트.

---

## 9. 엔지니어링 품질 및 3단계 검증 파이프라인

LionSQL은 모든 코드 변경, 리팩토링, 기능 추가 시 엄격한 **3단계 검증 파이프라인 (Build ➔ Test ➔ Commit)**을 강제합니다:

1. **컴파일 무결성 검증 (Build)**:
   ```bash
   go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql && \
   go build -tags wiredtiger -buildvcs=false -o bin/bench ./cmd/bench && \
   go build -tags wiredtiger -buildvcs=false -o bin/tpcc-runtime ./cmd/tpcc_runtime
   ```
2. **결정론적 데이터 레이스 무결성 검증 (Test)**:
   ```bash
   go test -tags wiredtiger -count=1 -v -race ./...
   ```
   모든 패키지에서 100% PASS를 달성해야 하며, **데이터 레이스(Data Race)가 0건**이어야 합니다.

   - **확장 통합 스모크 테스트 (Extended Smoke Test)**:
     [`notes/TEST_VERIFICATION_REPORT.ko.md`](notes/reports/TEST_VERIFICATION_REPORT.ko.md)의 13대 핵심 아키텍처 도메인을 약 3초 만에 일괄 자동 검증합니다 ([`scripts/README.md`](scripts/README.md) 참조):
     ```bash
     # 1. 기본 실행 (In-Memory OCC 초고속 검증)
     ./scripts/verify_report.sh

     # 2. WiredTiger B+Tree 영속 엔진 기반 전체 검증
     ./scripts/verify_report.sh --engine=wiredtiger
     ```

   - **SQLLogicTest (SLT) 107개 풀세트 (551,217 쿼리) 블랙박스 정합성 오라클 검증 (100% PASS)**:
     SQLite 공식 대규모 스위트(`select1~5.test`), 표준 명세(`evidence/*`), B-Tree 인덱스 경로(`index/*`), 난수 대수식/집계(`random/*`) 및 LionSQL 정선 엣지 케이스를 원클릭으로 일괄 검증합니다 (상세 실측 보고서: [검증 보고서](notes/reports/SLT_FULL_SUITE_100_PERCENT_REPORT.ko.md), [운영 가이드](doc/SQLLOGICTEST_GUIDE.ko.md), [Babelfish T-SQL 통합 보고서](notes/reports/BABELFISH_INTEGRATION_REPORT.ko.md)):
     ```bash
     # 1. 1.0 GA 공식 풀세트 다운로드 (온디맨드 캐싱)
     ./scripts/fetch_slt.sh

     # 2. 8코어 병렬 초고속 검증 (107개 파일, 551,217 쿼리 47.2초 완주)
     ./bin/sqllogictest -dir test/slt -parallel 8

     # 3. 절차형(T-SQL/Babelfish) 스위트 검증 (1,289개 스위트 100% PASS)
     go test -tags wiredtiger -v -race ./test/slt_proc/...
     ```
3. **커밋 무결성 규약 (Commit)**:
   - Conventional Commits 형식 준수 (`feat`, `fix`, `docs`, `refactor`, `test`, `perf`, `chore`).
   - 모든 코드, 로그, 주석, 문서, 커밋 메시지에서 장식용 이모지를 엄격히 배제하고 엔지니어링 톤을 유지합니다.

---

## 호환성 경계 및 의도적 차이 (v1.0 기준)

- **영구 Spec-Out (아키텍처 원칙상 제외)**:
  - 프로세스 내 물리적 다중 DB 스토리지 분리 (단일 커널 기반 논리 3-tier 복합키 `__db_<db>_<schema>_<table>` 지원)
  - 2PC 분산 트랜잭션 및 멀티 마스터 샤딩 (1-Writer Multi-Reader WAL 복제만 지원)
  - `READ UNCOMMITTED` 더티 리드 및 전통적 2PL 공유 읽기 락 (Non-Blocking Read Committed / Snapshot Isolation)
  - 양방향 스크롤 커서 (`FETCH PRIOR`/`FIRST`/`LAST`/`ABSOLUTE`/`RELATIVE`, `FORWARD_ONLY`만 지원)
- **Post-1.0 로드맵 이관 (`v1.1+`)**:
  - **SQL 및 스키마**: 다국어 Collation / Locale 확장 (`notes/COLLATION_AND_LOCALE_PLAN.ko.md`), Cross-DB `FOREIGN KEY`, TVP(`CREATE TYPE ... AS TABLE`), 멀티-스테이트먼트 TVF, `AT TIME ZONE`, `PARSE`/`TRY_PARSE`
  - **보안 및 인증**: PGWire `SCRAM-SHA-256` 인증 (v1.0은 PBKDF2-HMAC-SHA-256 4,096회 해시 및 기존 `salt:sha256` 로그인 시 자동 업그레이드 지원, 외부 노출 시 TLS 사용 권장), Webhook 아웃바운드 SSRF 차단 및 `AllowPrivateNetworks` 설정 (`pkg/api/webhook.go`), 관리자 파일 경로 기준 디렉토리 제한 (`validateAdminFilePath`, `pkg/api/handlers_admin.go`), URL 쿼리 토큰 허용 범위 축소, TDS 미인증 `default:` 패킷 응답 제한
  - **카탈로그 및 격리**: `pkg/catalog` 글로벌 prefix 키의 DB/스키마 스코프 맵 이관 (`pkg/catalog/catalog.go`, `synonym.go`), 내부 물리 테이블명(`__db_*`) 직접 쿼리 차단
  - **방어적 엣지 케이스**: `EncodeIndexKeyPart`의 `\x00`/빈 문자열/`TypeDate`/`TypeUUID` 정규화, `proc.PlanCache` `PutByName` 상한, `parseCTEs`/ANTLR `GetText()`/`sqlutil` 세부 엣지 케이스
- **의도적 SQL Server 내장 함수 차이 (`146/158`, `92.41%`, 계산 버그 0건)**:
  - `ROUND(...)`: 수학적 값은 동일하며 SQL Server의 입력 `NUMERIC` scale 패딩(`123.4600`, `3.0`) 대신 PG 방식의 후행 `0` 제거 형식(`123.46`, `3`)을 반환합니다. 고정 자릿수가 필요하면 `CAST(ROUND(...) AS DECIMAL(p, s))`를 명시합니다.
  - `DATALENGTH(N'...')`: UTF-16LE(`4`) 대신 내부 UTF-8 바이트 길이(`N'한글'` -> `6`)를 반환합니다.
  - `SQRT(-1)`, `ASIN(2)`, `ACOS(-2)`: `NaN` 대신 Windows SQL Server 공식 문서와 동일한 `Msg 3623` 오류를 발생시킵니다.
  - `GREATEST` / `LEAST`는 SQL Server 2022+ 및 PG16 표준으로 지원하며, `COALESCE(NULL, NULL)`은 PG/표준 SQL 호환을 위해 `NULL`을 반환합니다.
- 전체 매트릭스: [doc/TSQL_COMPATIBILITY_MATRIX.ko.md](doc/TSQL_COMPATIBILITY_MATRIX.ko.md)

---

## 10. 라이선스 및 저작권 (License & Third-Party Notices)

### 오픈 소스 라이선스
LionSQL은 **GNU General Public License v3 (GPL-3.0-or-later)** 하에 배포되는 자유 오픈 소스 소프트웨어입니다. 전문은 [LICENSE](LICENSE) 파일을 참조하십시오.

### 서드파티 소프트웨어 저작권 고지 (Third-Party Software & Copyright Attribution)
LionSQL은 다음 오픈 소스 소프트웨어를 통합하거나 동적 링크하여 사용하며, 해당 라이선스를 철저히 준수합니다:
- **WiredTiger Storage Engine**:
  - Copyright (c) MongoDB, Inc.
  - Copyright (c) Keith Bostic and Michael Cahill.
  - 라이선스: **GNU General Public License (GPLv2 또는 GPLv3)**.
  - `-tags wiredtiger` 플래그로 빌드된 LionSQL 바이너리는 `libwiredtiger`에 링크되며 GPL 카피레프트 조건이 적용됩니다.
