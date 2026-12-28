package auth_test

import (
	"os"
	"path/filepath"
	"testing"

	"lionsql/pkg/auth"
)

func TestCorruptAuthJSON_RefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	authPath := filepath.Join(dir, "auth.json")
	corruptPayload := []byte("{corrupt json")
	if err := os.WriteFile(authPath, corruptPayload, 0644); err != nil {
		t.Fatalf("write corrupt auth.json: %v", err)
	}

	svc := auth.NewAuthService(auth.Config{DataDir: dir})
	if _, err := svc.EnsureDefaultSuperuser("admin@local", "pw"); err == nil {
		t.Fatalf("expected EnsureDefaultSuperuser to refuse overwriting corrupt auth.json")
	}

	after, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read auth.json: %v", err)
	}
	if string(after) != string(corruptPayload) {
		t.Fatalf("corrupt auth.json was overwritten: got %q", string(after))
	}
}
