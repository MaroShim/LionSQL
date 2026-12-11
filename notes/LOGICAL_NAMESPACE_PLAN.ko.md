# 논리 3단 계층 네임스페이스 단순 구현 및 점진 적용 계획

> **상태**: Planned (Post-1.0)
> **아키텍처 기준**: [`GEMINI.md`](../GEMINI.md) Invariant 2 (단일 커널 + 논리 3단 계층 `__db_<dbname>_<schema>_<tablename>`)
> **설계 원칙**: `[RULE:RadicalKISS]`, `[RULE:ModularAbstraction]`

---

## 1. 핵심 전략: 스토리지·VDBE·플래너 무수정 (Single Name Resolver)

논리 3단 계층 네임스페이스를 전체 코드베이스(~19만 줄)에 걸쳐 침습적으로 구현하지 않고, **스토리지 엔진(`memengine`, `wiredtiger`), VDBE VM, CBO 플래너는 단일 평면 테이블명 인터페이스를 그대로 유지**한 채 `Coordinator` 입구의 이름 변환 계층 하나만 추가해 구현 복잡도를 최소화한다.

### 1.1 리뷰를 통해 확인된 4가지 필수 가드레일
1. **`TableSchema.Name` 자체가 유일한 물리 복합 키여야 함**:
   - `storage.Engine`의 카탈로그 맵(`e.tables[name]`)과 WiredTiger Self-Healing(`wt_engine.go`, `PhysicalName` 복구 로직)은 모두 `TableSchema.Name`을 기본 식별자로 사용한다.
   - 따라서 비기본 DB/스키마 테이블은 `TableSchema.PhysicalName`만 바꾸는 것이 아니라 **`TableSchema.Name` 자체를 `__db_<db>_<schema>_<table>`로 저장**해야 스토리지 엔진 수정 없이 인덱스·FK·트랜잭션·WiredTiger 파일이 그대로 동작한다.
2. **기본 DB/스키마 100% 하위 호환(Zero-Migration)**:
   - 기본 DB(`""`, `"master"`, `"lionsql"`, `"postgres"`) + 기본 스키마(`""`, `"dbo"`, `"public"`)일 때는 기존 이름 그대로(`users` -> `users`) 유지한다.
   - 기존 데이터 디렉터리, SQLLogicTest(SLT), 회귀 테스트에 영향이 0이다.
3. **PlanCache / PreparedPlan 키에 `cs.Database` 포함 필수**:
   - `USE db1; SELECT * FROM users`와 `USE db2; SELECT * FROM users`가 동일한 SQL 문자열로 플랜 캐시/Prepared Plan에 충돌하지 않도록 캐시 키에 `cs.Database`를 반드시 포함한다 (Cross-DB Plan Poisoning 방지).
4. **와이어 프로토콜 접속 DB 동기화**:
   - PGWire `StartupMessage`의 `database` 파라미터와 TDS `Login7`의 `Database` 필드를 세션 생성 시 `cs.Database`에 동기화해 `USE <db>` 없이도 DB별 접속 격리가 동작하도록 한다.

---

## 2. 최소 변경 설계

### 2.1 `storage.TableSchema` 메타데이터 2필드 추가
`pkg/storage/engine.go`의 `TableSchema`에 논리 소속 정보를 추가한다:
```go
Database    string `json:"database,omitempty"`     // 논리 DB (빈 값이면 기본 DB)
Schema      string `json:"schema,omitempty"`       // 논리 스키마 (빈 값이면 기본 dbo/public)
DisplayName string `json:"display_name,omitempty"` // 사용자 표시용 논리 테이블명
```
- `SHOW TABLES`, `information_schema.tables`, `sys.tables`, `sp_tables`에서 문자열 접두사를 파싱하지 않고 **`tbl.Database == curDB` 비교 한 줄**로 DB별 카탈로그를 격리할 수 있다.

### 2.2 단일 변환 헬퍼 (`pkg/engine/namespace.go`)
`Coordinator`에 단일 진입점 헬퍼를 둔다:
```go
func resolveLogicalTable(cs *Session, rawIdent string) (db, schema, logicalName, storageName string)
```
- `rawIdent`가 3단(`db.schema.table`) 또는 2단(`schema.table`)이면 명시된 DB/스키마를 우선 사용하고, 1단(`table`)이면 `cs.Database`와 기본 스키마를 사용한다.
- `(db, schema)`가 기본값이면 `storageName = logicalName`, 그 외에는 `storageName = "__db_" + strings.ToLower(db) + "_" + strings.ToLower(schema) + "_" + strings.ToLower(logicalName)`를 반환한다.

---

## 3. 3단계 점진 적용 로드맵

### Stage 1: DB별 테이블 격리 및 PlanCache 분리 (최우선)
- `CREATE DATABASE` 시 영속 가상 DB 목록에 등록 (`DROP DATABASE` 시 소속 테이블 일괄 정리 또는 거부 정책 적용).
- `USE <db>`, PGWire `database`, TDS `Login7.Database` -> `cs.Database` 반영.
- `Coordinator`의 DDL(`CreateTable`, `DropTable`, `AlterTable`, `CreateIndex`) 및 DML/Scan 테이블 바인딩 입구에서 `resolveLogicalTable` 적용.
- `PlanCache` 키에 `cs.Database` 포함.
- **기대 효과**: `CREATE DATABASE test_1` 후 마이그레이션을 돌려도 기존 DB의 동일 테이블명과 충돌하지 않음.

### Stage 2: 시스템 카탈로그 및 메타데이터 뷰 격리
- `SHOW TABLES`, `information_schema.tables`, `information_schema.columns`, `sys.tables`, `sp_tables` / `sp_columns` 응답을 `cs.Database` 기준으로 필터링하고 `DisplayName`을 반환.

### Stage 3: Cross-DB 3-Tier Join (완료) 및 Cross-DB FK (Spec-Out)
- **Cross-DB `SELECT` / `JOIN` (Stage 1으로 사실상 해소)**: Stage 1의 `resolveLogicalTable(cs, rawIdent)`가 `db.schema.table` 3계층 분기를 처리하므로 `FROM db1.dbo.orders o JOIN db2.dbo.users u ON ...` 같은 Cross-DB 조회·조인은 단일 엔진 내에서 자연스럽게 동작한다.
- **Cross-DB `FOREIGN KEY` (Spec-Out)**: SQL Server(`Msg 1763: Cross-database foreign key references are not supported`)와 PostgreSQL 모두 서로 다른 데이터베이스 간 외래 키 참조를 지원하지 않는다. 논리 DB 격리 및 독립적인 `DROP DATABASE`/마이그레이션 수명주기를 유지하기 위해 Cross-DB FK는 표준 준수 차원에서 공식 **Spec-Out**으로 제외한다.

---

## Appendix. 참고 및 아카이브 문서

- **이전 물리 전환 방식 초안 (Spec-Out / 공식 폐기)**: [`notes/archive/IN_PROCESS_REBOOT_MULTI_DATABASE_PLAN.ko.md`](archive/IN_PROCESS_REBOOT_MULTI_DATABASE_PLAN.ko.md)
- **Model B 초기 전체 사양서**: [`notes/archive/LOGICAL_NAMESPACE_DATABASE_PREFIX_PLAN.ko.md`](archive/LOGICAL_NAMESPACE_DATABASE_PREFIX_PLAN.ko.md)
