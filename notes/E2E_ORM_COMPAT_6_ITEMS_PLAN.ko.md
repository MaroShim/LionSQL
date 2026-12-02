# 실전 ORM · 서비스 E2E 발굴 결함 6건 TDD Red-Green 해결 플랜 (`E2E_ORM_COMPAT_6_ITEMS_PLAN.ko.md`)

> **작성 일자**: 2026-12-03  
> **대상 마일스톤**: `v1.0.0` (Pre-1.0 최종 호환성 마감)  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:PipelineVerification]`, `[RULE:ModularAbstraction]`, `[RULE:RadicalKISS]`

---

## 1. 개요 및 발굴 근거

2026-12-03 GORM(`gorm.io/gorm` v1.25.12) 공식 드라이버(Postgres / SQLServer) 통합 테스트와 실제 서비스(Gitea 1.22, Vikunja v2.7.1, Vaultwarden 1.37.4) 로그인 이후 CRUD E2E 및 `[QUERY-ERROR]` 로그 수집을 통해 아래 6건의 실전 호환성 결함을 확인하였다.

모든 항목은 **TDD Red(재현 테스트 작성 및 실패 확인) ➔ 원인 수정 ➔ Green(단위/레이스/실서비스 재검증 통과)** 순서로 해결한다.

---

## 2. 항목별 TDD Red-Green 실행 계획

### Item 1: GORM Postgres `HasTable` 실패 (`information_schema.tables` + `CURRENT_SCHEMA()`)
- **증상**: `db.AutoMigrate(&GormUser{})`로 테이블 생성에 성공했으나 직후 `db.Migrator().HasTable(&GormUser{})`가 `false`를 반환.
- **TDD Red**:
  - `pkg/wire` 또는 `pkg/engine`에 GORM Postgres `HasTable` 패턴(`SELECT count(*) FROM information_schema.tables WHERE table_schema = CURRENT_SCHEMA() AND table_name = $1 AND table_type = $2`) 재현 테스트 추가.
- **원인 점검 및 Green 수정**:
  - `information_schema.tables` 가상 카탈로그 필터/조인 및 `CURRENT_SCHEMA()` 함수 비교/`table_type = 'BASE TABLE'` 매칭 확인 후 수정.

### Item 2: GORM Postgres `bool` 컬럼 필터(`WHERE active = $1`) 0건 반환 결함
- **증상**: `db.Where("active = ?", true).Order("age ASC").Offset(1).Limit(2).Find(&page)`가 PostgreSQL 와이어에서는 `0`건 반환(동일 테스트가 SQLServer TDS에서는 통과).
- **TDD Red**:
  - `pkg/wire`에 `BOOL` 컬럼 + `PGWire` extended query 바인딩(`$1 = true`) + `ORDER BY / OFFSET / LIMIT` 결합 테스트 추가.
- **원인 점검 및 Green 수정**:
  - `pgx`가 전달하는 `bool` 파라미터 타입/값 디코딩(`'t'`/`'true'`/`true`) 또는 `VDBE`/`Volcano` 필터 비교 경로에서 `TypeBool` vs `TypeInt`/`TypeVarChar` 불일치 수정.

### Item 3: GORM SQLServer `OnConflictUpsert` (`MERGE`) 미반영 결함
- **증상**: GORM SQLServer 드라이버의 `Clauses(clause.OnConflict{...}).Create(&u)` 실행 시 에러 없이 통과했으나 기존 행(`Alice`, `30`)이 `AliceUpdated`, `31`로 갱신되지 않음.
- **TDD Red**:
  - GORM SQLServer가 생성하는 `MERGE INTO ... USING (...) ON ... WHEN MATCHED THEN UPDATE ... WHEN NOT MATCHED THEN INSERT ...` 쿼리를 TDS/엔진 테스트로 재현.
- **원인 점검 및 Green 수정**:
  - `MERGE` 문 파싱/실행 경로(`pkg/engine/sqlexec_dml.go` 등)에서 매칭 시 `UPDATE`가 누락되거나 조건 평가가 스킵되는 원인 수정.

### Item 4: GORM SQLServer `AutoMigrate` `nvarchar(max)` 유니크 인덱스 호환 점검
- **증상**: `gorm:"uniqueIndex"`가 붙은 `string` 필드를 GORM SQLServer가 `nvarchar(max)`로 생성하고 `CREATE UNIQUE INDEX`를 날려 `Msg 1946 (LOB/MAX type invalid for index key)`로 `AutoMigrate`가 중단됨.
- **TDD Red**:
  - `NVARCHAR(MAX)` 컬럼에 `CREATE UNIQUE INDEX` 요청 시의 동작 정책 검증 테스트 작성.
- **원인 점검 및 Green 수정**:
  - SQL Server 표준(900B/1700B 키 제한, `MAX` 타입 인덱싱 금지)과의 경계를 확인하고, GORM `size:255` vs 스키마/인덱스 정책(유니크 인덱스 키 제한 유지 여부 또는 안전한 처리 방안) 검토 및 문서화/보완.

### Item 5: Vikunja 회원가입 `500` (`uuid` `NOT NULL` 디폴트) 및 필터 크론 `WHERE` 문법 에러
- **증상**:
  1. `POST /api/v1/register` -> `500`: `column "uuid" violates not-null constraint: no default value provided (SQLSTATE 23502)`
  2. 백그라운드 크론 `[Add Task To Filter View Cron]` -> `syntax error in WHERE clause: expected next token to be ), got ) (")") at line 1:195 (SQLSTATE 42601)`
- **TDD Red**:
  - Vikunja 마이그레이션이 `users.uuid`를 생성/변경하는 DDL(`DEFAULT gen_random_uuid()` / `ALTER TABLE ... ADD COLUMN ... DEFAULT ...`) 및 크론 `SELECT ... WHERE ...` 쿼리 원문을 추출해 단위 테스트로 재현.
- **원인 점검 및 Green 수정**:
  - DDL `DEFAULT` 표현식(특히 `gen_random_uuid()` / `uuid_generate_v4()` 또는 `ALTER TABLE` 디폴트 보존)과 `INSERT` 시 디폴트 평가 경로 수정, 및 `WHERE` 절 AST 파서 괄호 처리 결함 수정.

### Item 6: Gitea 이슈 댓글 등록 `500` (`issue does not exist [id: 0, repo_id: 1, index: 1]`)
- **증상**: Gitea `Create Repo (201)` 및 `Create Issue (201, number=1)`는 성공했으나 `POST .../issues/1/comments` 시 `issue does not exist [id: 0, repo_id: 1, index: 1]` 500 에러 발생.
- **TDD Red**:
  - `gitea` 컨테이너 일반/슬로우 로그 또는 LionSQL 로그에서 댓글 등록 직전 XORM이 날리는 `issue` 조회 쿼리(`SELECT ... FROM "issue" WHERE ...`)를 캡처해 단위 테스트로 재현.
- **원인 점검 및 Green 수정**:
  - 이슈 조회 조건(`repo_id`, `index`, `is_pull` 등 `bool`/컬럼 바인딩 또는 `INSERT ... RETURNING id` 반환값) 불일치 수정.

---

## 3. 검증 및 완료 기준

1. 6개 항목 모두 **TDD Red 테스트** 작성 후 수정하여 **Green** 전환 (`go test -tags wiredtiger -race ./pkg/...`).
2. `gorm_probe` (Postgres 7/7 + SQLServer) 재실행 통과 확인.
3. `e2e-vikunja` 회원가입·프로젝트·태스크 CRUD 및 `e2e-gitea` 이슈·댓글 등록 `201` 통과, LionSQL `[QUERY-ERROR]` 0건 확인.
