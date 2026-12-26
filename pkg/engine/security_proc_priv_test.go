package engine

import (
	"testing"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestSecurity_UnprivilegedUser_CannotEscalateViaProcDDLOrExec(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	authSvc := auth.NewAuthService(auth.Config{DataDir: t.TempDir()})
	coord := NewCoordinator(cat, eng, Config{})
	coord.SetAuthService(authSvc, true)
	defer coord.Close()

	// Admin creates a secret table and a procedure
	if _, err := coord.ExecuteSQL("CREATE TABLE secrets (id INT PRIMARY KEY, val VARCHAR(64))"); err != nil {
		t.Fatalf("CREATE TABLE secrets: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO secrets (id, val) VALUES (1, 'top-secret')"); err != nil {
		t.Fatalf("INSERT secrets: %v", err)
	}
	if _, err := coord.ExecuteSQL("CREATE PROCEDURE p_secret AS BEGIN SELECT val FROM secrets WHERE id = 1; END"); err != nil {
		t.Fatalf("CREATE PROCEDURE p_secret: %v", err)
	}

	// Create low-privilege login/user with zero grants
	if _, err := authSvc.CreateLogin("lowuser", "pass1234"); err != nil {
		t.Fatalf("CreateLogin: %v", err)
	}
	if _, err := authSvc.CreateUser("lowuser", "lowuser"); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	sess, err := coord.GetOrCreateSession("lowuser-sess")
	if err != nil {
		t.Fatalf("GetOrCreateSession: %v", err)
	}
	sess.Mu.Lock()
	sess.User = "lowuser"
	sess.Mu.Unlock()

	// 1. Unprivileged user must NOT create/drop procedures, functions, or triggers
	if _, err := coord.ExecuteSessionSQL("lowuser-sess", "CREATE PROCEDURE p_evil AS BEGIN SELECT val FROM secrets; END"); err == nil {
		t.Fatal("expected unprivileged CREATE PROCEDURE to be denied")
	}
	if _, err := coord.ExecuteSessionSQL("lowuser-sess", "DROP PROCEDURE p_secret"); err == nil {
		t.Fatal("expected unprivileged DROP PROCEDURE to be denied")
	}

	// 2. Unprivileged user must NOT execute p_secret without EXECUTE grant
	if _, err := coord.ExecuteSessionSQL("lowuser-sess", "EXEC p_secret"); err == nil {
		t.Fatal("expected unprivileged EXEC p_secret to be denied")
	}
}
