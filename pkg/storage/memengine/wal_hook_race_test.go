package memengine

import (
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
)

func TestWALHook_ConcurrentSetAndNotify_NoRace(t *testing.T) {
	eng := New()
	defer eng.Close()

	var count atomic.Int64
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if (id+i)%2 == 0 {
					eng.SetWALHook(func(rec WALRecord) {
						count.Add(1)
					})
				} else {
					eng.AddWALHook(func(rec WALRecord) {
						count.Add(1)
					})
				}
			}
		}(g)
	}
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_, _ = eng.recordWALLocked([]WALOp{{Type: OpInsert, Table: "t", Key: "k", Data: []byte("v")}})
			}
		}()
	}
	wg.Wait()
}

func TestWALHook_FailedSyncDoesNotStallPendingHooks(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultOptions(dir)
	opts.FsyncPolicy = FsyncAlways
	eng := NewWithOptions(opts)
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	var delivered atomic.Int64
	eng.SetWALHook(func(rec WALRecord) {
		delivered.Add(1)
	})

	// Inject a transient write failure on the first write
	var failOnce atomic.Bool
	failOnce.Store(true)
	eng.SetWALHooks(func(f *os.File, b []byte) (int, error) {
		if failOnce.Swap(false) {
			return 0, errors.New("injected write error")
		}
		return f.Write(b)
	}, nil)

	if _, err := eng.recordWALLocked([]WALOp{{Type: OpInsert, Table: "t", Key: "k1", Data: []byte("v1")}}); err == nil {
		t.Fatalf("expected injected fsync error")
	}

	// Subsequent successful commits must still be delivered and not stuck behind the failed LSN
	for i := 0; i < 5; i++ {
		if _, err := eng.recordWALLocked([]WALOp{{Type: OpInsert, Table: "t", Key: "k2", Data: []byte("v2")}}); err != nil {
			t.Fatalf("commit %d failed: %v", i, err)
		}
	}

	if got := delivered.Load(); got != 5 {
		t.Fatalf("expected 5 delivered hooks after transient failure, got %d (pending=%d)", got, len(eng.pendingHooks))
	}
	eng.walHookMu.Lock()
	pendingLen := len(eng.pendingHooks)
	eng.walHookMu.Unlock()
	if pendingLen != 0 {
		t.Fatalf("expected 0 pendingHooks, got %d", pendingLen)
	}
}
