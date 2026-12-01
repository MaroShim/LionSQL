//go:build cgo && wiredtiger

package engine

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/wiredtiger"
)

// TestSessionPooling_2500Clients_WiredTiger_ZeroSessionLimitError verifies ARCH-TRUE-SESSION-POOLING-10K-1:
// 2,500 distinct ClientSessions multiplex onto a hard-bounded SessionPool (MaxActiveSessions=64)
// on a WiredTiger engine configured with session_max=128, experiencing zero -31802 errors and
// returning ActiveSessions to 0 once queries and transactions finish.
func TestSessionPooling_2500Clients_WiredTiger_ZeroSessionLimitError(t *testing.T) {
	dir := t.TempDir()
	wtEng := wiredtiger.New()
	wtEng.SetSessionMax(128)
	if err := wtEng.Open(dir); err != nil {
		t.Fatalf("failed to open wiredtiger engine: %v", err)
	}
	defer wtEng.Close()

	cat := catalog.New(wtEng)
	cfg := DefaultConfig()
	cfg.PoolConfig = PoolConfig{
		MaxWorkers:        32,
		MaxIdleSessions:   64,
		MaxActiveSessions: 64,
		AcquireTimeout:    15 * time.Second,
	}
	coord := NewCoordinator(cat, wtEng, cfg)
	coord.SetMaxConnections(5000)
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE pool_10k_test (id INT PRIMARY KEY, val INT);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	for i := 1; i <= 200; i++ {
		if _, err := coord.ExecuteSQL(fmt.Sprintf("INSERT INTO pool_10k_test VALUES (%d, %d);", i, i*10)); err != nil {
			t.Fatalf("INSERT %d failed: %v", i, err)
		}
	}

	const totalClients = 2500
	const concurrency = 64

	var wg sync.WaitGroup
	var nextClient atomic.Int64
	var errCount atomic.Int64
	var sessionLimitErrs atomic.Int64
	var maxObservedActive atomic.Int64

	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				idx := int(nextClient.Add(1) - 1)
				if idx >= totalClients {
					return
				}
				sessID := fmt.Sprintf("pg-pool-client-%d", idx)
				rowID := (idx % 200) + 1

				// 1. Autocommit fast-path point lookup
				res, err := coord.ExecutePointLookup(sessID, "pool_10k_test", storage.IntValue(int64(rowID)), []string{"id", "val"})
				if err != nil {
					errCount.Add(1)
					if strings.Contains(err.Error(), "-31802") || strings.Contains(err.Error(), "session_max") {
						sessionLimitErrs.Add(1)
					}
					continue
				}
				if res == nil || len(res.Rows) != 1 {
					errCount.Add(1)
				}

				// 2. Autocommit SQL query with session variable state
				if _, err := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("SELECT val FROM pool_10k_test WHERE id = %d;", rowID)); err != nil {
					errCount.Add(1)
					if strings.Contains(err.Error(), "-31802") || strings.Contains(err.Error(), "session_max") {
						sessionLimitErrs.Add(1)
					}
					continue
				}

				// 3. Periodic explicit transaction (BEGIN -> SELECT -> COMMIT)
				if idx%10 == 0 {
					if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN;"); err != nil {
						errCount.Add(1)
						if strings.Contains(err.Error(), "-31802") || strings.Contains(err.Error(), "session_max") {
							sessionLimitErrs.Add(1)
						}
						continue
					}
					_, _ = coord.ExecuteSessionSQL(sessID, fmt.Sprintf("SELECT val FROM pool_10k_test WHERE id = %d;", rowID))
					if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT;"); err != nil {
						errCount.Add(1)
					}
				}

				active := int64(coord.pool.Stats().ActiveSessions)
				for {
					prev := maxObservedActive.Load()
					if active <= prev || maxObservedActive.CompareAndSwap(prev, active) {
						break
					}
				}
			}
		}()
	}

	wg.Wait()

	if sessionLimitErrs.Load() > 0 {
		t.Fatalf("observed %d WiredTiger session_max (-31802) errors!", sessionLimitErrs.Load())
	}
	if errCount.Load() > 0 {
		t.Fatalf("observed %d unexpected query errors across 2,500 clients", errCount.Load())
	}
	if maxObservedActive.Load() > 64 {
		t.Fatalf("MaxActiveSessions bound violated: observed %d > 64", maxObservedActive.Load())
	}

	stats := coord.pool.Stats()
	if stats.ActiveSessions != 0 {
		t.Fatalf("expected ActiveSessions == 0 after all 2,500 clients became idle, got %d", stats.ActiveSessions)
	}

	// Verify all 2,500 ClientSessions remain registered with cs.Session == nil (detached)
	for _, sampleID := range []string{"pg-pool-client-0", "pg-pool-client-1249", "pg-pool-client-2499"} {
		cs := coord.GetSession(sampleID)
		if cs == nil {
			t.Fatalf("expected ClientSession %s to remain registered", sampleID)
		}
		cs.Mu.Lock()
		pinned := cs.Session != nil
		cs.Mu.Unlock()
		if pinned {
			t.Fatalf("expected ClientSession %s to have detached cs.Session == nil while idle", sampleID)
		}
	}
}
