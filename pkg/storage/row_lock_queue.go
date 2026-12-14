package storage

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultRowLockStripes is the fixed power-of-two stripe count (16K) for Passive RowLockQueue.
	DefaultRowLockStripes = 16384
	// DefaultRowLockTimeout is the default maximum wait duration on a hotspot row lock.
	DefaultRowLockTimeout = 500 * time.Millisecond
	// DefaultRowLockHotTTL is how long a stripe remains marked hot after a conflict-driven Acquire.
	DefaultRowLockHotTTL = 200 * time.Millisecond
)

// ErrLockTimeout is returned when waiting for a hotspot row lock exceeds lock_timeout.
var ErrLockTimeout = errors.New("lock wait timeout exceeded")

type rowLockWaiter struct {
	ch   chan struct{}
	next *rowLockWaiter
}

var rowLockWaiterPool = sync.Pool{
	New: func() any {
		return &rowLockWaiter{ch: make(chan struct{}, 1)}
	},
}

type rowLockStripe struct {
	mu           sync.Mutex
	locked       bool
	head         *rowLockWaiter
	tail         *rowLockWaiter
	hotUntilNano atomic.Int64
}

// RowLockToken identifies an acquired stripe lock for zero-allocation release.
type RowLockToken struct {
	stripeIdx uint32
	acquired  bool
	waited    bool
}

// Acquired reports whether this token holds an active stripe lock.
func (t RowLockToken) Acquired() bool { return t.acquired }

// Waited reports whether the caller queued behind an active lock holder before acquiring this token.
func (t RowLockToken) Waited() bool { return t.waited }

// RowLockQueueStats captures contention and hotspot diagnostics for RowLockQueue.
type RowLockQueueStats struct {
	ActiveLocks     int32 `json:"active_locks"`
	ActiveWaiters   int32 `json:"active_waiters"`
	AcquireTotal    int64 `json:"acquire_total"`
	WaitTotal       int64 `json:"wait_total"`
	WaitTimeouts    int64 `json:"wait_timeouts"`
	WaitMicrosTotal int64 `json:"wait_micros_total"`
	HotMarksTotal   int64 `json:"hot_marks_total"`
}

// RowLockQueue is a fixed-stripe passive FIFO lock queue used only after an OCC/MVCC
// write conflict to serialize hotspot retries without overhead on non-conflicting paths.
type RowLockQueue struct {
	stripes         [DefaultRowLockStripes]rowLockStripe
	activeLocks     atomic.Int32
	waiterCount     atomic.Int32
	lastHotNano     atomic.Int64
	acquireTotal    atomic.Int64
	waitTotal       atomic.Int64
	waitTimeouts    atomic.Int64
	waitMicrosTotal atomic.Int64
	hotMarksTotal   atomic.Int64
}

// Stats returns a point-in-time atomic snapshot of RowLockQueue contention metrics.
func (q *RowLockQueue) Stats() RowLockQueueStats {
	if q == nil {
		return RowLockQueueStats{}
	}
	return RowLockQueueStats{
		ActiveLocks:     q.activeLocks.Load(),
		ActiveWaiters:   q.waiterCount.Load(),
		AcquireTotal:    q.acquireTotal.Load(),
		WaitTotal:       q.waitTotal.Load(),
		WaitTimeouts:    q.waitTimeouts.Load(),
		WaitMicrosTotal: q.waitMicrosTotal.Load(),
		HotMarksTotal:   q.hotMarksTotal.Load(),
	}
}

// NewRowLockQueue allocates a new fixed-stripe Passive RowLockQueue.
func NewRowLockQueue() *RowLockQueue {
	return &RowLockQueue{}
}

func rowLockStripeIndex(tableName string, pkBytes []byte) uint32 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	var h uint64 = offset64
	for i := 0; i < len(tableName); i++ {
		c := tableName[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		h ^= uint64(c)
		h *= prime64
	}
	h ^= 0x00
	h *= prime64
	for i := 0; i < len(pkBytes); i++ {
		h ^= uint64(pkBytes[i])
		h *= prime64
	}
	return uint32(h) & (DefaultRowLockStripes - 1)
}

// Acquire acquires the FIFO lock for (tableName, pkBytes), waiting up to timeout or ctx cancellation.
func (q *RowLockQueue) Acquire(ctx context.Context, tableName string, pkBytes []byte, timeout time.Duration) (RowLockToken, error) {
	if q == nil {
		return RowLockToken{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RowLockToken{}, err
	}
	if timeout <= 0 {
		timeout = DefaultRowLockTimeout
	}

	idx := rowLockStripeIndex(tableName, pkBytes)
	s := &q.stripes[idx]

	until := time.Now().UnixNano() + int64(DefaultRowLockHotTTL)
	s.hotUntilNano.Store(until)
	q.lastHotNano.Store(until)
	q.hotMarksTotal.Add(1)

	s.mu.Lock()
	if !s.locked {
		s.locked = true
		q.activeLocks.Add(1)
		q.acquireTotal.Add(1)
		s.mu.Unlock()
		return RowLockToken{stripeIdx: idx, acquired: true}, nil
	}

	return q.enqueueAndWaitLocked(ctx, s, idx, timeout)
}

// AcquireIfContended acquires the lock if another worker is already holding/waiting on this
// stripe or if the stripe was recently marked hot by a conflict-driven Acquire (proactive
// hotspot serialization). When no locks are active and no stripe is hot, it returns immediately
// without acquiring any lock (zero overhead on cold OCC/MVCC paths).
func (q *RowLockQueue) AcquireIfContended(ctx context.Context, tableName string, pkBytes []byte, timeout time.Duration) (RowLockToken, error) {
	if q == nil {
		return RowLockToken{}, nil
	}
	active := q.activeLocks.Load() > 0
	globalHot := q.lastHotNano.Load()
	if !active && globalHot == 0 {
		return RowLockToken{}, nil
	}
	var now int64
	if globalHot != 0 {
		now = time.Now().UnixNano()
	}
	if !active && now >= globalHot {
		q.lastHotNano.CompareAndSwap(globalHot, 0)
		return RowLockToken{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RowLockToken{}, err
	}
	if timeout <= 0 {
		timeout = DefaultRowLockTimeout
	}

	idx := rowLockStripeIndex(tableName, pkBytes)
	s := &q.stripes[idx]
	hot := globalHot != 0 && s.hotUntilNano.Load() > now
	if !active && !hot {
		return RowLockToken{}, nil
	}

	s.mu.Lock()
	if !s.locked {
		if !hot {
			s.mu.Unlock()
			return RowLockToken{}, nil
		}
		s.locked = true
		q.activeLocks.Add(1)
		q.acquireTotal.Add(1)
		s.mu.Unlock()
		return RowLockToken{stripeIdx: idx, acquired: true}, nil
	}

	return q.enqueueAndWaitLocked(ctx, s, idx, timeout)
}

// HasActiveOrHot reports whether any hotspot stripe lock is currently held or
// a stripe was recently marked hot (cooldown resets lastHotNano to 0 on expiry).
func (q *RowLockQueue) HasActiveOrHot() bool {
	return q != nil && (q.activeLocks.Load() > 0 || q.lastHotNano.Load() != 0)
}

// MarkHot marks the stripe for (tableName, pkBytes) as hot for DefaultRowLockHotTTL
// without acquiring or blocking on the lock, enabling proactive serialization on subsequent transactions.
func (q *RowLockQueue) MarkHot(tableName string, pkBytes []byte) {
	if q == nil || tableName == "" || len(pkBytes) == 0 {
		return
	}
	idx := rowLockStripeIndex(tableName, pkBytes)
	until := time.Now().UnixNano() + int64(DefaultRowLockHotTTL)
	q.stripes[idx].hotUntilNano.Store(until)
	q.lastHotNano.Store(until)
	q.hotMarksTotal.Add(1)
}

// AcquireProactive acquires the stripe lock only when the queue has active locks or a recent
// hotspot, avoiding hashing and mutex overhead on cold paths.
func (q *RowLockQueue) AcquireProactive(ctx context.Context, tableName string, pkBytes []byte, timeout time.Duration) (RowLockToken, error) {
	if !q.HasActiveOrHot() {
		return RowLockToken{}, nil
	}
	return q.AcquireIfContended(ctx, tableName, pkBytes, timeout)
}

// ShouldExtendRetry reports whether a conflict retry loop should extend its retry budget
// because the caller holds a hotspot lock with active contention or commit progress.
func (q *RowLockQueue) ShouldExtendRetry(tok RowLockToken, commitsProgressed bool) bool {
	return tok.Acquired() && (tok.Waited() || q.HasWaiters() || commitsProgressed)
}

// HasWaiters reports whether any goroutine is currently waiting in the FIFO queue.
func (q *RowLockQueue) HasWaiters() bool {
	return q != nil && q.waiterCount.Load() > 0
}

func (q *RowLockQueue) enqueueAndWaitLocked(ctx context.Context, s *rowLockStripe, idx uint32, timeout time.Duration) (RowLockToken, error) {
	q.waiterCount.Add(1)
	defer q.waiterCount.Add(-1)
	q.waitTotal.Add(1)
	waitStart := time.Now()

	w := rowLockWaiterPool.Get().(*rowLockWaiter)
	w.next = nil
	select {
	case <-w.ch:
	default:
	}
	if s.tail == nil {
		s.head = w
		s.tail = w
	} else {
		s.tail.next = w
		s.tail = w
	}
	s.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-w.ch:
		q.waitMicrosTotal.Add(time.Since(waitStart).Microseconds())
		q.acquireTotal.Add(1)
		rowLockWaiterPool.Put(w)
		return RowLockToken{stripeIdx: idx, acquired: true, waited: true}, nil
	case <-ctx.Done():
		q.waitMicrosTotal.Add(time.Since(waitStart).Microseconds())
		q.cancelWaiter(s, idx, w)
		return RowLockToken{}, ctx.Err()
	case <-timer.C:
		q.waitMicrosTotal.Add(time.Since(waitStart).Microseconds())
		q.waitTimeouts.Add(1)
		q.cancelWaiter(s, idx, w)
		return RowLockToken{}, ErrLockTimeout
	}
}

func (q *RowLockQueue) cancelWaiter(s *rowLockStripe, idx uint32, w *rowLockWaiter) {
	s.mu.Lock()
	removed := false
	var prev *rowLockWaiter
	for cur := s.head; cur != nil; cur = cur.next {
		if cur == w {
			if prev == nil {
				s.head = cur.next
			} else {
				prev.next = cur.next
			}
			if s.tail == cur {
				s.tail = prev
			}
			cur.next = nil
			removed = true
			break
		}
		prev = cur
	}
	if !removed {
		// Release already popped w and handed ownership via w.ch; drain and pass baton.
		select {
		case <-w.ch:
			if !s.passBatonLocked() {
				q.activeLocks.Add(-1)
			}
		default:
		}
	}
	s.mu.Unlock()
	rowLockWaiterPool.Put(w)
}

func (s *rowLockStripe) passBatonLocked() bool {
	if s.head != nil {
		next := s.head
		s.head = next.next
		if s.head == nil {
			s.tail = nil
		}
		next.next = nil
		next.ch <- struct{}{}
		return true
	}
	s.locked = false
	return false
}

// Release releases a previously acquired RowLockToken, waking the next FIFO waiter if any.
func (q *RowLockQueue) Release(tok RowLockToken) {
	if q == nil || !tok.acquired {
		return
	}
	s := &q.stripes[tok.stripeIdx]
	s.mu.Lock()
	if !s.passBatonLocked() {
		q.activeLocks.Add(-1)
	}
	s.mu.Unlock()
}

// WaitConflictRetryBackoff yields or pauses briefly on repeated conflict retries while holding
// a RowLockToken so an in-flight unqueued writer can finish committing.
func WaitConflictRetryBackoff(ctx context.Context, heldLock RowLockToken, attempt int) error {
	if heldLock.Acquired() && attempt >= 3 {
		shift := attempt - 3
		if shift > 5 {
			shift = 5
		}
		backoff := time.Duration(25<<shift) * time.Microsecond
		if ctx != nil {
			timer := time.NewTimer(backoff)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
		} else {
			time.Sleep(backoff)
		}
		return nil
	}
	runtime.Gosched()
	return nil
}
