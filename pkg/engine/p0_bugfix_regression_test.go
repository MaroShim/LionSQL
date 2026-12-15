package engine

import (
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestReapIdleClientSessions_TempTableDDL_NoSelfDeadlock(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	coord := NewCoordinator(catalog.New(eng), eng, DefaultConfig())
	defer coord.Close()

	sessID := "idle_temp_ddl_sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE #idle_tmp (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("CREATE TABLE #idle_tmp failed: %v", err)
	}

	cs := coord.GetSession(sessID)
	if cs == nil {
		t.Fatal("expected session to exist")
	}
	cs.Mu.Lock()
	cs.lastUsedAt = time.Now().Add(-10 * time.Minute)
	cs.Mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		coord.ReapIdleClientSessions(1 * time.Second)
	}()

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("ReapIdleClientSessions deadlocked on cs.Mu while rolling back #temp DDL")
	}

	if cs.Tx() != nil {
		t.Fatal("expected idle transaction to be rolled back")
	}
}
