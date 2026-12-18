package tx

import (
	"context"
	"sync/atomic"
	"testing"

	"lionsql/pkg/storage/memengine"
)

func TestTx_Savepoint_TrimSpaceAndPruneShadowSnapshots(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	var seq atomic.Uint64
	mgr := NewManager("sess-p1", sess, nil, &seq)
	if _, err := mgr.Begin(context.Background(), Options{}); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	defer func() { _ = mgr.Rollback(context.Background()) }()

	if err := mgr.Savepoint(" sp1 "); err != nil {
		t.Fatalf("Savepoint sp1 failed: %v", err)
	}
	if err := mgr.Savepoint("sp2"); err != nil {
		t.Fatalf("Savepoint sp2 failed: %v", err)
	}

	mgr.current.mu.Lock()
	if mgr.current.ShadowSnapshots == nil {
		mgr.current.ShadowSnapshots = make(map[string]ShadowSnapshot)
	}
	mgr.current.ShadowSnapshots["sp1"] = ShadowSnapshot{}
	mgr.current.ShadowSnapshots["sp2"] = ShadowSnapshot{}
	mgr.current.mu.Unlock()

	if err := mgr.RollbackTo("SP1"); err != nil {
		t.Fatalf("RollbackTo SP1 failed: %v", err)
	}

	mgr.current.mu.Lock()
	_, hasSP1 := mgr.current.ShadowSnapshots["sp1"]
	_, hasSP2 := mgr.current.ShadowSnapshots["sp2"]
	mgr.current.mu.Unlock()

	if !hasSP1 {
		t.Fatalf("expected ShadowSnapshots[sp1] to remain after RollbackTo(SP1)")
	}
	if hasSP2 {
		t.Fatalf("expected ShadowSnapshots[sp2] to be pruned after RollbackTo(SP1)")
	}
}
