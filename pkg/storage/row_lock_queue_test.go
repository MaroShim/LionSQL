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
