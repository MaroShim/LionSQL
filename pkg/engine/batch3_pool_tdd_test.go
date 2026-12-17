package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"lionsql/pkg/storage/memengine"
)

func TestBatch3_SessionPool_DoubleReleaseNoDeadlock(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	pool := NewSessionPool(eng, PoolConfig{
		MaxWorkers:        4,
		MaxActiveSessions: 2,
		MaxIdleSessions:   2,
		AcquireTimeout:    time.Second,
	})
	defer pool.Close()

	sess, err := pool.AcquireSession()
	if err != nil {
		t.Fatalf("AcquireSession: %v", err)
	}
	pool.ReleaseSession(sess)

	// Force pool closed and release again (double release) — must not block on <-p.semSessions
	done := make(chan struct{})
	go func() {
		_ = pool.Close()
		pool.ReleaseSession(sess)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatalf("DEADLOCK on double ReleaseSession after Close")
	}
}

func TestBatch3_SessionPool_AcquireWorkerAfterClose(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	pool := NewSessionPool(eng, DefaultPoolConfig())
	_ = pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := pool.AcquireWorker(ctx)
	if !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("expected ErrPoolClosed after Close(), got %v", err)
	}
}
