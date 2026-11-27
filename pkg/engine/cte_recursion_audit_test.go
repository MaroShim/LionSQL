package engine

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestCTE_ParseMaxRecursion_LiteralContamination verifies that string literals or comments containing
// 'MAXRECURSION 0' do not corrupt parseMaxRecursion into allowing infinite recursion ([AUDIT-CTE-RECURSION-CONTEXT-GUARD-1]).
func TestCTE_ParseMaxRecursion_LiteralContamination(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()

	// Query contains string literal 'MAXRECURSION 0' but NO OPTION clause.
	// It should terminate at default MAXRECURSION 100 with standard Msg 530 error, NOT loop infinitely.
	query := `WITH cte AS (
		SELECT 1 AS n, 'MAXRECURSION 0' AS note
		UNION ALL
		SELECT n + 1, note FROM cte
	)
	SELECT * FROM cte;`

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := coord.ExecuteSessionSQLContext(ctx, "sess-cte-audit-1", query)
	if err == nil {
		t.Fatalf("expected maximum recursion 100 exhaustion error, got nil")
	}
	if !strings.Contains(err.Error(), "maximum recursion 100 has been exhausted") {
		t.Fatalf("expected maximum recursion 100 error, got: %v", err)
	}
}

// TestCTE_CooperativeCancellation_ImmediateAbort verifies that a long-running or infinite recursive CTE
// terminates immediately when the query context is canceled ([RULE:CooperativeAbort]).
func TestCTE_CooperativeCancellation_ImmediateAbort(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()

	query := `WITH cte AS (
		SELECT 1 AS n
		UNION ALL
		SELECT n + 1 FROM cte
	)
	SELECT * FROM cte OPTION (MAXRECURSION 0);`

	ctx, cancel := context.WithCancel(context.Background())

	// Cancel after 30ms while query is in flight
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err := coord.ExecuteSessionSQLContext(ctx, "sess-cte-audit-2", query)
	duration := time.Since(start)

	if err == nil {
		t.Fatalf("expected context cancellation error, got nil")
	}
	if duration > 1*time.Second {
		t.Fatalf("cooperative abort took too long (%v), loop did not check ctx.Done() promptly", duration)
	}
}

// TestCTE_MaxRecursionZero_CappedAtUpperLimit verifies that OPTION (MAXRECURSION 0) is bounded
// by the standard SQL Server ceiling (32767) rather than running unboundedly to OOM ([RULE:BoundedRecursion]).
func TestCTE_MaxRecursionZero_CappedAtUpperLimit(t *testing.T) {
	// MAXRECURSION 0 should allow up to 32767 iterations, but if unhalted must exhaust at 32767
	limit := parseMaxRecursion("SELECT * FROM t OPTION (MAXRECURSION 0);")
	if limit != 32767 {
		t.Fatalf("expected MAXRECURSION 0 to be normalized to 32767 upper bound, got: %d", limit)
	}
}
