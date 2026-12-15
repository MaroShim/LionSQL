package storage

import (
	"fmt"
	"strings"
	"testing"
)

func TestPutTupleBuffer_DropsOversizedBuffers(t *testing.T) {
	// Put a 1MB oversized buffer into PutTupleBuffer; it must NOT be retained in tupleBufferPool.
	big := make([]byte, 0, 1024*1024)
	PutTupleBuffer(&big)

	// Drain pool a few times and verify no 1MB buffer is handed back.
	for i := 0; i < 8; i++ {
		got := GetTupleBuffer()
		if cap(*got) > maxPooledTupleBufferCap {
			t.Fatalf("tupleBufferPool retained oversized buffer: cap=%d > max=%d", cap(*got), maxPooledTupleBufferCap)
		}
		PutTupleBuffer(got)
	}
}

func TestJSONDOMCache_SkipsOversizedDocsAndCompactsKeys(t *testing.T) {
	cache := &jsonDOMCache{
		items: make(map[string]any, 8),
		keys:  make([]string, 0, 8),
		cap:   8,
	}

	// Oversized JSON document (>64 KiB) must NOT be cached.
	bigDoc := `{"blob":"` + strings.Repeat("A", maxCachedJSONDocBytes+128) + `"}`
	cache.put(bigDoc, map[string]any{"blob": "big"})
	if _, ok := cache.get(bigDoc); ok {
		t.Fatalf("expected oversized JSON doc (%d bytes) to bypass DOM cache", len(bigDoc))
	}

	// Trigger eviction and verify key slice stays bounded and compacted.
	for i := 0; i < 20; i++ {
		k := fmt.Sprintf(`{"id":%d}`, i)
		cache.put(k, map[string]any{"id": i})
	}
	if len(cache.items) > cache.cap || len(cache.keys) > cache.cap {
		t.Fatalf("cache exceeded cap: items=%d keys=%d cap=%d", len(cache.items), len(cache.keys), cache.cap)
	}
}
