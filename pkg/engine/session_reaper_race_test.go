package engine

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestSessionReaper_ConcurrentQueryAndPrepared_Race(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE reap_tbl (id INT PRIMARY KEY, v INT);"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO reap_tbl VALUES (1, 10), (2, 20);"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	prepSel, err := coord.PrepareSelectPlan("SELECT id, v FROM reap_tbl WHERE id = $1")
	if err != nil {
		t.Fatalf("PrepareSelectPlan: %v", err)
	}
	prepDML, err := coord.PrepareDMLPlan("UPDATE reap_tbl SET v = $1 WHERE id = $2")
	if err != nil {
		t.Fatalf("PrepareDMLPlan: %v", err)
	}

	const sessID = "reap_race_sess"
	if _, err := coord.GetOrCreateSession(sessID); err != nil {
		t.Fatalf("GetOrCreateSession: %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if cs := coord.GetSession(sessID); cs != nil {
				cs.SetLastUsedAtForTest(time.Now().Add(-10 * time.Millisecond))
			}
			coord.ReapIdleClientSessions(1 * time.Millisecond)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(stop)
		for i := 0; i < 30; i++ {
			_, _ = coord.ExecuteSessionSQLContext(context.Background(), sessID, "BEGIN;")
			_, _ = coord.ExecuteSessionSQLContext(context.Background(), sessID, "SELECT id, v FROM reap_tbl WHERE id = 1;")
			if prepSel != nil {
				_, _ = coord.ExecutePreparedSelectPlan(sessID, prepSel, nil, nil, []string{"1"})
			}
			if prepDML != nil {
				_, _ = coord.ExecutePreparedDMLPlan(sessID, prepDML, nil, []string{fmt.Sprintf("%d", i), "1"})
			}
			_, _ = coord.ExecuteSessionSQLContext(context.Background(), sessID, "COMMIT;")
		}
	}()

	wg.Wait()
}

func TestCloseSession_InFlightBarrier_Race(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE close_tbl (id INT PRIMARY KEY, v INT);"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO close_tbl VALUES (1, 100);"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	prepSel, err := coord.PrepareSelectPlan("SELECT id, v FROM close_tbl WHERE id = $1")
	if err != nil {
		t.Fatalf("PrepareSelectPlan: %v", err)
	}

	for iter := 0; iter < 15; iter++ {
		sessID := fmt.Sprintf("close_race_%d", iter)
		if _, err := coord.GetOrCreateSession(sessID); err != nil {
			t.Fatalf("GetOrCreateSession: %v", err)
		}

		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, _ = coord.ExecuteSessionSQLContext(context.Background(), sessID, "BEGIN;")
			_, _ = coord.ExecuteSessionSQLContext(context.Background(), sessID, "SELECT id, v FROM close_tbl WHERE id = 1;")
			if prepSel != nil {
				_, _ = coord.ExecutePreparedSelectPlan(sessID, prepSel, nil, nil, []string{"1"})
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			coord.CloseSession(sessID)
		}()
		close(start)
		wg.Wait()
	}
}
