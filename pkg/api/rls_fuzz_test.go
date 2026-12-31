package api

import "testing"

func FuzzRLSEvaluateRule(f *testing.F) {
	seeds := []string{
		"",
		"user_id = @auth.id",
		"tenant_id = @auth.tenant_id && role = 'admin'",
		"owner_id = @auth.id || is_public = true",
		"!",
		"&",
		"|",
		"((((user_id = @auth.id))))",
		"email = 'unterminated",
		"score >= 1e20 || score <= -1e20",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	mgr := NewRLSManager()
	auth := &AuthContext{
		ID:          "u_123",
		Email:       "user@example.com",
		Role:        "user",
		TenantID:    "t_1",
		IsSuperuser: false,
	}
	rec := map[string]any{
		"user_id":   "u_123",
		"owner_id":  "u_999",
		"tenant_id": "t_1",
		"is_public": false,
		"score":     float64(1e20),
	}

	f.Fuzz(func(t *testing.T, rule string) {
		if len(rule) > 1024 {
			return
		}
		_, _ = mgr.EvaluateRule(rule, rec, auth)
	})
}
