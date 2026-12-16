package engine

import (
	"math"
	"sync"
	"sync/atomic"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestAdvanceCursor_PastEndBackwardAndOverflow(t *testing.T) {
	rows := []map[string]any{
		{"id": 1},
		{"id": 2},
		{"id": 3},
	}

	t.Run("AbsolutePastEndThenBackward", func(t *testing.T) {
		cur := &SessionCursor{Rows: rows, IsOpen: true}
		// ABSOLUTE 100 moves cursor past end (cur.Pos = total + 1 = 4)
		got := advanceCursor(cur, "ABSOLUTE", 100, false)
		if len(got) != 0 {
			t.Fatalf("expected 0 rows on past-end ABSOLUTE, got %d", len(got))
		}
		// Subsequent BACKWARD 1 must not panic with slice bounds out of range
		got = advanceCursor(cur, "BACKWARD", 1, false)
		if len(got) != 1 || got[0]["id"] != 3 {
			t.Fatalf("expected last row {id: 3} on BACKWARD 1, got %v", got)
		}
	})

	t.Run("NextSignedIntOverflow", func(t *testing.T) {
		cur := &SessionCursor{Rows: rows, Pos: 1, IsOpen: true}
		got := advanceCursor(cur, "NEXT", math.MaxInt, false)
		if len(got) != 2 || got[0]["id"] != 2 || got[1]["id"] != 3 {
			t.Fatalf("expected remaining 2 rows, got %v", got)
		}
		if cur.Pos != 3 {
			t.Fatalf("expected Pos=3, got %d", cur.Pos)
		}
	})

	t.Run("RelativeSignedIntOverflow", func(t *testing.T) {
		cur := &SessionCursor{Rows: rows, Pos: 1, IsOpen: true}
		got := advanceCursor(cur, "RELATIVE", math.MaxInt, false)
		if len(got) != 0 {
			t.Fatalf("expected 0 rows past end, got %d", len(got))
		}
		if cur.Pos != len(rows)+1 {
			t.Fatalf("expected Pos=%d, got %d", len(rows)+1, cur.Pos)
		}
	})
}

func TestCursor_ConcurrentDeclare_ExactlyOneSucceeds(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "declare-toctou"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE decl_t (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO decl_t VALUES (1)"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	var successes atomic.Int32
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := coord.ExecuteSessionSQL(sessID, "DECLARE c_dup CURSOR FOR SELECT id FROM decl_t"); err == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := successes.Load(); got != 1 {
		t.Fatalf("expected exactly 1 DECLARE to succeed, got %d", got)
	}
}
