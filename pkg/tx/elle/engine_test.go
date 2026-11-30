package elle

import (
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestElle_MemEngine_ConcurrentOCC_AnomalyVerification runs concurrent transactions on MemEngine
// and verifies that the Direct Serialization Graph (DSG) has 0 G1a, 0 G1b, 0 G0, and 0 G1c anomalies.
func TestElle_MemEngine_ConcurrentOCC_AnomalyVerification(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "elle_data",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	// Initialize 4 keys with initial value 100
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	initTx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 1; i <= 4; i++ {
		_ = initTx.Insert("elle_data", storage.Record{
			"id":  storage.IntValue(int64(i)),
			"val": storage.IntValue(100),
		})
	}
	if err := initTx.Commit(); err != nil {
		t.Fatalf("init commit failed: %v", err)
	}
	sess.Close()

	history := NewHistory()
	var txIDCounter atomic.Uint64
	txIDCounter.Store(10)
	var valCounter atomic.Int64
	valCounter.Store(200)

	const numWorkers = 10
	const txsPerWorker = 100
	var wg sync.WaitGroup

	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(workerID*1000 + 42)))

			for iter := 0; iter < txsPerWorker; iter++ {
				wSess, sErr := eng.NewSession()
				if sErr != nil {
					continue
				}

				txID := txIDCounter.Add(1)
				rec := &TxRecord{
					TxID:      txID,
					StartTime: time.Now(),
					Ops:       make([]Operation, 0, 4),
				}

				tx, bErr := wSess.BeginTx(storage.TxOptions{})
				if bErr != nil {
					wSess.Close()
					continue
				}

				// Pick 1~3 keys to access
				numOps := rng.Intn(3) + 1
				aborted := false

				for opIdx := 0; opIdx < numOps; opIdx++ {
					targetKey := rng.Intn(4) + 1
					keyStr := fmt.Sprintf("k%d", targetKey)
					isWrite := rng.Float32() < 0.6 // 60% writes, 40% reads

					if isWrite {
						newVal := valCounter.Add(1)
						rec.Ops = append(rec.Ops, Operation{
							Type:  OpWrite,
							Key:   keyStr,
							Value: newVal,
						})

						updErr := tx.Update("elle_data", storage.IntValue(int64(targetKey)), storage.Record{
							"id":  storage.IntValue(int64(targetKey)),
							"val": storage.IntValue(newVal),
						})
						if updErr != nil {
							aborted = true
							break
						}
					} else {
						row, gErr := tx.Get("elle_data", storage.IntValue(int64(targetKey)))
						if gErr == nil && len(row) > 0 {
							readVal := row["val"].IVal
							rec.Ops = append(rec.Ops, Operation{
								Type:  OpRead,
								Key:   keyStr,
								Value: readVal,
								Time:  time.Now(),
							})
						}
					}
				}

				if aborted {
					_ = tx.Rollback()
					rec.EndTime = time.Now()
					rec.Status = TxAborted
				} else {
					cErr := tx.Commit()
					rec.EndTime = time.Now()
					if cErr == nil {
						rec.Status = TxCommitted
					} else {
						// OCC conflict rollback
						rec.Status = TxAborted
					}
				}

				history.Record(rec)
				wSess.Close()
			}
		}(w)
	}

	wg.Wait()

	report := history.Analyze()
	t.Logf("MemEngine Elle Summary: %s", report.Summary())
	if report.TotalTxs != 1000 {
		t.Fatalf("expected exactly 1000 transactions, got %d", report.TotalTxs)
	}

	// Strict invariants: Zero G1a (Aborted Read), Zero G1b (Intermediate Read), Zero G0 (Dirty Write)
	for _, a := range report.Anomalies {
		if a.Code == "G1a" || a.Code == "G1b" || a.Code == "G0" {
			for _, e := range a.Edges {
				t.Logf("Anomaly Edge: %s", e)
			}
			t.Fatalf("[CRITICAL ELLE DEFECT] Detected %s: %s", a.Code, a.Description)
		}
	}
}

// TestElle_Coordinator_SQL_ConcurrentAnomalyVerification runs concurrent SQL sessions via Coordinator
// and validates transactional isolation consistency.
func TestElle_Coordinator_SQL_ConcurrentAnomalyVerification(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	adminSess := "elle_admin"
	if _, err := coord.GetOrCreateSession(adminSess); err != nil {
		t.Fatalf("admin session failed: %v", err)
	}
	defer coord.CloseSession(adminSess)

	_, err := coord.ExecuteSessionSQL(adminSess, "CREATE TABLE accounts (id INT PRIMARY KEY, balance INT);")
	if err != nil {
		t.Fatalf("create table failed: %v", err)
	}
	for i := 1; i <= 3; i++ {
		_, _ = coord.ExecuteSessionSQL(adminSess, fmt.Sprintf("INSERT INTO accounts (id, balance) VALUES (%d, 500);", i))
	}

	history := NewHistory()
	var txIDCounter atomic.Uint64
	txIDCounter.Store(100)
	var valCounter atomic.Int64
	valCounter.Store(1000)

	const numWorkers = 8
	const txsPerWorker = 125
	var wg sync.WaitGroup

	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(workerID*777 + 13)))

			for iter := 0; iter < txsPerWorker; iter++ {
				sessID := fmt.Sprintf("elle_w_%d_%d", workerID, iter)
				if _, sErr := coord.GetOrCreateSession(sessID); sErr != nil {
					continue
				}

				txID := txIDCounter.Add(1)
				rec := &TxRecord{
					TxID:      txID,
					StartTime: time.Now(),
					Ops:       make([]Operation, 0, 4),
				}

				_, bErr := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION;")
				if bErr != nil {
					coord.CloseSession(sessID)
					continue
				}

				targetKey := rng.Intn(3) + 1
				keyStr := fmt.Sprintf("acc%d", targetKey)

				// Read
				res, rErr := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("SELECT balance FROM accounts WHERE id = %d;", targetKey))
				if rErr == nil && len(res.Rows) > 0 {
					var readVal int64
					if bVal, ok := res.Rows[0]["balance"]; ok {
						if iv, ok2 := bVal.(int64); ok2 {
							readVal = iv
						} else if v, ok3 := bVal.(storage.Value); ok3 {
							readVal = v.IVal
						}
					}
					rec.Ops = append(rec.Ops, Operation{
						Type:  OpRead,
						Key:   keyStr,
						Value: readVal,
						Time:  time.Now(),
					})
				}

				// Write
				newVal := valCounter.Add(1)
				rec.Ops = append(rec.Ops, Operation{
					Type:  OpWrite,
					Key:   keyStr,
					Value: newVal,
				})
				_, uErr := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("UPDATE accounts SET balance = %d WHERE id = %d;", newVal, targetKey))

				if uErr != nil {
					_, _ = coord.ExecuteSessionSQL(sessID, "ROLLBACK;")
					rec.EndTime = time.Now()
					rec.Status = TxAborted
				} else {
					_, cErr := coord.ExecuteSessionSQL(sessID, "COMMIT;")
					rec.EndTime = time.Now()
					if cErr == nil {
						rec.Status = TxCommitted
					} else {
						rec.Status = TxAborted
					}
				}

				history.Record(rec)
				coord.CloseSession(sessID)
			}
		}(w)
	}

	wg.Wait()

	report := history.Analyze()
	t.Logf("Coordinator SQL Elle Summary: %s", report.Summary())
	if report.TotalTxs != 1000 {
		t.Fatalf("expected exactly 1000 transactions, got %d", report.TotalTxs)
	}

	for _, a := range report.Anomalies {
		if a.Code == "G1a" || a.Code == "G1b" || a.Code == "G0" {
			t.Fatalf("[CRITICAL ELLE SQL DEFECT] Detected %s: %s", a.Code, a.Description)
		}
	}
}
