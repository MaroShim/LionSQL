package auth

import (
	"testing"
)

func TestRBAC_SchemaAndBracketNormalization_DenyNotBypassed(t *testing.T) {
	svc := NewAuthService(Config{DataDir: t.TempDir()})
	if _, err := svc.CreateLogin("bob", "secret"); err != nil {
		t.Fatalf("CreateLogin: %v", err)
	}
	if _, err := svc.CreateUser("bob", "bob", "reader"); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := svc.GrantTable("bob", "users", PrivSelect); err != nil {
		t.Fatalf("GrantTable: %v", err)
	}
	if err := svc.DenyTable("bob", "dbo.users", PrivSelect); err != nil {
		t.Fatalf("DenyTable dbo.users: %v", err)
	}
	ok, err := svc.HasTablePermission("bob", "users", PrivSelect)
	if err != nil {
		t.Fatalf("HasTablePermission: %v", err)
	}
	if ok {
		t.Fatalf("expected DENY on dbo.users to block SELECT on users")
	}

	if err := svc.DenyTable("bob", "[orders]", PrivSelect); err != nil {
		t.Fatalf("DenyTable [orders]: %v", err)
	}
	ok, err = svc.HasTablePermission("bob", "orders", PrivSelect)
	if err != nil {
		t.Fatalf("HasTablePermission orders: %v", err)
	}
	if ok {
		t.Fatalf("expected DENY on [orders] to block SELECT on orders")
	}
}

func TestRBAC_RevokeSinglePrivilege_DoesNotWipeDenyAll(t *testing.T) {
	svc := NewAuthService(Config{DataDir: t.TempDir()})
	if _, err := svc.CreateLogin("alice", "secret"); err != nil {
		t.Fatalf("CreateLogin: %v", err)
	}
	if _, err := svc.CreateUser("alice", "alice", "editor"); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := svc.GrantTable("editor", "secrets", PrivInsert); err != nil {
		t.Fatalf("GrantTable editor: %v", err)
	}
	if err := svc.DenyTable("alice", "secrets", PrivAll); err != nil {
		t.Fatalf("DenyTable alice ALL: %v", err)
	}
	if err := svc.RevokeTable("alice", "secrets", PrivSelect); err != nil {
		t.Fatalf("RevokeTable alice SELECT: %v", err)
	}
	ok, err := svc.HasTablePermission("alice", "secrets", PrivInsert)
	if err != nil {
		t.Fatalf("HasTablePermission: %v", err)
	}
	if ok {
		t.Fatalf("expected REVOKE SELECT to preserve DENY ALL and keep INSERT denied")
	}
}
