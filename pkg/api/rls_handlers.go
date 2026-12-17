package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"lionsql/pkg/auth"
)

func (s *Server) extractAuthContext(r *http.Request) *AuthContext {
	authCtx := &AuthContext{
		Custom: make(map[string]string),
	}

	// 1. Check Bearer Token (Superuser JWT) via Authorization header or ?token= query parameter
	var bearerToken string
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		bearerToken = strings.TrimPrefix(authHeader, "Bearer ")
	} else if qTok := r.URL.Query().Get("token"); qTok != "" {
		bearerToken = qTok
	}
	if bearerToken != "" {
		claims, err := s.auth.ValidateToken(bearerToken)
		if err == nil && claims != nil {
			authCtx.ID = claims.ID
			authCtx.Email = claims.Email
			authCtx.Role = "admin"
			authCtx.IsSuperuser = true
			return authCtx
		}
	}

	// 2. Check API Key via X-API-Key, Authorization: ApiKey, or ?api_key= query parameter
	apiKey := r.Header.Get("X-API-Key")
	if apiKey == "" && strings.HasPrefix(authHeader, "ApiKey ") {
		apiKey = strings.TrimPrefix(authHeader, "ApiKey ")
	}
	if apiKey == "" {
		apiKey = r.URL.Query().Get("api_key")
	}
	if apiKey != "" {
		keyObj, err := s.auth.ValidateAPIKey(apiKey)
		if err == nil && keyObj != nil {
			authCtx.ID = keyObj.ID
			authCtx.Role = string(keyObj.Role)
			if keyObj.Role == auth.RoleAdmin {
				authCtx.IsSuperuser = true
			}
		}
	}

	// 3. Forwarded identity headers from trusted API Gateway / Superuser only.
	// When auth is enabled, non-superuser callers cannot spoof X-User-Role / X-User-ID to bypass RLS.
	if !s.enableAuth || authCtx.IsSuperuser {
		if uid := r.Header.Get("X-User-ID"); uid != "" {
			authCtx.ID = uid
		} else if aid := r.Header.Get("X-Auth-ID"); aid != "" {
			authCtx.ID = aid
		}
		if email := r.Header.Get("X-User-Email"); email != "" {
			authCtx.Email = email
		}
		if role := r.Header.Get("X-User-Role"); role != "" {
			authCtx.Role = role
		}
		if tid := r.Header.Get("X-Tenant-ID"); tid != "" {
			authCtx.TenantID = tid
		}
	}

	return authCtx
}

func (s *Server) handleGetTableRules(w http.ResponseWriter, r *http.Request) {
	tableName := getTableName(r)
	if tableName == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("table name is required"))
		return
	}

	rules, exists := s.rls.GetRules(tableName)
	if !exists {
		writeJSON(w, http.StatusOK, TableRules{
			TableName: tableName,
		})
		return
	}

	writeJSON(w, http.StatusOK, rules)
}

func (s *Server) handleSetTableRules(w http.ResponseWriter, r *http.Request) {
	tableName := getTableName(r)
	if tableName == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("table name is required"))
		return
	}

	var tr TableRules
	if err := json.NewDecoder(r.Body).Decode(&tr); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid json payload: %w", err))
		return
	}
	tr.TableName = tableName

	if err := s.rls.SetRules(&tr); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	writeJSON(w, http.StatusOK, tr)
}

func (s *Server) handleDeleteTableRules(w http.ResponseWriter, r *http.Request) {
	tableName := getTableName(r)
	if tableName == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("table name is required"))
		return
	}

	s.rls.DeleteRules(tableName)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"message": "table rls rules deleted",
		"table":   tableName,
	})
}
