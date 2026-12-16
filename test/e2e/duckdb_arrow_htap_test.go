package e2e_test

import (
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"lionsql/pkg/cdc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestE2E_DuckDB_ArrowHTAP_100K commits 100,000 rows concurrently into LionSQL's
// In-Memory OCC engine and verifies that DuckDB ingests all 100,000 rows via
// Apache Arrow IPC CDC streaming with 100% COUNT(*) and SUM(amount) parity.
func TestE2E_DuckDB_ArrowHTAP_100K(t *testing.T) {
	if os.Getenv("RUN_DUCKDB_E2E") != "1" {
		t.Skip("set RUN_DUCKDB_E2E=1 to run 100K LionSQL->DuckDB Arrow HTAP E2E test")
	}
	uvPath, err := exec.LookPath("uv")
	if err != nil {
		t.Skipf("uv not found in PATH: %v", err)
	}

	const (
		totalRows  = 100_000
		numWorkers = 8
		rowsPerW   = totalRows / numWorkers
	)

	eng := memengine.New()
	defer eng.Close()

	streamer := cdc.NewStreamer(150_000)
	defer streamer.Close()
	streamer.SetSnapshotGenerator(cdc.NewSnapshotGenerator(eng))
	eng.SetWALHook(streamer.OnWALRecord)

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "customer_id", Type: storage.TypeInt},
			{Name: "amount", Type: storage.TypeFloat},
			{Name: "status", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	srv := httptest.NewServer(streamer)
	defer srv.Close()

	duckDBFile := filepath.Join(t.TempDir(), "htap_100k.duckdb")
	workerScript := filepath.Join("..", "..", "scripts", "duckdb_arrow_worker.py")

	cmd := exec.Command(
		uvPath, "run", "--with", "duckdb", "--with", "pyarrow",
		"python", workerScript,
		"--base-url", srv.URL,
		"--table", "orders",
		"--db", duckDBFile,
		"--expect-rows", fmt.Sprintf("%d", totalRows),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	killWorker := func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	defer killWorker()

	type cmdRes struct {
		out []byte
		err error
	}
	resCh := make(chan cmdRes, 1)
	go func() {
		out, runErr := cmd.CombinedOutput()
		resCh <- cmdRes{out: out, err: runErr}
	}()

	// Wait deterministically for the DuckDB worker to subscribe before committing
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if streamer.SubscriberCount() == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if streamer.SubscriberCount() != 1 {
		killWorker()
		t.Fatalf("DuckDB worker did not subscribe within timeout")
	}

	// Commit 100,000 rows concurrently in batches of 100 rows per transaction
	start := time.Now()
	var wg sync.WaitGroup
	errCh := make(chan error, numWorkers)
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			sess, sErr := eng.NewSession()
			if sErr != nil {
				errCh <- sErr
				return
			}
			defer sess.Close()

			baseID := workerID * rowsPerW
			const txBatch = 100
			for offset := 0; offset < rowsPerW; offset += txBatch {
				tx, txErr := sess.BeginTx(storage.TxOptions{})
				if txErr != nil {
					errCh <- txErr
					return
				}
				for j := 0; j < txBatch; j++ {
					id := int64(baseID + offset + j + 1)
					rec := storage.Record{
						"id":          storage.IntValue(id),
						"customer_id": storage.IntValue(1000 + (id % 500)),
						"amount":      storage.FloatValue(10.0),
						"status":      storage.StringValue("PAID"),
					}
					if iErr := tx.Insert("orders", rec); iErr != nil {
						_ = tx.Rollback()
						errCh <- iErr
						return
					}
				}
				if cErr := tx.Commit(); cErr != nil {
					errCh <- cErr
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		if e != nil {
			killWorker()
			t.Fatalf("concurrent insert error: %v", e)
		}
	}
	commitElapsed := time.Since(start)

	select {
	case res := <-resCh:
		totalElapsed := time.Since(start)
		if res.err != nil {
			t.Fatalf("DuckDB 100K worker failed (dropped=%d): %v\nOutput:\n%s",
				streamer.DroppedCount(), res.err, string(res.out))
		}
		outStr := string(res.out)
		t.Logf("100K OLTP commit=%v, total E2E (incl. DuckDB ingestion)=%v, dropped=%d, output=%s",
			commitElapsed, totalElapsed, streamer.DroppedCount(), strings.TrimSpace(outStr))

		want := "INGESTED=100000 DUCKDB_COUNT=100000 DUCKDB_SUM=1000000.00"
		if !strings.Contains(outStr, want) {
			t.Fatalf("expected output to contain %q, got %q", want, outStr)
		}
	case <-time.After(30 * time.Second):
		killWorker()
		t.Fatalf("DuckDB 100K E2E test timed out (dropped=%d)", streamer.DroppedCount())
	}
}
