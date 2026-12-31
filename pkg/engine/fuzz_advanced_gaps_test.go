package engine

import (
	"fmt"
	"math/rand"
	"reflect"
	"sync"
	"testing"
)

func execFuzzMust(t *testing.T, coord *Coordinator, sess, q string) *QueryResult {
	t.Helper()
	r, err := coord.ExecuteSessionSQL(sess, q)
	if err != nil {
		t.Fatalf("exec %q failed: %v", q, err)
	}
	return r
}

// 1. Secondary index (single + composite + UNIQUE) x UPDATE PK x DDL (RENAME/ALTER/DROP)
func TestFuzzGap1_IndexedPKUpdateAndDDL_BothEngines(t *testing.T) {
	engines := []struct {
		name string
		open func(t *testing.T) (*Coordinator, func())
	}{
		{"Compact", func(t *testing.T) (*Coordinator, func()) {
			return newCompactTestCoord(t), func() {}
		}},
		{"WiredTiger", openWTTestCoord},
	}

	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			coord, cleanup := e.open(t)
			defer cleanup()
			sess := "fuzz_gap1"

			for _, q := range []string{
				"CREATE TABLE g1_t (id INT PRIMARY KEY, a INT NOT NULL, b VARCHAR(30), u VARCHAR(30));",
				"CREATE INDEX idx_g1_a ON g1_t (a);",
				"CREATE INDEX idx_g1_ab ON g1_t (a, b);",
				"CREATE UNIQUE INDEX idx_g1_u ON g1_t (u);",
				"INSERT INTO g1_t VALUES (1, 10, 'x', 'u1'), (2, 20, 'y', 'u2'), (3, 30, 'z', 'u3');",
			} {
				execFuzzMust(t, coord, sess, q)
			}

			// Move PK on a row that has single, composite, and UNIQUE secondary indexes.
			execFuzzMust(t, coord, sess, "UPDATE g1_t SET id = 102, a = 25 WHERE id = 2;")

			// Old PK must be gone; new PK must be found via PK and secondary indexes.
			rOld := execFuzzMust(t, coord, sess, "SELECT id FROM g1_t WHERE id = 2;")
			if len(rOld.Rows) != 0 {
				t.Fatalf("old PK=2 still visible: %+v", rOld.Rows)
			}
			rNew := execFuzzMust(t, coord, sess, "SELECT id, a, u FROM g1_t WHERE id = 102;")
			if len(rNew.Rows) != 1 || rNew.Rows[0]["a"] != int64(25) {
				t.Fatalf("new PK=102 lookup mismatch: %+v", rNew.Rows)
			}
			rSec := execFuzzMust(t, coord, sess, "SELECT id FROM g1_t WHERE a = 25;")
			if len(rSec.Rows) != 1 || rSec.Rows[0]["id"] != int64(102) {
				t.Fatalf("secondary index lookup for a=25 mismatch: %+v", rSec.Rows)
			}
			rUniq := execFuzzMust(t, coord, sess, "SELECT id FROM g1_t WHERE u = 'u2';")
			if len(rUniq.Rows) != 1 || rUniq.Rows[0]["id"] != int64(102) {
				t.Fatalf("unique index lookup for u='u2' mismatch: %+v", rUniq.Rows)
			}
			// Stale old secondary index entry (a=20) must be removed.
			rStale := execFuzzMust(t, coord, sess, "SELECT id FROM g1_t WHERE a = 20;")
			if len(rStale.Rows) != 0 {
				t.Fatalf("stale index entry a=20 still present: %+v", rStale.Rows)
			}

			// Cross with RENAME COLUMN, ADD COLUMN, and DROP COLUMN.
			execFuzzMust(t, coord, sess, "ALTER TABLE g1_t RENAME COLUMN a TO a_new;")
			execFuzzMust(t, coord, sess, "ALTER TABLE g1_t ADD COLUMN extra INT DEFAULT 7;")
			execFuzzMust(t, coord, sess, "ALTER TABLE g1_t DROP COLUMN b;")
			execFuzzMust(t, coord, sess, "UPDATE g1_t SET id = 202 WHERE id = 102;")

			rFinal := execFuzzMust(t, coord, sess, "SELECT id, a_new, extra FROM g1_t WHERE a_new = 25;")
			if len(rFinal.Rows) != 1 || rFinal.Rows[0]["id"] != int64(202) || rFinal.Rows[0]["extra"] != int64(7) {
				t.Fatalf("after rename+add+drop+pk-move mismatch: %+v", rFinal.Rows)
			}
		})
	}
}

// 2. Live 2-session concurrency (Conc_WriteConflict): zero lost updates, no deadlock.
func TestFuzzGap2_TwoSessionConcurrency_BothEngines(t *testing.T) {
	engines := []struct {
		name string
		open func(t *testing.T) (*Coordinator, func())
	}{
		{"Compact", func(t *testing.T) (*Coordinator, func()) {
			return newCompactTestCoord(t), func() {}
		}},
		{"WiredTiger", openWTTestCoord},
	}

	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			coord, cleanup := e.open(t)
			defer cleanup()

			execFuzzMust(t, coord, "s_init", "CREATE TABLE conc_t (id INT PRIMARY KEY, bal INT NOT NULL);")
			execFuzzMust(t, coord, "s_init", "INSERT INTO conc_t VALUES (1, 0);")

			const workers = 2
			const iters = 25
			var wg sync.WaitGroup
			var mu sync.Mutex
			committed := int64(0)

			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func(wid int) {
					defer wg.Done()
					sess := fmt.Sprintf("conc_w_%d", wid)
					for i := 0; i < iters; i++ {
						if _, err := coord.ExecuteSessionSQL(sess, "BEGIN;"); err != nil {
							continue
						}
						if _, err := coord.ExecuteSessionSQL(sess, "UPDATE conc_t SET bal = bal + 10 WHERE id = 1;"); err != nil {
							_, _ = coord.ExecuteSessionSQL(sess, "ROLLBACK;")
							continue
						}
						if _, err := coord.ExecuteSessionSQL(sess, "COMMIT;"); err != nil {
							_, _ = coord.ExecuteSessionSQL(sess, "ROLLBACK;")
							continue
						}
						mu.Lock()
						committed++
						mu.Unlock()
					}
				}(w)
			}
			wg.Wait()

			r := execFuzzMust(t, coord, "s_chk", "SELECT bal FROM conc_t WHERE id = 1;")
			if len(r.Rows) != 1 {
				t.Fatalf("expected 1 row, got %+v", r.Rows)
			}
			want := committed * 10
			if got := r.Rows[0]["bal"]; got != want {
				t.Fatalf("lost update detected! got bal=%v, want %d (committed=%d)", got, want, committed)
			}
			if committed == 0 {
				t.Fatalf("expected at least 1 committed transaction")
			}
			t.Logf("%s: committed=%d/%d bal=%v (zero lost updates)", e.name, committed, workers*iters, r.Rows[0]["bal"])
		})
	}
}

// 3. Dual-Engine (Compact vs WiredTiger) deterministic randomized DDL+DML+PK+Savepoint parity
func TestFuzzGap3_CompactVsWiredTiger_Parity(t *testing.T) {
	cCoord := newCompactTestCoord(t)
	wtCoord, wtCleanup := openWTTestCoord(t)
	defer wtCleanup()

	execBoth := func(q string) {
		t.Helper()
		_, errC := cCoord.ExecuteSessionSQL("p_s", q)
		_, errW := wtCoord.ExecuteSessionSQL("p_s", q)
		if (errC != nil) != (errW != nil) {
			t.Fatalf("error parity mismatch on %q:\n  Compact:    %v\n  WiredTiger: %v", q, errC, errW)
		}
	}

	execBoth("CREATE TABLE dual_t (id INT PRIMARY KEY, c1 INT, c2 VARCHAR(30));")
	execBoth("CREATE INDEX idx_dual_c1 ON dual_t (c1);")
	for i := 1; i <= 10; i++ {
		execBoth(fmt.Sprintf("INSERT INTO dual_t VALUES (%d, %d, 'v%d');", i, i*10, i))
	}

	rng := rand.New(rand.NewSource(20261231))
	nextPK := 100
	for i := 0; i < 60; i++ {
		target := rng.Intn(10) + 1
		switch rng.Intn(6) {
		case 0:
			nextPK++
			execBoth(fmt.Sprintf("INSERT INTO dual_t VALUES (%d, %d, 'n%d');", nextPK, rng.Intn(50), nextPK))
		case 1:
			execBoth(fmt.Sprintf("UPDATE dual_t SET c1 = %d WHERE id = %d;", rng.Intn(100), target))
		case 2:
			nextPK++
			execBoth(fmt.Sprintf("UPDATE dual_t SET id = %d WHERE id = %d;", nextPK, target))
		case 3:
			execBoth(fmt.Sprintf("DELETE FROM dual_t WHERE id = %d;", target))
		case 4:
			execBoth("BEGIN;")
			execBoth(fmt.Sprintf("UPDATE dual_t SET c1 = 999 WHERE id = %d;", target))
			execBoth("SAVEPOINT sp1;")
			nextPK++
			execBoth(fmt.Sprintf("INSERT INTO dual_t VALUES (%d, 777, 'sp');", nextPK))
			execBoth("ROLLBACK TO SAVEPOINT sp1;")
			execBoth("COMMIT;")
		case 5:
			execBoth("BEGIN;")
			execBoth(fmt.Sprintf("DELETE FROM dual_t WHERE id = %d;", target))
			execBoth("ROLLBACK;")
		}
	}

	rC := execFuzzMust(t, cCoord, "p_s", "SELECT id, c1, c2 FROM dual_t ORDER BY id ASC;")
	rW := execFuzzMust(t, wtCoord, "p_s", "SELECT id, c1, c2 FROM dual_t ORDER BY id ASC;")
	if !reflect.DeepEqual(rC.Rows, rW.Rows) {
		t.Fatalf("Compact vs WiredTiger row mismatch!\n  Compact (%d):    %+v\n  WiredTiger (%d): %+v",
			len(rC.Rows), rC.Rows, len(rW.Rows), rW.Rows)
	}
	t.Logf("Compact vs WiredTiger matched %d rows bit-for-bit after 60 randomized ops", len(rC.Rows))
}
