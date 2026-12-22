package tx

import (
	"context"
	"errors"
	"testing"

	"lionsql/pkg/storage"
)

type stubTx struct {
	storage.Transaction
	closed     bool
	commitErr  error
	rbErr      error
	committed  bool
	rolledBack bool
}

func (s *stubTx) Commit() error {
	if s.commitErr != nil {
		return s.commitErr
	}
	s.committed = true
	s.closed = true
	return nil
}

func (s *stubTx) Rollback() error {
	if s.rbErr != nil {
		return s.rbErr
	}
	s.rolledBack = true
	s.closed = true
	return nil
}

func (s *stubTx) IsClosed() bool {
	return s.closed
}

func (s *stubTx) Savepoint(_ string) error {
	return nil
}

func (s *stubTx) RollbackTo(_ string) error {
	return nil
}

func (s *stubTx) ReleaseSavepoint(_ string) error {
	return nil
}

type stubSess struct {
	storage.Session
	beginErr error
	nextTx   storage.Transaction
}

func (s *stubSess) BeginTx(_ storage.TxOptions) (storage.Transaction, error) {
	if s.beginErr != nil {
		return nil, s.beginErr
	}
	return s.nextTx, nil
}

type stubEng struct {
	storage.Engine
	sessErr error
	sess    storage.Session
}

func (e *stubEng) NewSession() (storage.Session, error) {
	if e.sessErr != nil {
		return nil, e.sessErr
	}
	return e.sess, nil
}

func TestManager_TryLock(t *testing.T) {
	sess := &stubSess{nextTx: &stubTx{}}
	m := NewManager("sess-trylock", sess, &stubEng{sess: sess}, nil)
	if !m.TryLock() {
		t.Fatal("expected TryLock to succeed when unlocked")
	}

	res := make(chan bool, 1)
	go func() {
		res <- m.TryLock()
	}()
	if <-res {
		t.Fatal("expected TryLock to fail while held by another goroutine")
	}
	m.Unlock()

	if !m.TryLock() {
		t.Fatal("expected TryLock to succeed after Unlock")
	}
	m.Unlock()
}

func TestManager_ActiveAndSetStorageTx(t *testing.T) {
	sess := &stubSess{nextTx: &stubTx{}}
	m := NewManager("sess-stx", sess, &stubEng{sess: sess}, nil)
	if m.ActiveStorageTx() != nil {
		t.Fatal("expected nil ActiveStorageTx when idle")
	}

	stx := &stubTx{}
	m.SetActiveStorageTx(stx)
	if m.ActiveStorageTx() != stx {
		t.Fatal("expected ActiveStorageTx to return newly set storage tx")
	}

	stx2 := &stubTx{}
	m.SetActiveStorageTx(stx2)
	if m.ActiveStorageTx() != stx2 {
		t.Fatal("expected ActiveStorageTx to return updated storage tx")
	}

	stx2.closed = true
	if m.ActiveStorageTx() != nil {
		t.Fatal("expected nil ActiveStorageTx when underlying storage tx reports closed")
	}
}

func TestManager_BeginEphemeral_Branches(t *testing.T) {
	ctx := context.Background()
	stx := &stubTx{}
	sess := &stubSess{nextTx: stx}
	m := NewManager("sess-eph", sess, &stubEng{sess: sess}, nil)
	m.SetReadOnly(true)
	m.SetIsolation(IsolationLevel(3))
	m.SetXactAbort(true)

	txCtx, err := m.BeginEphemeral(ctx, Options{})
	if err != nil {
		t.Fatalf("BeginEphemeral: %v", err)
	}
	if !txCtx.Ephemeral || !txCtx.IsReadOnly() || txCtx.Isolation() != IsolationLevel(3) || !txCtx.IsXactAbort() {
		t.Fatalf("unexpected ephemeral options inherited: %+v", txCtx)
	}

	// Second BeginEphemeral while active returns existing context.
	sameCtx, err := m.BeginEphemeral(ctx, Options{})
	if err != nil || sameCtx != txCtx {
		t.Fatalf("expected existing context, got %v, err=%v", sameCtx, err)
	}

	// StateInError rejects BeginEphemeral.
	txCtx.SetState(StateInError)
	if _, err := m.BeginEphemeral(ctx, Options{}); !errors.Is(err, ErrTxInError) {
		t.Fatalf("expected ErrTxInError, got %v", err)
	}
	_ = m.Rollback(ctx)

	// NewSession error propagates.
	mErr := NewManager("sess-err", nil, &stubEng{sessErr: errors.New("boom")}, nil)
	if _, err := mErr.BeginEphemeral(ctx, Options{}); err == nil {
		t.Fatal("expected BeginEphemeral to fail when NewSession fails")
	}
}

func TestManager_Commit_ErrorAndDeferredBranches(t *testing.T) {
	ctx := context.Background()

	// 1. StateInError aborts on Commit
	stxInErr := &stubTx{}
	sess1 := &stubSess{nextTx: stxInErr}
	m1 := NewManager("sess-c1", sess1, &stubEng{sess: sess1}, nil)
	tx1, err := m1.Begin(ctx, Options{})
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	tx1.SetState(StateInError)
	if err := m1.Commit(ctx); !errors.Is(err, ErrTxInError) {
		t.Fatalf("expected ErrTxInError on Commit, got %v", err)
	}
	if !stxInErr.rolledBack || m1.Current() != nil {
		t.Fatal("expected rollback and cleared current tx on StateInError commit")
	}

	// 2. Storage Commit failure triggers storage rollback + rollback actions
	rbErr := errors.New("rollback action err")
	stxFail := &stubTx{commitErr: errors.New("commit fail"), rbErr: errors.New("storage rb fail")}
	sess2 := &stubSess{nextTx: stxFail}
	m2 := NewManager("sess-c2", sess2, &stubEng{sess: sess2}, nil)
	tx2, err := m2.Begin(ctx, Options{})
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	deferredRan := false
	tx2.AddDeferredAction(func() error { deferredRan = true; return nil })
	tx2.AddRollbackAction(func() error { return rbErr })
	err = m2.Commit(ctx)
	if err == nil || !errors.Is(err, rbErr) {
		t.Fatalf("expected joined commit/rollback error, got %v", err)
	}
	if deferredRan || m2.Current() != nil || tx2.GetState() != StateAborted {
		t.Fatal("expected aborted state, cleared current, and skipped deferred actions")
	}

	// 3. Deferred action failure after successful commit does not fail Commit
	stxOK := &stubTx{}
	sess3 := &stubSess{nextTx: stxOK}
	m3 := NewManager("sess-c3", sess3, &stubEng{sess: sess3}, nil)
	tx3, err := m3.Begin(ctx, Options{})
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	tx3.AddDeferredAction(func() error { return errors.New("cleanup warn") })
	if err := m3.Commit(ctx); err != nil {
		t.Fatalf("expected Commit to succeed despite deferred cleanup error, got %v", err)
	}
	if !stxOK.committed || tx3.GetState() != StateCommitted {
		t.Fatal("expected StateCommitted")
	}
}

func TestManager_ReleaseSavepoint_Branches(t *testing.T) {
	ctx := context.Background()
	sessSp := &stubSess{nextTx: &stubTx{}}
	m := NewManager("sess-sp", sessSp, &stubEng{sess: sessSp}, nil)

	if err := m.ReleaseSavepoint("sp1"); !errors.Is(err, ErrTxIdle) {
		t.Fatalf("expected ErrTxIdle, got %v", err)
	}

	txCtx, err := m.Begin(ctx, Options{})
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	txCtx.SetState(StateInError)
	if err := m.ReleaseSavepoint("sp1"); !errors.Is(err, ErrTxInError) {
		t.Fatalf("expected ErrTxInError, got %v", err)
	}
	txCtx.SetState(StateActive)

	if err := m.ReleaseSavepoint("missing"); err == nil {
		t.Fatal("expected error releasing non-existent savepoint")
	}
	if err := m.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint: %v", err)
	}
	if err := m.ReleaseSavepoint("sp1"); err != nil {
		t.Fatalf("ReleaseSavepoint: %v", err)
	}
	_ = m.Rollback(ctx)
}

func TestShadowCatalog_SnapshotAndRestore(t *testing.T) {
	var nilShadow *ShadowCatalog
	_ = nilShadow.Snapshot()
	nilShadow.Restore(ShadowSnapshot{})
	nilShadow.Clear()

	sc := NewShadowCatalog()
	sc.MarkTableDropped("t_drop")
	sc.MarkTableCreated(&storage.TableSchema{
		Name:    "t_create",
		Columns: []storage.Column{{Name: "id", Type: storage.TypeInt, PrimaryKey: true}},
	})
	sc.MarkTableAltered(&storage.TableSchema{
		Name:    "t_alter",
		Columns: []storage.Column{{Name: "id", Type: storage.TypeInt, PrimaryKey: true}},
	})

	snap := sc.Snapshot()

	// Mutate after snapshot
	sc.MarkTableDropped("t_extra")
	sc.Clear()

	sc.Restore(snap)
	if !sc.IsTableDropped("t_drop") || sc.IsTableDropped("t_extra") {
		t.Fatal("unexpected dropped state after Restore")
	}
	if tbl, ok := sc.GetTable("t_create"); !ok || tbl == nil || tbl.Name != "t_create" {
		t.Fatalf("expected t_create restored, got %+v, ok=%v", tbl, ok)
	}
	if tbl, ok := sc.GetTable("t_alter"); !ok || tbl == nil || tbl.Name != "t_alter" {
		t.Fatalf("expected t_alter restored, got %+v, ok=%v", tbl, ok)
	}
}
