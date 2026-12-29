package auth_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"lionsql/pkg/auth"
)

func TestHashPassword_PBKDF2AndLegacyUpgrade(t *testing.T) {
	hash, err := auth.HashPassword("S3cur3!Pass")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$pbkdf2-sha256$i=4096$") {
		t.Fatalf("expected $pbkdf2-sha256$i=4096$ prefix, got %q", hash)
	}
	if auth.IsLegacyPasswordHash(hash) {
		t.Fatalf("expected PBKDF2 hash not to be classified as legacy")
	}
	if !auth.VerifyPassword("S3cur3!Pass", hash) {
		t.Fatalf("expected PBKDF2 verification to succeed")
	}
	if auth.VerifyPassword("wrong", hash) {
		t.Fatalf("expected wrong password to fail PBKDF2 verification")
	}

	// Legacy salt:sha256 format must still verify and be flagged as legacy.
	salt := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte("legacy-pw"))
	legacy := hex.EncodeToString(salt) + ":" + hex.EncodeToString(h.Sum(nil))
	if !auth.IsLegacyPasswordHash(legacy) {
		t.Fatalf("expected legacy SHA-256 hash to be flagged as legacy")
	}
	if !auth.VerifyPassword("legacy-pw", legacy) {
		t.Fatalf("expected legacy SHA-256 verification to succeed")
	}
	if auth.VerifyPassword("wrong", legacy) {
		t.Fatalf("expected wrong password to fail legacy verification")
	}
}
