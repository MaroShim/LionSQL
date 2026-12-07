package runtime

import (
	"context"
	"testing"
	"time"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestAcquireAmbientHotspotLock_SkipsColdFirstDMLAndLocksHotTrailingDML(t *testing.T) {
	q := storage.NewRowLockQueue()
	exec := &Executor{rowLockQueue: q}

	// Mark ("pgbench_branches", "1") as hot via a prior conflict-driven Acquire + Release.
	seedTok, err := q.Acquire(context.Background(), "pgbench_branches", []byte("1"), time.Second)
	if err != nil {
		t.Fatalf("seed Acquire failed: %v", err)
	}
	q.Release(seedTok)

	prog := &proc.Program{
		AuxData: []any{
			nil,
			&proc.DMLData{
				Table:    "pgbench_accounts",
				WhereVal: &proc.VariableExpr{Name: "@aid"},
			},
			&proc.DMLData{
				Table:    "pgbench_tellers",
				WhereVal: &proc.VariableExpr{Name: "@tid"},
			},
			&proc.DMLData{
				Table:    "pgbench_branches",
				WhereVal: &proc.VariableExpr{Name: "@bid"},
			},
		},
		Instructions: []proc.Instruction{
			{Op: proc.OpUpdateWhere, Aux: 1},
			{Op: proc.OpUpdateWhere, Aux: 2},
			{Op: proc.OpUpdateWhere, Aux: 3},
		},
	}

	params := map[string]any{
		"@aid": int64(42),
		"@tid": int64(3),
		"@bid": int64(1),
	}

	tok, err := exec.acquireAmbientHotspotLock(context.Background(), prog, params)
	if err != nil {
		t.Fatalf("acquireAmbientHotspotLock failed: %v", err)
	}
	if !tok.Acquired() {
		t.Fatalf("expected hot trailing DML (pgbench_branches:1) to be proactively locked")
	}
	q.Release(tok)

	// Cold bid=999 should not acquire any lock even when HasActiveOrHot() is true.
	coldParams := map[string]any{
		"@aid": int64(42),
		"@tid": int64(3),
		"@bid": int64(999),
	}
	coldTok, err := exec.acquireAmbientHotspotLock(context.Background(), prog, coldParams)
	if err != nil {
		t.Fatalf("acquireAmbientHotspotLock cold failed: %v", err)
	}
	if coldTok.Acquired() {
		q.Release(coldTok)
		t.Fatalf("expected cold keys not to acquire any lock")
	}

	// Literal PK in trailing DML should work even with nil params.
	litProg := &proc.Program{
		AuxData: []any{
			nil,
			&proc.DMLData{
				Table:    "pgbench_accounts",
				WhereVal: &proc.LiteralExpr{Val: storage.IntValue(42)},
			},
			&proc.DMLData{
				Table:    "pgbench_branches",
				WhereVal: &proc.LiteralExpr{Val: storage.IntValue(1)},
			},
		},
		Instructions: []proc.Instruction{
			{Op: proc.OpUpdateWhere, Aux: 1},
			{Op: proc.OpUpdateWhere, Aux: 2},
		},
	}
	litTok, err := exec.acquireAmbientHotspotLock(context.Background(), litProg, nil)
	if err != nil {
		t.Fatalf("acquireAmbientHotspotLock literal failed: %v", err)
	}
	if !litTok.Acquired() {
		t.Fatalf("expected hot literal trailing DML (pgbench_branches:1) to be proactively locked")
	}
	q.Release(litTok)
}
