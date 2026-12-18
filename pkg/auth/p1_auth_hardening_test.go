package auth

import (
	"testing"
	"time"
)

type lockProbingProvider struct {
	svc *AuthService
}

func (p *lockProbingProvider) Name() string { return "probe" }

func (p *lockProbingProvider) Authenticate(username, password string) (*Login, error) {
	// Acquire write lock inside Authenticate; if AuthenticateLogin holds s.mu.RLock(),
	// this will deadlock!
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = p.svc.CreateLogin("concurrent_probe_user", "Pass123!")
	}()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		return nil, ErrInvalidCredentials
	}
	return &Login{Name: username}, nil
}

func TestAuth_AuthenticateLogin_ProviderOutsideLock(t *testing.T) {
	svc := NewAuthService(Config{})
	svc.RegisterProvider(&lockProbingProvider{svc: svc})

	login, err := svc.AuthenticateLogin("ext_user", "any_pw")
	if err != nil || login == nil || login.Name != "ext_user" {
		t.Fatalf("expected external provider authentication without lock deadlock, got login=%v err=%v", login, err)
	}
}
