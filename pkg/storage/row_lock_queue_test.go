package storage

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRowLockQueue_ZeroAllocUncontended(t *testing.T) {
	q := NewRowLockQueue()
	ctx := context.Background()
	pk := []byte("12345")

	allocs := testing.AllocsPerRun(100, func() {
		tok, err := q.Acquire(ctx, "accounts", pk, DefaultRowLockTimeout)
		if err != nil {
			t.Fatalf("Acquire failed: %v", err)
		}
		q.Release(tok)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs per uncontended Acquire/Release, got %v", allocs)
	}
}

func TestRowLockQueue_ConcurrentSerializationAndRace(t *testing.T) {
	q := NewRowLockQueue()
	ctx := context.Background()
	pk := []byte("hotspot_pk_1")

	const workers = 64
	var counter int64
	var active atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)

	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			tok, err := q.Acquire(ctx, "accounts", pk, 2*time.Second)
			if err != nil {
				t.Errorf("Acquire failed: %v", err)
				return
			}
			if cur := active.Add(1); cur != 1 {
				t.Errorf("mutual exclusion violated: active=%d", cur)
			}
			counter++
			active.Add(-1)
			q.Release(tok)
		}()
	}
	wg.Wait()

	if counter != workers {
		t.Fatalf("expected counter=%d, got %d", workers, counter)
	}
}

func TestRowLockQueue_TimeoutAndCancel(t *testing.T) {
	q := NewRowLockQueue()
	pk := []byte("locked_row")

	tok, err := q.Acquire(context.Background(), "t1", pk, time.Second)
	if err != nil {
		t.Fatalf("initial Acquire failed: %v", err)
	}

	if _, err := q.Acquire(context.Background(), "t1", pk, 20*time.Millisecond); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("expected ErrLockTimeout, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := q.Acquire(ctx, "t1", pk, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	q.Release(tok)

	// Stripe must be cleanly usable after timeout & cancellation
	tok2, err := q.Acquire(context.Background(), "t1", pk, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("Acquire after Release failed: %v", err)
	}
	q.Release(tok2)
}

func TestRowLockQueue_HotStripeProactiveAndTTL(t *testing.T) {
	q := NewRowLockQueue()
	ctx := context.Background()
	hotPK := []byte("hot_wh_1")
	coldPK := []byte("cold_wh_2")

	// 1. Cold path: AcquireIfContended must not acquire any lock.
	tok, err := q.AcquireIfContended(ctx, "warehouse", hotPK, DefaultRowLockTimeout)
	if err != nil {
		t.Fatalf("AcquireIfContended cold failed: %v", err)
	}
	if tok.Acquired() {
		t.Fatalf("expected cold AcquireIfContended not to acquire lock")
	}

	// 2. Conflict-driven Acquire marks the stripe hot.
	tok, err = q.Acquire(ctx, "warehouse", hotPK, DefaultRowLockTimeout)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	q.Release(tok)
	if !q.HasActiveOrHot() {
		t.Fatalf("expected HasActiveOrHot to be true immediately after Acquire+Release")
	}

	// 3. Even when unheld, AcquireIfContended proactively acquires the hot stripe.
	tokHot, err := q.AcquireIfContended(ctx, "warehouse", hotPK, DefaultRowLockTimeout)
	if err != nil {
		t.Fatalf("AcquireIfContended hot failed: %v", err)
	}
	if !tokHot.Acquired() {
		t.Fatalf("expected hot AcquireIfContended to proactively acquire lock")
	}
	q.Release(tokHot)

	// 4. Cold stripe remains uncontended even while another stripe is hot.
	tokCold, err := q.AcquireIfContended(ctx, "warehouse", coldPK, DefaultRowLockTimeout)
	if err != nil {
		t.Fatalf("AcquireIfContended coldPK failed: %v", err)
	}
	if tokCold.Acquired() {
		t.Fatalf("expected unheated stripe not to be acquired")
	}

	// 5. Deterministically expire TTL and verify AcquireIfContended resets lastHotNano and returns to cold path.
	idx := rowLockStripeIndex("warehouse", hotPK)
	expired := time.Now().Add(-time.Millisecond).UnixNano()
	q.stripes[idx].hotUntilNano.Store(expired)
	q.lastHotNano.Store(expired)

	tokExpired, err := q.AcquireIfContended(ctx, "warehouse", hotPK, DefaultRowLockTimeout)
	if err != nil {
		t.Fatalf("AcquireIfContended expired failed: %v", err)
	}
	if tokExpired.Acquired() {
		t.Fatalf("expected expired hot stripe not to acquire lock")
	}
	if q.HasActiveOrHot() {
		t.Fatalf("expected HasActiveOrHot to reset to false after TTL expiry")
	}
}

func TestRowLockQueue_ZeroAllocColdAcquireIfContended(t *testing.T) {
	q := NewRowLockQueue()
	ctx := context.Background()
	pk := []byte("cold_pk")

	allocs := testing.AllocsPerRun(100, func() {
		tok, err := q.AcquireProactive(ctx, "accounts", pk, DefaultRowLockTimeout)
		if err != nil {
			t.Fatalf("AcquireProactive failed: %v", err)
		}
		if tok.Acquired() {
			q.Release(tok)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs on cold AcquireProactive, got %v", allocs)
	}
}

func TestRowLockQueue_ShouldExtendRetry(t *testing.T) {
	q := NewRowLockQueue()
	if q.ShouldExtendRetry(RowLockToken{}, true) {
		t.Fatalf("expected unacquired token not to extend retry")
	}
	if q.ShouldExtendRetry(RowLockToken{acquired: true}, false) {
		t.Fatalf("expected uncontended token without progress not to extend retry")
	}
	if !q.ShouldExtendRetry(RowLockToken{acquired: true, waited: true}, false) {
		t.Fatalf("expected waited token to extend retry")
	}
	if !q.ShouldExtendRetry(RowLockToken{acquired: true}, true) {
		t.Fatalf("expected token with commit progress to extend retry")
	}
}

func TestRowLockQueue_ContentionStats(t *testing.T) {
	q := NewRowLockQueue()
	ctx := context.Background()
	pk := []byte("hot_pk")

	// Uncontended acquire
	tok, err := q.Acquire(ctx, "orders", pk, DefaultRowLockTimeout)
	if err != nil || !tok.Acquired() {
		t.Fatalf("Acquire failed: tok=%+v err=%v", tok, err)
	}

	// Contended timeout while first holder holds the stripe
	if _, err := q.Acquire(ctx, "orders", pk, 5*time.Millisecond); err != ErrLockTimeout {
		t.Fatalf("expected ErrLockTimeout, got %v", err)
	}

	// Contended wait that succeeds after release
	done := make(chan RowLockToken, 1)
	go func() {
		tok2, err2 := q.Acquire(ctx, "orders", pk, time.Second)
		if err2 != nil {
			t.Errorf("background Acquire failed: %v", err2)
		}
		done <- tok2
	}()
	// Wait until waiterCount > 0 deterministically
	for !q.HasWaiters() {
		time.Sleep(100 * time.Microsecond)
	}
	q.Release(tok)
	tok2 := <-done
	q.Release(tok2)

	st := q.Stats()
	if st.ActiveLocks != 0 || st.ActiveWaiters != 0 {
		t.Fatalf("expected 0 active locks/waiters after release, got %+v", st)
	}
	if st.AcquireTotal != 2 || st.WaitTotal != 2 || st.WaitTimeouts != 1 || st.HotMarksTotal < 3 {
		t.Fatalf("unexpected RowLockQueueStats: %+v", st)
	}
}
