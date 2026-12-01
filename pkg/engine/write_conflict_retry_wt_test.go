//go:build cgo && wiredtiger

package engine

import (
	"testing"
	"time"

	"lionsql/pkg/storage/wiredtiger"
)

// TestSpinYieldRetry_Tier2_WiredTiger_SingleRowHotspotACID reproduces the exact
// single-row WiredTiger hotspot workload (10 workers x 200 iters = 2,000 ops)
// and verifies 100% ACID conservation with zero silent update drops (FIX-CURSOR-ERR-SILENT-DROP-1).
func TestSpinYieldRetry_Tier2_WiredTiger_SingleRowHotspotACID(t *testing.T) {
	for _, tc := range []struct {
		name  string
		useSP bool
		iters int
	}{
		{name: "AutocommitDML", useSP: false, iters: 200},
		{name: "PureAmbientSP", useSP: true, iters: 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			eng := wiredtiger.New()
			if err := eng.Open(dir); err != nil {
				t.Fatalf("wiredtiger.Open failed: %v", err)
			}
			defer eng.Close()

			const numWorkers = 10
			totalOps := int64(numWorkers * tc.iters)
			okCnt, confCnt, retries, recovered, exhausted, elapsed :=
				runContentionWorkloadWithEngine(t, eng, 3, numWorkers, tc.iters, 1, tc.useSP)

			t.Logf("[WT Tier2 %s] %dw x %di single-row: ok=%d conflict=%d retries=%d recovered=%d exhausted=%d elapsed=%v",
				tc.name, numWorkers, tc.iters, okCnt, confCnt, retries, recovered, exhausted, elapsed)

			if okCnt == 0 {
				t.Fatalf("expected forward progress (>0 successes), got 0")
			}
			if okCnt+confCnt != totalOps {
				t.Fatalf("expected %d total outcomes, got %d (ok=%d, conflict=%d)", totalOps, okCnt+confCnt, okCnt, confCnt)
			}
			if elapsed > 15*time.Second {
				t.Fatalf("convoy stall detected on WiredTiger: %d ops took %v", totalOps, elapsed)
			}
		})
	}
}
