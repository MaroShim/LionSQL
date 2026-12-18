# LionSQL 전체 코드베이스 리뷰 및 P0/P1 수정 계획 (`FULL_CODEBASE_REVIEW_2026_12_18.ko.md`)

- **작성일**: 2026-12-18
- **대상 마일스톤**: LionSQL v1.0 GA 전수 하드닝 (P0 + P1 TDD 수정, P2는 Post-1.0)

---

## 1. P0 — v1.0 필수 수정 (보안 · 데드락/레이스 · 데이터 무결성)

### 1.1 보안 · 인증
1. **`SEC-TDS-RPC-SQLI-1`**: `pkg/wire/tds/server.go:1378-1391` — `handleRPC` 기본 폴백이 클라이언트 `rpc.ProcName`, `p.Name`을 검증·이스케이프 없이 `EXEC %s %s`로 보간하는 SQL Injection 제거.
2. **`SEC-AUTH-SUPERUSER-OVERWRITE-1`**: `pkg/auth/auth.go:246-258`, `cmd/lionsql/server.go:772` — `EnsureDefaultSuperuser`가 이미 `auth.json`에 존재하는 관리자 해시를 재기동 시 기본 비밀번호로 덮어쓰는 결함 수정.

### 1.2 동시성 · 데드락 (`pkg/engine`, `pkg/catalog`)
3. **`ENG-PANIC-ROLLBACK-DEADLOCK-1`**: `pkg/engine/sqlexec.go:829-839` — `cs.Mu.Lock()` 보유 중 `cs.TxMgr.Rollback` 호출로 인한 `TxMgr.Lock -> cs.Mu` 락 역전 및 셀프 데드락 해소.
4. **`ENG-FASTPATH-SESSION-RACE-1`**: `pkg/engine/sqlexec.go:758-771,618-643` — `execReadOnlySelectFast` 락/세션 수명주기 경합 해소 및 `isReadOnlyAutocommitSelect` 토크나이저 전환.
5. **`CAT-SEQUENCE-LOCK-RACE-1`**: `pkg/engine/sqlexec_sequence.go:265-331`, `pkg/catalog/sequence.go:207-216`, `catalog.go:1124-1138` — `SequenceDef` 락 보호·영속화 및 `DumpSchemaDDL` 스냅샷 복사.
6. **`ENG-SESSION-FIELDS-RACE-1`**: `pkg/engine/namespace.go:171-179`, `session.go:1015,1023,1380-1388` — `cs.Database`, `cs.Dialect`, `cs.SkipRowMaps` `cs.Mu` 동기화.

### 1.3 스토리지 · 실행 무결성
7. **`WT-FK-CASCADE-DEPTH-ERR-1`**: `pkg/storage/wiredtiger/wt_fk_adapter.go:21-28,135-145`, `wt_engine.go:5592-5732` — FK 연쇄 깊이(`depth`) 전달 복원 및 `WT_ROLLBACK`/I/O 에러 삼킴 제거.
8. **`WT-BATCH-DURABILITY-ATOM-1`**: `pkg/storage/wiredtiger/wt_engine.go:4453-4557,844-849,1505-1508` — `batchInsertRowsLocked` 롤백/파티션/캐시 보완, `saveLSN`/`saveCatalog` `Sync()`+`syncDir()` 및 DDL 실패 시 인메모리 카탈로그 롤백.
9. **`MEM-ENCODE-SILENT-DROP-1`**: `pkg/storage/memengine/table_data.go:290-300`, `tx.go:2045,2058` — `EncodeRowToFlat` 에러 전파 (`buildShardEntry`/`scanLocked`).
10. **`VDBE-IDENTITY-FLAG-CHECK-1`**: `pkg/proc/runtime/vm_dispatcher.go:1655,1748` — `colSchema.Identity == true`일 때만 `@@IDENTITY`/`SCOPE_IDENTITY()` 갱신.
11. **`EXEC-HASHJOIN-VALIDATOR-1`**: `pkg/execution/builder.go:369-371,458-468`, `pkg/planner/validator.go:511,534,3120-3123` — HashJoin 폴백 필터/컨텍스트 보존 및 `open*` 테이블/MERGE 검증 보완.

---

## 2. P1 — v1.0 안정화 수정 (프로토콜 · 락 순서 · Invariant 12)

1. **`WIRE-PG-RECOVER-SSL-RACE-1`**: `pkg/wire/server.go:325,334,351,629-937,699`, `copy.go:352,694`, `tds/server.go:217,226` — PGWire `recover()` 추가, `requireSSL` fail-closed, `s.listener` 뮤텍스 보호, COPY/BCP 빈 사용자 권한 우회 차단.
2. **`WIRE-TDS-BCP-TX-PARITY-1`**: `pkg/wire/tds/bcp.go:309-343`, `tds/server.go:3012-3048` — BCP 미지 토큰 fail-closed 및 TDS `tmCommitXact`/`tmRollbackXact` 에러 확인 후 `inTx` 해제.
3. **`API-RESTORE-AUTH-STREAM-1`**: `pkg/api/middleware.go:13,91`, `handlers_admin.go:596-642`, `server.go:346-365`, `handlers_import_export.go:58,119`, `handlers_procs.go:156-167` — 256MB Restore 업로드 허용, Replication auth 연결, Export/Backup 스트림 에러 처리, `handleExecProc` 결과/트랜잭션 보완.
4. **`AUTH-CLI-HARDENING-1`**: `pkg/auth/rbac.go:228-255`, `auth.go:100-231`, `cmd/lionsql/server.go:807-814,988-1039` — `AuthenticateLogin` 락 외부 `AuthProvider` 호출, RNG 에러 체크, CLI 종료 정리 및 `-seed` 빈 카탈로그 가드.
5. **`STOR-LOCK-BUILD-HYGIENE-1`**: `pkg/storage/wiredtiger/wal_hook_race_test.go:1`, `memengine/persistence.go:541-545`, `memengine/fk_adapter.go:52-70`, `memengine/tx.go:1798,2904`, `pkg/tx/manager.go:399,455` — 빌드 태그 추가, `memengine` 락 순서·맵 레이스 수정, `ShadowSnapshots` 정규화/정리.
6. **`SQL-INV12-ERR-TYPE-PARITY-1`**: `pkg/proc/compiler.go:1410-1445`, `pkg/planner/planner.go:1651-1666`, `decorrelate.go:448,549-550`, `vm.go:2628-2631`, `builtins_string.go:722-725`, `execution/eval.go:387-391`, `engine/query_utils.go:518-651`, `sqlexec.go:1893,2812-2861`, `sqlexec_cursor.go:302-351` — `Invariant 12` 위반 제거, `sp_prepare`/평가 에러 전파, 타입 강제 통일, Sequence/Synonym DDL 읽기전용 차단 및 커서 보완.

---

## 3. P2 — Post-1.0 구조 리팩토링

- 초대형 파일(`wt_engine.go`, `vm.go`, `sqlexec_select.go`, `aggregate.go`, `planner.go`, `proc/eval.go`, `sqlexec.go`) 모듈 분할 및 중복 SQL 스플리터/평가기/바이패스 통합.
