package auth_test

import (
	"sync"
	"testing"

	"lionsql/pkg/auth"
)

func TestBatch5B_AuthCopyIsolationAndRace(t *testing.T) {
	svc := auth.NewAuthService(auth.Config{DataDir: t.TempDir()})
	su, err := svc.EnsureDefaultSuperuser("admin@lionsql.dev", "Secret123!")
	if err != nil {
		t.Fatalf("EnsureDefaultSuperuser: %v", err)
	}
	if _, err := svc.CreateLogin("alice", "AlicePass1!"); err != nil {
		t.Fatalf("CreateLogin: %v", err)
	}
	if _, err := svc.CreateUser("alice_u", "alice", "db_datareader"); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	// 1. Returned pointers must be isolated copies (caller mutation must not corrupt internal state)
	l1, err := svc.GetLogin("alice")
	if err != nil {
		t.Fatalf("GetLogin: %v", err)
	}
	l1.IsDisabled = true
	l2, err := svc.GetLogin("alice")
	if err != nil {
		t.Fatalf("GetLogin 2: %v", err)
	}
	if l2.IsDisabled {
		t.Fatalf("caller mutation of *Login leaked into AuthService internal map")
	}

	u1, err := svc.GetUser("alice_u")
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	u1.Roles[0] = "db_owner"
	u2, err := svc.GetUser("alice_u")
	if err != nil {
		t.Fatalf("GetUser 2: %v", err)
	}
	if u2.Roles[0] != "db_datareader" {
		t.Fatalf("caller mutation of *User.Roles leaked into AuthService internal map")
	}

	su1, tok, err := svc.Authenticate("admin@lionsql.dev", "Secret123!")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	su1.Email = "mutated@example.com"
	su2, err := svc.GetUserByID(su.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if su2.Email != "admin@lionsql.dev" {
		t.Fatalf("caller mutation of *Superuser leaked into AuthService internal map")
	}

	// 2. Concurrent readers + writers under -race
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_, _ = svc.GetLogin("alice")
				_, _ = svc.AuthenticateLogin("alice", "AlicePass1!")
				_, _, _ = svc.Authenticate("admin@lionsql.dev", "Secret123!")
				_, _ = svc.ValidateToken(tok)
				_, _ = svc.GetUserByID(su.ID)
				_, _ = svc.GetUser("alice_u")
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 5; j++ {
			_ = svc.AlterLoginPassword("alice", "AlicePass1!")
			_ = svc.RevokeAllTokens(su.ID)
		}
	}()
	wg.Wait()
}
