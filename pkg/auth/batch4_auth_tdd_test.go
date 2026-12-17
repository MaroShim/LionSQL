package auth

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBatch4_NewAuthService_CorruptFileNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	authFile := filepath.Join(dir, "auth.json")
	corrupt := []byte("{corrupt-auth-json")
	if err := os.WriteFile(authFile, corrupt, 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	_ = NewAuthService(Config{DataDir: dir})

	got, err := os.ReadFile(authFile)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != string(corrupt) {
		t.Fatalf("corrupt auth.json was overwritten! got %q", string(got))
	}
}

func TestBatch4_AuthService_RevokeAndRenameRollbackOnSaveError(t *testing.T) {
	dir := t.TempDir()
	svc := NewAuthService(Config{DataDir: dir})
	if _, err := svc.CreateLogin("u1", "pass"); err != nil {
		t.Fatalf("CreateLogin: %v", err)
	}
	if _, err := svc.CreateUser("u1", "u1"); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := svc.GrantTable("u1", "t1", PrivInsert); err != nil {
		t.Fatalf("GrantTable: %v", err)
	}

	// Point dataFile to a directory so saveLocked() fails
	svc.dataFile = dir

	if err := svc.RevokeTable("u1", "t1", PrivInsert); err == nil {
		t.Fatalf("expected error on RevokeTable when save fails")
	}
	if ok, _ := svc.HasTablePermission("u1", "t1", PrivInsert); !ok {
		t.Fatalf("expected PrivInsert to be rolled back after RevokeTable save failure")
	}

	if err := svc.RenameTable("t1", "t2"); err == nil {
		t.Fatalf("expected error on RenameTable when save fails")
	}
	ok1, _ := svc.HasTablePermission("u1", "t1", PrivInsert)
	ok2, _ := svc.HasTablePermission("u1", "t2", PrivInsert)
	if !ok1 || ok2 {
		t.Fatalf("expected grants on t1 to be rolled back after RenameTable save failure (t1=%v t2=%v)", ok1, ok2)
	}
}
