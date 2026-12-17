package engine

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/execution"
	"lionsql/pkg/storage"
)

var (
	ErrPoolClosed    = errors.New("session pool is closed")
	ErrPoolTimeout   = errors.New("timeout waiting for available session from pool")
	ErrPoolExhausted = errors.New("maximum active sessions reached and queue full")
)

// PoolConfig specifies parameters for the built-in Goroutine Connection Pooler.
type PoolConfig struct {
	MaxWorkers        int           // Maximum concurrent query execution workers
	MaxActiveSessions int           // Hard upper bound on concurrently leased storage sessions (default 256)
	MaxIdleSessions   int           // Maximum cached idle storage sessions (default 256)
	AcquireTimeout    time.Duration // Timeout for waiting for a worker/session from the pool
	IdleSessionTTL    time.Duration // Maximum idle time before an idle session is reaped (default 30m)
	SweepInterval     time.Duration // Interval for background TTL reaping and periodic session reset (default 5m)
}

// DefaultPoolConfig returns sensible production defaults for connection pooling.
func DefaultPoolConfig() PoolConfig {
	workers := runtime.NumCPU() * 4
	if workers < 16 {
		workers = 16
	}
	maxActive := 256
	if workers > maxActive {
		maxActive = workers
	}
	return PoolConfig{
		MaxWorkers:        workers,
		MaxActiveSessions: maxActive,
		MaxIdleSessions:   256,
		AcquireTimeout:    10 * time.Second,
		IdleSessionTTL:    30 * time.Minute,
		SweepInterval:     5 * time.Minute,
	}
}

// PoolStats holds snapshot metrics for monitoring the connection pool.
type PoolStats struct {
	MaxWorkers        int   `json:"max_workers"`
	MaxActiveSessions int   `json:"max_active_sessions"`
	MaxIdleSessions   int   `json:"max_idle_sessions"`
	ActiveWorkers     int64 `json:"active_workers"`
	ActiveSessions    int64 `json:"active_sessions"`
	IdleSessions      int   `json:"idle_sessions"`
	QueuedRequests    int64 `json:"queued_requests"`
	SessionWaits      int64 `json:"session_waits"`
	SessionTimeouts   int64 `json:"session_timeouts"`
	TotalAcquired     int64 `json:"total_acquired"`
	TotalReleased     int64 `json:"total_released"`
	TotalTimeouts     int64 `json:"total_timeouts"`
	WaitDurationNano  int64 `json:"wait_duration_ns"`
}

type idleSessionItem struct {
	sess      storage.Session
	idleTime  time.Time
	lastReset time.Time
}

// SessionPool manages multiplexed access to storage engine sessions across thousands of client connections.
type SessionPool struct {
	engine storage.Engine
	config PoolConfig

	idleCh      chan idleSessionItem // lock-free buffered LIFO/FIFO cache of warm idle sessions
	semWorkers  chan struct{}        // limits concurrent active execution workers
	semSessions chan struct{}        // hard upper bound on active storage sessions ([RULE:BoundedBuffers])
	closed      atomic.Bool

	stopCh    chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once

	// Realtime metrics
	activeWorkers    int64
	activeSessions   int64
	queuedRequests   int64
	sessionWaits     int64
	sessionTimeouts  int64
	totalAcquired    int64
	totalReleased    int64
	totalTimeouts    int64
	waitDurationNano int64
}

// NewSessionPool creates a new Goroutine Connection Pooler for the given storage engine.
func NewSessionPool(eng storage.Engine, cfg PoolConfig) *SessionPool {
	if cfg.MaxWorkers <= 0 {
		cfg.MaxWorkers = runtime.NumCPU() * 4
		if cfg.MaxWorkers < 16 {
			cfg.MaxWorkers = 16
		}
	}
	if cfg.MaxActiveSessions <= 0 {
		cfg.MaxActiveSessions = 256
		if cfg.MaxWorkers > cfg.MaxActiveSessions {
			cfg.MaxActiveSessions = cfg.MaxWorkers
		}
	}
	if cfg.MaxIdleSessions <= 0 {
		cfg.MaxIdleSessions = cfg.MaxActiveSessions
		if cfg.MaxIdleSessions > 256 {
			cfg.MaxIdleSessions = 256
		}
	}
	if cfg.AcquireTimeout <= 0 {
		cfg.AcquireTimeout = 10 * time.Second
	}
	if cfg.IdleSessionTTL <= 0 {
		cfg.IdleSessionTTL = 30 * time.Minute
	}
	if cfg.SweepInterval <= 0 {
		cfg.SweepInterval = 5 * time.Minute
		if cfg.IdleSessionTTL < cfg.SweepInterval {
			cfg.SweepInterval = cfg.IdleSessionTTL
		}
		if cfg.SweepInterval < 10*time.Millisecond {
			cfg.SweepInterval = 10 * time.Millisecond
		}
	}

	// Reserve at least 40% of MaxWorkers for single-row OLTP by capping parallel OLAP workers at 60%.
	olapCap := (cfg.MaxWorkers * 60) / 100
	if olapCap < 2 {
		olapCap = 2
	}
	execution.SetMaxParallelOLAPWorkers(olapCap)

	p := &SessionPool{
		engine:      eng,
		config:      cfg,
		idleCh:      make(chan idleSessionItem, cfg.MaxIdleSessions),
		semWorkers:  make(chan struct{}, cfg.MaxWorkers),
		semSessions: make(chan struct{}, cfg.MaxActiveSessions),
		stopCh:      make(chan struct{}),
	}
	p.wg.Add(1)
	go p.sweepLoop()
	return p
}

// AcquireWorker acquires a slot in the concurrent execution worker pool with backpressure.
func (p *SessionPool) AcquireWorker(ctx context.Context) error {
	if p.closed.Load() {
		return ErrPoolClosed
	}
	atomic.AddInt64(&p.queuedRequests, 1)
	defer atomic.AddInt64(&p.queuedRequests, -1)

	start := time.Now()

	timeout := p.config.AcquireTimeout
	var timer *time.Timer
	var timeoutCh <-chan time.Time

	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		timeoutCh = timer.C
	}

	select {
	case <-p.stopCh:
		return ErrPoolClosed
	case <-ctx.Done():
		return ctx.Err()
	case <-timeoutCh:
		atomic.AddInt64(&p.totalTimeouts, 1)
		return ErrPoolTimeout
	case p.semWorkers <- struct{}{}:
		waitNs := time.Since(start).Nanoseconds()
		atomic.AddInt64(&p.waitDurationNano, waitNs)
		atomic.AddInt64(&p.activeWorkers, 1)
		return nil
	}
}

// ReleaseWorker frees a slot in the concurrent execution worker pool.
func (p *SessionPool) ReleaseWorker() {
	select {
	case <-p.semWorkers:
		atomic.AddInt64(&p.activeWorkers, -1)
	default:
	}
}

// AcquireSession retrieves an idle storage session from the pool or allocates a new one
// within the MaxActiveSessions bound.
func (p *SessionPool) AcquireSession() (storage.Session, error) {
	return p.AcquireSessionContext(context.Background())
}

// AcquireSessionContext retrieves an idle storage session from the bounded pool or creates
// a new one if below MaxActiveSessions, applying backpressure if all slots are in use.
func (p *SessionPool) AcquireSessionContext(ctx context.Context) (storage.Session, error) {
	if p.closed.Load() {
		return nil, ErrPoolClosed
	}

	// Fast-path non-blocking semaphore acquisition
	select {
	case p.semSessions <- struct{}{}:
	default:
		atomic.AddInt64(&p.sessionWaits, 1)
		timeout := p.config.AcquireTimeout
		var timer *time.Timer
		var timeoutCh <-chan time.Time
		if timeout > 0 {
			timer = time.NewTimer(timeout)
			defer timer.Stop()
			timeoutCh = timer.C
		}
		select {
		case <-p.stopCh:
			return nil, ErrPoolClosed
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timeoutCh:
			atomic.AddInt64(&p.sessionTimeouts, 1)
			return nil, ErrPoolTimeout
		case p.semSessions <- struct{}{}:
		}
	}

	if p.closed.Load() {
		<-p.semSessions
		return nil, ErrPoolClosed
	}

	// Try lock-free idle channel cache first
	for {
		select {
		case item, ok := <-p.idleCh:
			if !ok {
				<-p.semSessions
				return nil, ErrPoolClosed
			}
			if p.config.IdleSessionTTL > 0 && time.Since(item.idleTime) > p.config.IdleSessionTTL {
				_ = item.sess.Close()
				continue
			}
			atomic.AddInt64(&p.activeSessions, 1)
			atomic.AddInt64(&p.totalAcquired, 1)
			return item.sess, nil
		default:
			goto allocNew
		}
	}

allocNew:
	sess, err := p.engine.NewSession()
	if err != nil {
		<-p.semSessions
		return nil, err
	}

	atomic.AddInt64(&p.activeSessions, 1)
	atomic.AddInt64(&p.totalAcquired, 1)
	return sess, nil
}

// ReleaseSession resets and returns an idle storage session back to the pool,
// or closes it if the pool is closed or full.
func (p *SessionPool) ReleaseSession(sess storage.Session) {
	p.releaseSessionInternal(sess, true)
}

// ReleaseCleanSession returns a session whose autocommit transaction has already cleanly
// ended without calling CGo Reset(), preserving WiredTiger cursor caches for hot point lookups.
func (p *SessionPool) ReleaseCleanSession(sess storage.Session) {
	p.releaseSessionInternal(sess, false)
}

func (p *SessionPool) releaseSessionInternal(sess storage.Session, reset bool) {
	if sess == nil {
		return
	}

	atomic.AddInt64(&p.activeSessions, -1)
	atomic.AddInt64(&p.totalReleased, 1)

	if reset {
		if r, ok := sess.(interface{ Reset() error }); ok {
			if err := r.Reset(); err != nil {
				_ = sess.Close()
				select {
				case <-p.semSessions:
				default:
				}
				return
			}
		}
	}

	if p.closed.Load() {
		_ = sess.Close()
		select {
		case <-p.semSessions:
		default:
		}
		return
	}

	now := time.Now()
	item := idleSessionItem{
		sess:      sess,
		idleTime:  now,
		lastReset: now,
	}

	select {
	case p.idleCh <- item:
		// If Close() raced concurrently and already drained idleCh, reclaim and close immediately.
		if p.closed.Load() {
			select {
			case leaked := <-p.idleCh:
				_ = leaked.sess.Close()
			default:
			}
		}
	default:
		_ = sess.Close()
	}

	select {
	case <-p.semSessions:
	default:
	}
}

func (p *SessionPool) sweepLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(p.config.SweepInterval)
	defer ticker.Stop()

	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			p.Sweep()
		}
	}
}

// Sweep expires idle sessions exceeding IdleSessionTTL across the entire pool
// and resets remaining idle sessions that have been inactive for SweepInterval
// so WiredTiger's sweep-server does not emit 60-minute idle session warnings.
func (p *SessionPool) Sweep() (closedCount, resetCount int) {
	if p.closed.Load() {
		return 0, 0
	}
	now := time.Now()
	n := len(p.idleCh)
	if n == 0 {
		return 0, 0
	}

	var kept []idleSessionItem
	for i := 0; i < n; i++ {
		select {
		case item := <-p.idleCh:
			if p.config.IdleSessionTTL > 0 && now.Sub(item.idleTime) > p.config.IdleSessionTTL {
				_ = item.sess.Close()
				closedCount++
			} else if p.config.SweepInterval > 0 && now.Sub(item.lastReset) >= p.config.SweepInterval {
				if r, ok := item.sess.(interface{ Reset() error }); ok {
					if err := r.Reset(); err != nil {
						_ = item.sess.Close()
						closedCount++
						continue
					}
				}
				resetCount++
				item.lastReset = time.Now()
				kept = append(kept, item)
			} else {
				kept = append(kept, item)
			}
		default:
		}
	}

	for _, item := range kept {
		if p.closed.Load() {
			_ = item.sess.Close()
			closedCount++
			continue
		}
		select {
		case p.idleCh <- item:
		default:
			_ = item.sess.Close()
			closedCount++
		}
	}
	return closedCount, resetCount
}

// Stats returns a snapshot of current connection pool and worker metrics.
func (p *SessionPool) Stats() PoolStats {
	return PoolStats{
		MaxWorkers:        p.config.MaxWorkers,
		MaxActiveSessions: p.config.MaxActiveSessions,
		MaxIdleSessions:   p.config.MaxIdleSessions,
		ActiveWorkers:     atomic.LoadInt64(&p.activeWorkers),
		ActiveSessions:    atomic.LoadInt64(&p.activeSessions),
		IdleSessions:      len(p.idleCh),
		QueuedRequests:    atomic.LoadInt64(&p.queuedRequests),
		SessionWaits:      atomic.LoadInt64(&p.sessionWaits),
		SessionTimeouts:   atomic.LoadInt64(&p.sessionTimeouts),
		TotalAcquired:     atomic.LoadInt64(&p.totalAcquired),
		TotalReleased:     atomic.LoadInt64(&p.totalReleased),
		TotalTimeouts:     atomic.LoadInt64(&p.totalTimeouts),
		WaitDurationNano:  atomic.LoadInt64(&p.waitDurationNano),
	}
}

// Close stops the background sweep goroutine and closes all idle sessions in the pool.
func (p *SessionPool) Close() error {
	p.closeOnce.Do(func() {
		p.closed.Store(true)
		close(p.stopCh)
		p.wg.Wait()

		for {
			select {
			case item := <-p.idleCh:
				_ = item.sess.Close()
			default:
				return
			}
		}
	})
	return nil
}
