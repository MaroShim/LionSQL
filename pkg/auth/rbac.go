package auth

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"lionsql/pkg/storage"
)

var (
	ErrLoginNotFound    = errors.New("login not found")
	ErrLoginExists      = storage.NewClassSentinel(storage.ErrObjectAlreadyExists, "login already exists")
	ErrDBUserNotFound   = errors.New("database user not found")
	ErrDBUserExists     = storage.NewClassSentinel(storage.ErrObjectAlreadyExists, "database user already exists")
	ErrInvalidPrivilege = errors.New("invalid privilege")
)

// Privilege represents an authorization action on database objects.
type Privilege string

const (
	PrivSelect  Privilege = "SELECT"
	PrivInsert  Privilege = "INSERT"
	PrivUpdate  Privilege = "UPDATE"
	PrivDelete  Privilege = "DELETE"
	PrivExecute Privilege = "EXECUTE"
	PrivAll     Privilege = "ALL"
)

// ParsePrivilege parses a privilege string case-insensitively.
func ParsePrivilege(s string) (Privilege, error) {
	upper := strings.ToUpper(strings.TrimSpace(s))
	switch upper {
	case "SELECT":
		return PrivSelect, nil
	case "INSERT":
		return PrivInsert, nil
	case "UPDATE":
		return PrivUpdate, nil
	case "DELETE":
		return PrivDelete, nil
	case "EXECUTE", "EXEC":
		return PrivExecute, nil
	case "ALL", "ALL PRIVILEGES":
		return PrivAll, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidPrivilege, s)
	}
}

// GrantType distinguishes between GRANT (allow) and DENY.
type GrantType int

const (
	GrantAllow GrantType = 1
	GrantDeny  GrantType = 2
)

// Login represents an instance-level server principal.
type Login struct {
	Name         string    `json:"name"`
	PasswordHash string    `json:"-"`
	IsDisabled   bool      `json:"is_disabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// User represents a database-level principal mapped to a login.
type User struct {
	Name      string    `json:"name"`
	LoginName string    `json:"login_name"`
	Roles     []string  `json:"roles"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CreateLogin registers a new server login principal.
func (s *AuthService) CreateLogin(name, password string) (*Login, error) {
	norm := strings.ToLower(strings.TrimSpace(name))
	if norm == "" {
		return nil, errors.New("login name cannot be empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.logins[norm]; exists {
		return nil, fmt.Errorf("%w: %s", ErrLoginExists, name)
	}

	pwHash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	l := &Login{
		Name:         norm,
		PasswordHash: pwHash,
		IsDisabled:   false,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	s.logins[norm] = l
	if err := s.saveLocked(); err != nil {
		delete(s.logins, norm)
		return nil, err
	}
	return cloneLogin(l), nil
}

// IsBuiltinAdminLogin checks whether a login name represents a built-in administrator (sa, postgres, admin).
func IsBuiltinAdminLogin(name string) bool {
	norm := strings.ToLower(strings.TrimSpace(name))
	return norm == "sa" || norm == "postgres" || norm == "admin"
}

// AlterLoginPassword updates the password for an existing login.
// If altering a built-in administrator login, it synchronizes the unified superuser password.
func (s *AuthService) AlterLoginPassword(name, newPassword string) error {
	norm := strings.ToLower(strings.TrimSpace(name))
	s.mu.Lock()
	defer s.mu.Unlock()

	pwHash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	now := time.Now().UTC()

	var prevAdmin *Superuser
	var prevAdminHash string
	var prevAdminUpdated time.Time
	if IsBuiltinAdminLogin(norm) && s.defaultAdminEmail != "" {
		if admin, exists := s.users[s.defaultAdminEmail]; exists {
			prevAdmin = admin
			prevAdminHash = admin.PasswordHash
			prevAdminUpdated = admin.UpdatedAt
			admin.PasswordHash = pwHash
			admin.UpdatedAt = now
		}
	}

	l, exists := s.logins[norm]
	var createdLogin bool
	var prevLoginHash string
	var prevLoginUpdated time.Time
	if !exists {
		if !IsBuiltinAdminLogin(norm) {
			if prevAdmin != nil {
				prevAdmin.PasswordHash = prevAdminHash
				prevAdmin.UpdatedAt = prevAdminUpdated
			}
			return fmt.Errorf("%w: %s", ErrLoginNotFound, name)
		}
		l = &Login{Name: norm, IsDisabled: false, CreatedAt: now}
		s.logins[norm] = l
		createdLogin = true
	} else {
		prevLoginHash = l.PasswordHash
		prevLoginUpdated = l.UpdatedAt
	}

	l.PasswordHash = pwHash
	l.UpdatedAt = now
	if err := s.saveLocked(); err != nil {
		if prevAdmin != nil {
			prevAdmin.PasswordHash = prevAdminHash
			prevAdmin.UpdatedAt = prevAdminUpdated
		}
		if createdLogin {
			delete(s.logins, norm)
		} else {
			l.PasswordHash = prevLoginHash
			l.UpdatedAt = prevLoginUpdated
		}
		return err
	}
	return nil
}

// DropLogin removes a server login principal.
func (s *AuthService) DropLogin(name string) error {
	norm := strings.ToLower(strings.TrimSpace(name))
	if IsBuiltinAdminLogin(norm) {
		return errors.New("cannot drop built-in administrator login")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prevLogin, exists := s.logins[norm]
	if !exists {
		return fmt.Errorf("%w: %s", ErrLoginNotFound, name)
	}
	delete(s.logins, norm)
	if err := s.saveLocked(); err != nil {
		s.logins[norm] = prevLogin
		return err
	}
	return nil
}

// GetLogin retrieves a server login by name.
func (s *AuthService) GetLogin(name string) (*Login, error) {
	norm := strings.ToLower(strings.TrimSpace(name))
	s.mu.RLock()
	defer s.mu.RUnlock()

	l, exists := s.logins[norm]
	if !exists {
		if IsBuiltinAdminLogin(norm) {
			now := time.Now().UTC()
			return &Login{Name: norm, IsDisabled: false, CreatedAt: now, UpdatedAt: now}, nil
		}
		return nil, fmt.Errorf("%w: %s", ErrLoginNotFound, name)
	}
	lCopy := *l
	return &lCopy, nil
}

// AuthenticateLogin verifies login name and password.
// Built-in administrative logins (sa, postgres, admin) authenticate against the single unified superuser password.
// External directory providers (e.g. LDAP, Active Directory) are consulted before local user accounts.
func (s *AuthService) AuthenticateLogin(name, password string) (*Login, error) {
	norm := strings.ToLower(strings.TrimSpace(name))
	s.mu.RLock()

	if IsBuiltinAdminLogin(norm) {
		if s.defaultAdminEmail != "" {
			if admin, exists := s.users[s.defaultAdminEmail]; exists && admin.PasswordHash != "" {
				adminEmail := s.defaultAdminEmail
				adminHash := admin.PasswordHash
				l, loginExists := s.logins[norm]
				if loginExists && l != nil && l.IsDisabled {
					s.mu.RUnlock()
					return nil, ErrInvalidCredentials
				}
				var lCopy Login
				if loginExists && l != nil {
					lCopy = *l
				}
				s.mu.RUnlock()

				if !VerifyPassword(password, adminHash) {
					return nil, ErrInvalidCredentials
				}
				if IsLegacyPasswordHash(adminHash) {
					if newHash, hErr := HashPassword(password); hErr == nil {
						s.mu.Lock()
						if cur, ok := s.users[adminEmail]; ok && cur != nil && cur.PasswordHash == adminHash {
							cur.PasswordHash = newHash
							cur.UpdatedAt = time.Now().UTC()
							if err := s.saveLocked(); err != nil {
								log.Printf("[auth] WARN: failed to persist upgraded password hash for %q: %v", adminEmail, err)
							}
						}
						s.mu.Unlock()
					}
				}
				if !loginExists {
					now := time.Now().UTC()
					return &Login{Name: norm, IsDisabled: false, CreatedAt: now, UpdatedAt: now}, nil
				}
				return &lCopy, nil
			}
		}
	}

	localLogin, localExists := s.logins[norm]
	if localExists && localLogin.IsDisabled {
		s.mu.RUnlock()
		return nil, ErrInvalidCredentials
	}
	providers := append([]AuthProvider(nil), s.providers...)
	s.mu.RUnlock()

	// Consult registered external authentication providers outside s.mu to avoid lock contention/deadlocks.
	for _, prov := range providers {
		if login, err := prov.Authenticate(norm, password); err == nil && login != nil && !login.IsDisabled {
			return login, nil
		}
	}

	s.mu.RLock()
	l, exists := s.logins[norm]
	if !exists || l.IsDisabled {
		s.mu.RUnlock()
		return nil, ErrInvalidCredentials
	}
	pwHash := l.PasswordHash
	lCopy := *l
	s.mu.RUnlock()

	if !VerifyPassword(password, pwHash) {
		return nil, ErrInvalidCredentials
	}
	if IsLegacyPasswordHash(pwHash) {
		if newHash, hErr := HashPassword(password); hErr == nil {
			s.mu.Lock()
			if cur, ok := s.logins[norm]; ok && cur != nil && cur.PasswordHash == pwHash {
				cur.PasswordHash = newHash
				cur.UpdatedAt = time.Now().UTC()
				if err := s.saveLocked(); err != nil {
					log.Printf("[auth] WARN: failed to persist upgraded login password hash for %q: %v", norm, err)
				}
			}
			s.mu.Unlock()
		}
	}
	return &lCopy, nil
}

// CreateUser registers a database-level principal mapped to a login.
func (s *AuthService) CreateUser(name, loginName string, roles ...string) (*User, error) {
	normUser := strings.ToLower(strings.TrimSpace(name))
	normLogin := strings.ToLower(strings.TrimSpace(loginName))
	if normUser == "" {
		return nil, errors.New("user name cannot be empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.dbUsers[normUser]; exists {
		return nil, fmt.Errorf("%w: %s", ErrDBUserExists, name)
	}

	// Verify that the login exists if specified
	if normLogin != "" {
		if _, exists := s.logins[normLogin]; !exists {
			return nil, fmt.Errorf("%w: %s", ErrLoginNotFound, loginName)
		}
	} else {
		normLogin = normUser
	}

	now := time.Now().UTC()
	u := &User{
		Name:      normUser,
		LoginName: normLogin,
		Roles:     roles,
		CreatedAt: now,
		UpdatedAt: now,
	}
	s.dbUsers[normUser] = u
	if err := s.saveLocked(); err != nil {
		delete(s.dbUsers, normUser)
		return nil, err
	}
	return cloneUser(u), nil
}

// ResolveUserForLogin returns the database user mapped to loginName, or loginName if none.
func (s *AuthService) ResolveUserForLogin(loginName string) string {
	norm := strings.ToLower(strings.TrimSpace(loginName))
	if norm == "" {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.dbUsers[norm]; ok {
		return norm
	}
	for dbUserName, u := range s.dbUsers {
		if strings.EqualFold(u.LoginName, norm) {
			return dbUserName
		}
	}
	return norm
}

// HasDBUser reports whether a database user or login mapping exists for name.
func (s *AuthService) HasDBUser(name string) bool {
	norm := strings.ToLower(strings.TrimSpace(name))
	if norm == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.dbUsers[norm]; ok {
		return true
	}
	for _, u := range s.dbUsers {
		if strings.EqualFold(u.LoginName, norm) {
			return true
		}
	}
	return false
}

// DropUser removes a database-level user principal and cleans up its grants.
func (s *AuthService) DropUser(name string) error {
	norm := strings.ToLower(strings.TrimSpace(name))
	if norm == "dbo" || norm == "guest" || norm == "sa" || norm == "postgres" || norm == "admin" {
		return errors.New("cannot drop built-in database user")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prevUser, exists := s.dbUsers[norm]
	if !exists {
		return fmt.Errorf("%w: %s", ErrDBUserNotFound, name)
	}
	prevGrants, hadGrants := s.grants[norm]
	delete(s.dbUsers, norm)
	delete(s.grants, norm)
	if err := s.saveLocked(); err != nil {
		s.dbUsers[norm] = prevUser
		if hadGrants {
			s.grants[norm] = prevGrants
		}
		return err
	}
	return nil
}

// GetUser retrieves a database user by name.
func (s *AuthService) GetUser(name string) (*User, error) {
	norm := strings.ToLower(strings.TrimSpace(name))
	s.mu.RLock()
	defer s.mu.RUnlock()

	u, exists := s.dbUsers[norm]
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrDBUserNotFound, name)
	}
	uCopy := *u
	uCopy.Roles = append([]string(nil), u.Roles...)
	return &uCopy, nil
}

func (s *AuthService) isValidSubjectLocked(subj string) bool {
	if subj == "public" || subj == "guest" {
		return true
	}
	if _, exists := s.dbUsers[subj]; exists {
		return true
	}
	for _, u := range s.dbUsers {
		for _, r := range u.Roles {
			if strings.EqualFold(strings.TrimSpace(r), subj) {
				return true
			}
		}
	}
	return false
}

// GrantTable grants a privilege on a table to a database user or assigned role.
func (s *AuthService) GrantTable(user, table string, priv Privilege) error {
	normUser := strings.ToLower(strings.TrimSpace(user))
	normTable := normalizeAPIKeyTable(table)

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.isValidSubjectLocked(normUser) {
		return fmt.Errorf("%w: %s", ErrDBUserNotFound, user)
	}

	if s.grants[normUser] == nil {
		s.grants[normUser] = make(map[string]map[Privilege]GrantType)
	}
	if s.grants[normUser][normTable] == nil {
		s.grants[normUser][normTable] = make(map[Privilege]GrantType)
	}

	prevGrant, hadGrant := s.grants[normUser][normTable][priv]
	s.grants[normUser][normTable][priv] = GrantAllow
	if err := s.saveLocked(); err != nil {
		if hadGrant {
			s.grants[normUser][normTable][priv] = prevGrant
		} else {
			delete(s.grants[normUser][normTable], priv)
		}
		return err
	}
	return nil
}

// RevokeTable revokes a privilege on a table from a database user or role.
func (s *AuthService) RevokeTable(user, table string, priv Privilege) error {
	normUser := strings.ToLower(strings.TrimSpace(user))
	normTable := normalizeAPIKeyTable(table)

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.isValidSubjectLocked(normUser) {
		return fmt.Errorf("%w: %s", ErrDBUserNotFound, user)
	}

	var prevTablePerms map[Privilege]GrantType
	hadTablePerms := false
	if s.grants[normUser] != nil && s.grants[normUser][normTable] != nil {
		hadTablePerms = true
		prevTablePerms = make(map[Privilege]GrantType, len(s.grants[normUser][normTable]))
		for k, v := range s.grants[normUser][normTable] {
			prevTablePerms[k] = v
		}
		if priv == PrivAll {
			delete(s.grants[normUser], normTable)
		} else {
			delete(s.grants[normUser][normTable], priv)
			// Only remove PrivAll when it is an ALLOW grant; never wipe an explicit DENY ALL.
			if s.grants[normUser][normTable][PrivAll] == GrantAllow {
				delete(s.grants[normUser][normTable], PrivAll)
			}
		}
	}
	if err := s.saveLocked(); err != nil {
		if hadTablePerms {
			if s.grants[normUser] == nil {
				s.grants[normUser] = make(map[string]map[Privilege]GrantType)
			}
			s.grants[normUser][normTable] = prevTablePerms
		}
		return err
	}
	return nil
}

// DenyTable explicitly denies a privilege on a table to a database user or assigned role.
func (s *AuthService) DenyTable(user, table string, priv Privilege) error {
	normUser := strings.ToLower(strings.TrimSpace(user))
	normTable := normalizeAPIKeyTable(table)

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.isValidSubjectLocked(normUser) {
		return fmt.Errorf("%w: %s", ErrDBUserNotFound, user)
	}

	if s.grants[normUser] == nil {
		s.grants[normUser] = make(map[string]map[Privilege]GrantType)
	}
	if s.grants[normUser][normTable] == nil {
		s.grants[normUser][normTable] = make(map[Privilege]GrantType)
	}

	prevGrant, hadGrant := s.grants[normUser][normTable][priv]
	s.grants[normUser][normTable][priv] = GrantDeny
	if err := s.saveLocked(); err != nil {
		if hadGrant {
			s.grants[normUser][normTable][priv] = prevGrant
		} else {
			delete(s.grants[normUser][normTable], priv)
		}
		return err
	}
	return nil
}

// RenameTable transfers all grants and denies on oldTable to newTable.
func (s *AuthService) RenameTable(oldTable, newTable string) error {
	normOld := normalizeAPIKeyTable(oldTable)
	normNew := normalizeAPIKeyTable(newTable)
	if normOld == normNew || normOld == "" || normNew == "" {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var renamedSubjs []string
	for subj, tables := range s.grants {
		if perms, exists := tables[normOld]; exists {
			tables[normNew] = perms
			delete(tables, normOld)
			s.grants[subj] = tables
			renamedSubjs = append(renamedSubjs, subj)
		}
	}
	if err := s.saveLocked(); err != nil {
		for _, subj := range renamedSubjs {
			if tables := s.grants[subj]; tables != nil {
				tables[normOld] = tables[normNew]
				delete(tables, normNew)
			}
		}
		return err
	}
	return nil
}

// HasTablePermission checks if a user has the specified privilege on a table.
// Administrative principals (sa, admin, dbo) bypass all checks.
// Explicit DENY takes precedence over any GRANT.
func (s *AuthService) HasTablePermission(user, table string, priv Privilege) (bool, error) {
	normUser := strings.ToLower(strings.TrimSpace(user))
	normTable := normalizeAPIKeyTable(table)

	// Administrator bypass
	if normUser == "sa" || normUser == "admin" || normUser == "dbo" || normUser == "postgres" {
		return true, nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	u, exists := s.dbUsers[normUser]
	if exists {
		// db_owner bypasses object-level checks
		for _, r := range u.Roles {
			if strings.EqualFold(r, "db_owner") {
				return true, nil
			}
		}
	}

	// Helper to inspect grants map for a subject across BOTH exact table and wildcard "*".
	// Explicit DENY on either exact table or "*" strictly takes precedence over any GRANT.
	checkSubject := func(subj string) (hasGrant bool, isDenied bool) {
		subjGrants := s.grants[subj]
		if subjGrants == nil {
			return false, false
		}
		for _, tblKey := range []string{normTable, "*"} {
			if tg := subjGrants[tblKey]; tg != nil {
				if tg[priv] == GrantDeny || tg[PrivAll] == GrantDeny {
					return false, true
				}
				if tg[priv] == GrantAllow || tg[PrivAll] == GrantAllow {
					hasGrant = true
				}
			}
		}
		return hasGrant, false
	}

	// Phase 1: Check ALL explicit DENYs first (user, assigned roles, public)
	userGranted, userDenied := checkSubject(normUser)
	if userDenied {
		return false, nil
	}
	anyRoleGranted := false
	if u != nil && len(u.Roles) > 0 {
		for _, r := range u.Roles {
			normRole := strings.ToLower(strings.TrimSpace(r))
			roleGranted, roleDenied := checkSubject(normRole)
			if roleDenied {
				return false, nil
			}
			if roleGranted {
				anyRoleGranted = true
			}
		}
	}
	pubGranted, pubDenied := checkSubject("public")
	if pubDenied {
		return false, nil
	}

	// Phase 2: Built-in fixed database roles (evaluated after explicit DENYs)
	if exists {
		for _, r := range u.Roles {
			if strings.EqualFold(r, "db_datareader") && priv == PrivSelect {
				return true, nil
			}
			if strings.EqualFold(r, "db_datawriter") && (priv == PrivInsert || priv == PrivUpdate || priv == PrivDelete) {
				return true, nil
			}
		}
	}

	// Phase 3: Explicit GRANTs (user, roles, public)
	if userGranted || anyRoleGranted || pubGranted {
		return true, nil
	}

	return false, nil
}
