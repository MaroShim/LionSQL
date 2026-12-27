# LionSQL v0.99.1 릴리즈 노트 (`notes/release_notes/RELEASE_NOTES_v0.99.1.ko.md`)

(English Release Notes: [RELEASE_NOTES_v0.99.1.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.99.1.md))

> - **릴리즈 일자**: 2026-12-27
> - **버전**: `v0.99.1` (패치 릴리즈: 데이터 안전성, FK 동시성, 3-Tier 네임스페이스 정합성)
> - **Breaking Change**: 없음

---

## 1. 핵심 변경 사항

LionSQL `v0.99.1`은 `v1.0.0` 이전 남아 있던 핵심 구조 과제(`HARDEN-REVIEW-POST10-1`) 3건을 전량 해소한 패치 릴리즈입니다.

1. **WiredTiger `ALTER TABLE` / `DROP COLUMN` 스냅샷 롤백 및 `ROLLBACK TO` 정합성 (`e61cd139`)**
   - `reencodeTableRowsLocked`가 재인코딩 전 구 바이트(`oldData`)를 `activeWTTx.undoLog`에 `OpUpdate` undo 레코드로 기록하고 `readCache`를 무효화하도록 수정.
   - `RestoreTableSchema` / `RestoreTableSchemaInTx` 및 `restoreTableSchemaOnRollback`을 추가해 WiredTiger의 `Rollback()` / `RollbackTo()` 이후 메타데이터만 복원하도록 정합화 (`DROP COLUMN` 후 `ROLLBACK` 시 구 바이트가 신 스키마로 재디코딩되어 행이 손상되던 버그 수정).

2. **WiredTiger 외래키 Write Skew 방지 (`1bfecab1`)**
   - `wtLockShard`에 1024-way 샤드 기반 공유 FK 참조 락(`activeReaders`, `acquiredRefLocks`, `spRefLocks`)을 추가하고 커밋/롤백/세이브포인트 롤백 시 샤드 정렬 순서로 누수 없이 해제.
   - `checkRefLockOnParentUpdateLocked`가 lock-free `tablesMapSnap.Load()`를 사용하도록 변경해 `sess.mu -> eng.mu` 락 역전 및 핫패스 경합을 제거하고, `cursorCurrentPK`로 인덱스 FK 검사 시 불필요한 `GetRow()` 재진입을 제거.
   - 성능 유지 확인: WiredTiger TPC-C **`932,097.69 tpmC`** (`34,489.70 TPS`, `0.00%` abort, 2W / 10 workers / 5s).

3. **3-Tier 복합키(`db.schema.table`) 매핑 일원화 (`52a7499a`)**
   - DDL, DML, 뷰(`execCreateView`, `execDropView`, `rewriteViewsAsCTEForSession`), 시스템 카탈로그 뷰(`sys.views`, `sys.objects`, `sp_tables`의 `v.LogicalName()` 반환) 전반에 논리 DB 매핑(`__db_<db>_<schema>_<table>`)을 일원화.
   - `preserveQualifiedOrCleanTableName`이 `sqlutil.FindTopLevelChar` + `sqlutil.SplitTopLevel`을 사용해 빈 세그먼트(`..t`, `master..t`)는 기존 `CleanSchemaPrefix` 경로를 유지하도록 수정.

---

## 2. 검증 결과

- **회귀 테스트 (`a6bd02da`, `-race`)**: `TestAuthService_ValueCopySafety_Race`, `TestWT_FK_WriteSkew_ConcurrentStress_ZeroOrphans`, `TestWT_SQL_AlterTable_DropColumn_SavepointWithDMLAndNested`, `TestWT_ThreeTier_Persistence_Reopen_And_AlterRollback` 5/5 PASS.
- **WiredTiger 크래시 복구 (`cmd/crashtest`)**: **10/10 PASS** (`12,784`건 커밋 내구성, `SIGKILL`, `SIGKILL+DOUBLE_KILL`, `SIGTERM`, 동시 DDL 포함).
- **듀얼 오라클 차등 퍼징 (`cmd/speckit_oracle`, 총 10분)**:
  - **SQL Server (`:11434`, 5m)**: **99.99%** (`96,577` ops, Row/Value mismatch **0건**, `INT`/`BIGINT` 단락 평가 순서 차이 12건).
  - **PostgreSQL 16 (`:5432`, 5m)**: **99.98%** (`98,897` ops, Row/Value mismatch **0건**, `INT`/`BIGINT` 단락 평가 순서 차이 18건).
- **라이브 SQL Server 내장 함수 패리티**: `146/158` (`92.41%`) 문자열 완전 일치, 계산/로직 버그 **0건**.
- **호환성 경계 문서화 (`e6afd206`)**: `README.md`, `README.ko.md`, `doc/TSQL_COMPATIBILITY_MATRIX.ko.md`에 영구 Spec-Out, Post-1.0 이관 범위, 의도적 내장 함수 차이 고정.
- **CI**: `a6bd02da` 기준 `Static` 및 `Dual-Engine` 워크플로 전량 통과.
