package engine

import (
	"context"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"
)

// 1. FLOAT 1e+20 must round-trip without clamping to MaxInt64 (9.223372036854776e+18).
func TestFuzzBatch10_1_Float1e20_NoInt64Clamp(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b10_flt"
		for _, q := range []string{
			"CREATE TABLE flt_t (id INT PRIMARY KEY, f FLOAT, d DECIMAL(18,4));",
			"INSERT INTO flt_t VALUES (1, 1e20, 0.0);",
			"INSERT INTO flt_t VALUES (2, 1e+20, 0.0);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		execFuzzMust(t, coord, sess, "UPDATE flt_t SET f = 1e20 WHERE id = 1;")

		r := execFuzzMust(t, coord, sess, "SELECT id, f FROM flt_t ORDER BY id ASC;")
		if len(r.Rows) != 2 {
			t.Fatalf("%s: expected 2 rows, got %+v", name, r.Rows)
		}
		for _, row := range r.Rows {
			fv, ok := row["f"].(float64)
			if !ok {
				t.Fatalf("%s: expected float64 for id=%v, got %T (%v)", name, row["id"], row["f"], row["f"])
			}
			if math.Abs(fv-1e20) > 1e14 {
				t.Fatalf("%s: float 1e20 corrupted/clamped for id=%v: got %g", name, row["id"], fv)
			}
		}
	})
}

// 2. Concurrent ALTER TABLE and UPDATE PK on WiredTiger must never AB-BA deadlock.
func TestFuzzBatch10_2_ConcurrentAlterTableAndPKUpdate_NoDeadlock_WT(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	execFuzzMust(t, coord, "b10_init", "CREATE TABLE dl_t (id INT PRIMARY KEY, v INT NOT NULL);")
	execFuzzMust(t, coord, "b10_init", "INSERT INTO dl_t VALUES (1, 10), (2, 20), (3, 30);")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)

	// Goroutine A: repeatedly moves PK on row id=1 via UpdateRow fast-path.
	go func() {
		defer wg.Done()
		curID := 1
		for i := 0; i < 40 && ctx.Err() == nil; i++ {
			nextID := 100 + i
			if _, err := coord.ExecuteSessionSQL("dl_upd", fmt.Sprintf("UPDATE dl_t SET id = %d WHERE id = %d;", nextID, curID)); err == nil {
				curID = nextID
			}
		}
	}()

	// Goroutine B: repeatedly runs ALTER TABLE ADD/DROP COLUMN (acquires e.mu.Lock -> evictAllCursors -> sess.mu.Lock).
	go func() {
		defer wg.Done()
		for i := 0; i < 10 && ctx.Err() == nil; i++ {
			col := fmt.Sprintf("tmp_%d", i)
			_, _ = coord.ExecuteSessionSQL("dl_ddl", fmt.Sprintf("ALTER TABLE dl_t ADD COLUMN %s INT;", col))
			_, _ = coord.ExecuteSessionSQL("dl_ddl", fmt.Sprintf("ALTER TABLE dl_t DROP COLUMN %s;", col))
		}
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("deadlock detected between concurrent ALTER TABLE and UPDATE PK on WiredTiger")
	}
}
