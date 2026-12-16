package api

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/catalog"
)

func TestRealtimeStream_EnforcesViewRLS(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	authSvc := auth.NewAuthService(auth.Config{SecretKey: []byte("test-secret")})
	srv := NewServerWithAuth(cat, eng, authSvc, true)
	defer srv.Close()

	rule := "owner = @auth.id"
	if err := srv.RLS().SetRules(&TableRules{
		TableName: "secrets",
		ViewRule:  &rule,
	}); err != nil {
		t.Fatalf("SetRules: %v", err)
	}

	key, err := authSvc.CreateAPIKey("ro", auth.RoleReadOnly, nil)
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/realtime", nil).WithContext(ctx)
	req.Header.Set("X-API-Key", key.Key)
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.ServeHTTP(rec, req)
	}()

	// Wait briefly for subscription to register, then broadcast an unauthorized event.
	time.Sleep(30 * time.Millisecond)
	srv.broker.Broadcast(RealtimeEvent{
		Action: ActionCreate,
		Table:  "secrets",
		Record: map[string]any{"id": 1, "owner": "someone_else"},
	})
	<-done

	scanner := bufio.NewScanner(strings.NewReader(rec.Body.String()))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "someone_else") {
			t.Fatalf("RLS ViewRule violated: unauthorized record leaked to /api/realtime: %s", line)
		}
	}
}
