package auth

import "testing"

func TestBatchD_BuiltinAdmin_DisabledRejected(t *testing.T) {
	svc := NewAuthService(Config{})
	if _, err := svc.EnsureDefaultSuperuser("admin@test.local", "secret123"); err != nil {
		t.Fatalf("EnsureDefaultSuperuser: %v", err)
	}

	svc.mu.Lock()
	if l, ok := svc.logins["sa"]; ok {
		l.IsDisabled = true
	}
	svc.mu.Unlock()

	if _, err := svc.AuthenticateLogin("sa", "secret123"); err == nil {
		t.Fatalf("expected disabled built-in login 'sa' to be rejected, got nil")
	}
}
