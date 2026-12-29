package auth_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lionsql/pkg/auth"
)

func TestAuthenticate_UpgradesLegacySHA256ToPBKDF2OnDisk(t *testing.T) {
	dir := t.TempDir()
	svc := auth.NewAuthService(auth.Config{DataDir: dir})
	if _, err := svc.EnsureDefaultSuperuser("admin@local", "initial-pw"); err != nil {
		t.Fatalf("EnsureDefaultSuperuser: %v", err)
	}

	// Overwrite persisted password hash with a legacy salt:sha256 entry.
	authPath := filepath.Join(dir, "auth.json")
	raw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read auth.json: %v", err)
	}
	var store map[string]any
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatalf("unmarshal auth.json: %v", err)
	}
	salt := []byte{10, 20, 30, 40, 50, 60, 70, 80, 9, 8, 7, 6, 5, 4, 3, 2}
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte("legacy-admin-pw"))
	legacyHash := hex.EncodeToString(salt) + ":" + hex.EncodeToString(h.Sum(nil))

	users := store["superusers"].(map[string]any)
	admin := users["admin@local"].(map[string]any)
	admin["password_hash"] = legacyHash
	patched, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		t.Fatalf("marshal patched auth.json: %v", err)
	}
	if err := os.WriteFile(authPath, patched, 0644); err != nil {
		t.Fatalf("write patched auth.json: %v", err)
	}

	// Reload service and authenticate with legacy password.
	svc2 := auth.NewAuthService(auth.Config{DataDir: dir})
	if _, tok, err := svc2.Authenticate("admin@local", "legacy-admin-pw"); err != nil || tok == "" {
		t.Fatalf("expected legacy Authenticate to succeed, got tok=%q err=%v", tok, err)
	}

	// Persisted auth.json must now contain a $pbkdf2-sha256$ hash.
	afterRaw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("re-read auth.json: %v", err)
	}
	if !strings.Contains(string(afterRaw), "$pbkdf2-sha256$") {
		t.Fatalf("expected auth.json to be upgraded to $pbkdf2-sha256$, got: %s", string(afterRaw))
	}
}

func TestAPIKey_ReturnedCopiesAreIsolated(t *testing.T) {
	svc := auth.NewAuthService(auth.Config{DataDir: t.TempDir()})
	created, err := svc.CreateAPIKey("svc-key", auth.RoleReadWrite, []string{"orders"})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	// Mutate returned copy's slice.
	created.AllowedTables[0] = "hacked"

	// Re-validate must still see original "orders", and plaintext Key must be cleared in memory.
	validated, err := svc.ValidateAPIKey(created.Key)
	if err != nil {
		t.Fatalf("ValidateAPIKey: %v", err)
	}
	if validated.Key != "" {
		t.Fatalf("expected stored APIKey plaintext Key to be cleared, got %q", validated.Key)
	}
	if len(validated.AllowedTables) != 1 || validated.AllowedTables[0] != "orders" {
		t.Fatalf("expected AllowedTables [orders], got %v", validated.AllowedTables)
	}
	validated.AllowedTables[0] = "hacked2"

	listed := svc.ListAPIKeys()
	if len(listed) != 1 || listed[0].AllowedTables[0] != "orders" {
		t.Fatalf("expected ListAPIKeys AllowedTables [orders], got %+v", listed)
	}
}

func TestAuthenticateLogin_UpgradesLegacySHA256ToPBKDF2OnDisk(t *testing.T) {
	dir := t.TempDir()
	svc := auth.NewAuthService(auth.Config{DataDir: dir})
	if _, err := svc.CreateLogin("legacy_sql", "SqlPass!123"); err != nil {
		t.Fatalf("CreateLogin: %v", err)
	}

	// Overwrite login password_hash with a legacy salt:sha256 entry.
	authPath := filepath.Join(dir, "auth.json")
	raw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read auth.json: %v", err)
	}
	var store map[string]any
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatalf("unmarshal auth.json: %v", err)
	}
	salt := []byte{1, 3, 5, 7, 9, 11, 13, 15, 2, 4, 6, 8, 10, 12, 14, 16}
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte("SqlPass!123"))
	legacyHash := hex.EncodeToString(salt) + ":" + hex.EncodeToString(h.Sum(nil))

	logins := store["logins"].(map[string]any)
	l := logins["legacy_sql"].(map[string]any)
	l["password_hash"] = legacyHash
	patched, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		t.Fatalf("marshal patched auth.json: %v", err)
	}
	if err := os.WriteFile(authPath, patched, 0644); err != nil {
		t.Fatalf("write patched auth.json: %v", err)
	}

	svc2 := auth.NewAuthService(auth.Config{DataDir: dir})
	// Wrong password must fail and must NOT modify the legacy hash on disk.
	if got, err := svc2.AuthenticateLogin("legacy_sql", "wrong-password"); err == nil || got != nil {
		t.Fatalf("expected wrong password AuthenticateLogin to fail, got=%+v err=%v", got, err)
	}
	midRaw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("re-read auth.json after wrong password: %v", err)
	}
	if !strings.Contains(string(midRaw), legacyHash) || strings.Contains(string(midRaw), "$pbkdf2-sha256$") {
		t.Fatalf("expected legacy hash to remain untouched after wrong password, got: %s", string(midRaw))
	}

	if got, err := svc2.AuthenticateLogin("legacy_sql", "SqlPass!123"); err != nil || got == nil {
		t.Fatalf("expected legacy AuthenticateLogin to succeed, got=%+v err=%v", got, err)
	}

	afterRaw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("re-read auth.json: %v", err)
	}
	if !strings.Contains(string(afterRaw), "$pbkdf2-sha256$") {
		t.Fatalf("expected auth.json login hash to be upgraded to $pbkdf2-sha256$, got: %s", string(afterRaw))
	}

	// Reload from disk and verify re-login succeeds with the upgraded hash.
	svc3 := auth.NewAuthService(auth.Config{DataDir: dir})
	if got, err := svc3.AuthenticateLogin("legacy_sql", "SqlPass!123"); err != nil || got == nil {
		t.Fatalf("expected reloaded AuthenticateLogin to succeed, got=%+v err=%v", got, err)
	}
}

func TestAuthenticateLogin_BuiltinAdminUpgradesLegacySHA256ToPBKDF2OnDisk(t *testing.T) {
	dir := t.TempDir()
	svc := auth.NewAuthService(auth.Config{DataDir: dir})
	if _, err := svc.EnsureDefaultSuperuser("admin@local", "initial-pw"); err != nil {
		t.Fatalf("EnsureDefaultSuperuser: %v", err)
	}

	authPath := filepath.Join(dir, "auth.json")
	raw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read auth.json: %v", err)
	}
	var store map[string]any
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatalf("unmarshal auth.json: %v", err)
	}
	salt := []byte{11, 22, 33, 44, 55, 66, 77, 88, 12, 23, 34, 45, 56, 67, 78, 89}
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte("legacy-sa-pw"))
	legacyHash := hex.EncodeToString(salt) + ":" + hex.EncodeToString(h.Sum(nil))

	users := store["superusers"].(map[string]any)
	admin := users["admin@local"].(map[string]any)
	admin["password_hash"] = legacyHash
	patched, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		t.Fatalf("marshal patched auth.json: %v", err)
	}
	if err := os.WriteFile(authPath, patched, 0644); err != nil {
		t.Fatalf("write patched auth.json: %v", err)
	}

	svc2 := auth.NewAuthService(auth.Config{DataDir: dir})
	// Wrong password must fail without modifying legacy hash.
	if got, err := svc2.AuthenticateLogin("sa", "wrong-sa-pw"); err == nil || got != nil {
		t.Fatalf("expected wrong password sa login to fail, got=%+v err=%v", got, err)
	}
	midRaw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("re-read auth.json after wrong sa password: %v", err)
	}
	if !strings.Contains(string(midRaw), legacyHash) || strings.Contains(string(midRaw), "$pbkdf2-sha256$") {
		t.Fatalf("expected legacy admin hash to remain untouched after wrong password, got: %s", string(midRaw))
	}

	if got, err := svc2.AuthenticateLogin("sa", "legacy-sa-pw"); err != nil || got == nil {
		t.Fatalf("expected builtin admin sa login to succeed, got=%+v err=%v", got, err)
	}
	afterRaw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("re-read auth.json: %v", err)
	}
	if !strings.Contains(string(afterRaw), "$pbkdf2-sha256$") {
		t.Fatalf("expected auth.json admin hash to be upgraded to $pbkdf2-sha256$, got: %s", string(afterRaw))
	}

	// Reload from disk and verify re-login succeeds with the upgraded hash.
	svc3 := auth.NewAuthService(auth.Config{DataDir: dir})
	if got, err := svc3.AuthenticateLogin("sa", "legacy-sa-pw"); err != nil || got == nil {
		t.Fatalf("expected reloaded builtin admin sa login to succeed, got=%+v err=%v", got, err)
	}
}
