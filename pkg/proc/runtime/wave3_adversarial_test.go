package runtime

import (
	"context"
	"errors"
	"testing"
)

func TestPlanCache_InvalidateEvictsBothMaps(t *testing.T) {
	c := NewPlanCache()
	script := "CREATE PROCEDURE sp_w3 AS BEGIN SELECT 1; END"
	prog, err := c.GetOrCompile(script)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	c.PutByName("sp_w3", prog)
	c.Invalidate("sp_w3")

	if _, ok := c.GetByName("sp_w3"); ok {
		t.Fatalf("expected byName entry to be invalidated")
	}
	if _, exists := c.programs[script]; exists {
		t.Fatalf("expected script-keyed programs entry to be evicted on Invalidate")
	}
}

func TestHandleCatch_DoesNotSwallowCancellation(t *testing.T) {
	f := &VMFrame{catchStack: []int{99}}
	pc := 0
	if err := f.handleCatch(context.Canceled, &pc); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled to propagate out of TRY..CATCH, got %v", err)
	}
	if err := f.handleCatch(context.DeadlineExceeded, &pc); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded to propagate out of TRY..CATCH, got %v", err)
	}
}
