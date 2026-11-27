package catalog

import (
	"errors"
	"testing"
)

func TestCatalog_SequencePersistenceAcrossReload(t *testing.T) {
	tmpDir := t.TempDir()

	cat1 := New(nil)
	if err := cat1.SetPersistenceDir(tmpDir); err != nil {
		t.Fatalf("SetPersistenceDir failed: %v", err)
	}

	seq := &SequenceDef{
		Name:      "audit_seq",
		StartWith: 10,
		Increment: 2,
		MinValue:  1,
		MaxValue:  1000,
		Current:   10,
		HasNext:   true,
	}
	if err := cat1.RegisterSequence(seq); err != nil {
		t.Fatalf("RegisterSequence failed: %v", err)
	}

	// Verify sequence exists in cat1
	s1, err := cat1.GetSequence("audit_seq")
	if err != nil {
		t.Fatalf("GetSequence failed in cat1: %v", err)
	}
	if s1.Current != 10 {
		t.Fatalf("expected current 10, got %d", s1.Current)
	}

	// Create second catalog loading from the same directory
	cat2 := New(nil)
	if err := cat2.SetPersistenceDir(tmpDir); err != nil {
		t.Fatalf("SetPersistenceDir cat2 failed: %v", err)
	}

	s2, err := cat2.GetSequence("audit_seq")
	if err != nil {
		t.Fatalf("[CAT-003 DEFECT] Expected sequence to persist across reload, got: %v", err)
	}
	if s2.StartWith != 10 || s2.Increment != 2 {
		t.Fatalf("sequence properties mismatch: %+v", s2)
	}

	// Test DropSequence persistence
	if err := cat1.DropSequence("audit_seq", false); err != nil {
		t.Fatalf("DropSequence failed: %v", err)
	}

	cat3 := New(nil)
	if err := cat3.SetPersistenceDir(tmpDir); err != nil {
		t.Fatalf("SetPersistenceDir cat3 failed: %v", err)
	}
	if _, err := cat3.GetSequence("audit_seq"); !errors.Is(err, ErrSequenceNotFound) {
		t.Fatalf("expected ErrSequenceNotFound after DropSequence, got: %v", err)
	}
}
