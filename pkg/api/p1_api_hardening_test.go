package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/replication"
	"lionsql/pkg/storage/memengine"
)

func TestAPI_RestoreBodyLimit_AllowsOver32MB(t *testing.T) {
	var bodyTooLarge bool
	handler := corsAndSecurityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 33<<20)
		_, err := r.Body.Read(buf)
		if err != nil && err.Error() == "http: request body too large" {
			bodyTooLarge = true
		}
		w.WriteHeader(http.StatusOK)
	}))

	// 1. /api/restore must allow > 32MB (up to 256MB)
	bigPayload := make([]byte, 33<<20)
	req := httptest.NewRequest(http.MethodPost, "/api/restore", bytes.NewReader(bigPayload))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if bodyTooLarge {
		t.Fatalf("expected /api/restore to allow >32MB payload, got http: request body too large")
	}

	// 2. Normal route /api/query must still enforce 32MB limit
	bodyTooLarge = false
	req2 := httptest.NewRequest(http.MethodPost, "/api/query", bytes.NewReader(bigPayload))
	rr2 := httptest.NewRecorder()
	handler.ServeHTTP(rr2, req2)
	if !bodyTooLarge {
		t.Fatalf("expected /api/query to enforce 32MB limit, but 33MB payload was not rejected")
	}
}

func TestAPI_SetEnableAuth_SyncsReplicationValidator(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer(cat, eng)
	srv.SetEnableAuth(false)
	defer srv.Close()

	rm, err := replication.NewManager(replication.Config{
		NodeID: "node-1",
		Role:   replication.RolePrimary,
		Engine: eng,
	})
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	// Mount replication manager BEFORE enabling auth
	srv.SetReplicationManager(rm)

	// Now enable auth; replication endpoints must enforce auth!
	srv.SetEnableAuth(true)

	req := httptest.NewRequest(http.MethodGet, "/api/replication/status", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on /api/replication/status after SetEnableAuth(true), got %d", rr.Code)
	}
}

func TestAPI_HandleExecProc_IncludesResultSets(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer(cat, eng)
	srv.SetEnableAuth(false)
	defer srv.Close()

	_, err := srv.ExecuteSQL("CREATE PROCEDURE dbo.sp_p1_test AS BEGIN SELECT 123 AS val; RETURN 7; END")
	if err != nil {
		t.Fatalf("create procedure failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/procs/dbo.sp_p1_test/exec", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rr.Code, rr.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if _, ok := resp["result_sets"]; !ok {
		t.Fatalf("expected result_sets in /api/procedures/.../exec response, got: %v", resp)
	}
}
