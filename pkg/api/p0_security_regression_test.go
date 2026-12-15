package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func setupSecurityAPIServer(t *testing.T) (*Server, *auth.AuthService, string, string) {
	t.Helper()
	eng := memengine.New()
	t.Cleanup(func() { _ = eng.Close() })
	cat := catalog.New(eng)
	authSvc := auth.NewAuthService(auth.Config{})
	su, err := authSvc.EnsureDefaultSuperuser("admin@test.local", "AdminPass!123")
	if err != nil {
		t.Fatalf("EnsureDefaultSuperuser failed: %v", err)
	}
	jwtTok, err := authSvc.GenerateToken(su)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	roKey, err := authSvc.CreateAPIKey("ro-key", auth.RoleReadOnly, []string{"public_items"})
	if err != nil {
		t.Fatalf("CreateAPIKey failed: %v", err)
	}

	srv := NewServer(cat, eng)
	srv.auth = authSvc
	srv.SetEnableAuth(true)
	return srv, authSvc, jwtTok, roKey.Key
}

func TestAPI_ReadOnlyKey_BlockedFromSQLSeedAndProcExec(t *testing.T) {
	srv, _, _, roKey := setupSecurityAPIServer(t)

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{"POST", "/api/sql", `{"sql":"DROP TABLE users"}`},
		{"POST", "/api/seed", `{}`},
		{"POST", "/api/procs/sp_test/exec", `{}`},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", roKey)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s with read_only API key: expected 403 Forbidden, got %d (%s)", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

func TestAPI_RLS_CannotSpoofAdminHeader_AndExportEnforcesRLS(t *testing.T) {
	srv, _, _, roKey := setupSecurityAPIServer(t)

	if err := srv.engine.CreateTable(&storage.TableSchema{
		Name: "public_items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "owner_id", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}
	sess, _ := srv.engine.NewSession()
	tx, _ := sess.BeginTx(storage.TxOptions{})
	_ = tx.Insert("public_items", storage.Record{"id": storage.IntValue(1), "owner_id": storage.StringValue("alice")})
	_ = tx.Commit()
	sess.Close()

	// Lock table to owner_id = @auth.id (so roKey cannot see alice's row)
	rule := "owner_id = @auth.id"
	_ = srv.rls.SetRules(&TableRules{
		TableName: "public_items",
		ListRule:  &rule,
		ViewRule:  &rule,
	})

	// 1. Spoofing X-User-Role: admin must NOT grant admin RLS bypass
	req := httptest.NewRequest("GET", "/api/tables/public_items/records", nil)
	req.Header.Set("X-API-Key", roKey)
	req.Header.Set("X-User-Role", "admin")
	req.Header.Set("X-User-ID", "alice")
	authCtx := srv.extractAuthContext(req)
	if authCtx.Role == "admin" || authCtx.IsSuperuser || authCtx.ID == "alice" {
		t.Fatalf("RLS header spoofing succeeded for non-admin key: %+v", authCtx)
	}

	// 2. Export endpoint must enforce RLS and NOT leak alice's row
	expReq := httptest.NewRequest("GET", "/api/tables/public_items/export?format=json", nil)
	expReq.Header.Set("X-API-Key", roKey)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, expReq)
	if w.Code == http.StatusOK && bytes.Contains(w.Body.Bytes(), []byte("alice")) {
		t.Fatalf("GET /api/tables/public_items/export bypassed RLS and leaked row: %s", w.Body.String())
	}
}

func TestAPI_BackupRestoreLogFile_RejectsPathTraversal(t *testing.T) {
	srv, _, jwtTok, _ := setupSecurityAPIServer(t)

	cases := []struct {
		path string
		body string
	}{
		{"/api/backup", `{"target":"../../../tmp/evil_backup.tar.gz"}`},
		{"/api/restore", `{"source":"../../../etc/passwd"}`},
		{"/api/slow-queries/logfile", `{"file_path":"../../../tmp/evil_slow.log"}`},
		{"/api/general-queries/logfile", `{"file_path":"../../../tmp/evil_gen.log"}`},
	}

	for _, tc := range cases {
		req := httptest.NewRequest("POST", tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwtTok)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("POST %s with path traversal: expected 400 Bad Request, got %d (%s)", tc.path, w.Code, w.Body.String())
		}
	}
}

func TestAPI_RealtimeAndCDCStream_BlockedForTableRestrictedKey(t *testing.T) {
	srv, _, _, roKey := setupSecurityAPIServer(t)

	for _, path := range []string{"/api/realtime", "/api/cdc/stream"} {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-API-Key", roKey)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Errorf("GET %s with table-restricted key: expected 403 Forbidden, got %d (%s)", path, w.Code, w.Body.String())
		}
	}
}

func TestAPI_GzipMiddleware_NoBodyOn204And304(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusNotModified} {
		h := gzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		req := httptest.NewRequest("GET", "/test", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)

		if w.Code != status {
			t.Errorf("status %d: got %d", status, w.Code)
		}
		if w.Body.Len() != 0 {
			t.Errorf("status %d: expected empty body, got %d bytes (%x)", status, w.Body.Len(), w.Body.Bytes())
		}
		if ce := w.Header().Get("Content-Encoding"); ce != "" {
			t.Errorf("status %d: expected empty Content-Encoding, got %q", status, ce)
		}
	}
}

func TestMailer_RejectsCRLFHeaderInjection(t *testing.T) {
	m := NewMailer(SMTPConfig{
		Host:      "smtp.example.com",
		Port:      587,
		FromEmail: "noreply@example.com",
		FromName:  "LionSQL",
		Enabled:   true,
	})
	m.SetSendFunc(func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		t.Fatalf("sendFunc should NOT be invoked on CRLF header injection payload")
		return nil
	})

	cases := []EmailMessage{
		{To: "victim@example.com", Subject: "Hi\r\nBcc: attacker@evil.com", Body: "body"},
		{To: "victim@example.com\r\nBcc: attacker@evil.com", Subject: "Hi", Body: "body"},
		{To: "victim@example.com", Subject: "Hi\nX-Injected: 1", Body: "body"},
	}
	for _, tc := range cases {
		if err := m.Send(tc); err == nil {
			t.Errorf("expected CRLF header injection error for %+v", tc)
		}
	}
}

func TestParseFilter_RejectsDeepNesting(t *testing.T) {
	deep := strings.Repeat("(", 200) + "id = 1" + strings.Repeat(")", 200)
	if _, err := ParseFilter(deep); err == nil || !strings.Contains(err.Error(), "maximum nesting depth") {
		t.Fatalf("expected maximum nesting depth error, got %v", err)
	}
}

func TestSandboxSPAHandler_BlocksSymlinkEscape(t *testing.T) {
	outsideDir := t.TempDir()
	secretPath := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("TOP_SECRET"), 0600); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	spaDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(spaDir, "index.html"), []byte("<html>ok</html>"), 0600); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(spaDir, "assets"), 0755); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	if err := os.Symlink(secretPath, filepath.Join(spaDir, "assets", "leak.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	h, err := NewSandboxSPAHandler(spaDir)
	if err != nil {
		t.Fatalf("NewSandboxSPAHandler: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/assets/leak.txt", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for symlinked asset escaping SPA root, got %d (body=%q)", rec.Code, rec.Body.String())
	}
}

func TestRLS_ApplyListRule_RejectsParenBreakout(t *testing.T) {
	mgr := NewRLSManager()
	rule := "owner_id = @auth.id"
	if err := mgr.SetRules(&TableRules{
		TableName: "secrets",
		ListRule:  &rule,
	}); err != nil {
		t.Fatalf("SetRules: %v", err)
	}

	authCtx := &AuthContext{ID: "user-1", Role: "user"}
	if _, err := mgr.ApplyListRule("secrets", "1=1) || (1=1", authCtx); err == nil {
		t.Fatalf("expected error for parenthesis breakout payload in ApplyListRule, got nil")
	}

	combined, err := mgr.ApplyListRule("secrets", "status = 'active'", authCtx)
	if err != nil {
		t.Fatalf("expected valid client filter to succeed, got %v", err)
	}
	if !strings.Contains(combined, "owner_id = 'user-1'") || !strings.Contains(combined, "status = 'active'") {
		t.Fatalf("unexpected combined filter: %q", combined)
	}
}
