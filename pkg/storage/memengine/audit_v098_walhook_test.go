package memengine

import "testing"

func TestAuditV098_WALHook_SaturatedBufferDeletesStale(t *testing.T) {
	eng := New()
	defer eng.Close()

	var called int
	eng.SetWALHook(func(rec WALRecord) {
		called++
	})

	eng.walHookMu.Lock()
	eng.lastHookLSN = 1
	eng.pendingHooks = make(map[int64]WALRecord, maxPendingWALHooks)
	for i := int64(3); i < int64(3+maxPendingWALHooks); i++ {
		eng.pendingHooks[i] = WALRecord{LSN: i}
	}
	eng.walHookMu.Unlock()

	eng.notifyWALHook(WALRecord{LSN: 5000})

	eng.walHookMu.Lock()
	remaining := len(eng.pendingHooks)
	eng.walHookMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected stale pendingHooks to be cleared below rec.LSN, got %d remaining", remaining)
	}
	if called != 1 {
		t.Fatalf("expected hook called once, got %d", called)
	}
}
