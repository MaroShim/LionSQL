package storage

import (
	"testing"
)

// TestJSON_CacheEviction_SliceBoundsProtection verifies that when the DOM cache evicts entries,
// if len(keys) is smaller than evictCount, it safely evicts without slicing out of bounds ([RULE:DefensiveIndexing]).
func TestJSON_CacheEviction_SliceBoundsProtection(t *testing.T) {
	cache := jsonDOMCache{
		items: make(map[string]any),
		keys:  make([]string, 0),
		cap:   10,
	}

	// Manually populate items to cap (10) but keys with fewer entries (e.g. 1)
	for i := 0; i < 10; i++ {
		cache.items[string(rune('a'+i))] = i
	}
	cache.keys = append(cache.keys, "a")

	// Trigger put which attempts eviction (evictCount = cap / 4 = 2, but len(keys) is only 1)
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("PANIC during cache eviction with short keys slice: %v", r)
		}
	}()

	cache.put("new_doc", 999)
	if cache.items["new_doc"] != 999 {
		t.Fatalf("expected new_doc in cache after eviction, got nil")
	}
}
