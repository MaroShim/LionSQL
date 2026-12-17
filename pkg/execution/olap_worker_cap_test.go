package execution

import (
	"context"
	"testing"
	"time"
)

func TestParallelOLAPWorkerCap_AcquireAndRelease(t *testing.T) {
	prev := MaxParallelOLAPWorkers()
	defer SetMaxParallelOLAPWorkers(prev)

	SetMaxParallelOLAPWorkers(4)
	if got := MaxParallelOLAPWorkers(); got != 4 {
		t.Fatalf("expected cap=4, got %d", got)
	}

	// First caller requests 8 slots, should be capped at 4.
	ctx := context.Background()
	acq1, rel1, err := AcquireParallelOLAPWorkers(ctx, 8)
	if err != nil {
		t.Fatalf("AcquireParallelOLAPWorkers failed: %v", err)
	}
	if acq1 != 4 {
		t.Fatalf("expected acquired=4, got %d", acq1)
	}

	// Second caller with short timeout should cancel cleanly because all 4 slots are busy.
	ctxShort, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, _, err := AcquireParallelOLAPWorkers(ctxShort, 2); err == nil {
		t.Fatalf("expected context deadline exceeded when OLAP cap is saturated")
	}

	// Release (idempotent double-call check) and verify new caller acquires immediately.
	rel1()
	rel1()

	acq2, rel2, err := AcquireParallelOLAPWorkers(ctx, 2)
	if err != nil {
		t.Fatalf("AcquireParallelOLAPWorkers after release failed: %v", err)
	}
	if acq2 != 2 {
		t.Fatalf("expected acquired=2, got %d", acq2)
	}
	rel2()
}
