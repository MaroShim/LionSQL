package memengine_test

import (
	"sync"
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestFault_AOF_Rewrite_Concurrent_Commit verifies T2 from Core DBMS Technical Audit:
// When RewriteAOF runs concurrently with high-frequency commits, the SnapshotLSN
// and table snapshot must match atomically. Reopening the engine must replay WAL
// with ZERO duplicate executions and ZERO lost updates ([RULE:ConflictPrevention], [RULE:AtomicSaves]).
func TestFault_AOF_Rewrite_Concurrent_Commit(t *testing.T) {
	tempDir := t.TempDir()

	opts := memengine.Options{
		EnableAOF:   true,
		FsyncPolicy: memengine.FsyncEverySec,
	}
	eng := memengine.NewWithOptions(opts)
	if err := eng.Open(tempDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	schema := &storage.TableSchema{
		Name: "accounts",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "balance", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	// 1. Seed initial row: id=1, balance=0
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := tx.Insert("accounts", storage.Record{"id": storage.IntValue(1), "balance": storage.IntValue(0)}); err != nil {
		t.Fatalf("Seed insert failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Seed commit failed: %v", err)
	}

	// 2. Concurrently commit 50 increments while RewriteAOF executes
	var wg sync.WaitGroup
	numWorkers := 5
	incrementsPerWorker := 10
	totalIncrements := numWorkers * incrementsPerWorker

	startCh := make(chan struct{})

	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			wSess, sErr := eng.NewSession()
			if sErr != nil {
				t.Errorf("worker %d NewSession failed: %v", workerID, sErr)
				return
			}
			defer wSess.Close()

			<-startCh

			for i := 0; i < incrementsPerWorker; i++ {
				for {
					wTx, bErr := wSess.BeginTx(storage.TxOptions{})
					if bErr != nil {
						t.Errorf("worker %d BeginTx failed: %v", workerID, bErr)
						return
					}
					rec, gErr := wTx.Get("accounts", storage.IntValue(1))
					if gErr != nil {
						_ = wTx.Rollback()
						continue
					}
					curBal := rec["balance"].IVal
					uErr := wTx.Update("accounts", storage.IntValue(1), storage.Record{
						"id":      storage.IntValue(1),
						"balance": storage.IntValue(curBal + 1),
					})
					if uErr != nil {
						_ = wTx.Rollback()
						continue
					}
					if cErr := wTx.Commit(); cErr != nil {
						_ = wTx.Rollback()
						continue
					}
					break
				}
			}
		}(w)
	}

	close(startCh)

	// Run RewriteAOF multiple times during concurrent writes
	for r := 0; r < 3; r++ {
		if rwErr := eng.RewriteAOF(); rwErr != nil {
			t.Fatalf("RewriteAOF failed: %v", rwErr)
		}
	}

	wg.Wait()

	// 3. Verify in-memory state before closing
	checkTx, _ := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	recBeforeClose, err := checkTx.Get("accounts", storage.IntValue(1))
	_ = checkTx.Rollback()
	if err != nil || recBeforeClose == nil {
		t.Fatalf("Failed to read account before close: %v", err)
	}
	expectedBalance := recBeforeClose["balance"].IVal
	if expectedBalance != int64(totalIncrements) {
		t.Fatalf("Expected balance %d before close, got %d", totalIncrements, expectedBalance)
	}

	sess.Close()
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close failed: %v", err)
	}

	// 4. Reopen engine on the same data directory (triggers snapshot recovery + WAL replay)
	engRecovered := memengine.NewWithOptions(opts)
	if err := engRecovered.Open(tempDir); err != nil {
		t.Fatalf("Recovered Open failed: %v", err)
	}
	defer engRecovered.Close()

	sessRec, err := engRecovered.NewSession()
	if err != nil {
		t.Fatalf("Recovered NewSession failed: %v", err)
	}
	defer sessRec.Close()

	txRec, err := sessRec.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("Recovered BeginTx failed: %v", err)
	}
	recRecovered, err := txRec.Get("accounts", storage.IntValue(1))
	_ = txRec.Rollback()
	if err != nil || recRecovered == nil {
		t.Fatalf("Failed to read account after recovery: %v", err)
	}

	actualBalance := recRecovered["balance"].IVal
	if actualBalance != expectedBalance {
		t.Fatalf("[T2 DEFECT] AOF Recovery data mismatch! Before close: balance=%d, after recovery: balance=%d (duplicate replay or lost updates detected!)",
			expectedBalance, actualBalance)
	}

	t.Logf("[T2 PASS] AOF recovery 100%% accurate across %d concurrent commits and RewriteAOF: final balance = %d",
		totalIncrements, actualBalance)
}
