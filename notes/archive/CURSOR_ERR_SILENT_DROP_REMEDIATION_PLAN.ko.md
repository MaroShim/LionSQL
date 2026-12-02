# LionSQL 커서 에러 누락(Silent Update/Row Drop) 전수 완치 및 정적 가드 계획서 (`CURSOR_ERR_SILENT_DROP_REMEDIATION_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **개정 일자**: 2026-12-01 (전수 48개 지점 완치, `go/ast` 정적 가드 및 WiredTiger 2,000-op 핫스팟 0-Drop 실측 완료)  
> **상태**: 구현 및 실측 검증 완료 (Completed & Verified)  
> **과제 식별 코드**: `FIX-CURSOR-ERR-SILENT-DROP-1`  
> **관련 규칙**: `[RULE:ExplicitError]`, `[RULE:PlanPersistence]`, `[RULE:DeterministicTesting]`, `[RULE:PipelineVerification]`

---

## 1. 장애 현상 및 근본 원인 (`/tmp/error.txt` + 전수 정적 감사)

### 1.1 제보된 P0 정합성 결함 (`execUpdate` Silent Update Drop)
- **증상**: WiredTiger 단일 행 극한 핫스팟(`UPDATE pgbench_branches SET bbalance = bbalance + 1 WHERE bid = 1;`, `c=10`, `-t 200`) 실행 시:
  - 클라이언트 성공 응답: `1,749건` / 실패: `251건`
  - 실제 DB 반영량: **`+1,747건` (성공 응답을 받은 2건이 조용히 증발 — Silent Lost Update)**
- **근본 원인 ([`pkg/engine/sqlexec_dml.go:1771`](../../pkg/engine/sqlexec_dml.go))**:
  - WiredTiger 스캔 도중 `WT_ROLLBACK`(-31800) 충돌 또는 I/O 오류가 발생하면 `cursor.Next()`는 `false`를 반환하고 실제 원인을 `cursor.Err()`에 저장.
  - `execUpdate`가 `for cursor.Next()` 루프 종료 직후 **`cursor.Err()`를 확인하지 않고 `cursor.Close()`를 호출**함에 따라 `scanErr == nil`로 통과 ➔ **`UPDATE 0`(성공)**으로 클라이언트에 오응답하고, 상위 `TX-SPIN-YIELD-RETRY-1` 재시도 루프조차 타지 못함.

### 1.2 전수 정적 감사 결과: 프로덕션 코드 내 총 48개 누락 지점 발견
`pkg/**/*.go` 비테스트 프로덕션 소스코드를 전수 스캔한 결과, **`execUpdate` 1곳이 아니라 총 48개 `storage.Cursor.Next()` 호출부에서 `cursor.Err()` 검사가 누락**되어 있음이 확인됨:

| 등급 | 영역 / 파일 | 누락 건수 | 잠재 장애 유형 |
| :---: | :--- | :---: | :--- |
| **P0** | `pkg/engine/sqlexec_dml.go` (`:313, :590, :820, :838, :1174, :1364, :1382, :1771, :2121`) | **9** | `UPDATE`/`DELETE` Silent Drop, `ON CONFLICT` 중복 판정 누락 |
| **P0** | `pkg/proc/runtime/vm.go` (`:2004, :2331, :2636, :2859, :2955, :3063, :3365`) & `vm_dispatcher.go` (`:168, :1674, :2789`) | **10** | 저장 프로시저(VDBE) 내 `UPDATE`/`DELETE`/`SELECT INTO`/커서 Silent Drop |
| **P0** | `pkg/storage/wiredtiger/wt_fk_adapter.go` (`:73, :83, :108`) & `wt_engine.go` (`:4575, :4588`) | **5** | **`cur.Next()`가 충돌로 `false` 반환 시 자식 행 없음으로 오판 ➔ FK 무결성 파괴 / CASCADE 누락** |
| **P0** | `pkg/engine/sqlexec_merge.go` (`:492, :579, :719, :887`) | **4** | `MERGE` 소스/타깃 스캔 중 충돌 시 Silent Mis-Merge / 누락 |
| **P0** | `pkg/execution/join.go` (`:1265`), `pkg/engine/min_max_seek.go` (`:118`), `pkg/engine/sqlexec_eval.go` (`:1451`) | **3** | Index NLJ, MIN/MAX Seek, Index SELECT에서 충돌 시 0행/부분행 오반환 |
| **P1** | `pkg/backup/backup.go` (`:109`), `pkg/wire/copy.go` (`:489, :779`) | **3** | 백업 및 `COPY TO` 중간 충돌/I/O 오류 시 **조용히 잘린 불완전 덤프 생성** |
| **P1** | `pkg/engine/sqlexec_ddl.go` (`:671, :2206`), `sqlexec_dbcc.go` (`:146, :168, :229`), `sqlexec_explain.go` (`:180, :224, :872`), `sqlexec_procs.go` (`:401`) | **9** | DDL 검증/백필, DBCC 무결성 검사, ANALYZE/통계 수집 오류 은폐 |
| **P1** | `pkg/api/handlers_import_export.go` (`:52, :100, :194, :331`), `handlers_records.go` (`:195, :232`) | **6** | REST Export/목록 조회 부분 결과 오반환 |

---

## 2. 4단계 완치 및 재발 영구 차단 로드맵

### Phase 1: P0 ACID 코어 31개 지점 즉시 완치 (`[RULE:ExplicitError]`)
모든 커서 루프 종료 직후, **`cursor.Close()` 호출 직전**에 `if err := cursor.Err(); err != nil`을 빠짐없이 전파:
1. **`pkg/engine/sqlexec_dml.go` (9곳) & `sqlexec_merge.go` (4곳)**:
   - `execUpdate` (`:1771`), `execDelete` (`:2121`), `INSERT`/`ON CONFLICT` 스캔, `MERGE` 스캔에서 `scanErr == nil`이면 `scanErr = cursor.Err()` 설정 후 롤백 및 원본 에러(`%w`) 반환 ➔ 상위 `TX-SPIN-YIELD-RETRY-1` 스핀 재시도가 정상 작동하고, 실패 시 반드시 에러 반환.
2. **`pkg/proc/runtime/vm.go` (7곳) & `vm_dispatcher.go` (3곳)**:
   - VDBE `OpUpdate`, `OpDelete`, `OpSelectInto`, `scanCursorRows`, 인덱스 스캔 등 모든 루프 종료 시 `cursor.Err()` 검사 후 즉시 에러 반환.
3. **`pkg/storage/wiredtiger/wt_fk_adapter.go` (3곳) & `wt_engine.go` (2곳)**:
   - `wt_fk_adapter.go:73` (`return cur.Next(), nil` ➔ `found := cur.Next(); if err := cur.Err(); err != nil { return false, err }; return found, nil`)로 FK 충돌 오판 원천 차단.
   - CASCADE 스캔 및 `wt_engine.go` 내부 인덱스 스캔 전량 `cur.Err()` 전파.
4. **`pkg/execution/join.go:1265`, `pkg/engine/min_max_seek.go:118`, `pkg/engine/sqlexec_eval.go:1451`**:
   - 읽기 경로 스캔 오류 즉시 상향 전파 (빈 결과 오반환 차단).

### Phase 2: P1 백업·COPY·DDL·DBCC·API 18개 지점 일괄 완치
- `pkg/backup/backup.go`, `pkg/wire/copy.go`, `pkg/engine/sqlexec_ddl.go`, `sqlexec_dbcc.go`, `sqlexec_explain.go`, `sqlexec_procs.go`, `pkg/api/handlers_import_export.go`, `pkg/api/handlers_records.go` 전량 `cursor.Err()` Fail-Closed 처리.

### Phase 3: 결정론적 회귀 테스트 + `go/ast` 정적 아키텍처 가드 영구 구축
1. **결정론적 단위/통합 테스트 (`pkg/engine/dml_io_error_failclosed_regression_test.go` 확장)**:
   - `WT_ROLLBACK`을 주입하는 Mock Cursor로 `execUpdate`, `execDelete`, `MERGE`, VDBE SP `UPDATE`/`DELETE`, `wt_fk_adapter` 호출 시 **`UPDATE 0` 대신 반드시 `WT_ROLLBACK` 에러 반환** (및 Autocommit 시 재시도 트리거) 검증.
2. **WiredTiger 핫스팟 ACID 0-Drop 검증 테스트 (`pkg/engine/wt_hotspot_zero_drop_test.go`)**:
   - WiredTiger 엔진에서 단일 행 `UPDATE` 10워커 × 200회(2,000 ops) 동시 실행 후 **`성공 응답 수 == 실제 balance 증가량` 정확 일치 (증발 0건)** 실측 검증.
3. **`go/ast` 정적 가드 테스트 (`pkg/storage/cursor_err_guard_test.go`)**:
   - `go test ./...` 시 `pkg/` 내 모든 비테스트 Go 파일에서 `storage.Cursor` 타입의 `.Next()`를 호출하는 함수가 `.Err()`를 호출하지 않으면 **즉시 테스트 실패** ➔ 동일 유형 버그의 향후 재유입을 영구적으로 0% 차단.

### Phase 4: 3단계 파이프라인 검증 및 커밋 (`[RULE:PipelineVerification]`)
- Build: `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
- Test: `go test -race ./pkg/storage/... ./pkg/proc/... ./pkg/execution/... ./pkg/engine/... ./pkg/backup/... ./pkg/api/... ./pkg/wire/...`
- Commit & Push (`fix(engine,runtime,storage): check cursor.Err() across all scan loops to eliminate silent update/row drops (FIX-CURSOR-ERR-SILENT-DROP-1)`)

---

## 3. 정량적 완료 기준 (Acceptance Criteria)
1. **정적 가드 100% 통과**: `pkg/` 전체 프로덕션 코드 내 `storage.Cursor.Next()` 미검사 지점 **48건 ➔ 0건**.
2. **WiredTiger 단일 행 핫스팟 정합성**: `10 workers × 200 ops` 실행 시 `성공 응답 수 == DB 최종 증가량` **오차 0건 (Zero Silent Drop)**.
3. **기존 전체 `-race` 스위트 100% PASS, 0 Data Race**.

---

## 4. 실측 검증 결과 (2026-12-01)
- **정적 가드 (`TestCursorNextMustCheckErrGuard` in `pkg/storage/cursor_err_guard_test.go`)**:
  - `pkg/` 전체 비테스트 Go 소스 스캔 결과 누락 **48건 ➔ 0건** (**100% PASS**).
- **WiredTiger 단일 행 극한 핫스팟 ACID 검증 (`TestSpinYieldRetry_Tier2_WiredTiger_SingleRowHotspotACID`, `-tags wiredtiger -race`)**:
  - **AutocommitDML** (10w × 200i = 2,000 ops): `ok=1810, conflict=190, recovered=739 (79.5% 복구), elapsed=376.9ms` ➔ **`SUM(balance) == 1810` (증발 0건)**.
  - **PureAmbientSP** (10w × 100i = 1,000 ops): `ok=641, conflict=359, recovered=391, elapsed=93.7ms` ➔ **`SUM(balance) == 641` (증발 0건)**.
