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

func TestImportCSV_EnforcesCreateRLS(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	authSvc := auth.NewAuthService(auth.Config{SecretKey: []byte("test-secret")})
	srv := NewServerWithAuth(cat, eng, authSvc, true)
	defer srv.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "owner", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	rule := "owner = @auth.id"
	if err := srv.RLS().SetRules(&TableRules{
		TableName:  "orders",
		CreateRule: &rule,
	}); err != nil {
		t.Fatalf("SetRules: %v", err)
	}

	key, err := authSvc.CreateAPIKey("rw", auth.RoleReadWrite, []string{"orders"})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	csvBody := "id,owner\n1,other_user\n"
	req := httptest.NewRequest(http.MethodPost, "/api/tables/orders/import", strings.NewReader(csvBody))
	req.Header.Set("Content-Type", "text/csv")
	req.Header.Set("X-API-Key", key.Key)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when CSV row violates CreateRule, got %d: %s", rec.Code, rec.Body.String())
	}
}
