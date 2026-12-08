# 사후 테이블별 내구성(DURABILITY) 및 레코드 TTL(TTL_COLUMN) 튜닝 계획

> - **태스크 ID**: `FEAT-ALTER-TABLE-DURABILITY-TTL-1`
> - **대상 마일스톤**: `v0.97.0`
> - **작성일**: 2026-12-08

---

## 1. 배경 및 목적
LionSQL은 `CREATE TABLE ... WITH (DURABILITY = ..., TTL_COLUMN = ...)` 시점에 테이블별 3단계 내구성(`SYNC_ALWAYS`, `SYNC_EVERY_SEC`, `MEMORY_ONLY`, `SCHEMA_AND_DATA`, `SCHEMA_ONLY`)과 행 단위 자동 만료(`TTL_COLUMN`)를 지원한다([pkg/storage/engine.go](file:///Users/maro/Projects/SQLion/pkg/storage/engine.go)).

그러나 n8n, Outline, Docmost처럼 외부 앱의 ORM이 `CREATE TABLE`을 직접 실행하는 환경에서는 앱 소스 코드를 수정하지 않고 이 옵션을 사후에 적용할 수 없다. 본 계획은 `ALTER TABLE` 한 줄로 기존 테이블의 내구성과 TTL을 무중단·무수정 튜닝할 수 있도록 확장하는 것을 목표로 한다.

---

## 2. 구현 범위

### 2.1 DDL 파서 확장 (`pkg/proc/parser_ddl.go`, `pkg/ast/ast.go`)
- `AlterTableAction`에 다음 옵션 설정 액션 추가:
  - `ALTER TABLE <table> SET (DURABILITY = <mode>)`
  - `ALTER TABLE <table> SET (TTL_COLUMN = '<col>')` / `SET (TTL_COLUMN = NULL)` (TTL 해제)
  - 콤마로 묶은 복합 옵션 `SET (DURABILITY = ..., TTL_COLUMN = ...)` 지원
- 허용 `DURABILITY` 값 검증: `SYNC_ALWAYS`, `SYNC_EVERY_SEC`, `MEMORY_ONLY`, `SCHEMA_AND_DATA`, `SCHEMA_ONLY`

### 2.2 실행기 및 스토리지 메타데이터 반영 (`pkg/engine/sqlexec_ddl.go`)
- `s.engine.AlterTable(tableName, ...)` 내부에서:
  - `DURABILITY`: `sch.Durability` 갱신 (기존 `SCHEMA_ONLY` ↔ `SCHEMA_AND_DATA` 제약 정합성 검증 포함)
  - `TTL_COLUMN`: 해당 컬럼 존재 여부 및 `DATETIME`/`TIMESTAMP`/`DATE` 타입 검증 후 `sch.TTLColumn` 갱신 (`NULL`/빈 문자열이면 TTL 비활성화)
- WAL `OpAlterTable` 및 `catalog.json` 영속화를 통해 재기동 후에도 설정 유지

### 2.3 동적 만료 시각 `DEFAULT` 표현식 연동 확인
- 기존 테이블에 만료 컬럼이 없는 경우 운영자가 다음 두 줄로 사후 TTL을 활성화할 수 있도록 `ADD COLUMN ... DEFAULT (...)` 평가 경로 점검:
  ```sql
  ALTER TABLE "events" ADD COLUMN "ttl_expires_at" TIMESTAMP DEFAULT (NOW() + INTERVAL '30 days');
  ALTER TABLE "events" SET (TTL_COLUMN = 'ttl_expires_at');
  ```
- ORM의 일반 `INSERT` (신규 `ttl_expires_at` 컬럼 생략) 시 `DEFAULT` 표현식이 자동 평가되어 만료 시각이 기록되는지 검증

---

## 3. 검증 계획 (TDD)
1. 단위/엔진 테스트 (`pkg/engine/`):
   - `ALTER TABLE ... SET (DURABILITY = 'SYNC_ALWAYS')` / `'MEMORY_ONLY'` / `'SYNC_EVERY_SEC'` 적용 및 재오픈 후 영속성 확인
   - `ALTER TABLE ... ADD COLUMN expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '...')` + `SET (TTL_COLUMN = 'expires_at')` 이후 `INSERT` 및 만료 행 자동 제거 확인
   - 잘못된 `DURABILITY` 값 또는 존재하지 않는/비날짜형 `TTL_COLUMN` 지정 시 Fail-Closed 에러 확인
2. 전체 파이프라인 검증 (`[RULE:PipelineVerification]`):
   - `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -race ./pkg/...`
