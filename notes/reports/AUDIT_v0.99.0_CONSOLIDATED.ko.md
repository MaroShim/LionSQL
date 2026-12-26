# LionSQL v0.99.0 Pre-Release Dual-AI Adversarial Audit Report
(`notes/reports/AUDIT_v0.99.0_CONSOLIDATED.ko.md`)

> - **최초 작성일**: 2026-12-24
> - **최종 갱신일**: 2026-12-26
> - **감사 대상 릴리스**: `v0.99.0`
> - **감사 커밋 범위**: `v0.98.0..HEAD` (124개 프로덕션 Go 파일 + 사후 수정 `22000d67`)
> - **감사 참여**: Storage/Tx/Wire/API Diff Auditor & Engine/Planner/Execution/Proc Diff Auditor
> - **상태**: 감사 완료 / P0 0건 · P1 2건 전량 치료 완료 (Gate 0 PASS)

---

## 1. 2중 감사 결과 요약

| 구분 | Storage / Wire 감사 | Engine / Execution / Proc 감사 | 통합 조치 완료 (Resolved) |
| :--- | :---: | :---: | :---: |
| **P0 (Must Fix)** | 0건 | 0건 | 0건 |
| **P1 (Fix)** | 0건 | 2건 | 2건 (수정 및 회귀 테스트 완료) |
| **P2 (Defer)** | 0건 | 0건 | 0건 |

---

## 2. 통합 결함 트리아지 매트릭스 (P0 / P1 / P2)

### P0 결함 (Must Fix Before Release)
*P0 결함 0건.*

### P1 결함 (Fix Before Release — 전량 수정 완료)
- [x] **P1-1 (`pkg/proc/parser_expr.go`) — 의도된 기존 계약 확인 (No-Change)**: 콤마 구분 `TRIM(cutset, target)`는 기존 `TestTableDrivenExpressions/String/Func_TRIM_Cutset` 계약(`TRIM('.,! ', '...hello world!!.') == 'hello world'`)을 따르며, `(target, cutset)` 순서는 `BTRIM(target, cutset)`로 분리되어 있음 (`TestTrim_CommaAndFromSyntax`로 양쪽 계약 고정).
- [x] **P1-2 (`pkg/proc/runtime/vm.go`, `pkg/engine/coordinator_impl.go`)**: VDBE `execUpdateWhere`/`execDeleteWhere`의 `data.RawSQL` 우회 경로(`UPDATE ... FROM ...`, `DELETE ... FROM ...`)가 변수 맵에 `nil`을 전달하고 `@@ROWCOUNT`를 `0`으로 반환하던 문제 -> `execRawDMLViaQueryExecutor` 헬퍼로 통합하여 `f.getStorageVarsMap()` 및 `WithDMLRowsAffectedOut` 기반 `@@ROWCOUNT` 전파 (`TestVDBE_DeleteAndUpdateFrom_VarsAndRowCount` 검증).

---

## 3. 치료 및 검증 TDD 내역
- [x] `TestTrim_CommaAndFromSyntax` (`go test -v -race ./pkg/proc/...`) 통과
- [x] `TestVDBE_DeleteAndUpdateFrom_VarsAndRowCount` (`go test -v -race ./pkg/engine/...`) 통과
- [x] `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql` 및 전체 패키지 `-race` 검증 완료
- [x] **사후 보강 (`22000d67`, 2026-12-26)**: `chaosaudit-race` 12시간 실행 중 발견된 `memengine` `txPool` 이중 롤백 재사용(`*txScratch` 풀링 전환 및 `sessionTxWrapper.rolledBack atomic.Bool` 가드, `pkg/engine/session_tx_wrapper_test.go`) 및 `RowLockQueue` 24워커 버스트 재시도 상한(`+48`) 수정 완료. 이후 12시간 `chaosaudit-race` (`58.5M ops`, 0 race/violation) 및 12시간 `spec_fuzz` (`11.38M queries`, 0 discrepancy) 재검증 통과.
- [x] Gate 0 PASS (미해결 P0/P1 0건)
