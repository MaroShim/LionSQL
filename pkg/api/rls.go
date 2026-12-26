package api

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

var (
	ErrRLSLocked    = errors.New("access denied by table rule (admin only)")
	ErrRLSViolation = errors.New("row-level security rule condition not satisfied")
)

// AuthContext captures the security identity and claims of an incoming request.
type AuthContext struct {
	ID          string            `json:"id"`
	Email       string            `json:"email"`
	Role        string            `json:"role"`      // "admin", "user", "read_only", etc.
	TenantID    string            `json:"tenant_id"` // Multi-tenant organization / tenant ID
	IsSuperuser bool              `json:"is_superuser"`
	Custom      map[string]string `json:"custom,omitempty"`
}

// TableRules defines declarative Row-Level Security rules for table CRUD operations.
// A nil rule means open / default table-level auth applies.
// An empty string rule ("") locks the action exclusively to Superusers.
// A non-empty rule is evaluated as a boolean predicate (e.g. "user_id = @auth.id").
type TableRules struct {
	TableName  string  `json:"table"`
	ListRule   *string `json:"list_rule"`   // For GET /api/tables/:name/records
	ViewRule   *string `json:"view_rule"`   // For GET /api/tables/:name/records/:pk
	CreateRule *string `json:"create_rule"` // For POST /api/tables/:name/records
	UpdateRule *string `json:"update_rule"` // For PATCH/PUT /api/tables/:name/records/:pk
	DeleteRule *string `json:"delete_rule"` // For DELETE /api/tables/:name/records/:pk
}

// RLSManager manages and evaluates declarative Row-Level Security rules.
type RLSManager struct {
	mu    sync.RWMutex
	rules map[string]*TableRules // lowercase table name -> rules
}

// NewRLSManager creates a new thread-safe RLS management engine.
func NewRLSManager() *RLSManager {
	return &RLSManager{
		rules: make(map[string]*TableRules),
	}
}

func normalizeRLSTableName(table string) string {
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

// SetRules stores or updates RLS rules for a table.
func (m *RLSManager) SetRules(tr *TableRules) error {
	if tr == nil || normalizeRLSTableName(tr.TableName) == "" {
		return errors.New("table name is required for rls rules")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cpy := *tr
	m.rules[normalizeRLSTableName(tr.TableName)] = &cpy
	return nil
}

// GetRules retrieves RLS rules for a table.
func (m *RLSManager) GetRules(table string) (*TableRules, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := m.rules[normalizeRLSTableName(table)]
	if !ok {
		return nil, false
	}
	cpy := *r
	return &cpy, true
}

// DeleteRules removes all custom RLS rules for a table.
func (m *RLSManager) DeleteRules(table string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.rules, normalizeRLSTableName(table))
}

// GetListRuleExpr resolves and compiles the table's ListRule into an independent FilterExpr AST.
// Returns (nil, nil) if no rule is defined or if the user is a superuser/admin.
func (m *RLSManager) GetListRuleExpr(table string, auth *AuthContext) (FilterExpr, error) {
	if auth != nil && (auth.IsSuperuser || auth.Role == "admin") {
		// Superusers/Admins bypass RLS restrictions
		return nil, nil
	}

	rules, exists := m.GetRules(table)
	if !exists || rules.ListRule == nil {
		return nil, nil
	}

	ruleStr := strings.TrimSpace(*rules.ListRule)
	if ruleStr == "" {
		return nil, ErrRLSLocked
	}

	resolvedRule := SubstituteAuthTokens(ruleStr, auth)
	return ParseFilter(resolvedRule)
}

// ApplyListRule combines a client-provided filter string with the table's ListRule.
// Deprecated: Prefer GetListRuleExpr for structural AST composition without string concatenation.
func (m *RLSManager) ApplyListRule(table, clientFilter string, auth *AuthContext) (string, error) {
	if auth != nil && (auth.IsSuperuser || auth.Role == "admin") {
		// Superusers/Admins bypass RLS restrictions
		return clientFilter, nil
	}

	rules, exists := m.GetRules(table)
	if !exists || rules.ListRule == nil {
		// No RLS list rule defined; pass through client filter
		return clientFilter, nil
	}

	ruleStr := strings.TrimSpace(*rules.ListRule)
	if ruleStr == "" {
		// Locked: Only superuser/admin permitted
		return "", ErrRLSLocked
	}

	resolvedRule := SubstituteAuthTokens(ruleStr, auth)

	clientFilter = strings.TrimSpace(clientFilter)
	if clientFilter == "" {
		return resolvedRule, nil
	}

	// Validate clientFilter as an independent expression to prevent parenthesis breakout
	// (e.g. "1=1) || (1=1") from bypassing the RLS conjunction.
	if _, err := ParseFilter(clientFilter); err != nil {
		return "", fmt.Errorf("invalid client filter: %w", err)
	}

	// Enforce strict conjunction: ((rls_rule)) && (client_filter)
	return fmt.Sprintf("(%s) && (%s)", resolvedRule, clientFilter), nil
}

// CanView checks if an authenticated context satisfies ViewRule for a specific record.
func (m *RLSManager) CanView(table string, record map[string]any, auth *AuthContext) (bool, error) {
	if auth != nil && (auth.IsSuperuser || auth.Role == "admin") {
		return true, nil
	}

	rules, exists := m.GetRules(table)
	if !exists || rules.ViewRule == nil {
		return true, nil
	}

	ruleStr := strings.TrimSpace(*rules.ViewRule)
	if ruleStr == "" {
		return false, ErrRLSLocked
	}

	return m.EvaluateRule(ruleStr, record, auth)
}

// CanCreate checks if the inserted record values satisfy CreateRule.
func (m *RLSManager) CanCreate(table string, record map[string]any, auth *AuthContext) (bool, error) {
	if auth != nil && (auth.IsSuperuser || auth.Role == "admin") {
		return true, nil
	}

	rules, exists := m.GetRules(table)
	if !exists || rules.CreateRule == nil {
		return true, nil
	}

	ruleStr := strings.TrimSpace(*rules.CreateRule)
	if ruleStr == "" {
		return false, ErrRLSLocked
	}

	return m.EvaluateRule(ruleStr, record, auth)
}

// CanUpdate checks if an update operation satisfies UpdateRule.
func (m *RLSManager) CanUpdate(table string, existing, updated map[string]any, auth *AuthContext) (bool, error) {
	if auth != nil && (auth.IsSuperuser || auth.Role == "admin") {
		return true, nil
	}

	rules, exists := m.GetRules(table)
	if !exists || rules.UpdateRule == nil {
		return true, nil
	}

	ruleStr := strings.TrimSpace(*rules.UpdateRule)
	if ruleStr == "" {
		return false, ErrRLSLocked
	}

	// Check against existing row state to ensure user has permission to modify this specific row
	allowed, err := m.EvaluateRule(ruleStr, existing, auth)
	if err != nil || !allowed {
		return false, err
	}

	// If update payload contains modified columns, also verify that the resulting state doesn't violate rules
	if updated != nil {
		merged := make(map[string]any, len(existing)+len(updated))
		for k, v := range existing {
			merged[k] = v
		}
		for k, v := range updated {
			matchedKey := k
			for ek := range merged {
				if strings.EqualFold(ek, k) {
					matchedKey = ek
					break
				}
			}
			merged[matchedKey] = v
		}
		return m.EvaluateRule(ruleStr, merged, auth)
	}

	return true, nil
}

// CanDelete checks if an authenticated context satisfies DeleteRule.
func (m *RLSManager) CanDelete(table string, record map[string]any, auth *AuthContext) (bool, error) {
	if auth != nil && (auth.IsSuperuser || auth.Role == "admin") {
		return true, nil
	}

	rules, exists := m.GetRules(table)
	if !exists || rules.DeleteRule == nil {
		return true, nil
	}

	ruleStr := strings.TrimSpace(*rules.DeleteRule)
	if ruleStr == "" {
		return false, ErrRLSLocked
	}

	return m.EvaluateRule(ruleStr, record, auth)
}

// EvaluateRule evaluates an expression string against a row map and auth context.
func (m *RLSManager) EvaluateRule(ruleStr string, record map[string]any, auth *AuthContext) (bool, error) {
	resolved := SubstituteAuthTokens(ruleStr, auth)

	expr, err := ParseFilter(resolved)
	if err != nil {
		return false, fmt.Errorf("invalid rls rule expression %q: %w", resolved, err)
	}
	if expr == nil {
		return true, nil
	}

	matches := expr.Matches(record, nil)
	if !matches {
		return false, ErrRLSViolation
	}
	return true, nil
}

// SubstituteAuthTokens replaces @auth.<field> tokens outside single-quoted string literals
// in a rule string with escaped literal values.
func SubstituteAuthTokens(ruleStr string, auth *AuthContext) string {
	if !strings.Contains(ruleStr, "@auth.") {
		return ruleStr
	}

	resolveField := func(field string) string {
		var val string
		if auth != nil {
			switch strings.ToLower(field) {
			case "id":
				val = auth.ID
			case "email":
				val = auth.Email
			case "role":
				val = auth.Role
			case "tenant_id", "tenant":
				val = auth.TenantID
			default:
				if auth.Custom != nil {
					val = auth.Custom[strings.ToLower(field)]
				}
			}
		}
		if val == "" {
			return "''"
		}
		escaped := strings.ReplaceAll(val, "\\", "\\\\")
		escaped = strings.ReplaceAll(escaped, "'", "''")
		return "'" + escaped + "'"
	}

	var sb strings.Builder
	sb.Grow(len(ruleStr))
	var quote byte
	for i := 0; i < len(ruleStr); {
		c := ruleStr[i]
		if quote != 0 {
			sb.WriteByte(c)
			if c == '\\' && i+1 < len(ruleStr) {
				sb.WriteByte(ruleStr[i+1])
				i += 2
				continue
			}
			if c == quote {
				if quote == '\'' && i+1 < len(ruleStr) && ruleStr[i+1] == '\'' {
					sb.WriteByte(ruleStr[i+1])
					i += 2
					continue
				}
				quote = 0
			}
			i++
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			sb.WriteByte(c)
			i++
			continue
		}
		if strings.HasPrefix(ruleStr[i:], "@auth.") {
			j := i + 6
			for j < len(ruleStr) && (ruleStr[j] == '_' || (ruleStr[j] >= 'a' && ruleStr[j] <= 'z') || (ruleStr[j] >= 'A' && ruleStr[j] <= 'Z') || (ruleStr[j] >= '0' && ruleStr[j] <= '9')) {
				j++
			}
			if j > i+6 {
				sb.WriteString(resolveField(ruleStr[i+6 : j]))
				i = j
				continue
			}
		}
		sb.WriteByte(c)
		i++
	}
	return sb.String()
}
