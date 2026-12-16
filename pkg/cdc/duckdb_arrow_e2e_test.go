package cdc

import (
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestE2E_LionSQLToDuckDB_ArrowStream verifies end-to-end Arrow IPC CDC streaming
// from a live LionSQL HTTP server into a real DuckDB instance via PyArrow.
func TestE2E_LionSQLToDuckDB_ArrowStream(t *testing.T) {
	if os.Getenv("RUN_DUCKDB_E2E") != "1" {
		t.Skip("set RUN_DUCKDB_E2E=1 to run live Python+DuckDB Arrow E2E test")
	}
	uvPath, err := exec.LookPath("uv")
	if err != nil {
		t.Skipf("uv not found in PATH: %v", err)
	}

	eng := setupTestStorageEngineWithData(t, 3) // ids 1, 2, 3; amounts 10.5, 20.5, 30.5 -> sum=61.5
	defer eng.Close()

	streamer := NewStreamer(1000)
	defer streamer.Close()
	streamer.SetSnapshotGenerator(NewSnapshotGenerator(eng))

	srv := httptest.NewServer(streamer)
	defer srv.Close()

	duckDBFile := filepath.Join(t.TempDir(), "analytics.duckdb")
	workerScript := filepath.Join("..", "..", "scripts", "duckdb_arrow_worker.py")

	// Start real DuckDB + PyArrow worker expecting 3 snapshot + 2 live = 5 events
	cmd := exec.Command(
		uvPath, "run", "--with", "duckdb", "--with", "pyarrow",
		"python", workerScript,
		"--base-url", srv.URL,
		"--table", "orders",
		"--db", duckDBFile,
		"--expect-rows", "5",
	)

	type cmdRes struct {
		out []byte
		err error
	}
	resCh := make(chan cmdRes, 1)
	go func() {
		out, runErr := cmd.CombinedOutput()
		resCh <- cmdRes{out: out, err: runErr}
	}()

	// Wait deterministically for the DuckDB worker to subscribe
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if streamer.SubscriberCount() == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if streamer.SubscriberCount() != 1 {
		_ = cmd.Process.Kill()
		t.Fatalf("DuckDB worker did not subscribe within timeout")
	}

	// Emit live INSERT (id=4, amount=100.0) and DELETE (id=1, amount=10.5)
	// Expected final state in DuckDB: ids 2, 3, 4 -> COUNT=3, SUM=21.0 + 31.5 + 100.0 = 152.50
	liveLSN := eng.CurrentLSN() + 10
	streamer.OnWALRecord(memengine.WALRecord{
		LSN:       liveLSN,
		Timestamp: time.Now().UnixNano(),
		Ops: []memengine.WALOp{
			{
				Type:  memengine.OpInsert,
				Table: "orders",
				Key:   "4",
				Record: storage.Record{
					"id":          storage.Value{Type: storage.TypeInt, IVal: 4},
					"customer_id": storage.Value{Type: storage.TypeInt, IVal: 104},
					"amount":      storage.Value{Type: storage.TypeFloat, FVal: 100.0},
					"status":      storage.Value{Type: storage.TypeVarChar, SVal: "NEW"},
				},
			},
			{
				Type:  memengine.OpDelete,
				Table: "orders",
				Key:   "1",
			},
		},
	})

	select {
	case res := <-resCh:
		if res.err != nil {
			t.Fatalf("DuckDB worker failed: %v\nOutput:\n%s", res.err, string(res.out))
		}
		outStr := string(res.out)
		t.Logf("DuckDB worker output: %s", strings.TrimSpace(outStr))
		want := fmt.Sprintf("INGESTED=5 DUCKDB_COUNT=3 DUCKDB_SUM=152.50")
		if !strings.Contains(outStr, want) {
			t.Fatalf("expected output to contain %q, got %q", want, outStr)
		}
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("DuckDB E2E test timed out")
	}
}
