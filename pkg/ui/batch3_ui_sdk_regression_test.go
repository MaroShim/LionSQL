package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch3_DashboardAndSDK_ContractRegression(t *testing.T) {
	dashBytes, err := os.ReadFile("dashboard.html")
	if err != nil {
		t.Fatalf("failed to read dashboard.html: %v", err)
	}
	dash := string(dashBytes)

	if strings.Contains(dash, "getAuthHeaders(") {
		t.Fatalf("dashboard.html must not call undefined getAuthHeaders()")
	}
	if strings.Contains(dash, "onTableChange(") {
		t.Fatalf("dashboard.html must not call undefined onTableChange()")
	}
	for _, want := range []string{
		"authFetch('/api/admin/perf-wizard')",
		"f.child_columns",
		"fk.parent_table",
		"loadCurrentTable();",
		"/api/realtime?token=",
	} {
		if !strings.Contains(dash, want) {
			t.Fatalf("dashboard.html missing expected contract %q", want)
		}
	}

	sdkBytes, err := os.ReadFile(filepath.Join("..", "api", "sdk", "lionsql.js"))
	if err != nil {
		t.Fatalf("failed to read lionsql.js: %v", err)
	}
	sdk := string(sdkBytes)
	if strings.Contains(sdk, "/api/procedures/execute") {
		t.Fatalf("lionsql.js must not call nonexistent /api/procedures/execute")
	}
	for _, want := range []string{
		"/api/procs/${encodeURIComponent(procName)}/exec",
		"addEventListener('record_change'",
		"headers['X-API-Key'] = this.token",
		"this.eventSource.close()",
	} {
		if !strings.Contains(sdk, want) {
			t.Fatalf("lionsql.js missing expected contract %q", want)
		}
	}
}
