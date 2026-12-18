package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lionsql/pkg/cdc"
)

func TestBatch1_RLS_Normalization_CaseCollision_And_Escape(t *testing.T) {
	rls := NewRLSManager()
	rule := "owner_id = @auth.id"
	if err := rls.SetRules(&TableRules{
		TableName:  "users",
		ListRule:   &rule,
		UpdateRule: &rule,
	}); err != nil {
		t.Fatalf("SetRules failed: %v", err)
	}

	// Schema-qualified and bracketed table names must resolve to "users" rules.
	if _, ok := rls.GetRules("dbo.users"); !ok {
		t.Fatalf("expected GetRules('dbo.users') to hit 'users' rule")
	}
	if _, ok := rls.GetRules("[users]"); !ok {
		t.Fatalf("expected GetRules('[users]') to hit 'users' rule")
	}

	// Case-insensitive column key collision in CanUpdate must not bypass UpdateRule.
	existing := map[string]any{"owner_id": "u1"}
	updates := map[string]any{"Owner_ID": "u2"}
	allowed, err := rls.CanUpdate("users", existing, updates, &AuthContext{ID: "u1", Role: "user"})
	if allowed || err == nil {
		t.Fatalf("expected CanUpdate with Owner_ID='u2' to be denied, got allowed=%v err=%v", allowed, err)
	}

	// Backslash + single quote in auth claim must not break out of literal string.
	injectedAuth := &AuthContext{ID: `x\' || id != z`, Role: "user"}
	if ok, err := rls.EvaluateRule(rule, map[string]any{"owner_id": "victim"}, injectedAuth); ok || err == nil {
		t.Fatalf("expected injected claim not to bypass RLS, got ok=%v err=%v", ok, err)
	}
	if ok, err := rls.EvaluateRule(rule, map[string]any{"owner_id": `o'brien@x.com`}, &AuthContext{ID: `o'brien@x.com`, Role: "user"}); !ok || err != nil {
		t.Fatalf("expected apostrophe claim to match safely, got ok=%v err=%v", ok, err)
	}
}

func TestBatch1_ValidateAdminFilePath_ParentSymlink(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	symDir := filepath.Join(base, "sym")
	if err := os.Symlink(realDir, symDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	target := filepath.Join(symDir, "new_backup.tar.gz")
	if err := validateAdminFilePath(target); err == nil {
		t.Fatalf("expected parent symlink path %q to be rejected", target)
	}
}

func TestBatch1_CDCStream_RLS_DeniedForNonAdmin(t *testing.T) {
	rls := NewRLSManager()
	rule := "owner_id = @auth.id"
	if err := rls.SetRules(&TableRules{TableName: "secrets", ListRule: &rule}); err != nil {
		t.Fatalf("SetRules failed: %v", err)
	}

	srv := &Server{
		rls:         rls,
		cdcStreamer: &cdc.Streamer{},
	}

	reqGlobal := httptest.NewRequest(http.MethodGet, "/api/cdc/stream", nil)
	recGlobal := httptest.NewRecorder()
	srv.handleCDCStream(recGlobal, reqGlobal)
	if recGlobal.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin global CDC stream when RLS is active, got %d", recGlobal.Code)
	}

	reqTable := httptest.NewRequest(http.MethodGet, "/api/cdc/stream?table=secrets", nil)
	recTable := httptest.NewRecorder()
	srv.handleCDCStream(recTable, reqTable)
	if recTable.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin CDC stream on RLS-protected table, got %d", recTable.Code)
	}
}
