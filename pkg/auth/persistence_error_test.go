package auth

import (
	"testing"
)

func TestAuth_SaveLockedFailurePropagatesAndRollsBack(t *testing.T) {
	dir := t.TempDir()
	svc := NewAuthService(Config{DataDir: dir, SecretKey: []byte("test-secret")})
	// Point dataFile at a directory so os.WriteFile / rename in saveLocked fails.
	svc.dataFile = dir

	if _, err := svc.CreateAPIKey("k1", RoleReadOnly, nil); err == nil {
		t.Fatalf("expected CreateAPIKey to fail when dataFile is a directory")
	}
	if keys := svc.ListAPIKeys(); len(keys) != 0 {
		t.Fatalf("expected API key rollback on save failure, got %d keys", len(keys))
	}

	if _, err := svc.CreateLogin("alice", "StrongPass1!"); err == nil {
		t.Fatalf("expected CreateLogin to fail when dataFile is a directory")
	}
	if _, err := svc.GetLogin("alice"); err == nil {
		t.Fatalf("expected login rollback on save failure")
	}

	if err := svc.GrantTable("dbo", "orders", PrivSelect); err == nil {
		t.Fatalf("expected GrantTable to fail when dataFile is a directory")
	}
}
