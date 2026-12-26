package engine

import (
	"errors"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestSessionTxWrapper_DoubleRollbackDoesNotCloseRecycledTx verifies that calling
// Rollback() twice on sessionTxWrapper never closes a pooled memengine.Transaction
// that has already been recycled to another session ([RULE:DoubleCloseSafety]).
func TestSessionTxWrapper_DoubleRollbackDoesNotCloseRecycledTx(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "t_recycle",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}); err != nil {
		t.Fatalf("create table: %v", err)
	}

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer func() { _ = coord.Close() }()

	cs, err := coord.GetOrCreateSession("s_recycle")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}

	sess1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("new session 1: %v", err)
	}
	defer func() { _ = sess1.Close() }()

	t1, err := sess1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("begin tx 1: %v", err)
	}
	wrapped := wrapSessionTx(cs, t1)

	// First rollback returns t1 to memengine's txPool.
	if err := wrapped.Rollback(); err != nil {
		t.Fatalf("first rollback failed: %v", err)
	}

	// Second session pops the recycled transaction from txPool.
	sess2, err := eng.NewSession()
	if err != nil {
		t.Fatalf("new session 2: %v", err)
	}
	defer func() { _ = sess2.Close() }()

	t2, err := sess2.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("begin tx 2: %v", err)
	}
	defer func() { _ = t2.Rollback() }()

	// Second rollback on the stale wrapper must fail closed without closing t2.
	if err := wrapped.Rollback(); !errors.Is(err, storage.ErrTxClosed) {
		t.Fatalf("expected ErrTxClosed on second rollback, got: %v", err)
	}

	if err := t2.Insert("t_recycle", storage.Record{"id": storage.IntValue(1)}); err != nil {
		t.Fatalf("recycled tx Insert failed after stale wrapper double-rollback: %v", err)
	}
	if err := t2.Commit(); err != nil {
		t.Fatalf("recycled tx Commit failed: %v", err)
	}
}
