package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestHandleRunCronNow_DeletedDuringExecutionReturns404(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer(cat, eng)
	defer srv.Close()

	jobID := "self-delete"
	srv.crons = NewCronScheduler(func(ctx context.Context, cmdType, cmd string) error {
		// Simulate concurrent deletion of the job right before RunJobNow finishes.
		srv.crons.DeleteJob(jobID)
		return nil
	})
	if err := srv.crons.AddJob(&CronJob{
		ID:          jobID,
		Name:        "self-delete",
		Schedule:    "* * * * *",
		CommandType: "sql",
		Command:     "SELECT 1",
		Enabled:     true,
	}); err != nil {
		t.Fatalf("AddJob: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/crons/"+jobID+"/run", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 Not Found when cron job is deleted mid-run, got %d: %s", rec.Code, rec.Body.String())
	}
}
