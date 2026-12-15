package auth

import (
	"errors"
	"testing"
)

func TestRBAC_DenyOverridesDatareaderAndUserGrant(t *testing.T) {
	svc := NewAuthService(Config{})

	if _, err := svc.CreateLogin("bob", "secret"); err != nil {
		t.Fatalf("CreateLogin failed: %v", err)
	}
	if _, err := svc.CreateUser("bob", "bob", "db_datareader", "restricted"); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	if err := svc.DenyTable("bob", "secrets", PrivSelect); err != nil {
		t.Fatalf("DenyTable failed: %v", err)
	}

	ok, err := svc.HasTablePermission("bob", "secrets", PrivSelect)
	if err != nil {
		t.Fatalf("HasTablePermission error: %v", err)
	}
	if ok {
		t.Fatal("expected DENY SELECT ON secrets to override db_datareader role")
	}

	// User-level GRANT must NOT override role-level DENY
	if err := svc.GrantTable("bob", "payroll", PrivSelect); err != nil {
		t.Fatalf("GrantTable failed: %v", err)
	}
	if err := svc.DenyTable("restricted", "payroll", PrivSelect); err != nil {
		t.Fatalf("DenyTable role failed: %v", err)
	}

	ok, err = svc.HasTablePermission("bob", "payroll", PrivSelect)
	if err != nil {
		t.Fatalf("HasTablePermission error: %v", err)
	}
	if ok {
		t.Fatal("expected role DENY on payroll to override user GRANT")
	}

	// Wildcard DENY must NOT be masked by a non-conflicting table-specific GRANT
	if err := svc.GrantTable("bob", "audit", PrivInsert); err != nil {
		t.Fatalf("GrantTable failed: %v", err)
	}
	if err := svc.DenyTable("bob", "*", PrivDelete); err != nil {
		t.Fatalf("DenyTable wildcard failed: %v", err)
	}
	if err := svc.GrantTable("public", "audit", PrivDelete); err != nil {
		t.Fatalf("GrantTable public failed: %v", err)
	}
	ok, err = svc.HasTablePermission("bob", "audit", PrivDelete)
	if err != nil {
		t.Fatalf("HasTablePermission error: %v", err)
	}
	if ok {
		t.Fatal("expected user wildcard DENY DELETE ON * to override public GRANT DELETE ON audit")
	}
}

func TestAPIKey_RoleValidation_FailClosed(t *testing.T) {
	svc := NewAuthService(Config{})

	if _, err := svc.CreateAPIKey("bad", APIKeyRole("viewer"), nil); err == nil {
		t.Fatal("expected CreateAPIKey to reject unknown role 'viewer'")
	}

	k := &APIKey{Role: APIKeyRole("unknown")}
	if err := k.CheckTableAccess("users", true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected fail-closed ErrPermissionDenied for unknown role on write, got %v", err)
	}
}
