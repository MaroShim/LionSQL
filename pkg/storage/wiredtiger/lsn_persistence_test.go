//go:build cgo && wiredtiger

package wiredtiger

import "testing"

func TestWT_LSNPersistenceOnRestart(t *testing.T) {
	dir := t.TempDir()

	eng1 := New()
	if err := eng1.Open(dir); err != nil {
		t.Fatalf("Open 1 failed: %v", err)
	}
	eng1.SetAppliedLSN(42)
	if got := eng1.CurrentLSN(); got != 42 {
		_ = eng1.Close()
		t.Fatalf("CurrentLSN before close = %d, want 42", got)
	}
	// Monotonic guard: lower LSN must not regress CurrentLSN
	eng1.SetAppliedLSN(10)
	if got := eng1.CurrentLSN(); got != 42 {
		_ = eng1.Close()
		t.Fatalf("CurrentLSN regressed to %d, want 42", got)
	}
	if err := eng1.Close(); err != nil {
		t.Fatalf("Close 1 failed: %v", err)
	}

	eng2 := New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("Open 2 failed: %v", err)
	}
	defer eng2.Close()
	if got := eng2.CurrentLSN(); got != 42 {
		t.Fatalf("CurrentLSN after restart = %d, want 42", got)
	}
}
