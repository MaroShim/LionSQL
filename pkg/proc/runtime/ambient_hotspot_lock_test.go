package runtime

import (
	"context"
	"testing"
	"time"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestAcquireAmbientHotspotLocks_MultiKeyOrderingAndColdSkip(t *testing.T) {
	q := storage.NewRowLockQueue()
	exec := &Executor{rowLockQueue: q}

	// Mark both ("pgbench_tellers", "3") and ("pgbench_branches", "1") as hot.
	for _, hot := range []struct {
		tbl string
		pk  string
	}{
		{"pgbench_tellers", "3"},
		{"pgbench_branches", "1"},
	} {
		tok, err := q.Acquire(context.Background(), hot.tbl, []byte(hot.pk), time.Second)
		if err != nil {
			t.Fatalf("seed Acquire(%s:%s) failed: %v", hot.tbl, hot.pk, err)
		}
		q.Release(tok)
	}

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

	var dst [8]storage.RowLockToken
	n, err := exec.acquireAmbientHotspotLocks(context.Background(), prog, params, dst[:])
	if err != nil {
		t.Fatalf("acquireAmbientHotspotLocks failed: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 hot locks (tellers:3 and branches:1), got %d", n)
	}
	for i := n - 1; i >= 0; i-- {
		q.Release(dst[i])
	}

	// Cold keys should acquire 0 locks even when HasActiveOrHot() is true.
	coldParams := map[string]any{
		"@aid": int64(42),
		"@tid": int64(99),
		"@bid": int64(999),
	}
	nCold, err := exec.acquireAmbientHotspotLocks(context.Background(), prog, coldParams, dst[:])
	if err != nil {
		t.Fatalf("acquireAmbientHotspotLocks cold failed: %v", err)
	}
	if nCold != 0 {
		for i := nCold - 1; i >= 0; i-- {
			q.Release(dst[i])
		}
		t.Fatalf("expected 0 locks for cold keys, got %d", nCold)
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
	nLit, err := exec.acquireAmbientHotspotLocks(context.Background(), litProg, nil, dst[:])
	if err != nil {
		t.Fatalf("acquireAmbientHotspotLocks literal failed: %v", err)
	}
	if nLit != 1 {
		t.Fatalf("expected 1 hot lock for literal trailing DML, got %d", nLit)
	}
	q.Release(dst[0])
}
