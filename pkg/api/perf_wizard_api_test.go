package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func TestAPIPerfWizard_AnalyzeApplyAndReset(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	authSvc := auth.NewAuthService(auth.Config{})
	_, _ = authSvc.EnsureDefaultSuperuser("admin@lionsql.local", "1234567890")

	server := NewServerWithAuth(cat, eng, authSvc, false)
	defer server.Close()

	if _, err := server.ExecuteSQL("CREATE TABLE api_wiz_items (id INT PRIMARY KEY, tenant_id INT NOT NULL, name VARCHAR(50));"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	for i := 1; i <= 20; i++ {
		if _, err := server.ExecuteSQL(fmt.Sprintf("INSERT INTO api_wiz_items VALUES (%d, %d, 'item_%d');", i, i%4, i)); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	for i := 0; i < 12; i++ {
		if _, err := server.ExecuteSessionSQL("api_wiz_sess", fmt.Sprintf("SELECT id, name FROM api_wiz_items WHERE tenant_id = %d;", i%4)); err != nil {
			t.Fatalf("select: %v", err)
		}
	}

	// 1. GET /api/admin/perf-wizard
	req := httptest.NewRequest(http.MethodGet, "/api/admin/perf-wizard", nil)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/perf-wizard expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var report engine.PerfWizardReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if report.Summary.NPlusOneCount == 0 || report.Summary.IndexRecommendationCount == 0 {
		t.Fatalf("expected N+1 and index recommendations, got %+v", report.Summary)
	}

	// 2. POST /api/admin/perf-wizard/apply-index
	applyBody, _ := json.Marshal(map[string]string{
		"table":      report.IndexRecommendations[0].Table,
		"column":     report.IndexRecommendations[0].Column,
		"index_name": report.IndexRecommendations[0].IndexName,
	})
	reqApply := httptest.NewRequest(http.MethodPost, "/api/admin/perf-wizard/apply-index", bytes.NewReader(applyBody))
	recApply := httptest.NewRecorder()
	server.Handler().ServeHTTP(recApply, reqApply)
	if recApply.Code != http.StatusOK {
		t.Fatalf("POST apply-index expected 200, got %d: %s", recApply.Code, recApply.Body.String())
	}

	// Verify recommendation is gone after applying index
	reqAfter := httptest.NewRequest(http.MethodGet, "/api/admin/perf-wizard", nil)
	recAfter := httptest.NewRecorder()
	server.Handler().ServeHTTP(recAfter, reqAfter)
	var reportAfter engine.PerfWizardReport
	_ = json.Unmarshal(recAfter.Body.Bytes(), &reportAfter)
	if reportAfter.Summary.IndexRecommendationCount != 0 {
		t.Fatalf("expected 0 recommendations after index applied, got %d", reportAfter.Summary.IndexRecommendationCount)
	}

	// 3. POST /api/admin/perf-wizard/reset
	reqReset := httptest.NewRequest(http.MethodPost, "/api/admin/perf-wizard/reset", nil)
	recReset := httptest.NewRecorder()
	server.Handler().ServeHTTP(recReset, reqReset)
	if recReset.Code != http.StatusOK {
		t.Fatalf("POST reset expected 200, got %d: %s", recReset.Code, recReset.Body.String())
	}
}
