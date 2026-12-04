# GroveERP & LionSQL 장기 포지셔닝 및 역할 분담 전략

> **작성일**: 2026-12-04  
> **문서 목적**: 5~10년 장기 관점에서 GroveERP와 LionSQL의 사업적·기술적 무게중심을 정의하고, PostgreSQL을 기본 DB로 채택할 때 LionSQL이 가져가야 할 명확한 역할과 호환성 경계선(Scope Boundary)을 명문화한다.

---

## 1. 핵심 전략 요약

1. **사업 및 제품의 무게중심은 `GroveERP`에 둔다.**
   - 범용 DB 시장은 신뢰 구축과 수익화에 긴 시간이 걸리는 반면, ERP 고객은 DB 종류 자체가 아니라 **업무 완결성, 도입 속도, 총소유비용(TCO) 절감**에 비용을 지불한다.
   - LionSQL은 단독 범용 DB로 시장을 정면 돌파하기보다, GroveERP의 경쟁력을 극대화하는 핵심 인프라 무기이자 특정 레거시 수요를 겨냥한 전문 엔진으로 포지셔닝한다.
2. **GroveERP의 기본(Default) 운영 DB는 `PostgreSQL`로 둔다.**
   - 기업 핵심 원장(회계·재고·세무)을 다루는 ERP 도입 시 고객사 IT·보안·감사 담당자의 신뢰 확보, 외부 BI/모니터링 생태계 연동, DBA/개발자 인력 수급 측면에서 PostgreSQL 기본 채택이 도입 장벽을 최소화한다.
3. **LionSQL은 PostgreSQL의 "무작정 대체재"가 아니라 명확한 2가지 포지션에 집중한다.**
   - **포지션 A**: GroveERP의 **"Zero-Install / 임베디드 / 엣지" 실행 엔진** (PGWire `:5433` 호환)
   - **포지션 B**: 독립 라인업 — **T-SQL / SQL Server 마이그레이션 엔진** (TDS `:1433` + VDBE VM)

---

## 2. LionSQL의 2대 핵심 포지션

### 포지션 A: GroveERP의 "Zero-Install / 임베디드 / 엣지" 모드

| 배포 시나리오 | 기본 DB | 선택 이유 |
|---|---|---|
| **중견·대기업 서버 / 클라우드 구축형** | **PostgreSQL** | 고객사의 기존 운영 표준, 검증된 백업/BI/DBA 생태계, 도입 리스크 최소화 |
| **소규모 사업장 / 공장·물류 엣지 / 데모·트라이얼 / 오프라인 패키지** | **LionSQL** (단일 바이너리) | 별도 DB 설치·튜닝·PgBouncer 없이 바이너리/컨테이너 하나로 ERP + DB + 웹 스튜디오 즉시 기동 |

- **단일 코드베이스 양립 (PGWire 호환 전략)**:
  - GroveERP 애플리케이션이 PostgreSQL 와이어 프로토콜(PGWire)을 통해 표준 SQL 계층으로만 통신하면, 코드 분기 없이 **운영 서버에서는 PostgreSQL**로, **무설치/임베디드/엣지 환경에서는 LionSQL**로 동일하게 동작할 수 있다.
  - PostgreSQL 16과의 지속적인 차분 테스트(Differential Fuzzing)는 이 이중 배포 모델의 정합성을 보증하는 핵심 검증 장치다.

### 포지션 B: 독립 라인업 — T-SQL / SQL Server 마이그레이션 엔진

- GroveERP와 별개로, 기존 Microsoft SQL Server의 T-SQL 저장 프로시저에 묶여 고가의 라이선스와 Windows 종속성을 벗어나지 못하는 레거시 시스템(ERP, MES, 사내 업무 시스템 등)이 존재한다.
- LionSQL의 **TDS 7.x/8.0 리스너(`:1433`)**, **2-Tier T-SQL 파서(Pratt + ANTLR4)**, **VDBE 바이트코드 VM**은 프로시저를 전면 재작성하지 않고 Linux/macOS/컨테이너 환경의 단일 바이너리로 이전(Drop-in Migration)할 수 있는 독자적 가치를 제공한다.

---

## 3. 5년 / 10년 중장기 비전과 수직 통합 시너지

- **5년 관점 (Zero-Ops TCO 파괴 & 실전 레퍼런스 축적)**
  - GroveERP는 PostgreSQL 기반 엔터프라이즈 구축과 LionSQL 기반 무설치 올인원 패키지를 동시에 제공하여 영업 커버리지를 넓힌다.
  - LionSQL은 GroveERP의 실제 ERP 워크로드(재고 선점 경합, 결산 배치, 동시 트랜잭션, PITR 복구)를 견뎌내며 프로덕션 신뢰성을 축적한다.
- **10년 관점 (수직 통합 기반의 자율형 / 로컬 퍼스트 플랫폼)**
  - 하드웨어 코어 수 증가에 맞춘 **Scale-Up First(단일 노드 고동시성 + 1-Writer Multi-Reader WAL 복제)** 아키텍처는 복잡한 분산 2PC 없이 대다수 중소·중견 ERP 워크로드를 처리할 수 있다.
  - 장기적으로 로컬/프라이빗 환경에서 AI 에이전트와 업무 자동화가 DB와 직접 결합할 때, 의존성 없이 즉시 기동 가능한 단일 바이너리 OLTP 엔진과 도메인 ERP의 수직 통합은 범용 DB 기반 경쟁 제품이 모방하기 어려운 구조적 해자가 된다.

---

## 4. 개발 리소스 보호를 위한 경계선 원칙 (SQL Scope Boundary)

PostgreSQL을 기본 DB로 채택할 경우 가장 경계해야 할 리스크는 **GroveERP가 PG 전용 확장 기능을 깊게 사용하면서 LionSQL이 끝없는 PG 클론 개발에 매몰되는 현상**이다. 이를 방지하기 위해 다음과 같이 경계선을 엄격히 유지한다.

### 4.1. GroveERP 공통 SQL 계층에서 허용하는 범위 (PG & LionSQL 100% 일치 목표)
- 표준 `SELECT`, `INNER/LEFT JOIN`, `CTE(WITH)`, 서브쿼리(`IN`, `NOT IN`, `EXISTS`, 스칼라 서브쿼리)
- 기본 집계(`COUNT`, `SUM`, `AVG`, `MIN`, `MAX`, `GROUP BY`, `HAVING`) 및 기본 윈도우 함수(`ROW_NUMBER`, `RANK`, `SUM OVER`)
- B-Tree 기본/유니크/복합 인덱스 및 단일 테이블/키 기반 기본 트랜잭션(`BEGIN` / `COMMIT` / `ROLLBACK`), 기본 `UPSERT` / Writable CTE

### 4.2. GroveERP 공통 SQL 계층에서 지양하는 PG 전용 기능 (LionSQL 복제 제외 대상)
1. **PG 확장 모듈 및 특수 인덱스**: `pg_trgm`, `ltree`, `PostGIS`, `pgvector`, `hstore`, `citext` 및 이를 요구하는 `GIN` / `GiST` / `SP-GiST` 인덱스
   - *대안*: 일반 B-Tree 인덱스 + 정규화 테이블 구조(예: Closure Table) 사용
2. **`PL/pgSQL` 저장 함수 및 트리거**: `DO $$ ... $$`, `LANGUAGE plpgsql`, `RETURNS TABLE` 등
   - *대안*: 비즈니스 로직은 Go 애플리케이션 계층에 집중 (LionSQL의 프로시저 VM은 T-SQL 레거시 호환에 집중)
3. **JSONB용 GIN 인덱스 및 `jsonb_path_query` (SQL/JSON Path 엔진)**: 기본 JSON/JSONB 연산자(`->`, `->>`, `@>`, `<@`, `?`, `?|`, `?&`)는 이미 지원하지만, `CREATE INDEX ... USING gin (col jsonb_path_ops)` 같은 역색인 엔진이나 `jsonb_path_query` / `jsonb_path_match` 전체 스펙까지 확장하는 것은 제외
   - *대안*: 핵심 트랜잭션 스키마는 관계형 컬럼으로 정규화하고, 부가 속성은 기본 JSONB 연산자(`->`, `->>`, `@>`, `?`, `?|`, `?&`) 범위 내에서 사용
4. **PG 전용 자료형·제약·세션 기능**:
   - 배열 타입(`INT[]`, `TEXT[]`) 및 `UNNEST` / 배열 연산자
   - Range 타입(`daterange`, `tsrange`) + `EXCLUDE USING gist`
   - `LISTEN / NOTIFY`, `pg_advisory_lock`
   - `ctid`, `xmin` 등 물리 튜플 시스템 컬럼 직접 참조 및 복잡한 `ON CONFLICT ... WHERE` 부분 인덱스 조합

---

## 5. 지속적 검증 원칙

- **정합성 검증**: PostgreSQL 16과 LionSQL PGWire 간의 대규모 랜덤 SQL 차분 테스트(Differential Fuzzing)를 상시 실행하여 공통 SQL 계층의 3-값 논리(`NULL`), 조인, 집계, 서브쿼리 동작 차이를 0건으로 유지한다.
- **동시성 및 내구성 검증**: `go test -race` 및 고동시성 경합(Writable CTE, `RowLockQueue`), 크래시 복구(`kill -9` + WAL/WiredTiger) 테스트를 통해 프로덕션 데이터 무결성을 보장한다.
