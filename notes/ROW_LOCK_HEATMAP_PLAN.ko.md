# RowLockQueue Stripe Contention Heatmap 구현 계획

## 1. 배경 및 문제 진단

`v0.96.0` 기준 TPC-C Runtime (`10 Warehouses, 100 Workers, 15s, fsync=everysec`) 벤치마크에서 다음 현상이 관측되었습니다.

- `memory` (OCC): `400,967.76 tpmC` (`14,874.44 TPS`), Commit `223,740`, Abort `233` (`0.10%`), Conflict Retries `207,632`
- `wiredtiger` (MVCC): `364,481.16 tpmC` (`13,521.25 TPS`), Commit `204,719`, Abort `355` (`0.17%`), Conflict Retries `173,932`

반면 경합도가 낮은 `16 Warehouses, 32 Workers`에서는 두 엔진 모두 `812k~833k tpmC` (`30,000+ TPS`, Abort `0.00%`)를 달성하고 있습니다.

원인은 `pkg/storage/row_lock_queue.go`의 `AcquireIfContended`가 현재 시점에 다른 워커가 스트라이프 락을 점유(`s.locked == true`)하고 있을 때만 대기하고, 잠깐이라도 락이 비어 있으면 그대로 통과시키기 때문입니다. 이로 인해 `10 Wh / 100 Wrk`처럼 10개 `WAREHOUSE` 행에 100개 워커가 몰리는 구간에서는 다수 워커가 락 없이 동시에 트랜잭션에 진입한 뒤, 커밋 직전 OCC/MVCC 쓰기 충돌을 일으켜 롤백 후 `Acquire`로 재시도하는 비용이 매초 ~1.1만~1.4만 회 발생합니다.

## 2. 해결 방안: Stripe Contention Heatmap (1안)

충돌이 발생한 스트라이프에 짧은 TTL 기반 히트맵(`hotUntilNano`)을 기록하여, 직후 진입하는 워커들이 `AcquireIfContended` 단계에서 충돌 전에 선제적으로 FIFO 큐 락을 획득하도록 개선합니다.

### 2.1 데이터 구조 및 상수 (`pkg/storage/row_lock_queue.go`)

- `DefaultRowLockHotTTL = 200 * time.Millisecond`: 충돌 발생 시 스트라이프가 hot 상태로 유지되는 TTL
- `rowLockStripe.hotUntilNano atomic.Int64`: 해당 스트라이프의 hot 만료 시각(UnixNano)
- `RowLockQueue.lastHotNano atomic.Int64`: 전체 큐 차원의 최근 hot 만료 시각(콜드 경로에서 해시/스트라이프 접근 없이 즉시 리턴하기 위한 lock-free fast-path)

### 2.2 동작 흐름

1. **충돌 후 재시도 (`Acquire`)**:
   - `now := time.Now().UnixNano()`, `until := now + int64(DefaultRowLockHotTTL)` 계산
   - `s.hotUntilNano.Store(until)` 및 `q.lastHotNano.Store(until)` 갱신
   - 이후 기존과 동일하게 스트라이프 뮤텍스/FIFO 큐에서 락 획득
2. **초회 진입 (`AcquireIfContended`)**:
   - `q.activeLocks.Load() == 0`이고 (`lastHotNano == 0` 또는 `now >= lastHotNano`)이면 즉시 `RowLockToken{}` 반환 (콜드 워크로드 제로 오버헤드 유지)
   - 해당 스트라이프 `s`에 대해 `active`도 아니고 `s.hotUntilNano.Load() <= now`이면 뮤텍스 잠금 없이 즉시 반환
   - `s.locked == false`이더라도 `hot == true`이면 선제적으로 `s.locked = true`, `q.activeLocks.Add(1)` 처리 후 `RowLockToken{acquired: true}` 반환
   - `s.locked == true`이면 `enqueueAndWaitLocked`로 FIFO 대기

## 3. 검증 계획

1. **단위 테스트 (`pkg/storage/row_lock_queue_test.go`)**:
   - `TestRowLockQueue_HotStripeProactiveAndTTL`: `Acquire` + `Release` 직후 `AcquireIfContended`가 선제적으로 락을 획득(`Acquired() == true`)하는지 확인하고, TTL 만료 후에는 `Acquired() == false`로 콜드 패스에 복귀하는지 결정적으로 검증
   - `TestRowLockQueue_ZeroAllocColdAcquireIfContended`: 콜드 상태에서 `AcquireIfContended` 0-alloc 유지 검증
2. **동시성 및 회귀 테스트**:
   - `go test -tags wiredtiger -race ./pkg/storage ./pkg/proc/runtime ./pkg/engine`
3. **TPC-C Runtime 성능 측정**:
   - `./bin/tpcc_runtime` 재빌드 후 `10 Wh / 100 Wrk / 15s / everysec` (`memory`, `wiredtiger`) 재측정 및 전후 비교
