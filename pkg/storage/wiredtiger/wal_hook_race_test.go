//go:build wiredtiger

package wiredtiger

import (
	"sync"
	"sync/atomic"
	"testing"

	"lionsql/pkg/storage/memengine"
)

func TestWT_WALHook_ConcurrentSetAndRecord_NoRace(t *testing.T) {
	eng := &Engine{}
	var count atomic.Int64
	var wg sync.WaitGroup

	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if (id+i)%2 == 0 {
					eng.SetWALHook(func(rec memengine.WALRecord) {
						count.Add(1)
					})
				} else {
					eng.AddWALHook(func(rec memengine.WALRecord) {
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
				eng.recordWALLocked([]memengine.WALOp{{Type: memengine.OpInsert, Table: "t", Key: "k", Data: []byte("v")}})
			}
		}()
	}
	wg.Wait()
}
