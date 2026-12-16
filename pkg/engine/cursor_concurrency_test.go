package engine_test

import (
	"sync"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func TestCursor_ConcurrentOpenClose_NoTOCTOURace(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	sessID := "cursor-race-sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE cur_items (id INT PRIMARY KEY, name VARCHAR(50))"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO cur_items VALUES (1, 'a'), (2, 'b'), (3, 'c')"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DECLARE c_race CURSOR FOR SELECT id, name FROM cur_items ORDER BY id"); err != nil {
		t.Fatalf("DECLARE CURSOR failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CLOSE c_race"); err != nil {
		t.Fatalf("initial CLOSE failed: %v", err)
	}

	// Hammer OPEN and CLOSE concurrently on the same session to verify zero TOCTOU race
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				if (id+i)%2 == 0 {
					_, _ = coord.ExecuteSessionSQL(sessID, "OPEN c_race")
				} else {
					_, _ = coord.ExecuteSessionSQL(sessID, "CLOSE c_race")
				}
			}
		}(g)
	}
	wg.Wait()

	// Final CLOSE followed by OPEN must leave cursor cleanly open and fetchable
	if _, err := coord.ExecuteSessionSQL(sessID, "CLOSE c_race"); err != nil {
		t.Fatalf("final CLOSE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "OPEN c_race"); err != nil {
		t.Fatalf("final OPEN failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL(sessID, "FETCH NEXT FROM c_race")
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("expected 1 row from FETCH NEXT after concurrent stress, got rows=%d err=%v", len(res.Rows), err)
	}
}
