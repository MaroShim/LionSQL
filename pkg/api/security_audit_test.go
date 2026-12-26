package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func strPtr(s string) *string { return &s }

func setupAPISecurityTestServer(t *testing.T) (*Server, *auth.AuthService, *auth.APIKey, string) {
	t.Helper()
	eng := memengine.New()
	cat := catalog.New(eng)
	srv := NewServer(cat, eng)
	t.Cleanup(func() {
		srv.Close()
		_ = eng.Close()
	})

	authSvc := auth.NewAuthService(auth.Config{DataDir: t.TempDir()})
	srv.auth = authSvc
	srv.enableAuth = true

	if _, err := authSvc.EnsureDefaultSuperuser("admin@test.local", "pass1234"); err != nil {
		t.Fatalf("EnsureDefaultSuperuser: %v", err)
	}
	_, jwtTok, err := authSvc.Authenticate("admin@test.local", "pass1234")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	rwKey, err := authSvc.CreateAPIKey("user-rw", auth.RoleReadWrite, nil)
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	schema := &storage.TableSchema{
		Name: "docs",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "owner_id", Type: storage.TypeVarChar, Precision: 64},
			{Name: "clearance", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	dbSess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer dbSess.Close()
	tx, err := dbSess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if err := tx.Insert("docs", storage.Record{
		"id":        storage.IntValue(1),
		"owner_id":  storage.StringValue(rwKey.ID),
		"clearance": storage.IntValue(10),
	}); err != nil {
		_ = tx.Rollback()
		t.Fatalf("Insert 1: %v", err)
	}
	if err := tx.Insert("docs", storage.Record{
		"id":        storage.IntValue(2),
		"owner_id":  storage.StringValue(rwKey.ID),
		"clearance": storage.IntValue(2),
	}); err != nil {
		_ = tx.Rollback()
		t.Fatalf("Insert 2: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	return srv, authSvc, rwKey, jwtTok
}

// #4: Duplicate case-variant JSON keys must be rejected deterministically before RLS.
func TestSecurity_UpdateRecord_DuplicateCaseVariantJSONKeys(t *testing.T) {
	srv, _, rwKey, _ := setupAPISecurityTestServer(t)
	if err := srv.rls.SetRules(&TableRules{
		TableName:  "docs",
		UpdateRule: strPtr("owner_id = @auth.id"),
	}); err != nil {
		t.Fatalf("SetRules: %v", err)
	}

	body := `{"owner_id":"` + rwKey.ID + `","OWNER_ID":"victim"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/tables/docs/records/1", strings.NewReader(body))
	req.Header.Set("X-API-Key", rwKey.Key)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest && rr.Code != http.StatusForbidden {
		t.Fatalf("expected 400/403 rejecting duplicate case-variant JSON keys, got %d: %s", rr.Code, rr.Body.String())
	}
}

// #8: CSV export must evaluate numeric RLS rules numerically ("10" <= "2" must be FALSE).
func TestSecurity_CSVExport_NumericRLS(t *testing.T) {
	srv, _, rwKey, _ := setupAPISecurityTestServer(t)
	if err := srv.rls.SetRules(&TableRules{
		TableName: "docs",
		ListRule:  strPtr("clearance <= 2"),
	}); err != nil {
		t.Fatalf("SetRules: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/tables/docs/export?format=csv", nil)
	req.Header.Set("X-API-Key", rwKey.Key)
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	lines := strings.Split(strings.TrimSpace(rr.Body.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected header + 1 row (clearance=2), got %d lines:\n%s", len(lines), rr.Body.String())
	}
}

// #9: Double-unescaping of \' must not collapse alice\' into alice'.
func TestSecurity_FilterNoDoubleUnescape(t *testing.T) {
	authA := &AuthContext{ID: `alice\'`}
	resolved := SubstituteAuthTokens(`owner_id = @auth.id`, authA)
	expr, err := ParseFilter(resolved)
	if err != nil {
		t.Fatalf("ParseFilter(%q): %v", resolved, err)
	}
	if expr.Matches(map[string]any{"owner_id": `alice'`}, nil) {
		t.Fatalf("identity collision: claim %q matched %q (resolved=%q)", authA.ID, `alice'`, resolved)
	}
	if !expr.Matches(map[string]any{"owner_id": `alice\'`}, nil) {
		t.Fatalf("expected claim %q to match itself (resolved=%q)", authA.ID, resolved)
	}
}

// #10: SubstituteAuthTokens must honor \' escapes and double-quoted literals.
func TestSecurity_SubstituteAuthTokens_EscapesAndDoubleQuotes(t *testing.T) {
	authCtx := &AuthContext{TenantID: "tenant_real"}
	in := `note = 'foo\' @auth.tenant_id' && tag = "@auth.tenant_id" && tenant_id = @auth.tenant_id`
	got := SubstituteAuthTokens(in, authCtx)
	want := `note = 'foo\' @auth.tenant_id' && tag = "@auth.tenant_id" && tenant_id = 'tenant_real'`
	if got != want {
		t.Fatalf("SubstituteAuthTokens mismatch:\n got: %s\nwant: %s", got, want)
	}
}

// #12: normalizeRLSTableName must distinguish logical 3-tier DBs.
func TestSecurity_NormalizeRLSTableName_PreservesQualifier(t *testing.T) {
	a := normalizeRLSTableName("[SalesDB].[dbo].[Users]")
	b := normalizeRLSTableName("[AuthDB].[dbo].[Users]")
	if a == b {
		t.Fatalf("expected distinct RLS keys for different logical DBs, both normalized to %q", a)
	}
}

// #6: wrapAuth and extractAuthContext must use identical credential precedence.
func TestSecurity_AuthCredentialPrecedenceConsistent(t *testing.T) {
	srv, _, rwKey, jwtTok := setupAPISecurityTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/tables/docs/records", nil)
	req.Header.Set("X-API-Key", rwKey.Key)
	req.Header.Set("Authorization", "Bearer "+jwtTok)

	principal := srv.resolveRequestPrincipal(req)
	if principal.IsSuperuser {
		t.Fatalf("expected non-superuser principal when X-API-Key takes precedence, got IsSuperuser=true")
	}
}

// #2: /api/realtime must enforce ListRule and drop nil-record DDL events for non-superusers.
func TestSecurity_RealtimeEventAllowed_ListRuleAndDDL(t *testing.T) {
	srv, _, _, _ := setupAPISecurityTestServer(t)
	if err := srv.rls.SetRules(&TableRules{
		TableName: "docs",
		ListRule:  strPtr(""), // admin-only list rule, ViewRule is nil
	}); err != nil {
		t.Fatalf("SetRules: %v", err)
	}
	userCtx := &AuthContext{ID: "u1", Role: string(auth.RoleReadOnly), IsSuperuser: false}

	ev := RealtimeEvent{Action: ActionCreate, Table: "docs", Record: map[string]any{"id": 1}}
	if srv.allowRealtimeEvent(ev, userCtx) {
		t.Fatal("expected event to be blocked when ListRule is locked (admin-only)")
	}
	ddlEv := RealtimeEvent{Action: ActionCreateTable, Table: "docs", Record: nil}
	if srv.allowRealtimeEvent(ddlEv, userCtx) {
		t.Fatal("expected nil-record DDL event to be blocked for non-superuser")
	}
	emptyTableEv := RealtimeEvent{Action: ActionDropTable, Table: "", Record: nil}
	if srv.allowRealtimeEvent(emptyTableEv, userCtx) {
		t.Fatal("expected empty-table event to be blocked for non-superuser")
	}
}

// #3: streamAuthRechecker must immediately fail once an API key is revoked.
func TestSecurity_StreamAuthRechecker_RevokedAPIKey(t *testing.T) {
	srv, authSvc, rwKey, _ := setupAPISecurityTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/realtime", nil)
	req.Header.Set("X-API-Key", rwKey.Key)

	recheck := srv.streamAuthRechecker(req)
	if recheck == nil || !recheck() {
		t.Fatal("expected valid API key to pass recheck before revocation")
	}
	if err := authSvc.RevokeAPIKey(rwKey.ID); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	if recheck() {
		t.Fatal("expected revoked API key to fail recheck immediately")
	}
}
