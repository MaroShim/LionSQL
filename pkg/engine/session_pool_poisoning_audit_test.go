package engine_test

import (
	"context"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/tx"
)

func TestSessionReset_EmptyOrAbortedTransaction_ZeroLeak(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	ctx := context.Background()
	sessID := "pool-worker-empty-tx"

	sess, err := coord.GetOrCreateSession(sessID)
	if err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}

	// 1. Begin transaction, but detach active storage tx to simulate lazy/aborted transaction
	if _, err := sess.TxMgr.Begin(ctx, tx.Options{}); err != nil {
		t.Fatalf("TxMgr.Begin failed: %v", err)
	}
	sess.TxMgr.SetActiveStorageTx(nil)

	if sess.Tx() != nil {
		t.Fatalf("expected cs.Tx() to be nil")
	}
	if !sess.InTransaction() {
		t.Fatalf("expected session to be in transaction before reset")
	}

	// 2. Client returns connection to pool (or pool runs ResetSession)
	if err := coord.ResetSession(sessID, true); err != nil {
		t.Fatalf("ResetSession failed: %v", err)
	}

	// 3. Verify transaction state is completely cleared
	if sess.InTransaction() {
		t.Fatalf("[POOL-001 DEFECT] Expected InTransaction() to be false after ResetSession, but got true!")
	}
	if sess.TxMgr.NestLevel() != 0 {
		t.Fatalf("[POOL-001 DEFECT] Expected NestLevel == 0 after ResetSession, got: %d", sess.TxMgr.NestLevel())
	}
}

func TestSessionReset_CancelRequestedAndEphemeral_ZeroLeak(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	sessID := "pool-worker-cancel"
	sess, err := coord.GetOrCreateSession(sessID)
	if err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}

	// Set cancel state and ephemeral table
	cancelCalled := false
	sess.SetCancel(func() { cancelCalled = true })
	sess.CancelQuery()

	if !cancelCalled {
		t.Fatalf("expected cancel func to be called")
	}
	if !sess.CancelRequested {
		t.Fatalf("expected CancelRequested to be true")
	}

	sess.RegisterEphemeralTable("ephemeral_leak", &storage.TableSchema{Name: "ephemeral_leak"}, nil, nil)
	if sess.GetEphemeralTable("ephemeral_leak") == nil {
		t.Fatalf("expected ephemeral table to exist")
	}

	// Reset session via ResetSessionWithOptions
	if err := coord.ResetSessionWithOptions(sessID, engine.ResetOptionsAll()); err != nil {
		t.Fatalf("ResetSessionWithOptions failed: %v", err)
	}

	// Check cancellation is cleared
	if sess.CancelRequested {
		t.Fatalf("[POOL-002 DEFECT] Expected CancelRequested to be false after ResetSession, but got true!")
	}
	if sess.RunningQuery != "" {
		t.Fatalf("[POOL-002 DEFECT] Expected RunningQuery to be empty after ResetSession, but got: %q", sess.RunningQuery)
	}
}
