# LionSQL 2026년 연말 회고: 107일간의 진화 기록 (`notes/LIONSQL_2026_YEAR_IN_REVIEW.ko.md`)

> - **최초 작성일**: 2026-12-31
> - **최종 갱신일**: 2026-12-31
> - **English Version**: [`LIONSQL_2026_YEAR_IN_REVIEW.md`](LIONSQL_2026_YEAR_IN_REVIEW.md)
> - **대상 기간**: `2026-09-15` (첫 커밋 `07da6152`) ~ `2026-12-31` (`a7df029b`, 107일)
> - **릴리스 범위**: `v0.1` ~ **`v0.99.2`** (총 **43개 태그**, **2,484 커밋**)

---

## 1. 한눈에 보는 2026년 지표

| 항목 | 수치 |
| :--- | :--- |
| **개발 기간** | 107일 (`2026-09-15` ~ `2026-12-31`) |
| **누적 커밋 수** | **2,484** 커밋 (일평균 약 `23.2`건) |
| **릴리스/태그 수** | **43개** (최신 정식 릴리스 `v0.99.2`) |
| **Go 프로덕션 코드** | **334파일 / 210,849줄** (ANTLR4 생성 코드 제외) |
| **Go 테스트 코드** | **990파일 / 197,998줄** (프로덕션 대비 `0.94 : 1`) |
| **ANTLR4 생성 코드** | 9파일 / 267,508줄 (`pkg/proc/parser/antlr/`) |
| **UI / 스크립트** | `pkg/ui/` 6,907줄 / `scripts/` 5,933줄 |
| **`go.mod` 직접 의존성** | **5개** (`antlr4-go/antlr/v4`, `pgx/v5`, `lib/pq`, `go-mssqldb`, `msgpack/v5`) |
| **문서화 현황** | `guide/` 21쌍(100%), `doc/` 루트 100% 영문/국문 쌍 완료 |

### 월별 커밋 추이

```mermaid
xychart-beta
    title "LionSQL Monthly Commits (2026-09 to 2026-12)"
    x-axis ["2026-09", "2026-10", "2026-11", "2026-12"]
    y-axis "Commits" 0 --> 1200
    bar [146, 644, 1049, 645]
```

| 월 | 커밋 수 | 핵심 테마 |
| :--- | ---: | :--- |
| **2026-09** | 146 | 탄생(`SqlTiger`), T-SQL 실행기·저장 프로시저·VDBE TPC-C, 복합 인덱스·세이브포인트 |
| **2026-10** | 644 | **`LionSQL` 리브랜딩**, 단일 바이너리 통합, PGWire/TDS 듀얼 프로토콜, Web Studio, `v0.90.0-beta` |
| **2026-11** | 1,049 | `v0.90.0` ~ `v0.95.0`, WiredTiger 4계층 봉인, SQLLogicTest 완주, 카오스·퍼징 체계 구축 |
| **2026-12** | 645 | `v0.96.0` ~ `v0.99.2`, 3-tier 논리 DB, PBKDF2 전환, 17개 실사용 앱 Gate 7, 4도메인 적대적 감사 |

---

## 2. 월별 발전 타임라인

### 2026년 9월: 탄생과 코어 프로토타입 (`146` 커밋)
- **`2026-09-15`**: 첫 커밋 `07da6152` (`feat: initial high-concurrency OLTP server with stored procedures`). 초기 이름은 `SqlTiger`(`8c49880e`)였고, 첫날에는 T-SQL → JavaScript 트랜스파일러(`6448fc4f`)를 실험하기도 했다.
- **`2026-09-30`**: 복합 인덱스 다중 컬럼 접두사 스캔(`0ccde8c2`), `SELECT DISTINCT`(`66045137`), `RELEASE SAVEPOINT` 및 다중 트랜잭션 세이브포인트 롤백(`d53a54e4`), 독립형 T-SQL VDBE 바이트코드 TPC-C 벤치마크(`e7fc8797`)가 자리 잡았다.

### 2026년 10월: `LionSQL` 정체성 확립과 듀얼 와이어 프로토콜 (`644` 커밋)
- **`2026-10-15`**: 프로젝트 브랜딩이 `SQLion`에서 **`LionSQL`**로 확정(`71aa6e9a`). 선언적 스키마 마이그레이션 엔진과 `lionsql` CLI(`c8eb3ca9`)가 추가되었다.
- **`2026-10-19`**: 서버와 CLI를 단일 `lionsql` 바이너리로 통합(`1ac70b5c`), 보안 기본값·CORS·gzip·보안 헤더와 Web Studio UI를 정비(`48777573`). 같은 날 `v0.3.0` ~ `v0.9.0`, `v0.21.0` ~ `v0.24.0` 태그를 거치며 초기 베타 궤도에 진입.
- **`2026-10-25` ~ `2026-10-30`**: `v0.90.0-beta0` ~ `beta4` 릴리스. Gitea/XORM 실전 연동을 통해 "인간이 쓴 SQL"과 "ORM이 기계적으로 생성하는 SQL" 사이의 거대한 간극을 처음 마주하고 사후 분석 보고서([`ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.ko.md`](reports/ORM_SQL_COMPATIBILITY_AND_TEST_BLIND_SPOTS_POSTMORTEM.ko.md))를 남겼다.
- **`2026-10-31`**: PGWire Prepared Statement를 VDBE 트랜잭션에 직결(`8511c52a`, `PERF-PGWIRE-PREP-TX`)하고 32/100/200 워커 확장성 벤치마크를 기록했다.

### 2026년 11월: 폭발적 고도화와 검증 게이트의 제도화 (`1,049` 커밋)
- 한 달 동안 가장 많은 **1,049건**의 커밋이 쌓이며 매주 정식 마이너 릴리스를 출하했다:
  - `v0.90.0` (`11-03`) → `v0.90.1` (`11-04`) → `v0.91.0` (`11-06`) → `v0.92.0` (`11-09`) → `v0.93.0` (`11-16`) → `v0.94.0` (`11-23`) → `v0.95.0` (`11-30`)
- **WiredTiger `transaction_sync` 96% 폭락 사고 및 4계층 영구 봉인**: `method=none`이어도 전역 직렬화 락이 걸려 146k TPS가 4.8k TPS로 떨어지던 원인을 규명하고, 런타임 패닉·단위 불변식 테스트·성능 게이트·아키텍처 헌법(`Invariant 10`)의 4계층으로 영구 차단했다([`WIREDTIGER_TRANSACTION_SYNC_POSTMORTEM.ko.md`](reports/WIREDTIGER_TRANSACTION_SYNC_POSTMORTEM.ko.md)).
- **Spec-Out 26대 결정(Negative Knowledge) 명문화**: PL/pgSQL 중복 인터프리터, XML DML, 2PC, DuckDB 직접 임베딩, `USING GIN` 등 만들지 않을 것들을 문서로 고정([`SPEC_OUT_DECISIONS.ko.md`](../doc/SPEC_OUT_DECISIONS.ko.md)).
- **기계적 방어망 확립**: `select1`~`select5` 및 확장 SQLLogicTest, `release.sh` 릴리즈 게이트, 1,152 시나리오 카오스 장애 주입(`eb867e91`), 스펙 퍼징(`b1c0d195`)을 구축했다([`TRUST_THE_GATES_NOT_INTUITION_AI_ERA_ENGINEERING.ko.md`](articles/TRUST_THE_GATES_NOT_INTUITION_AI_ERA_ENGINEERING.ko.md)).

### 2026년 12월: `v0.99.2` 안정화, 실사용 앱 17종, 그리고 `v1.0.0-rc0` 직전 (`645` 커밋)
- 릴리스 행진: `v0.96.0` (`12-07`) → `v0.97.0` (`12-14`) → `v0.98.0` (`12-21`) → `v0.99.0` (`12-27`) → `v0.99.1` (`12-27`) → **`v0.99.2` (`12-30`)**.
- **PostgreSQL 16 실측 비교 및 `pgbench -s 10` 가속**: 100만 행 대용량 분석/집계 3개 패턴과 단건 PK `UPDATE`에서 PG 16.16을 상회하는 결과를 기록([`PG16_BENCHMARK_COMPARISON.ko.md`](../doc/PG16_BENCHMARK_COMPARISON.ko.md)).
- **핵심 보안·정합성 정비**:
  - 3-tier 논리 DB(`__db_<db>_<schema>_<table>`) 일관성 완결, WiredTiger FK write skew 샤드 참조 락, `ALTER TABLE` 롤백 메타데이터 복원(`v0.99.1`).
  - `salt:sha256` → Go 표준 라이브러리 `crypto/pbkdf2`(`PBKDF2-HMAC-SHA-256`, 4,096회) 전환 및 로그인 시 자동 업그레이드(`1bf66ab5`, `c879eb5b`).
  - 적대적 리뷰 Critical 9건 및 Wave 2~4 High/Medium 수정(`83d2ef69` 등).
- **Gate 7(17개 실사용 오픈소스 앱 병렬 검증기) 탄생 (`4460afee`)**: Grafana, Metabase, Redmine, Gitea, Plane, Directus, GoCD, Woodpecker, Vaultwarden, Casdoor, n8n, Outline, Wiki.js, Umami, Vikunja, Docmost, DuckDB를 약 2분 30초 만에 병렬 구동해 **17/17 PASS** 달성.
- **2026-12-31 연말 마무리**:
  - `r/golang` 피드백(`RENAME COLUMN` 연산 생성기 누락)을 즉시 반영해 `cmd/speckit_oracle`을 확장했고, 그 첫 실행에서 PGWire `BIGINT` → `INT4` 바이너리 래핑 버그(`245d05f2`, `6aec219b`)를 잡아 수정.
  - 이어 4개 도메인 병렬 적대적 감사를 돌려 `wtTx.closed` 레이스, `RollbackTo` 조기 종료, `evictAllCursors` 락 순서 역전, RBAC 스키마/브래킷 정규화 우회, `subFrame.logs` 풀 앨리어싱 등 실제 버그를 5개 커밋(`320b4d5b` ~ `4358dca4`)으로 일괄 정리.
  - `doc/` 루트 핵심 문서 11종 + `notes/` 대표 아티클·포스트모텀 3종의 영문판(`*.md`) 완성 및 `doc/README.md` 색인 동기화(`39cadb0b`, `a7df029b`).

---

## 3. 겉보기엔 비슷해 보였지만, 안에서 완전히 바뀐 것들

초기부터 LionSQL의 목표(단일 바이너리, T-SQL 저장 프로시저 + PG/TDS 듀얼 프로토콜, 고동시성 OLTP)는 명확했다. 그래서 밖에서 보면 9월이나 12월이나 똑같이 "쿼리를 받아 실행하는 DB 서버"처럼 보였다. 하지만 내부에서는 **엔진의 뼈대가 통째로 여러 번 교체**되었다.

### 3.1 정규식(`regex`) 및 문맥 무시 `strings.*` SQL 파싱 퇴출
- 초기 DML·쿼리 라우팅 곳곳에 있던 정규식과 단순 `strings.Index`/`Split`/`Trim` 휴리스틱을 걷어내고, **결정론적 토크나이저(`pkg/sqlutil`, `proc.Lexer`)와 2-Tier AST 파서(Pratt + ANTLR4 fallback)**로 전면 전환했다.
- 대표 전환점:
  - `a781853b` (`2026-10-21`): `reDml` 정규식 제거 → 토큰 기반 DML 파서 (`ARCH-DML-1`)
  - `ba92c3b5` (`2026-10-24`): 레거시 정규식 스캔 삭제 및 2계층 쿼리 실행 통합 (`KISS-5`, `REV-ENG-008`)
  - `8fa5764e` (`2026-10-24`): 잔여 문자열 분리/키워드 스캔을 `pkg/sqlutil`로 일원화 (`ARCH-LEX-2`)
- 결과적으로 `'('`, `'--'`, `'$5'`(PBKDF2 해시) 같은 리터럴/주석 오염과 괄호 조기 절단을 구조적으로 차단(`Invariant 7`, `Invariant 12`)했다.

### 3.2 통합 트랜잭션 매니저(`pkg/tx`) 및 트랜잭셔널 DDL·세이브포인트
- 초기의 단순 실행기별 트랜잭션 처리를 통합해 **`pkg/tx` 트랜잭션 매니저 + Shadow Catalog + DDL 롤백 액션/세이브포인트 스택**으로 재편했다.
- WiredTiger에서는 `ALTER TABLE` / `DROP COLUMN` 시 **원시 행 바이트 스냅샷(`undoLog`) 보존 + 메타데이터 전용 복원(`RestoreTableSchemaInTx`)**, **`WTTx.spWrittenTables` 세이브포인트별 스냅샷/복원**(`5aa5a0f0`), 그리고 1024-샤드 FK 참조 락까지 구축해 DDL과 DML이 섞인 중첩 세이브포인트 롤백도 무결하게 동작하게 만들었다.

### 3.3 시맨틱 Validator / Gatekeeper 도입
- 파싱만 통과하면 바로 실행기로 내려보내던 구조에서 벗어나, **`ValidateDMLStatementAST` / `type_validator` 계층**을 도입했다(`2854b037`, `1bdffc78`).
- 존재하지 않는 컬럼, 잘못된 `DELETE JOIN`, 타입/정밀도 오버플로우(Msg 8115 / Error 220), 말포밍 튜플 등을 실행 전에 Fail-Closed로 차단한다.

### 3.4 물리 포맷·인덱스 구조의 단일 표준화
- **단일 정규 V2 바이너리 튜플 코덱 (`Invariant 13`)**: 4바이트 정렬 헤더(`0x02`), 레거시 V1 폴백 제거, 컬럼 상한 `1,024` / 인라인 `8,060B` / 논리 행 `16MB`, Row-Threshold `DROP COLUMN`(`< 10,000`행 허용 / `>= 10,000`행 Copy-and-Switch 유도).
- **테이블당 단일 멀티플렉싱 보조 인덱스 B-Tree (`Invariant 15`)**: 인덱스마다 파일을 만들던 구조를 `_idx_<Table>.wt` 1개 파일 + `<lower(IndexName)>\x00` 접두사로 통합해 `EBUSY`와 파일 폭증을 없앴다.

### 3.5 정적 분석·오라클 무변조·이중 실행의 제도화
- **전 레포 `nilerr` / `errcheck` CI 게이트 강제** (`50f427e7`): "에러를 조용히 삼키는 코드"를 구조적으로 머지 불가 상태로 전환.
- **Zero-Tampering Oracle Pre-commit 훅**: `test/slt/`, `test/slt_proc/`, `test/corpora/`의 읽기 전용 불변성을 매 커밋 자동 검사.
- **2-Tier 실행 엔진 정리**: `VDBE 바이트코드 VM`과 `Volcano CBO 파이프라인`의 책임을 분리하고, `sync.Pool` 레지스터 재활용과 Zero-Alloc 와이어 인코딩, 레거시 대비 바이트 단위 패리티 검증을 도입.

### 3.6 `USE <dbname>` 처리의 진화: 단일 DB에서 논리 3계층(`Model B`)까지
- 초기에는 프로세스당 단일 기본 데이터베이스 구조에서 `USE <dbname>` 구문이 에러를 내거나 단순 무시되었고, 이후에는 SSMS·DBeaver·마이그레이션 스크립트 호환을 위해 **`USE`를 허용하며 TDS `0xE3 ENVCHANGE` 토큰과 세션 컨텍스트(`DB_NAME()`, `CURRENT_DATABASE()`)만 맞추는 관용적 가상 `USE`** 단계로 발전했다.
- 하지만 실사용 앱이 늘어나면서 "같은 테이블명(`Users`, `Sessions`)이 서로 다른 논리 DB에 공존해야 하는 문제"가 드러났고, 프로세스 내 물리적 다중 DB 분리(2PC·락 경합·메모리 파편화 유발) 대신 **`Model B` 논리 3계층 복합 키(`db.schema.table` → `__db_<db>_<schema>_<table>`)**로 정착했다.
- 결과적으로 `CREATE DATABASE` / `DROP DATABASE` / `USE <dbname>`과 3단 식별자 DDL·DML·뷰·시스템 카탈로그(`sys.views`, `sys.objects`, `sp_tables`, `information_schema`)가 하나의 스토리지 커널 위에서 격리되면서도, 서로 다른 논리 DB 간 조인(`SELECT ... FROM DB1.dbo.A JOIN DB2.dbo.B`)은 네트워크/2PC 없이 로컬에서 그대로 실행된다(`Invariant 2`, `ARCH-LOGICAL-NAMESPACE-1`).

---

## 4. 2026년 말 기준 검증 스냅샷 (`v0.99.2` + `4358dca4`)

| Gate | 검증 항목 | 결과 |
| :--- | :--- | :--- |
| **Gate 1** | Auth / Spec Defects / E2E (`-race`) | **PASS** |
| **Gate 2** | 13개 도메인 통합 스모크 (`verify_report.sh`, `memory` & `wiredtiger`) | **13/13 PASS** (양쪽 엔진) |
| **Gate 3** | `sqllogictest` / `slt_proc` / `spec_fuzz` | SLT **90/90** (`380,184` 쿼리, 0 불일치), `slt_proc` **837/1,304**, `spec_fuzz` `137,054` 쿼리 / 0 불일치 |
| **Gate 4** | `TestTxRigor_` / `crashtest` (`kill -9`) / `soaktest` | **PASS** (`memory` 3/3, `wiredtiger` 3/3, `soaktest` 0 errs) |
| **Gate 5** | `tpcc_runtime` (`2W / 10w / 5s / 0.00% abort`) / `ssb` | `memory` **~978k ~ 1.04M tpmC**, `wiredtiger` **~920k tpmC**, `ssb` `30.24ms` / `22.92ms` |
| **Gate 6** | 라이브 차등 퍼징 (PG16 / SQL Server) | PG16 **99.98%** (`val_mismatch=0`), SQL Server **100.00%** (`val_mismatch=0`) |
| **Gate 7** | 수정되지 않은 실사용 오픈소스 앱 17종 병렬 검증 | **17/17 PASS** (`150.3s`) |

---

## 5. 2026년을 관통한 3가지 교훈

1. **합성 테스트가 통과해도 실제 앱과 드라이버는 전혀 다른 곳을 친다.**
   - 38만 개의 SLT 쿼리와 퍼징을 통과한 뒤에도 Gitea, Grafana, Redmine, Metabase는 `RENAME COLUMN`, `UPDATE ... FROM`, `repository.*`, `::BIGINT` 폭 유실, `$5` 문자열 치환 같은 미묘한 결함을 계속 끌어냈다.
2. **AI 시대에는 코드 생성 속도보다 '기계적 방어망'의 밀도가 품질을 결정한다.**
   - `transaction_sync` 5차례 재삽입 사고, 바이트 단위 패리티 불일치, `nilerr` lint 차단, 4도메인 병렬 적대적 감사 모두 "사람이나 AI의 자신감"이 아니라 **자동화된 게이트와 회귀 테스트**가 시스템을 지켜냈다.
3. **무엇을 만들지 않을지(Spec-Out) 정해두어야 단일 바이너리가 살아남는다.**
   - 26대 영구 기각 결정과 5개 직접 의존성 규율 덕분에 107일 만에 21만 줄이 쌓이는 동안에도 프로젝트는 단일 실행 파일과 서브밀리초 OLTP라는 정체성을 잃지 않았다.

---

## 6. 다음 장: 2027년 `v1.0.0-rc0`를 향해

- **단기**: 디스크·인증·프로토콜 계약을 동결하는 **`v1.0.0-rc0`** 릴리스 및 정식 `v1.0.0`.
- **`v1.1+` 로드맵**: PGWire `SCRAM-SHA-256`, Webhook SSRF 차단, `validateAdminFilePath`, DB/스키마 스코프 카탈로그 맵, 대형 Go 파일 점진적 분할(CGo `wt_engine.go`는 신중 유지), 확장 T-SQL 함수(`AT TIME ZONE`, `PARSE`), Cross-DB FK(Stage 3).

9월 15일의 첫 커밋(`07da6152`)에서 12월 31일의 `a7df029b`까지, 107일 만에 실험용 프로토타입이 **17개의 실제 오픈소스 앱을 돌리는 단일 바이너리 OLTP 데이터베이스 엔진**으로 자라났다.
