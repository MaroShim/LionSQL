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

func TestRowLockQueue_AcquireMultiIfContended_OrderingDedupAndRollback(t *testing.T) {
	q := NewRowLockQueue()
	ctx := context.Background()

	// Seed two hot stripes.
	t1, err := q.Acquire(ctx, "tellers", []byte("3"), DefaultRowLockTimeout)
	if err != nil {
		t.Fatalf("seed tellers failed: %v", err)
	}
	q.Release(t1)
	t2, err := q.Acquire(ctx, "branches", []byte("1"), DefaultRowLockTimeout)
	if err != nil {
		t.Fatalf("seed branches failed: %v", err)
	}
	q.Release(t2)

	// 1. Acquiring both hot keys + a cold key + a duplicate key must yield 2 unique tokens (no self-deadlock).
	var dst [4]RowLockToken
	keys := []RowLockKey{
		{Table: "accounts", PK: []byte("42")}, // cold
		{Table: "tellers", PK: []byte("3")},   // hot
		{Table: "branches", PK: []byte("1")},  // hot
		{Table: "branches", PK: []byte("1")},  // duplicate stripe -> deduped
	}
	n, err := q.AcquireMultiIfContended(ctx, keys, dst[:])
	if err != nil {
		t.Fatalf("AcquireMultiIfContended failed: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 unique hot tokens, got %d", n)
	}
	for i := 0; i < n; i++ {
		q.Release(dst[i])
	}
	if q.activeLocks.Load() != 0 {
		t.Fatalf("expected 0 activeLocks after release, got %d", q.activeLocks.Load())
	}

	// 2. Partial failure: hold the higher stripe index, then cancel ctx while acquiring both.
	sT := rowLockStripeIndex("tellers", []byte("3"))
	sB := rowLockStripeIndex("branches", []byte("1"))
	higherTbl, higherPK := "branches", []byte("1")
	if sT > sB {
		higherTbl, higherPK = "tellers", []byte("3")
	}
	blocker, err := q.Acquire(ctx, higherTbl, higherPK, DefaultRowLockTimeout)
	if err != nil {
		t.Fatalf("blocker Acquire failed: %v", err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	// Use a fresh non-canceled context only for the 2nd step? No: if ctx is already canceled,
	// AcquireMultiIfContended fails at ctx.Err(). To test rollback of 1st acquired token,
	// use a deadline that expires while waiting on the 2nd (held) stripe.
	_ = cancelCtx
	timeoutCtx, cancelTimeout := context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancelTimeout()
	failKeys := []RowLockKey{
		{Table: "tellers", PK: []byte("3")},
		{Table: "branches", PK: []byte("1")},
	}
	nFail, err := q.AcquireMultiIfContended(timeoutCtx, failKeys, dst[:])
	if err == nil {
		for i := 0; i < nFail; i++ {
			q.Release(dst[i])
		}
		q.Release(blocker)
		t.Fatalf("expected timeout error when higher stripe is held")
	}
	q.Release(blocker)
	if q.activeLocks.Load() != 0 {
		t.Fatalf("expected rollback release to leave 0 activeLocks, got %d", q.activeLocks.Load())
	}
}

func TestRowLockQueue_ZeroAllocColdAcquireMulti(t *testing.T) {
	q := NewRowLockQueue()
	ctx := context.Background()
	var dst [4]RowLockToken
	var keysBuf [3]RowLockKey
	keysBuf[0] = RowLockKey{Table: "accounts", PK: []byte("1")}
	keysBuf[1] = RowLockKey{Table: "tellers", PK: []byte("2")}
	keysBuf[2] = RowLockKey{Table: "branches", PK: []byte("3")}

	allocs := testing.AllocsPerRun(100, func() {
		n, err := q.AcquireMultiIfContended(ctx, keysBuf[:], dst[:])
		if err != nil {
			t.Fatalf("AcquireMultiIfContended cold failed: %v", err)
		}
		if n != 0 {
			t.Fatalf("expected 0 tokens on cold path, got %d", n)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs on cold AcquireMultiIfContended, got %v", allocs)
	}
}
