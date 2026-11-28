package engine_test

import (
	"context"
	"testing"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func TestConditionalRollback_ClearsFailedTransactionState(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	sessID := "sess_cond_rb"
	cs, err := coord.GetOrCreateSession(sessID)
	if err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE t_cond (id INT PRIMARY KEY, val INT);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	// 1. Start transaction and manually simulate or trigger an uncommittable failed state
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION; INSERT INTO t_cond VALUES (1, 100);"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	cs.MarkTxFailed()
	if !cs.IsTxFailed() {
		t.Fatalf("expected session to be in failed state")
	}

	// 2. Normal write statement must be rejected with Msg 3930
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO t_cond VALUES (2, 200);"); err == nil {
		t.Fatalf("expected Msg 3930 on write while transaction failed, got nil")
	}

	// 3. IF @@TRANCOUNT > 0 ROLLBACK; must succeed and clear the failed transaction state
	if _, err := coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;"); err != nil {
		t.Fatalf("IF @@TRANCOUNT > 0 ROLLBACK failed: %v", err)
	}

	if cs.IsTxFailed() {
		t.Fatalf("expected IsTxFailed to be false after conditional rollback")
	}
	if cs.InTransaction() {
		t.Fatalf("expected InTransaction to be false after conditional rollback")
	}
	if cs.TranCount() != 0 {
		t.Fatalf("expected TranCount to be 0 after conditional rollback, got %d", cs.TranCount())
	}

	// 4. Verify subsequent transactions and savepoints operate normally without errors
	seq := "BEGIN TRANSACTION; UPDATE t_cond SET val = 999 WHERE id = 1; SAVE TRANSACTION sp1; UPDATE t_cond SET val = 888 WHERE id = 1; ROLLBACK TRANSACTION sp1; COMMIT;"
	if _, err := coord.ExecuteSessionSQLContext(context.Background(), sessID, seq); err != nil {
		t.Fatalf("subsequent savepoint transaction failed: %v", err)
	}
}
