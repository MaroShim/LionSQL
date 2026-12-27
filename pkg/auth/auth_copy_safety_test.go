package auth

import (
	"sync"
	"testing"
)

func TestAuthService_ValueCopySafety_Race(t *testing.T) {
	svc := NewAuthService(Config{})

	su, err := svc.EnsureDefaultSuperuser("admin@lionsql.local", "StrongPass!123")
	if err != nil {
		t.Fatalf("EnsureDefaultSuperuser failed: %v", err)
	}
	_, token, err := svc.Authenticate("admin@lionsql.local", "StrongPass!123")
	if err != nil {
		t.Fatalf("Authenticate failed: %v", err)
	}
	if _, err := svc.CreateLogin("alice", "AlicePass!123"); err != nil {
		t.Fatalf("CreateLogin failed: %v", err)
	}

	// Mutating returned copies must never affect internal AuthService state.
	l, err := svc.GetLogin("alice")
	if err != nil {
		t.Fatalf("GetLogin failed: %v", err)
	}
	l.IsDisabled = true
	l.Name = "mutated"

	l2, err := svc.GetLogin("alice")
	if err != nil {
		t.Fatalf("GetLogin second call failed: %v", err)
	}
	if l2.IsDisabled || l2.Name != "alice" {
		t.Fatalf("GetLogin returned live pointer: internal state mutated to %+v", l2)
	}

	u, err := svc.GetUserByID(su.ID)
	if err != nil {
		t.Fatalf("GetUserByID failed: %v", err)
	}
	u.Email = "mutated@example.com"
	u.TokenKey = "mutated"

	u2, err := svc.GetUserByID(su.ID)
	if err != nil {
		t.Fatalf("GetUserByID second call failed: %v", err)
	}
	if u2.Email != "admin@lionsql.local" || u2.TokenKey == "mutated" {
		t.Fatalf("GetUserByID returned live pointer: internal state mutated to %+v", u2)
	}

	// Concurrent reads + mutations + RevokeAllTokens must be race-free.
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 50; j++ {
				if lg, gErr := svc.GetLogin("alice"); gErr == nil {
					lg.IsDisabled = true
				}
				if usr, gErr := svc.GetUserByID(su.ID); gErr == nil {
					usr.Email = "race@example.com"
				}
				if vu, vErr := svc.ValidateToken(token); vErr == nil {
					vu.TokenKey = "race"
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for j := 0; j < 20; j++ {
			_ = svc.RevokeAllTokens(su.ID)
		}
	}()
	close(start)
	wg.Wait()
}
