package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestBatch5_API_QueryTokenAuthContextAndProtectedEndpoints(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer(cat, eng)
	defer srv.Close()

	authSvc := auth.NewAuthService(auth.Config{DataDir: t.TempDir()})
	srv.auth = authSvc
	srv.enableAuth = true

	if _, err := srv.auth.EnsureDefaultSuperuser("admin@test.local", "pass1234"); err != nil {
		t.Fatalf("EnsureDefaultSuperuser: %v", err)
	}
	_, tok, err := srv.auth.Authenticate("admin@test.local", "pass1234")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/realtime?token="+tok, nil)
	actx := srv.extractAuthContext(req)
	if !actx.IsSuperuser {
		t.Fatalf("expected ?token= JWT to populate AuthContext.IsSuperuser=true, got %+v", actx)
	}

	for _, ep := range []string{"/api/realtime", "/api/cdc/stream"} {
		r := httptest.NewRequest(http.MethodGet, ep, nil)
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, r)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for unauthenticated %s when EnableAuth=true, got %d", ep, rec.Code)
		}
	}
}

func TestBatch5_Cron_UpdateJobValidatesFields(t *testing.T) {
	cs := NewCronScheduler(nil)
	if err := cs.AddJob(&CronJob{
		ID:          "j1",
		Name:        "job1",
		Schedule:    "* * * * *",
		CommandType: "sql",
		Command:     "SELECT 1",
	}); err != nil {
		t.Fatalf("AddJob: %v", err)
	}

	if err := cs.UpdateJob(&CronJob{
		ID:          "j1",
		Name:        "",
		Schedule:    "* * * * *",
		CommandType: "invalid_type",
		Command:     "",
	}); err == nil {
		t.Fatalf("expected validation error on UpdateJob with empty Name / invalid CommandType")
	}
}

func TestBatch5_Webhook_CloseConcurrentNoRace(t *testing.T) {
	wd := NewWebhookDispatcher()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = wd.Close()
	}()
	wd.mu.Lock()
	wd.broker = NewRealtimeBroker()
	wd.mu.Unlock()
	<-done
}

func TestBatch5_Cron_HandleCreateNoRace(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer(cat, eng)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.crons.Start(ctx)

	body := bytes.NewBufferString(`{"id":"j_race","name":"race","schedule":"* * * * *","command_type":"sql","command":"SELECT 1","enabled":true}`)
	req := httptest.NewRequest(http.MethodPost, "/api/crons", body)
	rec := httptest.NewRecorder()
	srv.handleCreateCron(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	time.Sleep(10 * time.Millisecond)
}

func TestBatch5_API_SortedRecordsTotalItemsBounded(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer(cat, eng)
	defer srv.Close()

	if _, err := srv.coordinator.ExecuteSessionSQL("s_sort", "CREATE TABLE t_sort (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	for i := 1; i <= 1005; i++ {
		if err := tx.Insert("t_sort", storage.Record{"id": storage.IntValue(int64(i))}); err != nil {
			t.Fatalf("Insert: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/tables/t_sort/records?sort=id&perPage=10", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		TotalItems int `json:"totalItems"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if resp.TotalItems > 1000 {
		t.Fatalf("expected sorted totalItems <= 1000, got %d", resp.TotalItems)
	}
}
