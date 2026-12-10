# ALTER TABLE ... PARTITION BY 구현 계획

## 1. 목표 및 범위
- 기존 비파티션 테이블을 무이관으로 LionSQL의 ClickHouse 스타일 자동 롤링 파티션 테이블로 전환하는 `ALTER TABLE <table> PARTITION BY <expr>` DDL을 지원한다.
- 안전성과 단순성을 위해 **비파티션 테이블 -> 파티션 테이블 전환만 허용**하며, 이미 파티션된 테이블의 재파티셔닝은 명시적 에러로 차단한다.
- `WiredTiger`와 `MemEngine` 양쪽 스토리지 엔진을 동일하게 지원하여 Dual-Engine Parity를 유지한다.

## 2. 아키텍처 설계
1. **AST / Parser (`pkg/ast`, `pkg/proc`)**:
   - `AlterActionType`에 `AlterPartitionBy = "PARTITION_BY"` 추가, `AlterTableAction`에 `Partition *storage.PartitionDef` 필드 추가.
   - `parseAlterTableAction`에서 `PARTITION` + `BY` 토큰을 파싱할 때 기존 `parsePartitionByClause()`를 재사용한다.
2. **Engine DDL (`pkg/engine/sqlexec_ddl.go`)**:
   - `execSingleAlterAction`에 `proc.AlterPartitionBy` 분기를 추가하고 `auth.PrivUpdate` 권한을 검사한다.
   - `s.engine.AlterTable(tableName, mutator)` 내부에서:
     - 이미 `schema.IsPartitioned()`인 경우 에러 반환
     - 파티션 컬럼 존재 여부 및 정규 컬럼명 매핑 검증
     - 지원 파티션 함수(`TOYYYYMM`, `MONTH`, `TOYYYYMMDD`, `DAY`, `TOYYYY`, `YEAR`, `COLUMN`) 검증
     - `schema.Partition` 설정
   - `s.InvalidatePKBypassCache()` 호출.
3. **MemEngine (`pkg/storage/memengine/ddl_alter.go`)**:
   - `applySchemaMigrationLocked`에서 `!oldSchema.IsPartitioned() && nextSchema.IsPartitioned()` 전환 시 기존 샤드 행을 스캔해 `td.Partitions` 맵(`partitionName -> PK set`)을 백필한다.
   - 라이브 `AlterTable`과 WAL `OpAlterTable` 리플레이가 모두 `applySchemaMigrationLocked`를 거치므로 재시작 복구 시에도 `td.Partitions`가 자동 복원된다.
4. **WiredTiger (`pkg/storage/wiredtiger/wt_engine.go`)**:
   - 기존 `AlterTable`이 `trialSchema` 저장, `Generation` 증가, `catalog.json` 저장, `OpAlterTable` WAL 기록을 이미 수행하므로 추가 물리 이동 없이 동작한다.

## 3. 검증 계획
- `MemEngine` 및 `WiredTiger` 양쪽에서:
  - 기존 데이터가 있는 비파티션 테이블에 `ALTER TABLE ... PARTITION BY toYYYYMM(created_at)` 실행 후 `SHOW PARTITIONS`, 파티션 프루닝 조회, `ALTER TABLE ... DROP PARTITION` 검증
  - 이미 파티션된 테이블에 재실행 시 실패, 존재하지 않는 컬럼 지정 시 실패 검증
  - `MemEngine` WAL 재오픈 및 `WiredTiger` 재오픈 후 파티션 상태 유지 검증
- `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql` 및 `go test -tags wiredtiger -race -count=1 ./pkg/proc ./pkg/storage/memengine ./pkg/storage/wiredtiger ./pkg/engine` 통과 확인.
