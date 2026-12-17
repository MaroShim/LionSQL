# PostgreSQL / ORM 근본적 호환성 아키텍처 개선 계획

## 1. 배경 및 문제 인식
LionSQL은 다수의 오픈소스 애플리케이션(Outline, Plane, Docmost, n8n 등)을 실제 구동하며 PostgreSQL Wire Protocol(`:5433`) 호환성을 검증해 왔다. 그러나 기존 SQL Logic Test(`test/slt/`, `test/slt_proc/`) 및 단위 테스트를 통과한 상태에서도, 새로운 ORM(Sequelize, Django ORM, Kysely, TypeORM 등)을 사용하는 서비스를 붙일 때마다 **단일 건이 아닌 수십 건의 엔진 수정**이 반복되는 구조적 한계가 드러났다.

이 현상의 근본 원인은 다음 세 가지다.
1. **ORM 특화 SQL 패턴과의 괴리**: 실제 ORM은 사람이 직접 작성하지 않는 카탈로그 리플렉션, 단일 트랜잭션 내 DDL+DML 혼합, 방언 특화 구문 조합(`INSERT ... AS alias`, `ON CONFLICT`, `RETURNING`, 표현식 인덱스, 비인용 키워드 별칭 등)을 자동 생성한다.
2. **가상 카탈로그의 패턴 매칭 의존**: `pkg/catalog/virtual/pg.go` 및 `interceptor.go`가 ORM 쿼리 패턴별 개별 인터셉터/컬럼 패치에 의존하고 있어, 새 ORM이 다른 조인/필터/컬럼 조합을 조회할 때마다 즉시 누락이 발생한다.
3. **트랜잭션-DDL 교차 지점 및 핸드라이팅 파서 갭**: `tx.local` 상태와 인-트랜잭션 DDL의 상호작용, 그리고 핸드라이팅 PG 파서(`pkg/engine/dml_parser.go`, `pkg/proc/parser_ddl.go`, `pkg/proc/parser_dml.go`)의 문법 누락이 서비스 통합 시점에 뒤늦게 노출된다.

본 문서는 **n8n 통합 마무리 이후** 착수할 4대 근본 해결 과제의 설계와 실행 순서를 정의한다.

---

## 2. 4대 핵심 과제 요약

| 순위 | 과제 | 핵심 대상 | 기대 효과 |
| :---: | :--- | :--- | :--- |
| **Phase 1** | **ORM 대표군 통합 회귀 스위트 구축** | `pkg/engine/`, `pkg/wire/` | 새 앱 구동 전 ORM 공통 패턴(4대 축) 사전 차단 |
| **Phase 2** | **`pg_catalog` / `information_schema` 정규화** | `pkg/catalog/virtual/pg.go`, `interceptor.go` | 패턴별 하드코딩 제거, 임의 JOIN/WHERE 리플렉션 수용 |
| **Phase 3** | **PostgreSQL DML/DDL 파서 갭 일괄 정비** | `pkg/engine/dml_parser.go`, `pkg/proc/parser_*.go` | `INSERT ... AS alias`, `ON CONFLICT`, 키워드 별칭, 표현식 인덱스 체계화 |
| **Phase 4** | **트랜잭션 + DDL 교차 시맨틱 검증 강화** | `pkg/storage/memengine/tx.go`, `ddl_alter.go`, `pkg/engine/sqlexec_ddl.go` | 인-트랜잭션 DDL+DML, FK 캐스케이드, 동일 이름 재생성 안정성 보장 |

---

## 3. 단계별 상세 계획

### Phase 1: ORM/드라이버 대표군 기반 통합 회귀 스위트 구축
개별 애플리케이션 단위가 아니라 **ORM/쿼리 빌더가 공통으로 생성하는 SQL 패턴군**을 표준 테스트 매트릭스로 고정한다.
- **대상 패턴 4대 축**:
  1. **스키마 리플렉션(Introspection)**: TypeORM, Prisma, Sequelize, Kysely, Django, SQLAlchemy/Alembic 등이 초기 부팅 및 마이그레이션 시 실행하는 `pg_catalog` / `information_schema` 조합 쿼리.
  2. **단일 트랜잭션 내 DDL + DML 혼합**: `BEGIN` ➔ `CREATE/ALTER TABLE` ➔ `INSERT/UPDATE/SELECT` ➔ `DROP/RENAME` ➔ `COMMIT` 시퀀스.
  3. **DML 확장 절 조합**: `INSERT/UPDATE/DELETE ... RETURNING`, `ON CONFLICT DO NOTHING / DO UPDATE`, 테이블 별칭(`INSERT INTO tbl AS alias (...)`), `UPDATE ... FROM ... WHERE EXISTS (...)` 상관 서브쿼리.
  4. **인덱스/제약조건/트리거 조합**: `PRIMARY KEY USING INDEX`, `COALESCE(...)` 등 표현식 인덱스, CHECK/FK/PK 제약조건 동적 조회 및 삭제(`DROP CONSTRAINT`), `BEFORE/AFTER TRUNCATE` 트리거, `setval(..., NULL)`.
- **완료 기준**:
  - `pkg/engine/` 및 `pkg/wire/`에 ORM 패턴 매트릭스 전용 회귀 테스트 파일 추가 및 `go test -race ./...` 100% 통과.

---

### Phase 2: `pg_catalog` 및 `information_schema` 정규화
현재 `pkg/catalog/virtual/pg.go`와 `interceptor.go`에 분산된 ORM별 특수 인터셉터를 단계적으로 정리하고, **일반화된 가상 카탈로그 테이블 모델**로 수렴한다.
- **핵심 개선 항목**:
  1. **표준 카탈로그 스키마 보강**: `pg_class`, `pg_attribute`, `pg_constraint` (`p`, `u`, `f`, `c` 타입 일관 제공), `pg_index`, `pg_namespace`, `pg_type`, `information_schema.columns` (`table_catalog`, `table_schema`, `ordinal_position`, `udt_schema` 등), `information_schema.tables`의 필수 컬럼 완전성 확보.
  2. **필터/조인 누락 방지**: `ExtractEqualityFilterDeep` 등에서 `"t"."relname" = '...'` 같은 별칭 한정 조건이 누락되어 전체 행(188~215건 등)이 반환되던 문제를 정리하고, 실제 쿼리 엔진의 WHERE/JOIN 평가와 일관되게 연동.
  3. **패턴 인터셉터 축소**: ORM 특화 분기(`execTypeORMConstraintSelect` 등)를 점진적으로 공통 가상 테이블 스캔 경로로 통합해 유지보수 비용 제거 (`[RULE:RadicalKISS]`).
- **완료 기준**:
  - 주요 ORM의 리플렉션 쿼리가 별도 특수 인터셉터 없이 공통 가상 카탈로그 경로로 정확한 결과 집합을 반환.

---

### Phase 3: PostgreSQL DML/DDL 파서 갭(Gap) 체계적 정비
이슈 발생 시마다 단발성 조건문을 추가하는 대신, PostgreSQL 문법 기준으로 핸드라이팅 파서의 빈칸을 일괄 점검·정비한다 (`GEMINI.md` Invariant 7 및 Invariant 12 준수: 정규식 및 컨텍스트 맹목 `strings.*` 금지, `pkg/sqlutil` / 토큰 파서 사용).
- **핵심 개선 항목**:
  1. **DML 파서 (`pkg/engine/dml_parser.go`, `pkg/proc/parser_dml.go`)**:
     - `INSERT INTO <table> [AS <alias>] (<cols>) ...` 및 `RETURNING` / `ON CONFLICT` 내 테이블 별칭 참조 일관 지원.
     - 키워드 성격을 띤 비인용 별칭(`AS count`, `AS status`, `AS type` 등) 처리 정규화.
     - `UPDATE` / `DELETE` 내 상관 서브쿼리(`ReplaceCorrelatedTokens` 등)에서 `FROM`/`JOIN` 테이블명 충돌 방지.
  2. **DDL 파서 (`pkg/proc/parser_ddl.go`, `pkg/engine/sqlexec_ddl.go`)**:
     - `ADD CONSTRAINT ... PRIMARY KEY USING INDEX ...` 및 `DROP CONSTRAINT` 계열 구문 일관화.
     - 인덱스 키 목록 내 표현식(`COALESCE(...)`, 함수식, 정렬 방향) 파싱 지원 확대.
     - `CREATE TRIGGER ... BEFORE/AFTER TRUNCATE` 등 이벤트 목록 완전 지원.
- **완료 기준**:
  - 파서 계층의 신규/정비 구문별 단위 테스트 구비 및 `go test -race ./...` 통과.

---

### Phase 4: 트랜잭션 + DDL 교차 지점 시맨틱 안정화
`pkg/storage/memengine/tx.go`, `pkg/storage/memengine/ddl_alter.go`, `pkg/engine/sqlexec_ddl.go` 경계에서 발생하는 상태 불일치를 근본적으로 차단한다.
- **핵심 개선 항목**:
  1. **인-트랜잭션 로컬 버퍼(`tx.local`) 스키마 동기화**: 트랜잭션 내부에서 `ADD COLUMN`, `DROP COLUMN`, `ALTER COLUMN TYPE` 수행 후 이어지는 `Scan` / `Update` / `Delete`가 항상 최신 스키마로 로컬 행을 리매핑·패딩하도록 불변식 테스트 강화.
  2. **동일 트랜잭션 내 객체 생명주기**: `DROP TABLE` 직후 같은 이름으로 `CREATE TABLE` 또는 `ALTER TABLE RENAME TO`를 수행할 때 `ShadowCatalog` 툼스톤/언마크 상태가 꼬이지 않도록 상태 전이 규칙 명문화 및 검증.
  3. **제약조건 캐스케이드 정합성**: `DROP COLUMN` 시 동일 테이블의 자식 FK 제약조건 등 종속 메타데이터 정리 규칙을 PostgreSQL 시맨틱과 일치시킴.
- **완료 기준**:
  - 트랜잭션 + DDL 혼합 스트레스/경계 테스트에서 데이터 손상·스키마 불일치 0건 달성.

---

## 4. 진행 원칙 및 착수 시점
- **백로그 등록**: **Post-1.0 (`v1.10.0+`)** 과제([`FEAT-PG-ORM-COMPAT-ARCH-1`](../TASKS.md))로 등록됨.
  - Phase 1(`pkg/engine/orm_compat_matrix_test.go`) 및 Phase 4(`ShadowCatalog` 기반)는 부분 선행 구현되었으며, Phase 2(`pg_catalog`/`interceptor.go` 정규화)·Phase 3(PG DML/DDL 파서 갭 정비) 및 잔여 보강은 1.0 LTS 이후 점진적으로 진행한다.
- **검증 규율**: 각 Phase 완료 시 `[RULE:PipelineVerification]` 3단계(`go build`, `go test -race ./...`, Conventional Commits)를 준수한다.
