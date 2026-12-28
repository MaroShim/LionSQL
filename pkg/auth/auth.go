package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"lionsql/pkg/storage"
)

var (
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrInvalidToken       = errors.New("invalid or expired auth token")
	ErrTokenRevoked       = errors.New("token has been revoked")
	ErrUserNotFound       = errors.New("superuser not found")
	ErrUserExists         = storage.NewClassSentinel(storage.ErrObjectAlreadyExists, "superuser already exists")
	ErrInvalidAPIKey      = errors.New("invalid or expired api key")
	ErrPermissionDenied   = errors.New("permission denied: action not permitted for this api key")
)

// APIKeyRole defines permissions for an API key.
type APIKeyRole string

const (
	RoleAdmin     APIKeyRole = "admin"      // Full read/write/DDL access
	RoleReadWrite APIKeyRole = "read_write" // Table-scoped read/write CRUD access
	RoleReadOnly  APIKeyRole = "read_only"  // Only SELECT queries allowed
)

// APIKey represents a machine-to-machine access key.
type APIKey struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Key           string     `json:"key,omitempty"` // Plaintext secret returned only upon creation
	HashedKey     string     `json:"-"`
	Role          APIKeyRole `json:"role"`           // "admin" or "read_only"
	AllowedTables []string   `json:"allowed_tables"` // nil or empty means all tables allowed
	CreatedAt     time.Time  `json:"created_at"`
}

// Superuser represents an administrative account modeled after PocketBase v0.25+.
type Superuser struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	Name         string    `json:"name,omitempty"`
	AvatarURL    string    `json:"avatar_url,omitempty"`
	PasswordHash string    `json:"-"`
	TokenKey     string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Claims represents JWT token payload.
type Claims struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	TokenKey  string `json:"token_key"`
	ExpiresAt int64  `json:"exp"`
	IssuedAt  int64  `json:"iat"`
}

// Config provides configuration for AuthService.
type Config struct {
	SecretKey     []byte
	TokenDuration time.Duration
	DataDir       string // Path to directory where auth.json is persisted (empty = purely in-memory)
}

// AuthService manages superuser authentication, password verification, JWT lifecycles, and API Keys.
type AuthService struct {
	secret            []byte
	tokenDuration     time.Duration
	dataDir           string
	dataFile          string
	corruptLoadErr    error
	defaultAdminEmail string
	users             map[string]*Superuser // keyed by normalized email
	usersByID         map[string]*Superuser
	apiKeys           map[string]*APIKey // keyed by hashed key
	apiKeysByID       map[string]*APIKey // keyed by ID
	logins            map[string]*Login  // keyed by normalized login name
	dbUsers           map[string]*User   // keyed by normalized database user name
	grants            map[string]map[string]map[Privilege]GrantType // user -> table -> priv -> allow/deny
	providers         []AuthProvider
	mu                sync.RWMutex
}

// NewAuthService creates a new AuthService.
func NewAuthService(cfg Config) *AuthService {
	secret := cfg.SecretKey
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			panic(fmt.Sprintf("auth: crypto/rand.Read failed: %v", err))
		}
	}
	dur := cfg.TokenDuration
	if dur <= 0 {
		dur = 14 * 24 * time.Hour // Default 14 days (matching PocketBase standard)
	}

	var dataFile string
	if cfg.DataDir != "" {
		dataFile = filepath.Join(filepath.Clean(cfg.DataDir), "auth.json")
	}

	svc := &AuthService{
		secret:        secret,
		tokenDuration: dur,
		dataDir:       cfg.DataDir,
		dataFile:      dataFile,
		users:         make(map[string]*Superuser),
		usersByID:     make(map[string]*Superuser),
		apiKeys:       make(map[string]*APIKey),
		apiKeysByID:   make(map[string]*APIKey),
		logins:        make(map[string]*Login),
		dbUsers:       make(map[string]*User),
		grants:        make(map[string]map[string]map[Privilege]GrantType),
	}

	svc.mu.Lock()
	defer svc.mu.Unlock()

	// 1. Try restoring existing credentials from auth.json ([RULE:AtomicSaves])
	restored, loadErr := svc.loadLocked()
	if loadErr != nil {
		svc.corruptLoadErr = loadErr
		log.Printf("[auth] CRITICAL: failed to load existing auth store (%v); preserving file on disk without overwrite", loadErr)
	}

	// 2. Ensure built-in administrative principals always exist
	now := time.Now().UTC()
	if _, ok := svc.logins["sa"]; !ok {
		svc.logins["sa"] = &Login{Name: "sa", IsDisabled: false, CreatedAt: now, UpdatedAt: now}
	}
	if _, ok := svc.logins["admin"]; !ok {
		svc.logins["admin"] = &Login{Name: "admin", IsDisabled: false, CreatedAt: now, UpdatedAt: now}
	}
	if _, ok := svc.logins["postgres"]; !ok {
		svc.logins["postgres"] = &Login{Name: "postgres", IsDisabled: false, CreatedAt: now, UpdatedAt: now}
	}
	if _, ok := svc.dbUsers["dbo"]; !ok {
		svc.dbUsers["dbo"] = &User{Name: "dbo", LoginName: "sa", Roles: []string{"db_owner"}, CreatedAt: now, UpdatedAt: now}
	}
	if _, ok := svc.dbUsers["guest"]; !ok {
		svc.dbUsers["guest"] = &User{Name: "guest", LoginName: "guest", Roles: []string{"public"}, CreatedAt: now, UpdatedAt: now}
	}
	if _, ok := svc.dbUsers["postgres"]; !ok {
		svc.dbUsers["postgres"] = &User{Name: "postgres", LoginName: "postgres", Roles: []string{"db_owner"}, CreatedAt: now, UpdatedAt: now}
	}

	// 3. If freshly created (and no existing file failed to load), persist initial state to disk
	if !restored && loadErr == nil && dataFile != "" {
		if err := svc.saveLocked(); err != nil {
			log.Printf("[auth] warning: failed to persist initial auth state: %v", err)
		}
	}

	return svc
}

// RegisterProvider registers an external authentication provider (e.g. LDAP, Active Directory).
func (s *AuthService) RegisterProvider(provider AuthProvider) {
	if provider == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providers = append(s.providers, provider)
}

// Providers returns a copy of all registered authentication providers.
func (s *AuthService) Providers() []AuthProvider {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AuthProvider, len(s.providers))
	copy(out, s.providers)
	return out
}

const (
	argon2Time    uint32 = 1
	argon2Memory  uint32 = 64 * 1024
	argon2Threads uint8  = 4
	argon2KeyLen  uint32 = 32
	argon2Prefix         = "$argon2id$"
)

// IsLegacyPasswordHash reports whether storedHash uses the legacy salted SHA-256 format.
func IsLegacyPasswordHash(storedHash string) bool {
	return !strings.HasPrefix(storedHash, argon2Prefix)
}

// HashPassword generates an Argon2id password hash:
// $argon2id$v=19$m=65536,t=1,p=4$<base64-salt>$<base64-key>.
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argon2Time, argon2Memory, argon2Threads, argon2KeyLen)
	b64Salt := base64.RawStdEncoding.EncodeToString(salt)
	b64Key := base64.RawStdEncoding.EncodeToString(key)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argon2Memory, argon2Time, argon2Threads, b64Salt, b64Key), nil
}

// VerifyPassword checks plaintext password against an Argon2id hash or a legacy salted SHA-256 hash.
func VerifyPassword(password, storedHash string) bool {
	if strings.HasPrefix(storedHash, argon2Prefix) {
		parts := strings.Split(storedHash, "$")
		if len(parts) != 6 || parts[1] != "argon2id" {
			return false
		}
		var mem, iter uint32
		var threads uint8
		if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &iter, &threads); err != nil || mem == 0 || iter == 0 || threads == 0 {
			return false
		}
		salt, err := base64.RawStdEncoding.DecodeString(parts[4])
		if err != nil || len(salt) == 0 {
			return false
		}
		expectedKey, err := base64.RawStdEncoding.DecodeString(parts[5])
		if err != nil || len(expectedKey) == 0 {
			return false
		}
		actualKey := argon2.IDKey([]byte(password), salt, iter, mem, threads, uint32(len(expectedKey)))
		return subtle.ConstantTimeCompare(expectedKey, actualKey) == 1
	}

	// Legacy salted SHA-256 verification (upgraded to Argon2id on successful login).
	parts := strings.Split(storedHash, ":")
	if len(parts) != 2 {
		return false
	}
	salt, err := hex.DecodeString(parts[0])
	if err != nil {
		return false
	}
	expectedHash, err := hex.DecodeString(parts[1])
	if err != nil {
		return false
	}

	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(password))
	actualHash := h.Sum(nil)

	return subtle.ConstantTimeCompare(expectedHash, actualHash) == 1
}

func generateRandomKey(byteLen int) string {
	b := make([]byte, byteLen)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("auth: crypto/rand.Read failed: %v", err))
	}
	return hex.EncodeToString(b)
}

// EnsureDefaultSuperuser creates or resets the default superuser if not already created.
func (s *AuthService) EnsureDefaultSuperuser(email, password string) (*Superuser, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	s.mu.Lock()
	defer s.mu.Unlock()

	s.defaultAdminEmail = normEmail
	pwHash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if u, exists := s.users[normEmail]; exists {
		if u.PasswordHash == "" && password != "" {
			u.PasswordHash = pwHash
			u.UpdatedAt = now
			if err := s.saveLocked(); err != nil {
				u.PasswordHash = ""
				return nil, err
			}
		}
		return cloneSuperuser(u), nil
	}
	u := &Superuser{
		ID:           "admin",
		Email:        normEmail,
		PasswordHash: pwHash,
		TokenKey:     generateRandomKey(16),
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	s.users[normEmail] = u
	s.usersByID[u.ID] = u
	if err := s.saveLocked(); err != nil {
		delete(s.users, normEmail)
		delete(s.usersByID, u.ID)
		return nil, err
	}
	return cloneSuperuser(u), nil
}

func cloneSuperuser(u *Superuser) *Superuser {
	if u == nil {
		return nil
	}
	cpy := *u
	return &cpy
}

func cloneAPIKey(k *APIKey) *APIKey {
	if k == nil {
		return nil
	}
	cpy := *k
	if k.AllowedTables != nil {
		cpy.AllowedTables = make([]string, len(k.AllowedTables))
		copy(cpy.AllowedTables, k.AllowedTables)
	}
	return &cpy
}

func cloneLogin(l *Login) *Login {
	if l == nil {
		return nil
	}
	cpy := *l
	return &cpy
}

func cloneUser(u *User) *User {
	if u == nil {
		return nil
	}
	cpy := *u
	if u.Roles != nil {
		cpy.Roles = make([]string, len(u.Roles))
		copy(cpy.Roles, u.Roles)
	}
	return &cpy
}

// Authenticate checks email/password and returns the superuser plus a newly signed JWT.
func (s *AuthService) Authenticate(email, password string) (*Superuser, string, error) {
	normEmail := strings.ToLower(strings.TrimSpace(email))
	s.mu.RLock()
	u, exists := s.users[normEmail]
	var pwHash string
	var uCopy Superuser
	if exists && u != nil {
		pwHash = u.PasswordHash
		uCopy = *u
	}
	s.mu.RUnlock()

	if !exists || !VerifyPassword(password, pwHash) {
		return nil, "", ErrInvalidCredentials
	}

	if IsLegacyPasswordHash(pwHash) {
		if newHash, hErr := HashPassword(password); hErr == nil {
			s.mu.Lock()
			if cur, ok := s.users[normEmail]; ok && cur != nil && cur.PasswordHash == pwHash {
				cur.PasswordHash = newHash
				cur.UpdatedAt = time.Now().UTC()
				if err := s.saveLocked(); err != nil {
					log.Printf("[auth] WARN: failed to persist upgraded password hash for %q: %v", normEmail, err)
				}
			}
			s.mu.Unlock()
		}
	}

	token, err := s.GenerateToken(&uCopy)
	if err != nil {
		return nil, "", err
	}
	return &uCopy, token, nil
}

// GenerateToken creates a signed HS256 JWT for the given superuser.
func (s *AuthService) GenerateToken(u *Superuser) (string, error) {
	s.mu.RLock()
	tokenKey := u.TokenKey
	s.mu.RUnlock()

	now := time.Now().UTC()
	claims := Claims{
		ID:        u.ID,
		Email:     u.Email,
		TokenKey:  tokenKey,
		ExpiresAt: now.Add(s.tokenDuration).Unix(),
		IssuedAt:  now.Unix(),
	}

	headerJSON, err := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}

	headerB64 := base64.RawURLEncoding.EncodeToString(headerJSON)
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadJSON)
	sigInput := headerB64 + "." + payloadB64

	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(sigInput))
	sig := mac.Sum(nil)
	sigB64 := base64.RawURLEncoding.EncodeToString(sig)

	return sigInput + "." + sigB64, nil
}

// ValidateToken verifies JWT signature, expiration, and matches the live user TokenKey.
func (s *AuthService) ValidateToken(tokenStr string) (*Superuser, error) {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, ErrInvalidToken
	}

	sigInput := parts[0] + "." + parts[1]
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrInvalidToken
	}

	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(sigInput))
	expectedSig := mac.Sum(nil)

	if subtle.ConstantTimeCompare(sig, expectedSig) != 1 {
		return nil, ErrInvalidToken
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalidToken
	}

	var claims Claims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrInvalidToken
	}

	if time.Now().UTC().Unix() >= claims.ExpiresAt {
		return nil, ErrInvalidToken
	}

	s.mu.RLock()
	u, exists := s.usersByID[claims.ID]
	var tokenKey string
	var uCopy Superuser
	if exists && u != nil {
		tokenKey = u.TokenKey
		uCopy = *u
	}
	s.mu.RUnlock()

	if !exists || u == nil {
		return nil, ErrUserNotFound
	}

	if subtle.ConstantTimeCompare([]byte(tokenKey), []byte(claims.TokenKey)) != 1 {
		return nil, ErrTokenRevoked
	}

	return &uCopy, nil
}

// RevokeAllTokens rotates the user's TokenKey, immediately invalidating all active JWTs.
func (s *AuthService) RevokeAllTokens(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	u, exists := s.usersByID[userID]
	if !exists {
		return ErrUserNotFound
	}

	u.TokenKey = generateRandomKey(16)
	u.UpdatedAt = time.Now().UTC()
	return s.saveLocked()
}

// RefreshToken validates an existing valid token and issues a fresh one.
func (s *AuthService) RefreshToken(tokenStr string) (*Superuser, string, error) {
	u, err := s.ValidateToken(tokenStr)
	if err != nil {
		return nil, "", err
	}
	freshToken, err := s.GenerateToken(u)
	if err != nil {
		return nil, "", err
	}
	return u, freshToken, nil
}

// GetUserByID returns user by ID.
func (s *AuthService) GetUserByID(id string) (*Superuser, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, exists := s.usersByID[id]
	if !exists {
		return nil, ErrUserNotFound
	}
	uCopy := *u
	return &uCopy, nil
}

// CreateAPIKey generates a new API key with the given name, role, and allowed tables.
// The plaintext key (`lionsql_...`) is returned in key.Key only once.
func (s *AuthService) CreateAPIKey(name string, role APIKeyRole, allowedTables []string) (*APIKey, error) {
	if role == "" {
		role = RoleReadOnly
	}
	switch role {
	case RoleAdmin, RoleReadWrite, RoleReadOnly:
	default:
		return nil, fmt.Errorf("invalid api key role %q", role)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rawSecret := generateRandomKey(24)
	plaintextKey := "lionsql_" + rawSecret
	hashedKey := hashSecret(plaintextKey)

	var normTables []string
	for _, t := range allowedTables {
		tClean := strings.TrimSpace(strings.ToLower(t))
		if tClean != "" {
			normTables = append(normTables, tClean)
		}
	}

	keyObj := &APIKey{
		ID:            generateRandomKey(8),
		Name:          name,
		Key:           plaintextKey,
		HashedKey:     hashedKey,
		Role:          role,
		AllowedTables: normTables,
		CreatedAt:     time.Now().UTC(),
	}

	s.apiKeys[hashedKey] = keyObj
	s.apiKeysByID[keyObj.ID] = keyObj
	if err := s.saveLocked(); err != nil {
		delete(s.apiKeys, hashedKey)
		delete(s.apiKeysByID, keyObj.ID)
		return nil, err
	}

	resp := cloneAPIKey(keyObj)
	keyObj.Key = ""
	return resp, nil
}

// ValidateAPIKey checks plaintext API key and returns the APIKey entity.
func (s *AuthService) ValidateAPIKey(plaintextKey string) (*APIKey, error) {
	if !strings.HasPrefix(plaintextKey, "lionsql_") {
		return nil, ErrInvalidAPIKey
	}
	hashedKey := hashSecret(plaintextKey)

	s.mu.RLock()
	defer s.mu.RUnlock()
	keyObj, exists := s.apiKeys[hashedKey]
	if !exists {
		return nil, ErrInvalidAPIKey
	}
	return cloneAPIKey(keyObj), nil
}

// RevokeAPIKey deletes an API key by its ID.
func (s *AuthService) RevokeAPIKey(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	keyObj, exists := s.apiKeysByID[id]
	if !exists {
		return errors.New("api key not found")
	}

	delete(s.apiKeys, keyObj.HashedKey)
	delete(s.apiKeysByID, id)
	if err := s.saveLocked(); err != nil {
		s.apiKeys[keyObj.HashedKey] = keyObj
		s.apiKeysByID[id] = keyObj
		return err
	}
	return nil
}

// ListAPIKeys returns all active API keys without secret keys.
func (s *AuthService) ListAPIKeys() []*APIKey {
	s.mu.RLock()
	defer s.mu.RUnlock()

	res := make([]*APIKey, 0, len(s.apiKeysByID))
	for _, k := range s.apiKeysByID {
		var allowed []string
		if k.AllowedTables != nil {
			allowed = make([]string, len(k.AllowedTables))
			copy(allowed, k.AllowedTables)
		}
		res = append(res, &APIKey{
			ID:            k.ID,
			Name:          k.Name,
			Role:          k.Role,
			AllowedTables: allowed,
			CreatedAt:     k.CreatedAt,
		})
	}
	return res
}

func normalizeAPIKeyTable(table string) string {
	s := strings.TrimSpace(table)
	if s == "" {
		return ""
	}
	parts := strings.Split(s, ".")
	normParts := make([]string, 0, len(parts))
	for _, p := range parts {
		clean := strings.ToLower(strings.Trim(strings.TrimSpace(p), "[]\"'` "))
		if clean != "" {
			normParts = append(normParts, clean)
		}
	}
	// Preserve default-schema equivalence (dbo.users == users) while keeping
	// 3-tier logical DB and non-default schema qualifiers distinct.
	if len(normParts) == 2 && normParts[0] == "dbo" {
		return normParts[1]
	}
	return strings.Join(normParts, ".")
}

// CheckTableAccess verifies whether an API key has permission to access a specific table.
func (k *APIKey) CheckTableAccess(table string, isWrite bool) error {
	if k == nil {
		return nil
	}
	if isWrite && k.Role != RoleAdmin && k.Role != RoleReadWrite {
		return fmt.Errorf("%w: API key with role %q cannot perform write operations", ErrPermissionDenied, k.Role)
	}
	if len(k.AllowedTables) == 0 {
		return nil // Access to all tables permitted
	}
	normTable := normalizeAPIKeyTable(table)
	for _, allowed := range k.AllowedTables {
		if allowed == "*" || normalizeAPIKeyTable(allowed) == normTable {
			return nil
		}
	}
	return fmt.Errorf("%w: table %q not in allowed tables list", ErrPermissionDenied, table)
}

func hashSecret(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}
