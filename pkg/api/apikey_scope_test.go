package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestRestrictedAPIKey_ListTablesAndRulesScoped(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	if err := eng.CreateTable(&storage.TableSchema{
		Name:    "public_items",
		Columns: []storage.Column{{Name: "id", Type: storage.TypeInt, PrimaryKey: true}},
	}); err != nil {
		t.Fatalf("create public_items: %v", err)
	}
	if err := eng.CreateTable(&storage.TableSchema{
		Name:    "secrets",
		Columns: []storage.Column{{Name: "id", Type: storage.TypeInt, PrimaryKey: true}},
	}); err != nil {
		t.Fatalf("create secrets: %v", err)
	}

	cat := catalog.New(eng)
	authSvc := auth.NewAuthService(auth.Config{DataDir: t.TempDir()})
	apiKey, err := authSvc.CreateAPIKey("scoped", auth.RoleReadOnly, []string{"public_items"})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	srv := NewServer(cat, eng)
	srv.auth = authSvc
	srv.enableAuth = true
	defer srv.Close()

	// GET /api/tables must only return "public_items".
	req := httptest.NewRequest(http.MethodGet, "/api/tables", nil)
	req.Header.Set("X-API-Key", apiKey.Key)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/tables status=%d body=%s", rec.Code, rec.Body.String())
	}
	var tables []TableSchemaDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &tables); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(tables) != 1 || tables[0].Name != "public_items" {
		t.Fatalf("expected only [public_items], got %+v", tables)
	}

	// GET /api/tables/secrets/rules must return 403 Forbidden.
	reqRules := httptest.NewRequest(http.MethodGet, "/api/tables/secrets/rules", nil)
	reqRules.Header.Set("X-API-Key", apiKey.Key)
	recRules := httptest.NewRecorder()
	srv.mux.ServeHTTP(recRules, reqRules)
	if recRules.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for out-of-scope rules, got %d: %s", recRules.Code, recRules.Body.String())
	}
}
