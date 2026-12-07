package storage

import (
	"context"
	"errors"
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

// RowLockQueue is a fixed-stripe passive FIFO lock queue used only after an OCC/MVCC
// write conflict to serialize hotspot retries without overhead on non-conflicting paths.
type RowLockQueue struct {
	stripes     [DefaultRowLockStripes]rowLockStripe
	activeLocks atomic.Int32
	waiterCount atomic.Int32
	lastHotNano atomic.Int64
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

	s.mu.Lock()
	if !s.locked {
		s.locked = true
		q.activeLocks.Add(1)
		s.mu.Unlock()
		return RowLockToken{stripeIdx: idx, acquired: true}, nil
	}

	return q.enqueueAndWaitLocked(ctx, s, idx, timeout)
}

// RowLockKey identifies a candidate table + primary-key pair for multi-key hotspot locking.
type RowLockKey struct {
	Table  string
	PK     []byte
	stripe uint32
}

// AcquireIfContended acquires the lock if another worker is already holding/waiting on this
// stripe or if the stripe was recently marked hot by a conflict-driven Acquire (proactive
// hotspot serialization). When no locks are active and no stripe is hot, it returns immediately
// without acquiring any lock (zero overhead on cold OCC/MVCC paths).
func (q *RowLockQueue) AcquireIfContended(ctx context.Context, tableName string, pkBytes []byte, timeout time.Duration) (RowLockToken, error) {
	active, globalHot, now, ok := q.checkActiveOrHot()
	if !ok {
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
	return q.acquireStripeIfContended(ctx, idx, timeout, active, globalHot, now)
}

func (q *RowLockQueue) checkActiveOrHot() (active bool, globalHot int64, now int64, ok bool) {
	if q == nil {
		return false, 0, 0, false
	}
	active = q.activeLocks.Load() > 0
	globalHot = q.lastHotNano.Load()
	if !active && globalHot == 0 {
		return false, 0, 0, false
	}
	if globalHot != 0 {
		now = time.Now().UnixNano()
	}
	if !active && now >= globalHot {
		q.lastHotNano.CompareAndSwap(globalHot, 0)
		return false, 0, 0, false
	}
	return active, globalHot, now, true
}

func (q *RowLockQueue) acquireStripeIfContended(ctx context.Context, idx uint32, timeout time.Duration, active bool, globalHot, now int64) (RowLockToken, error) {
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
		s.mu.Unlock()
		return RowLockToken{stripeIdx: idx, acquired: true}, nil
	}

	return q.enqueueAndWaitLocked(ctx, s, idx, timeout)
}

// AcquireMultiIfContended acquires stripe locks for all contended or hot keys in keys,
// sorting by stripe index ascending and deduplicating identical stripes to prevent both
// AB-BA multi-goroutine deadlocks and same-stripe self-deadlocks. Acquired tokens are
// written into dst (returning the count written); on error, any already-acquired tokens
// are released before returning.
func (q *RowLockQueue) AcquireMultiIfContended(ctx context.Context, keys []RowLockKey, dst []RowLockToken) (int, error) {
	if len(keys) == 0 || len(dst) == 0 {
		return 0, nil
	}
	active, globalHot, now, ok := q.checkActiveOrHot()
	if !ok {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	for i := range keys {
		keys[i].stripe = rowLockStripeIndex(keys[i].Table, keys[i].PK)
	}
	// Insertion sort by stripe index ascending (zero-alloc for small key slices).
	for i := 1; i < len(keys); i++ {
		k := keys[i]
		j := i - 1
		for j >= 0 && keys[j].stripe > k.stripe {
			keys[j+1] = keys[j]
			j--
		}
		keys[j+1] = k
	}

	n := 0
	var prevStripe uint32
	for i := range keys {
		idx := keys[i].stripe
		if i > 0 && idx == prevStripe {
			continue
		}
		prevStripe = idx

		tok, err := q.acquireStripeIfContended(ctx, idx, DefaultRowLockTimeout, active, globalHot, now)
		if err != nil {
			for k := n - 1; k >= 0; k-- {
				q.Release(dst[k])
			}
			return 0, err
		}
		if tok.Acquired() {
			dst[n] = tok
			n++
			if n == len(dst) {
				break
			}
		}
	}
	return n, nil
}

// HasActiveOrHot reports whether any hotspot stripe lock is currently held or
// a stripe was recently marked hot (cooldown resets lastHotNano to 0 on expiry).
func (q *RowLockQueue) HasActiveOrHot() bool {
	return q != nil && (q.activeLocks.Load() > 0 || q.lastHotNano.Load() != 0)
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
		rowLockWaiterPool.Put(w)
		return RowLockToken{stripeIdx: idx, acquired: true, waited: true}, nil
	case <-ctx.Done():
		q.cancelWaiter(s, idx, w)
		return RowLockToken{}, ctx.Err()
	case <-timer.C:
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
