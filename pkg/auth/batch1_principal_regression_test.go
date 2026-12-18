package auth

import (
	"testing"
)

func TestBatch1_ResolveUserForLogin_And_APIKeyNormalization(t *testing.T) {
	svc := NewAuthService(Config{})
	if _, err := svc.CreateLogin("app_login", "secret123"); err != nil {
		t.Fatalf("CreateLogin failed: %v", err)
	}
	if _, err := svc.CreateUser("app_user", "app_login", ""); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}

	if got := svc.ResolveUserForLogin("app_login"); got != "app_user" {
		t.Fatalf("ResolveUserForLogin('app_login') = %q, want 'app_user'", got)
	}
	if !svc.HasDBUser("app_login") {
		t.Fatalf("expected HasDBUser('app_login') = true")
	}

	if allowed, err := svc.HasTablePermission("postgres", "any_tbl", PrivSelect); err != nil || !allowed {
		t.Fatalf("expected postgres superuser bypass, got allowed=%v err=%v", allowed, err)
	}
	if err := svc.DropUser("postgres"); err == nil {
		t.Fatalf("expected DropUser('postgres') to be rejected")
	}

	key := &APIKey{
		Role:          RoleReadOnly,
		AllowedTables: []string{"users"},
	}
	if err := key.CheckTableAccess("dbo.users", false); err != nil {
		t.Fatalf("expected dbo.users to match AllowedTables['users']: %v", err)
	}
	if err := key.CheckTableAccess("[users]", false); err != nil {
		t.Fatalf("expected [users] to match AllowedTables['users']: %v", err)
	}
	if err := key.CheckTableAccess("dbo.orders", false); err == nil {
		t.Fatalf("expected dbo.orders to be rejected by AllowedTables['users']")
	}
}
