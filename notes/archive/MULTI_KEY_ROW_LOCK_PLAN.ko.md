# 범용 다중 핫스팟 키 정렬 일괄 락 플랜 (`MULTI_KEY_ROW_LOCK_PLAN`)

> **상태**: 구현(`557fd997`) 후 실효성·복잡도 검토에 따라 롤백 및 정리됨 (`85ae0977`).

## 1. 배경 및 목표
- 기존 `acquireAmbientHotspotLock`([`pkg/proc/runtime/vm.go`](../pkg/proc/runtime/vm.go))은 SP 내 DML을 순회하다 첫 번째 핫스팟 키 1개만 획득하고 즉시 반환한다.
- 이로 인해 `tellers`와 `branches` 등 **복수의 핫스팟 키를 갱신하는 SP**에서는 앞단 핫스팟만 잡고 뒷단 핫스팟(`branches` 등)은 잡지 못해 연쇄 롤백·재시도가 발생할 수 있다.
- 특정 워크로드(예: TPC-B DML 순서)에 의존하는 역순 휴리스틱 대신, **DML 순서와 무관하게 모든 핫스팟 키를 안전하게 일괄 잠금하는 범용 Multi-Key Lock**을 구현한다.

## 2. 핵심 설계 (`[RULE:LockHierarchy]`, `[RULE:ZeroAllocation]`, `[RULE:RadicalKISS]`)
1. **`stripeIdx` 오름차순 정렬 및 중복 제거 (`pkg/storage/row_lock_queue.go`)**:
   - `RowLockQueue`는 16,384개 고정 stripe 배열(`q.stripes[idx]`)을 사용하므로 문자열(`table+pk`) 순서가 아니라 **`stripeIdx` 오름차순**으로 정렬해야 AB-BA 교착이 원천 차단된다.
   - 서로 다른 키가 동일 `stripeIdx`로 해시 충돌할 경우 자기 자신에게 블로킹되는 Self-Deadlock을 막기 위해 정렬 후 **인접 중복 `stripeIdx`를 제거**한다.
2. **Zero-Alloc 스택 버퍼**:
   - `vm.go`에서 `[4]storage.RowLockKey`와 `[4]storage.RowLockToken` 스택 배열을 사용해 힙 할당 없이 최대 4개의 핫스팟 키를 수집·획득한다.
3. **부분 실패 롤백 해제**:
   - `AcquireMultiIfContended` 도중 타임아웃(`ErrLockTimeout`)이나 컨텍스트 취소(`ctx.Err()`)가 발생하면 이미 획득한 앞선 토큰 `dst[:n]`을 즉시 `Release`한다.

## 3. 구현 단계
1. [`pkg/storage/row_lock_queue.go`](../pkg/storage/row_lock_queue.go):
   - `RowLockKey` 타입 정의 (`Table string`, `PK []byte`, `stripe uint32`)
   - `AcquireIfContended`와 `AcquireMultiIfContended`가 공유하는 `acquireStripeIfContended` 내부 헬퍼 추출 (`[RULE:ModularAbstraction]`)
   - `AcquireMultiIfContended(ctx context.Context, keys []RowLockKey, dst []RowLockToken) (int, error)` 구현
2. [`pkg/proc/runtime/vm.go`](../pkg/proc/runtime/vm.go):
   - `acquireAmbientHotspotLocks(ctx, prog, params, dst []storage.RowLockToken) (int, error)` 구현
   - `RunContextWithOptions`에서 `var heldLocks [4]storage.RowLockToken`, `nHeld int` 관리 및 `defer` 일괄 해제
3. **테스트**:
   - [`pkg/storage/row_lock_queue_test.go`](../pkg/storage/row_lock_queue_test.go): 다중 키 일괄 획득, 역순 입력 시 데드락 없음, 동일 stripe 충돌 시 Self-Deadlock 없음, 중간 타임아웃 시 기획득 락 해제, 콜드 경로 Zero-Alloc 검증
   - [`pkg/proc/runtime/ambient_hotspot_lock_test.go`](../pkg/proc/runtime/ambient_hotspot_lock_test.go): 1번째 콜드 + 2번째/3번째 모두 핫스팟인 SP에서 두 핫스팟 락 모두 선행 획득 검증
4. **검증 및 커밋 (`[RULE:PipelineVerification]`)**:
   - `go test -tags wiredtiger -race -count=1 ./pkg/storage ./pkg/proc/runtime` 통과
   - `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql` 빌드
   - 커밋 및 푸시
