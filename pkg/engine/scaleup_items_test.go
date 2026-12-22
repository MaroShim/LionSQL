package engine

import (
	"strings"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

type mockCompactEngine struct {
	*memengine.Engine
	mu        sync.Mutex
	compacted []string
}

func (m *mockCompactEngine) CompactTable(tableName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.compacted = append(m.compacted, tableName)
	return nil
}

func TestScaleUp_WTCacheAndEvictionAutoScaling(t *testing.T) {
	if got := wiredtiger.ResolveAutoWTCacheSize(0); got != "500M" {
		t.Fatalf("expected 500M for 0 RAM, got %q", got)
	}
	// 16 GiB * 35% = 5.6 GiB = 5734M
	if got := wiredtiger.ResolveAutoWTCacheSize(16 * 1024 * 1024 * 1024); got != "5734M" {
		t.Fatalf("expected 5734M for 16GiB RAM, got %q", got)
	}
	// Cap at 64G for huge RAM
	if got := wiredtiger.ResolveAutoWTCacheSize(512 * 1024 * 1024 * 1024); got != "64G" {
		t.Fatalf("expected 64G cap for 512GiB RAM, got %q", got)
	}

	if minT, maxT := wiredtiger.ResolveAutoEvictionThreads(4); minT != 2 || maxT != 4 {
		t.Fatalf("expected (2,4) for 4 CPUs, got (%d,%d)", minT, maxT)
	}
	if minT, maxT := wiredtiger.ResolveAutoEvictionThreads(32); minT != 8 || maxT != 16 {
		t.Fatalf("expected (8,16) for 32 CPUs, got (%d,%d)", minT, maxT)
	}
	if minT, maxT := wiredtiger.ResolveAutoEvictionThreads(64); minT != 16 || maxT != 20 {
		t.Fatalf("expected (16,20) cap for 64 CPUs, got (%d,%d)", minT, maxT)
	}

	cfg := wiredtiger.BuildWiredTigerAutoOpenConfig("auto", 0, 16*1024*1024*1024, 32)
	if !strings.Contains(cfg, "cache_size=5734M") {
		t.Fatalf("expected auto cache_size=5734M in %q", cfg)
	}
	if !strings.Contains(cfg, "eviction=(threads_min=8,threads_max=16)") {
		t.Fatalf("expected eviction=(threads_min=8,threads_max=16) in %q", cfg)
	}
	if strings.Contains(cfg, "transaction_sync") {
		t.Fatalf("Invariant 10 violation: transaction_sync in %q", cfg)
	}
}

func TestScaleUp_VacuumCallsTableCompactor(t *testing.T) {
	eng := &mockCompactEngine{Engine: memengine.New()}
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("s1", "CREATE TABLE items (id INT PRIMARY KEY, val INT)"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s1", "VACUUM items"); err != nil {
		t.Fatalf("VACUUM items failed: %v", err)
	}

	eng.mu.Lock()
	defer eng.mu.Unlock()
	if len(eng.compacted) != 1 || eng.compacted[0] != "items" {
		t.Fatalf("expected CompactTable(items), got %v", eng.compacted)
	}
}

func TestScaleUp_RecordNonWALMutationTriggersAutoAnalyzer(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	// Simulate an engine without WALHookAppender (such as WiredTiger)
	coord.hasWALHook = false
	coord.autoAnalyzer = NewAutoAnalyzer(coord, AutoAnalyzeConfig{
		Enabled:      true,
		MinThreshold: 5,
		ScaleFactor:  0.1,
	})

	if _, err := coord.ExecuteSessionSQL("s1", "CREATE TABLE events (id INT PRIMARY KEY, kind VARCHAR)"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s1", "INSERT INTO events VALUES (1, 'a'), (2, 'b'), (3, 'c'), (4, 'd'), (5, 'e')"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	coord.RecordNonWALMutation("events", 5)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ts := cat.ListTableStats()["events"]; ts != nil && len(ts.Columns) == 2 && ts.RowCount >= 5 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	var _ storage.TableCompactor = (*mockCompactEngine)(nil)
	t.Fatalf("expected AutoAnalyzer to refresh stats via RecordNonWALMutation")
}
