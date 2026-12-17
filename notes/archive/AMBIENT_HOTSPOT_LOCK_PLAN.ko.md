# 다중 DML SP 단일 핫스팟 선행 직렬화 플랜 (`AMBIENT_HOTSPOT_LOCK_PLAN`)

> - **Status**: DONE (Archived)
> **상태**: 구현 후 후속 `MULTI_KEY_ROW_LOCK_PLAN`을 거쳐 최종적으로 실효성·복잡도 검토에 따라 롤백 및 정리됨 (`85ae0977`).

## 1. 배경 및 문제점
- 현재 [`pkg/proc/runtime/vm.go`](../../pkg/proc/runtime/vm.go)의 `extractAmbientDMLKey`는 프로시저 내 첫 번째 `OpUpdateWhere` / `OpUpdate` / `OpDelete` 명령어만 검사한 뒤 즉시 `break`한다.
- `sp_tpcb_transaction`처럼 여러 테이블(`pgbench_accounts` → `pgbench_tellers` → `pgbench_branches`)을 연달아 수정하는 SP에서는:
  1. 첫 번째 DML(`accounts`)은 키가 분산되어 경합이 없으므로 `AcquireIfContended`가 항상 미획득(`!tok.Acquired()`)으로 통과한다.
  2. 실제 핫스팟(`branches` 등)이 `RowLockQueue`에 이미 등록되어 있더라도 `attempt == 0`에서 선행 락을 잡지 못하고, 매번 일단 실행했다가 충돌 후 롤백·재시도하는 비용이 누적된다.

## 2. 목표 및 설계 원칙
- `[RULE:RadicalKISS]`, `[RULE:LockHierarchy]` 준수:
  - **`RowLockQueue` 자체(`pkg/storage/row_lock_queue.go`)는 수정하지 않는다.**
  - **단일 `RowLockToken`(`heldLock`)만 유지**하여 다중 락 교착 위험을 0으로 유지한다.
  - 비경합 경로(`!e.rowLockQueue.HasActiveOrHot()`)에는 오버헤드를 추가하지 않는다.

## 3. 구현 계획
1. **핫스팟 키 탐색형 선행 락 획득 (`pkg/proc/runtime/vm.go`)**:
   - `extractAmbientDMLKey`를 `acquireAmbientHotspotLock(ctx, prog, params) (storage.RowLockToken, error)`(또는 DML 키 추출 헬퍼 + 순회 루프)로 전환해 `prog.Instructions`의 모든 `OpUpdateWhere`/`OpUpdate`/`OpDelete`를 순회한다.
   - 각 DML에서 PK 키 `(tblName, pkBytes)`가 추출되면 `e.rowLockQueue.AcquireIfContended(ctx, tblName, pkBytes, storage.DefaultRowLockTimeout)`를 호출한다.
   - 콜드 키(`accounts`)는 `AcquireIfContended`가 즉시 미획득(`!tok.Acquired()`)을 반환하고, 실제로 경합 중이거나 핫스팟으로 등록된 첫 번째 키(`branches` 등)에서 `tok.Acquired() == true`가 되면 해당 락만 보유하고 즉시 반환한다.
2. **단위 테스트 추가 (`pkg/proc/runtime/`)**:
   - 1번째 DML 키는 콜드(`accounts`)이고 2번째 DML 키가 핫스팟(`branches`)인 2-DML `Program`을 구성해, `RunContextWithOptions` 진입 시(`attempt == 0`) 1차 실행 전에 `branches` 핫스팟 락을 선행 획득하고 롤백/재시도 없이 통과하는지 결정론적으로 검증한다.
3. **검증 및 커밋 (`[RULE:PipelineVerification]`)**:
   - `go test -tags wiredtiger -race -count=1 ./pkg/proc/runtime` 100% 통과 확인
   - `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql` 빌드 확인
   - 변경 사항 커밋 및 푸시
