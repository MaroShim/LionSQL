package tx

import (
	"context"
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

type testSessionProvider struct {
	eng storage.Engine
}

func (p *testSessionProvider) NewSession() (storage.Session, error) {
	return p.eng.NewSession()
}

func TestShadowCatalog_LifecycleAndNilSafety(t *testing.T) {
	var nilShadow *ShadowCatalog
	if nilShadow.ListCreatedTables() != nil {
		t.Fatalf("expected nil ListCreatedTables on nil receiver")
	}
	if nilShadow.IsTableDropped("orders") {
		t.Fatalf("expected false IsTableDropped on nil receiver")
	}
	if tbl, ok := nilShadow.GetTable("orders"); ok || tbl != nil {
		t.Fatalf("expected nil, false GetTable on nil receiver")
	}
	// Should not panic on nil receiver
	nilShadow.MarkTableDropped("orders")
	nilShadow.UnmarkTableDropped("orders")
	nilShadow.MarkTableCreated(&storage.TableSchema{Name: "orders"})
	nilShadow.MarkTableAltered(&storage.TableSchema{Name: "orders"})
	nilShadow.Clear()

	sc := NewShadowCatalog()
	s1 := &storage.TableSchema{Name: "Orders", Columns: []storage.Column{{Name: "id", Type: storage.TypeInt}}}
	sc.MarkTableCreated(s1)

	got, ok := sc.GetTable("orders")
	if !ok || got == nil || got.Name != "Orders" {
		t.Fatalf("expected case-insensitive GetTable('orders') to return Orders, got %+v ok=%v", got, ok)
	}
	if len(sc.ListCreatedTables()) != 1 {
		t.Fatalf("expected 1 created table, got %d", len(sc.ListCreatedTables()))
	}

	// Alter overrides created schema
	s1Altered := &storage.TableSchema{
		Name: "Orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt},
			{Name: "total", Type: storage.TypeFloat},
		},
	}
	sc.MarkTableAltered(s1Altered)
	got, ok = sc.GetTable("ORDERS")
	if !ok || len(got.Columns) != 2 {
		t.Fatalf("expected altered schema with 2 columns, got %+v ok=%v", got, ok)
	}

	// Drop masks both created and altered
	sc.MarkTableDropped("Orders")
	if !sc.IsTableDropped("orders") {
		t.Fatalf("expected IsTableDropped true")
	}
	if tbl, ok := sc.GetTable("orders"); ok || tbl != nil {
		t.Fatalf("expected dropped table to be hidden from GetTable")
	}
	if len(sc.ListCreatedTables()) != 0 {
		t.Fatalf("expected 0 created tables after drop, got %d", len(sc.ListCreatedTables()))
	}

	// UnmarkTableDropped + Clear
	sc.UnmarkTableDropped("Orders")
	if sc.IsTableDropped("orders") {
		t.Fatalf("expected IsTableDropped false after UnmarkTableDropped")
	}
	sc.MarkTableCreated(s1)
	sc.Clear()
	if len(sc.ListCreatedTables()) != 0 {
		t.Fatalf("expected 0 created tables after Clear")
	}
}

func TestTxStateAndIsolation_StringsAndTerminal(t *testing.T) {
	cases := []struct {
		s        State
		wantStr  string
		terminal bool
	}{
		{StateIdle, "IDLE", false},
		{StateActive, "ACTIVE", false},
		{StateInError, "IN_ERROR", false},
		{StateCommitted, "COMMITTED", true},
		{StateAborted, "ABORTED", true},
		{State(99), "UNKNOWN(99)", false},
	}
	for _, tc := range cases {
		if tc.s.String() != tc.wantStr {
			t.Errorf("State(%d).String() = %q, want %q", tc.s, tc.s.String(), tc.wantStr)
		}
		if tc.s.IsTerminal() != tc.terminal {
			t.Errorf("State(%d).IsTerminal() = %v, want %v", tc.s, tc.s.IsTerminal(), tc.terminal)
		}
	}

	isoCases := []struct {
		lvl  IsolationLevel
		want string
	}{
		{ReadCommitted, "read committed"},
		{RepeatableRead, "repeatable read"},
		{Snapshot, "snapshot"},
		{Serializable, "serializable"},
		{IsolationLevel(99), "read committed"},
	}
	for _, tc := range isoCases {
		if tc.lvl.String() != tc.want {
			t.Errorf("IsolationLevel(%d).String() = %q, want %q", tc.lvl, tc.lvl.String(), tc.want)
		}
	}
}

func TestManager_IntrospectionNestingAndErrorPaths(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	mgr := NewManager("ext-sess", sess, &testSessionProvider{eng: eng}, nil)
	defer mgr.Close()

	ctx := context.Background()
	if mgr.InTransaction() || mgr.IsInError() || mgr.Current() != nil {
		t.Fatalf("expected fresh manager to have no active transaction")
	}
	if mgr.NestLevel() != 0 {
		t.Fatalf("expected initial NestLevel 0, got %d", mgr.NestLevel())
	}
	if err := mgr.Commit(ctx); err == nil {
		t.Fatalf("expected error committing with no active transaction")
	}
	if err := mgr.ReleaseSavepoint("sp1"); err == nil {
		t.Fatalf("expected error releasing savepoint with no active transaction")
	}

	// Begin explicit transaction and test nesting + savepoint + error state
	txCtx, err := mgr.Begin(ctx, Options{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	if !mgr.InTransaction() || mgr.Current() != txCtx {
		t.Fatalf("expected InTransaction=true and Current()==txCtx")
	}
	if mgr.NestLevel() != 1 {
		t.Fatalf("expected NestLevel 1 after Begin, got %d", mgr.NestLevel())
	}
	if got := mgr.IncNestLevel(); got != 2 || mgr.NestLevel() != 2 {
		t.Fatalf("expected NestLevel 2 after Inc, got %d", got)
	}
	mgr.SetNestLevel(3)
	if mgr.NestLevel() != 3 {
		t.Fatalf("expected NestLevel 3, got %d", mgr.NestLevel())
	}
	if got := mgr.DecNestLevel(); got != 2 {
		t.Fatalf("expected NestLevel 2 after Dec, got %d", got)
	}

	// Savepoint + ReleaseSavepoint
	if err := mgr.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint failed: %v", err)
	}
	if err := mgr.ReleaseSavepoint("nonexistent"); err == nil {
		t.Fatalf("expected error releasing nonexistent savepoint")
	}
	if err := mgr.ReleaseSavepoint("sp1"); err != nil {
		t.Fatalf("ReleaseSavepoint(sp1) failed: %v", err)
	}

	// StateInError blocks Commit and ClearInError recovers to StateActive
	txCtx.SetState(StateInError)
	if !mgr.IsInError() {
		t.Fatalf("expected IsInError=true after SetState(StateInError)")
	}
	if err := mgr.Commit(ctx); err == nil {
		t.Fatalf("expected Commit to fail when transaction is in error state")
	}
	// Commit in StateInError aborts and clears the transaction
	if mgr.InTransaction() || mgr.IsInError() {
		t.Fatalf("expected clean state after aborted Commit")
	}

	// Idle manager edge cases: Inc/DecNestLevel, ActiveStorageTx, Session
	if mgr.IncNestLevel() != 0 || mgr.DecNestLevel() != 0 {
		t.Fatalf("expected 0 nest level when no active transaction")
	}
	if mgr.ActiveStorageTx() != nil {
		t.Fatalf("expected nil ActiveStorageTx when idle")
	}
	mgr.SetActiveStorageTx(nil)
	if mgr.Session() == nil {
		t.Fatalf("expected non-nil storage session")
	}
	mgr.SetSession(sess)

	// Nil Context receiver safety
	var nilCtx *Context
	if nilCtx.IsXactAbort() || nilCtx.IsReadOnly() || nilCtx.Isolation() != ReadCommitted {
		t.Fatalf("unexpected nil Context getter values")
	}
	nilCtx.SetXactAbort(true)
	nilCtx.SetReadOnly(true)
	nilCtx.SetIsolation(Serializable)

	// SavepointStack Push & Clear
	stack := NewSavepointStack()
	stack.Push("a", 1)
	stack.Push("b", 2)
	if sp, err := stack.Peek("b"); err != nil || sp == nil || sp.DMLOffset != 2 {
		t.Fatalf("expected Peek 'b' offset 2, got %+v err=%v", sp, err)
	}
	stack.Clear()
	if _, err := stack.Peek("b"); err == nil {
		t.Fatalf("expected error from Peek after Clear")
	}
}
