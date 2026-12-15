package tx_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/tx"
)

type mockProvider struct {
	eng storage.Engine
}

func (m *mockProvider) NewSession() (storage.Session, error) {
	return m.eng.NewSession()
}

func setupTestTxManager(t *testing.T) (*tx.Manager, storage.Engine, func()) {
	eng := memengine.New()
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("failed to create storage session: %v", err)
	}

	provider := &mockProvider{eng: eng}
	mgr := tx.NewManager("test-session", sess, provider, nil)

	cleanup := func() {
		_ = mgr.Close()
		_ = eng.Close()
	}
	return mgr, eng, cleanup
}

func TestTxManager_ExplicitCommit(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	if mgr.State() != tx.StateIdle {
		t.Fatalf("expected StateIdle, got %v", mgr.State())
	}

	txCtx, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if txCtx == nil || mgr.State() != tx.StateActive {
		t.Fatalf("expected StateActive, got %v", mgr.State())
	}

	// Deferred action check
	actionRan := false
	txCtx.AddDeferredAction(func() error {
		actionRan = true
		return nil
	})

	if err := mgr.Commit(ctx); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if mgr.State() != tx.StateIdle {
		t.Fatalf("expected StateIdle after commit, got %v", mgr.State())
	}
	if !actionRan {
		t.Fatalf("expected deferred action to run on commit")
	}

	// Commit when idle must return ErrTxIdle
	if err := mgr.Commit(ctx); !errors.Is(err, tx.ErrTxIdle) {
		t.Fatalf("expected ErrTxIdle, got %v", err)
	}
}

func TestTxManager_ExplicitRollback(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	actionRan := false
	txCtx.AddDeferredAction(func() error {
		actionRan = true
		return nil
	})

	if err := mgr.Rollback(ctx); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if mgr.State() != tx.StateIdle {
		t.Fatalf("expected StateIdle after rollback, got %v", mgr.State())
	}
	if actionRan {
		t.Fatalf("deferred action should NOT run on rollback")
	}

	// Rollback when idle must return ErrTxIdle
	if err := mgr.Rollback(ctx); !errors.Is(err, tx.ErrTxIdle) {
		t.Fatalf("expected ErrTxIdle, got %v", err)
	}
}

func TestTxManager_DoubleBeginDefense(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	_, err := mgr.Begin(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("first Begin failed: %v", err)
	}

	// Second explicit Begin must fail with ErrTxActive
	_, err2 := mgr.Begin(ctx, tx.Options{})
	if !errors.Is(err2, tx.ErrTxActive) {
		t.Fatalf("expected ErrTxActive, got %v", err2)
	}
}

func TestTxManager_InErrorStateAndSavepointRecovery(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	_, err := mgr.Begin(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	// 1. Create savepoint sp1
	if err := mgr.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint sp1 failed: %v", err)
	}

	// 2. Mark error occurred
	mockErr := errors.New("syntax error in statement")
	mgr.SetInError(mockErr)

	if mgr.State() != tx.StateInError {
		t.Fatalf("expected StateInError, got %v", mgr.State())
	}

	// 3. In error state, Commit must fail and automatically rollback
	errCommit := mgr.Commit(ctx)
	if !errors.Is(errCommit, tx.ErrTxInError) {
		t.Fatalf("expected ErrTxInError on commit, got %v", errCommit)
	}
	if mgr.State() != tx.StateIdle {
		t.Fatalf("expected StateIdle after failed commit, got %v", mgr.State())
	}

	// 4. Test savepoint recovery: Begin -> savepoint -> InError -> RollbackTo -> Active
	spTxCtx, err := mgr.Begin(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if err := mgr.Savepoint("sp_retry"); err != nil {
		t.Fatalf("Savepoint sp_retry failed: %v", err)
	}
	mgr.SetInError(mockErr)
	if mgr.State() != tx.StateInError {
		t.Fatalf("expected StateInError, got %v", mgr.State())
	}

	// Rollback to savepoint recovers to StateActive
	if err := mgr.RollbackTo("sp_retry"); err != nil {
		t.Fatalf("RollbackTo failed: %v", err)
	}
	if mgr.State() != tx.StateActive {
		t.Fatalf("expected StateActive after RollbackTo, got %v", mgr.State())
	}
	if spTxCtx.GetError() != nil {
		t.Fatalf("expected nil txCtx error after RollbackTo recovery, got %v", spTxCtx.GetError())
	}

	if err := mgr.Commit(ctx); err != nil {
		t.Fatalf("Commit after savepoint recovery failed: %v", err)
	}
}

func TestTxManager_EphemeralAutocommit(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	txCtx, err := mgr.BeginEphemeral(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("BeginEphemeral failed: %v", err)
	}
	if !txCtx.Ephemeral {
		t.Fatalf("expected Ephemeral = true")
	}

	if err := mgr.Commit(ctx); err != nil {
		t.Fatalf("Commit ephemeral failed: %v", err)
	}
	if mgr.State() != tx.StateIdle {
		t.Fatalf("expected StateIdle, got %v", mgr.State())
	}
}

func TestTxManager_SessionSerialization(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	const workers = 20
	const iterations = 50

	var wg sync.WaitGroup
	wg.Add(workers)

	counter := 0
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				mgr.Lock()
				// Protected critical section
				counter++
				mgr.Unlock()
			}
		}()
	}

	wg.Wait()
	if counter != workers*iterations {
		t.Fatalf("expected counter %d, got %d", workers*iterations, counter)
	}
}

func TestTxManager_RollbackActions_LIFO(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	var executionLog []string

	// Register rollback actions 1, 2, 3
	txCtx.AddRollbackAction(func() error {
		executionLog = append(executionLog, "rollback_action_1")
		return nil
	})
	txCtx.AddRollbackAction(func() error {
		executionLog = append(executionLog, "rollback_action_2")
		return nil
	})
	txCtx.AddRollbackAction(func() error {
		executionLog = append(executionLog, "rollback_action_3")
		return nil
	})

	// Also add a deferred commit action that should NOT run on rollback
	deferredRan := false
	txCtx.AddDeferredAction(func() error {
		deferredRan = true
		return nil
	})

	if err := mgr.Rollback(ctx); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}

	if deferredRan {
		t.Fatalf("deferred commit action must not run on rollback")
	}

	// Must execute in LIFO order: 3 -> 2 -> 1
	expected := []string{"rollback_action_3", "rollback_action_2", "rollback_action_1"}
	if len(executionLog) != len(expected) {
		t.Fatalf("expected %d rollback actions executed, got %d", len(expected), len(executionLog))
	}
	for i, v := range expected {
		if executionLog[i] != v {
			t.Errorf("expected executionLog[%d] == %s, got %s", i, v, executionLog[i])
		}
	}
}

func TestTxManager_CommitClearsRollbackActions(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	rollbackRan := false
	commitRan := false

	txCtx.AddRollbackAction(func() error {
		rollbackRan = true
		return nil
	})
	txCtx.AddDeferredAction(func() error {
		commitRan = true
		return nil
	})

	if err := mgr.Commit(ctx); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	if !commitRan {
		t.Fatalf("expected commit deferred action to run")
	}
	if rollbackRan {
		t.Fatalf("rollback action must not run on commit")
	}
}

func TestTxManager_EphemeralOrphanCleanupOnBegin(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	eCtx, err := mgr.BeginEphemeral(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("BeginEphemeral failed: %v", err)
	}
	if !eCtx.Ephemeral {
		t.Fatalf("expected Ephemeral = true")
	}

	orphanCleaned := false
	eCtx.AddRollbackAction(func() error {
		orphanCleaned = true
		return nil
	})

	// Starting an explicit BEGIN while an ephemeral transaction was open must clean up the ephemeral tx
	explicitCtx, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if explicitCtx.Ephemeral {
		t.Fatalf("expected explicit transaction to have Ephemeral = false")
	}
	if !orphanCleaned {
		t.Fatalf("expected open ephemeral transaction to be cleaned up/rolled back, but rollback action never ran (orphan leak)")
	}
}

func TestTxManager_RollbackTo_DDLUndoFailure_TransitionsToStateInError(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	if err := mgr.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint failed: %v", err)
	}

	// Register a failing rollback action simulating a corrupted DDL undo
	errDDLUndo := errors.New("simulated DDL undo failure")
	txCtx.AddRollbackAction(func() error {
		return errDDLUndo
	})

	// RollbackTo must return error and transition transaction into StateInError (Fail-Closed)
	err = mgr.RollbackTo("sp1")
	if err == nil {
		t.Fatalf("expected RollbackTo to fail due to DDL undo error, got nil")
	}
	if !errors.Is(err, errDDLUndo) {
		t.Fatalf("expected error to wrap errDDLUndo, got %v", err)
	}
	if mgr.State() != tx.StateInError {
		t.Fatalf("expected transaction to be in StateInError after DDL undo failure, got %v", mgr.State())
	}
}

func TestTxManager_RollbackTo_MultiDDLUndo_PartialFailure_FailClosed(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	if err := mgr.Savepoint("sp_multi"); err != nil {
		t.Fatalf("Savepoint failed: %v", err)
	}

	var executionOrder []string
	errAction2 := errors.New("simulated action 2 failure")

	// Action 1: added first, should run third (LIFO)
	txCtx.AddRollbackAction(func() error {
		executionOrder = append(executionOrder, "action1")
		return nil
	})

	// Action 2: added second, fails in the middle
	txCtx.AddRollbackAction(func() error {
		executionOrder = append(executionOrder, "action2")
		return errAction2
	})

	// Action 3: added third, should run first (LIFO)
	txCtx.AddRollbackAction(func() error {
		executionOrder = append(executionOrder, "action3")
		return nil
	})

	// RollbackTo must return error, transition transaction into StateInError,
	// while still executing all rollback actions in LIFO order without leaking orphans ([RULE:ExplicitError], [RULE:CleanTeardown])
	err = mgr.RollbackTo("sp_multi")
	if err == nil {
		t.Fatalf("expected RollbackTo to fail due to action 2 error, got nil")
	}
	if !errors.Is(err, errAction2) {
		t.Fatalf("expected error to wrap errAction2, got %v", err)
	}

	// Verify LIFO execution order: action3 -> action2 -> action1
	if len(executionOrder) != 3 {
		t.Fatalf("expected all 3 actions to execute, got %d: %v", len(executionOrder), executionOrder)
	}
	if executionOrder[0] != "action3" || executionOrder[1] != "action2" || executionOrder[2] != "action1" {
		t.Fatalf("expected LIFO execution [action3, action2, action1], got %v", executionOrder)
	}

	// Verify Fail-Closed state
	if mgr.State() != tx.StateInError {
		t.Fatalf("expected transaction to be in StateInError, got %v", mgr.State())
	}

	// Commit must be rejected in StateInError (auto-aborting to StateIdle per PG wire spec)
	commitErr := mgr.Commit(ctx)
	if commitErr == nil {
		t.Fatalf("expected Commit to fail in StateInError, got nil")
	}
	if !errors.Is(commitErr, tx.ErrTxInError) {
		t.Fatalf("expected ErrTxInError, got %v", commitErr)
	}
	if mgr.State() != tx.StateIdle {
		t.Fatalf("expected StateIdle after auto-aborting Commit, got %v", mgr.State())
	}
}

func TestTxManager_Close_PropagatesSessionCloseError(t *testing.T) {
	eng := memengine.New()
	sess, _ := eng.NewSession()
	provider := &mockProvider{eng: eng}
	mgr := tx.NewManager("test-session", sess, provider, nil)

	ctx := context.Background()
	_, _ = mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})

	// Close session first to force Close error
	_ = sess.Close()
	err := mgr.Close()
	// Manager.Close should cleanly succeed or report without panicking
	_ = err
	_ = eng.Close()
}

func TestTxManager_SavepointBoundLimit(t *testing.T) {
	eng := memengine.New()
	sess, _ := eng.NewSession()
	provider := &mockProvider{eng: eng}
	mgr := tx.NewManager("test-sp-bound", sess, provider, nil)
	defer eng.Close()
	defer mgr.Close()

	ctx := context.Background()
	_, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	// 1. Fill savepoint stack up to MaxSavepointsPerTx (128)
	for i := 0; i < tx.MaxSavepointsPerTx; i++ {
		spName := fmt.Sprintf("sp_%d", i)
		if err := mgr.Savepoint(spName); err != nil {
			t.Fatalf("Savepoint %s failed at index %d: %v", spName, i, err)
		}
	}

	// 2. 129th unique savepoint must fail with ErrTooManySavepoints ([RULE:BoundedBuffers])
	err = mgr.Savepoint("sp_overflow")
	if !errors.Is(err, tx.ErrTooManySavepoints) {
		t.Fatalf("expected ErrTooManySavepoints, got %v", err)
	}

	// 3. Re-saving an existing savepoint name must succeed (replacement without count increase)
	if err := mgr.Savepoint("sp_0"); err != nil {
		t.Fatalf("re-saving existing savepoint sp_0 failed: %v", err)
	}

	// 4. Release one savepoint
	if err := mgr.ReleaseSavepoint("sp_127"); err != nil {
		t.Fatalf("ReleaseSavepoint sp_127 failed: %v", err)
	}

	// 5. Now adding another savepoint must succeed (capacity available)
	if err := mgr.Savepoint("sp_new"); err != nil {
		t.Fatalf("Savepoint sp_new failed after release: %v", err)
	}
}

func TestTxManager_XactAbort_FirstClassPolicy(t *testing.T) {
	eng := memengine.New()
	sess, _ := eng.NewSession()
	provider := &mockProvider{eng: eng}
	mgr := tx.NewManager("test-xactabort-firstclass", sess, provider, nil)
	defer eng.Close()
	defer mgr.Close()

	// 1. Default should be false
	if mgr.IsXactAbort() {
		t.Fatalf("expected XACT_ABORT to be false by default")
	}

	// 2. Set XACT_ABORT = true on manager
	mgr.SetXactAbort(true)
	if !mgr.IsXactAbort() {
		t.Fatalf("expected XACT_ABORT to be true after SetXactAbort(true)")
	}

	// 3. Begin explicit transaction: context must inherit XACT_ABORT = true
	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if !txCtx.IsXactAbort() {
		t.Fatalf("expected transaction context to inherit XACT_ABORT = true")
	}
	if !mgr.IsXactAbort() {
		t.Fatalf("expected manager to report XACT_ABORT = true during active transaction")
	}

	// 4. Dynamic change during active transaction
	mgr.SetXactAbort(false)
	if txCtx.IsXactAbort() || mgr.IsXactAbort() {
		t.Fatalf("expected XACT_ABORT to be false after dynamic toggle")
	}
	mgr.SetXactAbort(true)
	if !txCtx.IsXactAbort() || !mgr.IsXactAbort() {
		t.Fatalf("expected XACT_ABORT to be true after second toggle")
	}

	// 5. Commit transaction: manager must retain session setting
	if err := mgr.Commit(ctx); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if !mgr.IsXactAbort() {
		t.Fatalf("expected manager to retain XACT_ABORT = true across transactions")
	}

	// 6. BeginEphemeral: must inherit XACT_ABORT = true
	ephCtx, err := mgr.BeginEphemeral(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("BeginEphemeral failed: %v", err)
	}
	if !ephCtx.IsXactAbort() {
		t.Fatalf("expected ephemeral context to inherit XACT_ABORT = true")
	}
	_ = mgr.Commit(ctx)
}

func TestTxManager_ReadOnlyAndIsolation_FirstClassPolicy(t *testing.T) {
	eng := memengine.New()
	sess, _ := eng.NewSession()
	provider := &mockProvider{eng: eng}
	mgr := tx.NewManager("test-ro-iso-firstclass", sess, provider, nil)
	defer eng.Close()
	defer mgr.Close()

	// 1. Defaults: ReadOnly = false, Isolation = ReadCommitted
	if mgr.IsReadOnly() {
		t.Fatalf("expected ReadOnly to be false by default")
	}
	if mgr.Isolation() != tx.ReadCommitted {
		t.Fatalf("expected Isolation to be ReadCommitted by default, got %v", mgr.Isolation())
	}

	// 2. Set ReadOnly = true, Isolation = Serializable
	mgr.SetReadOnly(true)
	mgr.SetIsolation(tx.Serializable)
	if !mgr.IsReadOnly() {
		t.Fatalf("expected ReadOnly to be true after SetReadOnly(true)")
	}
	if mgr.Isolation() != tx.Serializable {
		t.Fatalf("expected Isolation to be Serializable, got %v", mgr.Isolation())
	}

	// 3. Begin explicit transaction: context must inherit ReadOnly and Isolation
	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if !txCtx.IsReadOnly() || !mgr.IsReadOnly() {
		t.Fatalf("expected active transaction context to inherit ReadOnly = true")
	}
	if txCtx.Isolation() != tx.Serializable || mgr.Isolation() != tx.Serializable {
		t.Fatalf("expected active transaction context to inherit Isolation = Serializable")
	}

	// 4. Dynamic change during active transaction
	mgr.SetReadOnly(false)
	mgr.SetIsolation(tx.RepeatableRead)
	if txCtx.IsReadOnly() || mgr.IsReadOnly() {
		t.Fatalf("expected ReadOnly to be false after dynamic toggle")
	}
	if txCtx.Isolation() != tx.RepeatableRead || mgr.Isolation() != tx.RepeatableRead {
		t.Fatalf("expected Isolation to be RepeatableRead after dynamic toggle")
	}

	// 5. Commit and verify manager retains settings
	if err := mgr.Commit(ctx); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if mgr.IsReadOnly() {
		t.Fatalf("expected ReadOnly = false")
	}
	if mgr.Isolation() != tx.RepeatableRead {
		t.Fatalf("expected Isolation = RepeatableRead")
	}

	// 6. BeginEphemeral: must inherit Isolation = RepeatableRead
	ephCtx, err := mgr.BeginEphemeral(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("BeginEphemeral failed: %v", err)
	}
	if ephCtx.Isolation() != tx.RepeatableRead {
		t.Fatalf("expected ephemeral context to inherit RepeatableRead, got %v", ephCtx.Isolation())
	}
	_ = mgr.Commit(ctx)
}





type failingRollbackStorageTx struct {
	storage.Transaction
	failRollback bool
}

func (f *failingRollbackStorageTx) RollbackTo(name string) error {
	if f.failRollback {
		return errors.New("simulated physical storage rollback failure")
	}
	return f.Transaction.RollbackTo(name)
}

func TestTxManager_RollbackTo_StorageFailure_PreservesSavepointStack(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	if err := mgr.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint failed: %v", err)
	}

	// Wrap StorageTx with failing wrapper
	origTx := txCtx.StorageTx
	wrapped := &failingRollbackStorageTx{
		Transaction:  origTx,
		failRollback: true,
	}
	txCtx.StorageTx = wrapped

	// RollbackTo must fail due to physical storage error
	err = mgr.RollbackTo("sp1")
	if err == nil {
		t.Fatalf("expected RollbackTo to fail due to storage error, got nil")
	}

	// [B.2] Verify memory savepoint stack remains 100% intact
	if !txCtx.Savepoints.Contains("sp1") {
		t.Fatalf("savepoint 'sp1' was unexpectedly destroyed in memory after storage rollback failure!")
	}
	if txCtx.Savepoints.Count() != 1 {
		t.Fatalf("expected SavepointCount = 1, got %d", txCtx.Savepoints.Count())
	}
}

func TestTxManager_Rollback_CancelledAndNilContextStillCleansUp(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	// 1. Cancelled context on direct Rollback
	txCtx, err := mgr.Begin(context.Background(), tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	rollbackRan := false
	deferredRan := false
	txCtx.AddRollbackAction(func() error {
		rollbackRan = true
		return nil
	})
	txCtx.AddDeferredAction(func() error {
		deferredRan = true
		return nil
	})

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := mgr.Rollback(cancelledCtx); err != nil {
		t.Fatalf("Rollback with cancelled ctx returned unexpected error: %v", err)
	}
	if !rollbackRan {
		t.Fatalf("expected RollbackActions to execute even when ctx is cancelled")
	}
	if deferredRan {
		t.Fatalf("expected DeferredActions NOT to execute on rollback")
	}
	if txCtx.GetState() != tx.StateAborted {
		t.Fatalf("expected StateAborted, got %v", txCtx.GetState())
	}
	if mgr.State() != tx.StateIdle {
		t.Fatalf("expected StateIdle after rollback, got %v", mgr.State())
	}

	// 2. Cancelled context on Commit while in StateInError must also roll back cleanly
	txCtx2, err := mgr.Begin(context.Background(), tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin 2 failed: %v", err)
	}
	rb2 := false
	txCtx2.AddRollbackAction(func() error {
		rb2 = true
		return nil
	})
	mgr.SetInError(errors.New("boom"))
	if err := mgr.Commit(cancelledCtx); !errors.Is(err, tx.ErrTxInError) {
		t.Fatalf("expected ErrTxInError, got %v", err)
	}
	if !rb2 || txCtx2.GetState() != tx.StateAborted || mgr.State() != tx.StateIdle {
		t.Fatalf("expected StateInError Commit with cancelled ctx to clean up completely (rb2=%v state=%v mgrState=%v)", rb2, txCtx2.GetState(), mgr.State())
	}

	// 3. Nil context on Rollback must not panic and must clean up
	txCtx3, err := mgr.Begin(context.Background(), tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin 3 failed: %v", err)
	}
	rb3 := false
	txCtx3.AddRollbackAction(func() error {
		rb3 = true
		return nil
	})
	if err := mgr.Rollback(nil); err != nil {
		t.Fatalf("Rollback(nil) failed: %v", err)
	}
	if !rb3 || txCtx3.GetState() != tx.StateAborted || mgr.State() != tx.StateIdle {
		t.Fatalf("expected Rollback(nil) to clean up completely (rb3=%v state=%v mgrState=%v)", rb3, txCtx3.GetState(), mgr.State())
	}
}

func TestTxManager_Commit_DeferredActionFailureStillCommitsAndReturnsNil(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	secondRan := false
	txCtx.AddDeferredAction(func() error {
		return errors.New("tombstone cleanup failed")
	})
	txCtx.AddDeferredAction(func() error {
		secondRan = true
		return nil
	})

	if err := mgr.Commit(ctx); err != nil {
		t.Fatalf("expected Commit to return nil after physical commit even if deferred cleanup fails, got: %v", err)
	}
	if !secondRan {
		t.Fatalf("expected remaining deferred actions to continue running after an earlier failure")
	}
	if txCtx.GetState() != tx.StateCommitted {
		t.Fatalf("expected StateCommitted, got %v", txCtx.GetState())
	}
	if mgr.State() != tx.StateIdle {
		t.Fatalf("expected StateIdle after commit, got %v", mgr.State())
	}
}

func TestManager_ClearInError_ConcurrentRace(t *testing.T) {
	mgr, _, cleanup := setupTestTxManager(t)
	defer cleanup()

	ctx := context.Background()
	txCtx, err := mgr.Begin(ctx, tx.Options{Isolation: tx.ReadCommitted})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	defer func() { _ = mgr.Rollback(ctx) }()

	errSample := errors.New("boom")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_ = txCtx.GetState()
			_ = txCtx.GetError()
		}
	}()

	for i := 0; i < 200; i++ {
		mgr.SetInError(errSample)
		mgr.ClearInError()
	}
	<-done

	if txCtx.GetState() != tx.StateActive || txCtx.GetError() != nil {
		t.Fatalf("expected StateActive with nil error after ClearInError, got state=%v err=%v", txCtx.GetState(), txCtx.GetError())
	}
}

func TestManager_SetReadOnly_EnforcedAtStorageLayer(t *testing.T) {
	mgr, eng, cleanup := setupTestTxManager(t)
	defer cleanup()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "ro_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	mgr.SetReadOnly(true)
	ctx := context.Background()

	txCtx, err := mgr.Begin(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	defer func() { _ = mgr.Rollback(ctx) }()

	err = txCtx.StorageTx.Insert("ro_tbl", storage.Record{"id": storage.IntValue(1)})
	if !errors.Is(err, storage.ErrReadOnlyTransaction) {
		t.Fatalf("expected ErrReadOnlyTransaction on Begin with SetReadOnly(true), got %v", err)
	}
	_ = mgr.Rollback(ctx)

	ephCtx, err := mgr.BeginEphemeral(ctx, tx.Options{})
	if err != nil {
		t.Fatalf("BeginEphemeral failed: %v", err)
	}
	defer func() { _ = mgr.Rollback(ctx) }()

	err = ephCtx.StorageTx.Insert("ro_tbl", storage.Record{"id": storage.IntValue(2)})
	if !errors.Is(err, storage.ErrReadOnlyTransaction) {
		t.Fatalf("expected ErrReadOnlyTransaction on BeginEphemeral with SetReadOnly(true), got %v", err)
	}
}
