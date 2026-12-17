# Post-1.0 코어 아키텍처 통합 및 심화 개선 플랜 (`POST_1_0_CORE_HARDENING_AND_CONSOLIDATION_PLAN.ko.md`)

> - **작성일**: 2026-12-17
> - **대상 마일스톤**: Post-1.0 (`v1.10.0+` / `ARCH-POST10-CORE-CONSOLIDATION-1`)
> - **상태**: Planned (1.0 LTS 이후 단계적 착수)
> - **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:RadicalKISS]`, `[RULE:ModularAbstraction]`, `[RULE:PipelineVerification]`

---

## 1. 배경 및 목적
파싱 · Validation · Tx · Storage 전수 완결성 감사(2026-12-17)에서 단발성 버그·경계 누락(8건)은 즉시 TDD로 해결하되, **다수 패키지 경계를 가로지르거나 스토리지/파이프라인 구조를 개편해야 하는 6대 중·대형 과제**는 1.0 LTS 안정성을 해치지 않도록 본 Post-1.0 구조 개선 플랜으로 분리 등록한다.

---

## 2. 6대 구조 개선 과제 (Post-1.0)

### 1) Parsing: `dml_parser.go` 제거 및 단일 AST 파서 통합
- **현황**: `pkg/engine/dml_parser.go`(`ParseDMLCommand`)와 `pkg/proc/parser_dml.go`가 이원화되어 있으며, `dml_validator.go` 등에서 이중 파싱이 발생함. 또한 `ast_builder.go`의 ANTLR4 프로시저 폴백 본문이 다시 Tier 1 `ParseStatement()`로 위임됨.
- **목표**:
  - `ParseGeneralInsert` / `parseWith` (`WITH ... INSERT/UPDATE/DELETE`) / `MERGE` / `ParseSQLStatement` 디스패치를 Tier 1 AST로 완성하고 `pkg/engine/dml_parser.go`를 단계적 제거.
  - ANTLR4 `ASTBuilder`가 미지원 문장을 Tier 1으로 되돌리지 않고 직접 AST 노드를 생성하도록 보완.

### 2) Validation: `Binder` / `BoundSelectStmt` 프로덕션 전환 및 VDBE 검증 통합
- **현황**: `pkg/planner/binder.go`(`NewBinder`/`BindSelect`)가 단위 테스트 외 프로덕션 쿼리 경로(`FromASTWithArithAbort`)에 미연결 상태이며, VDBE 저장 프로시저 런타임(`pkg/proc/runtime`)은 `planner`의 `GROUP BY`/`HAVING`/상수 도메인 검증을 우회함.
- **목표**:
  - `BoundSelectStmt`를 플래너·실행기 표준 입력으로 승격하여 런타임 스코프 재탐색 제거.
  - VDBE 컴파일 시점(`pkg/proc/compiler.go`)에 `planner.ValidateQueryAST` / `ValidateDMLStmt` 정적 검증 통합.

### 3) Tx: 저장 프로시저 `OpTxCommit`/`OpTxRollback`의 `tx.Manager` 통합
- **현황**: `pkg/proc/runtime/vm_dispatcher.go`가 `f.tx.Commit()`/`Rollback()`을 스토리지 트랜잭션에 직접 호출해, 대화형 트랜잭션의 `DeferredActions`/`RollbackActions` 생명주기와 분리될 여지가 있음.
- **목표**: VDBE VM 트랜잭션 제어 명령이 `tx.Manager` 인터페이스를 경유하도록 추상화(`Commit`/`Rollback`/`Savepoint`).

### 4) Tx: `IsolationLevel` 스토리지 계층 전파 (`RepeatableRead` / `Serializable`)
- **현황**: `tx.Options.Isolation`이 `tx.Manager`·세션 변수 수준에만 보관되고 `storage.TxOptions`에는 `ReadOnly`만 전달됨(`memengine`은 Read Committed + Write-Conflict OCC, `wiredtiger`는 `isolation=snapshot` 고정).
- **목표**: `storage.TxOptions`에 `IsolationLevel`을 전달해 `Serializable` 요청 시 Read-Set 버전 검증 또는 Snapshot 격리를 명시적으로 선택 가능하게 확장.

### 5) Storage: `TOAST` 아웃오브라인 청크 저장소 실배선
- **현황**: `pkg/storage/tuple.go`에 `TupleFlagToast`, `ToastThreshold = 2048`, `ToastChunkSize = 4000`, `ToastPointer`가 정의·단위테스트만 되어 있으며, 현재는 16MB 이하 LOB가 전부 인라인 저장됨.
- **목표**: `memengine` 및 `wiredtiger`의 `_toast_<Table>` 보조 테이블에 2KB 초과 컬럼을 4KB 청크로 분리 저장/지연 역참조하도록 연결해 B-Tree 팬아웃 및 메모리 효율 극대화.

### 6) Storage: `WTTx.IndexOnlyScan` 직접 인덱스 서빙 & `TypeDecimal` 고정밀 인덱스 키
- **현황**: `WTTx.IndexOnlyScan`이 `IndexScan`으로 위임되어 기본 테이블 룩업을 수행하며, `EncodeIndexKeyPart`의 `TypeDecimal`이 `Float64()` 변환을 거쳐 53비트 초과 정밀도가 절사됨.
- **목표**: WiredTiger 커버링 인덱스 커서가 기본 테이블 룩업 없이 인덱스 키/PK만으로 튜플을 조립하고, `TypeDecimal`용 문자열/고정밀 순서 보존 인코딩 도입.

---

## 3. 검증 원칙
- 각 과제는 독립 PR/커밋 단위로 분할하여 착수하며, 착수 전 TDD Red 테스트를 먼저 작성하고 `[RULE:PipelineVerification]`(`go build -tags wiredtiger`, `go test -race ./...`, Conventional Commits)을 통과해야 완료 처리한다.
