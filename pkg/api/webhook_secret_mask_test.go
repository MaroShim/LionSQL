package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebhook_SecretMaskedInAPIResponses(t *testing.T) {
	srv := &Server{webhooks: NewWebhookDispatcher()}
	defer srv.webhooks.Close()

	body := `{"name":"test","table":"orders","events":["create"],"url":"https://example.com/hook","secret":"top-secret-hmac","enabled":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	srv.handleCreateWebhook(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "top-secret-hmac") {
		t.Fatalf("plaintext secret leaked in POST response: %s", rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if created["has_secret"] != true {
		t.Fatalf("expected has_secret=true, got %+v", created)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("expected webhook id")
	}

	// GET response must also mask secret while preserving internal HMAC secret.
	getReq := httptest.NewRequest(http.MethodGet, "/api/webhooks/"+id, nil)
	getReq.SetPathValue("id", id)
	getRec := httptest.NewRecorder()
	srv.handleGetWebhook(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", getRec.Code)
	}
	if strings.Contains(getRec.Body.String(), "top-secret-hmac") {
		t.Fatalf("plaintext secret leaked in GET response: %s", getRec.Body.String())
	}
	stored, ok := srv.webhooks.Get(id)
	if !ok || stored.Secret != "top-secret-hmac" {
		t.Fatalf("expected internal secret preserved, got %+v", stored)
	}
}
