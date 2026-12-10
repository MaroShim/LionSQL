package engine

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

func TestExplicitTxControlSP_ProactiveRowLockQueue(t *testing.T) {
	run := func(t *testing.T, eng storage.Engine) {
		cat := catalog.New(eng)
		coord := NewCoordinator(cat, eng, DefaultConfig())
		defer coord.Close()

		if _, err := coord.ExecuteSQL(`CREATE TABLE orders (id VARCHAR(64) PRIMARY KEY, item_id VARCHAR(64));`); err != nil {
			t.Fatalf("CREATE orders failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`CREATE TABLE inventories (item_id VARCHAR(64) PRIMARY KEY, reserved INT NOT NULL);`); err != nil {
			t.Fatalf("CREATE inventories failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`INSERT INTO inventories VALUES ('hot_item', 0);`); err != nil {
			t.Fatalf("seed failed: %v", err)
		}

		// Explicit BEGIN/COMMIT inside SP (RetrySafe == false)
		if _, err := coord.ExecuteSQL(`
			CREATE PROCEDURE sp_CreateOrderAtomic @oid VARCHAR(64), @item_id VARCHAR(64), @qty INT AS
			BEGIN
				BEGIN TRANSACTION;
				INSERT INTO orders (id, item_id) VALUES (@oid, @item_id);
				UPDATE inventories SET reserved = reserved + @qty WHERE item_id = @item_id;
				COMMIT TRANSACTION;
			END;
		`); err != nil {
			t.Fatalf("CREATE PROCEDURE failed: %v", err)
		}

		if _, err := coord.ExecuteSessionSQL("warmup", `EXEC sp_CreateOrderAtomic @oid='o0', @item_id='hot_item', @qty=1;`); err != nil {
			t.Fatalf("warmup failed: %v", err)
		}

		const workers = 16
		const iters = 15
		var okCnt atomic.Int64
		var conflictCnt atomic.Int64
		var wg sync.WaitGroup

		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(wid int) {
				defer wg.Done()
				sess := fmt.Sprintf("sp_uow_%d", wid)
				for i := 0; i < iters; i++ {
					oid := fmt.Sprintf("ord_%d_%d", wid, i)
					_, err := coord.ExecuteSessionSQL(sess, fmt.Sprintf(`EXEC sp_CreateOrderAtomic @oid='%s', @item_id='hot_item', @qty=1;`, oid))
					if err == nil {
						okCnt.Add(1)
					} else if storage.IsWriteConflict(err) {
						conflictCnt.Add(1)
					} else {
						t.Errorf("unexpected error on %s: %v", sess, err)
						return
					}
				}
			}(w)
		}
		wg.Wait()

		res, err := coord.ExecuteSQL(`SELECT reserved FROM inventories WHERE item_id = 'hot_item';`)
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("final check failed: %v", err)
		}
		gotReserved := res.Rows[0]["reserved"].(int64)
		wantReserved := 1 + okCnt.Load()
		if gotReserved != wantReserved {
			t.Fatalf("reserved mismatch: got %d, want %d (conflicts=%d)", gotReserved, wantReserved, conflictCnt.Load())
		}
		t.Logf("ExplicitTxControlSP: ok=%d conflicts=%d (out of %d)", okCnt.Load(), conflictCnt.Load(), workers*iters)
	}

	t.Run("MemEngine", func(t *testing.T) {
		eng := memengine.New()
		if err := eng.Open(""); err != nil {
			t.Fatalf("open memengine: %v", err)
		}
		defer eng.Close()
		run(t, eng)
	})

	t.Run("WiredTiger", func(t *testing.T) {
		eng := wiredtiger.New()
		if err := eng.Open(t.TempDir()); err != nil {
			t.Fatalf("open wiredtiger: %v", err)
		}
		defer eng.Close()
		run(t, eng)
	})
}
