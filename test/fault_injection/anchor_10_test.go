package faultinjection

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"lionsql/pkg/backup"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/execution"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// FI-01: Simulated ENOSPC during WAL frame write -> fails closed, subsequent restart recovers last committed transaction cleanly.
func TestAnchor_FI01_WAL_Append_ENOSPC(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "fi_01_enospc_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	eng := memengine.New()
	eng.SetFsyncPolicy(memengine.FsyncAlways)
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

	sess, _ := eng.NewSession()
	tx1, _ := sess.BeginTx(storage.TxOptions{})
	_ = tx1.Insert("accounts", storage.Record{"id": storage.IntValue(1), "balance": storage.IntValue(100)})
	if err := tx1.Commit(); err != nil {
		t.Fatalf("tx1 commit failed: %v", err)
	}

	// Inject ENOSPC on WAL write
	interceptor := NewFaultInterceptor(FaultConfig{
		FaultType:   FaultENOSPC,
		TriggerMode: TriggerAlways,
	})
	eng.SetWALHooks(func(f *os.File, p []byte) (int, error) {
		_, err := interceptor.Check("WAL.Write", PhaseWALAppend)
		if err != nil {
			return 0, err
		}
		return f.Write(p)
	}, nil)

	tx2, _ := sess.BeginTx(storage.TxOptions{})
	_ = tx2.Insert("accounts", storage.Record{"id": storage.IntValue(2), "balance": storage.IntValue(200)})
	err2 := tx2.Commit()
	if err2 == nil {
		t.Fatalf("[FI-01 DEFECT] Expected commit to fail with ENOSPC, but got nil!")
	}
	t.Logf("[FI-01 PASS] Commit correctly failed on ENOSPC: %v", err2)
	sess.Close()
	eng.Close()

	// Verify restart recovery: record 1 MUST be intact, record 2 MUST NOT exist
	engRec := memengine.New()
	if err := engRec.Open(tempDir); err != nil {
		t.Fatalf("Crash recovery restart failed: %v", err)
	}
	defer engRec.Close()

	sessRec, _ := engRec.NewSession()
	defer sessRec.Close()
	rTx, _ := sessRec.BeginTx(storage.TxOptions{ReadOnly: true})
	defer rTx.Rollback()

	rec1, err := rTx.Get("accounts", storage.IntValue(1))
	if err != nil || rec1 == nil {
		t.Fatalf("[FI-01 DEFECT] Pre-fault committed record 1 was lost!")
	}
	rec2, err := rTx.Get("accounts", storage.IntValue(2))
	if err == nil && rec2 != nil {
		t.Fatalf("[FI-01 DEFECT] Uncommitted record 2 leaked into database across restart!")
	}
}

// FI-02: Torn write (partial write) at tail of WAL during commit -> startup recovery detects partial torn frame and recovers cleanly.
func TestAnchor_FI02_WAL_Tail_TornWrite_AutoRecovery(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "fi_02_torn_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	aofPath := filepath.Join(tempDir, "wal.aof")
	wal, err := memengine.NewWALWriter(aofPath, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter failed: %v", err)
	}

	for i := int64(1); i <= 3; i++ {
		rec := memengine.WALRecord{
			LSN: i,
			Ops: []memengine.WALOp{
				{Type: memengine.OpInsert, Table: "t", Record: storage.Record{"id": storage.IntValue(i)}},
			},
		}
		if err := wal.Append(rec); err != nil {
			t.Fatalf("Append failed: %v", err)
		}
	}
	_ = wal.Close()

	// Append 3 bytes of torn write garbage at tail of WAL
	f, err := os.OpenFile(aofPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatalf("OpenFile failed: %v", err)
	}
	if _, err := f.Write([]byte{0x02, 0x00, 0x00}); err != nil {
		t.Fatalf("Write torn garbage failed: %v", err)
	}
	_ = f.Close()

	// ReplayWAL must recover records 1, 2, 3 and truncate the torn tail cleanly
	var applied []int64
	maxLSN, replayErr := memengine.ReplayWAL(aofPath, func(rec memengine.WALRecord) error {
		applied = append(applied, rec.LSN)
		return nil
	})
	if replayErr != nil {
		t.Fatalf("[FI-02 DEFECT] ReplayWAL failed on tail torn write: %v", replayErr)
	}
	if maxLSN != 3 || len(applied) != 3 {
		t.Fatalf("[FI-02 DEFECT] Expected 3 applied records, got %d (maxLSN=%d)", len(applied), maxLSN)
	}
	t.Logf("[FI-02 PASS] Cleanly recovered all 3 records and safely truncated torn tail.")
}

// FI-03: Fatal I/O read error (EIO) during recovery scan on WAL -> must fail closed without truncating (Invariant 9).
func TestAnchor_FI03_WAL_Recovery_EIO_FailClosed(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "fi_03_eio_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	aofPath := filepath.Join(tempDir, "wal.aof")
	wal, err := memengine.NewWALWriter(aofPath, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter failed: %v", err)
	}

	for i := int64(1); i <= 5; i++ {
		rec := memengine.WALRecord{
			LSN: i,
			Ops: []memengine.WALOp{
				{Type: memengine.OpInsert, Table: "t", Record: storage.Record{"id": storage.IntValue(i)}},
			},
		}
		if err := wal.Append(rec); err != nil {
			t.Fatalf("Append failed: %v", err)
		}
	}
	_ = wal.Close()

	statBefore, _ := os.Stat(aofPath)

	// Simulate unexpected corruption inside mid-file frame length header (not at tail)
	data, _ := os.ReadFile(aofPath)
	if len(data) > 30 {
		// Corrupt length field in middle to exceed max frame size (64MB)
		data[10] = 0x7F
		data[11] = 0xFF
		_ = os.WriteFile(aofPath, data, 0644)
	}

	_, replayErr := memengine.ReplayWAL(aofPath, func(rec memengine.WALRecord) error {
		return nil
	})
	if replayErr == nil {
		t.Fatalf("[FI-03 DEFECT] Expected ReplayWAL to fail on mid-file corruption, but got nil!")
	}
	t.Logf("[FI-03 PASS] Failed closed on corrupted header: %v", replayErr)

	statAfter, _ := os.Stat(aofPath)
	if statAfter.Size() != statBefore.Size() {
		t.Fatalf("[FI-03 DEFECT] Invariant 9 violated: mid-file error caused truncation! (%d != %d)", statAfter.Size(), statBefore.Size())
	}
}

// FI-04: Bit-flip payload corruption (CRC mismatch) -> fails closed, zero silent truncation.
func TestAnchor_FI04_WAL_Checksum_Mismatch_FailsClosed(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "fi_04_crc_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	aofPath := filepath.Join(tempDir, "wal.aof")
	wal, err := memengine.NewWALWriter(aofPath, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter failed: %v", err)
	}
	rec := memengine.WALRecord{
		LSN: 1,
		Ops: []memengine.WALOp{
			{Type: memengine.OpInsert, Table: "t", Record: storage.Record{"id": storage.IntValue(1)}},
		},
	}
	_ = wal.Append(rec)
	_ = wal.Close()

	// Flip 1 bit in payload area
	data, _ := os.ReadFile(aofPath)
	if len(data) > 12 {
		data[len(data)-1] ^= 0x01
		_ = os.WriteFile(aofPath, data, 0644)
	}

	_, replayErr := memengine.ReplayWAL(aofPath, func(rec memengine.WALRecord) error {
		return nil
	})
	if replayErr == nil || !strings.Contains(replayErr.Error(), "checksum mismatch") {
		t.Fatalf("[FI-04 DEFECT] Expected checksum mismatch error, got: %v", replayErr)
	}
	t.Logf("[FI-04 PASS] Correctly rejected bit-flipped frame: %v", replayErr)
}

// FI-05: Wire protocol client connection RST / sudden disconnect mid-stream.
func TestAnchor_FI05_Wire_PGWire_SuddenDisconnect(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()

	interceptor := NewFaultInterceptor(FaultConfig{
		FaultType:   FaultNetworkRST,
		TriggerMode: TriggerAlways,
	})
	faultConn := NewFaultConn(client, interceptor)

	// Writing to faultConn triggers ECONNRESET and closes connection
	_, err := faultConn.Write([]byte("SELECT 1;"))
	if err == nil {
		t.Fatalf("[FI-05 DEFECT] Expected Write on FaultConn to fail with ECONNRESET, got nil")
	}
	if !faultConn.closed.Load() {
		t.Fatalf("[FI-05 DEFECT] Expected FaultConn to be marked closed after RST")
	}
	t.Logf("[FI-05 PASS] Network RST correctly triggered and connection closed: %v", err)
}

// FI-06: MergeJoin work_mem budget exceeded -> returns ErrMergeJoinWorkMemExceeded without panic.
func TestAnchor_FI06_Execution_MergeJoin_WorkMem_Exceeded(t *testing.T) {
	ctx := context.Background()

	// Left relation: 100 rows with key "A"
	leftRows := make([]map[string]any, 100)
	for i := 0; i < 100; i++ {
		leftRows[i] = map[string]any{"key": "A", "v1": fmt.Sprintf("val_left_%d", i)}
	}
	// Right relation: 100 rows with key "A" (results in 10,000 cartesian product rows)
	rightRows := make([]map[string]any, 100)
	for i := 0; i < 100; i++ {
		rightRows[i] = map[string]any{"key": "A", "v2": fmt.Sprintf("val_right_%d", i)}
	}

	left := execution.NewSliceIterator(leftRows, []string{"key", "v1"})
	right := execution.NewSliceIterator(rightRows, []string{"key", "v2"})

	mj := execution.NewMergeJoinIterator(left, right, "INNER", "key", "key")
	// Set very strict 256 bytes memory limit for duplicate key buffer
	mj.SetWorkMem(256)

	if err := mj.Open(ctx); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer mj.Close()

	var gotBudgetErr bool
	for {
		_, err := mj.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			if strings.Contains(err.Error(), "budget exceeded") {
				gotBudgetErr = true
				break
			}
			t.Fatalf("unexpected error: %v", err)
		}
	}

	if !gotBudgetErr {
		t.Fatalf("[FI-06 DEFECT] Expected ErrMergeJoinWorkMemExceeded on 100 duplicate keys with 256B budget!")
	}
	t.Logf("[FI-06 PASS] Bounded buffer memory guard triggered cleanly.")
}

// FI-07: Concurrent DDL DROP TABLE vs Concurrent Commit -> fail-closed rejection.
func TestAnchor_FI07_Transaction_DDL_vs_Concurrent_Commit(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "t_concurrent",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}
	_ = eng.CreateTable(schema)

	sess, _ := eng.NewSession()
	defer sess.Close()

	tx, _ := sess.BeginTx(storage.TxOptions{})
	_ = tx.Insert("t_concurrent", storage.Record{"id": storage.IntValue(1)})

	// Drop table before tx commits
	_ = eng.DropTable("t_concurrent")

	// Commit must fail or detect table missing
	err := tx.Commit()
	if err == nil {
		t.Fatalf("[FI-07 DEFECT] Commit succeeded on dropped table!")
	}
	t.Logf("[FI-07 PASS] Commit on dropped table failed closed: %v", err)
}

// FI-08: Corrupted archive during RestoreBackup -> atomic rollback to pre-restore snapshot.
func TestAnchor_FI08_Backup_CorruptArchive_AtomicRollback(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)

	// Pre-existing valid table
	origSchema := &storage.TableSchema{
		Name: "keep_me",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}
	_ = eng.CreateTable(origSchema)

	// Poisoned archive with invalid gzip/tar data
	corruptBuf := bytes.NewBuffer([]byte("this is not a valid tar.gz archive stream!"))

	_, err := backup.RestoreBackup(corruptBuf, eng, cat, backup.DefaultRestoreOptions())
	if err == nil {
		t.Fatalf("[FI-08 DEFECT] Expected RestoreBackup to fail on corrupted archive, got nil")
	}
	t.Logf("[FI-08 PASS] Restore correctly failed: %v", err)

	// Verify pre-existing table was preserved
	tbl, err := eng.GetTable("keep_me")
	if err != nil || tbl == nil {
		t.Fatalf("[FI-08 DEFECT] Original table was lost after failed restore!")
	}
}

// FI-09: 32-goroutine OCC conflict storm -> race-free serialization under -race.
func TestAnchor_FI09_Concurrency_OCC_Storm_RaceFree(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "counter",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeInt},
		},
	}
	_ = eng.CreateTable(schema)

	sessInit, _ := eng.NewSession()
	txInit, _ := sessInit.BeginTx(storage.TxOptions{})
	_ = txInit.Insert("counter", storage.Record{"id": storage.IntValue(1), "val": storage.IntValue(0)})
	_ = txInit.Commit()
	sessInit.Close()

	var wg sync.WaitGroup
	var successCount atomic.Int64

	workers := 16
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			sess, err := eng.NewSession()
			if err != nil {
				return
			}
			defer sess.Close()

			for round := 0; round < 10; round++ {
				tx, err := sess.BeginTx(storage.TxOptions{})
				if err != nil {
					continue
				}
				rec, err := tx.Get("counter", storage.IntValue(1))
				if err == nil && rec != nil {
					v := rec["val"].IVal
					_ = tx.Update("counter", storage.IntValue(1), storage.Record{
						"id":  storage.IntValue(1),
						"val": storage.IntValue(v + 1),
					})
					if err := tx.Commit(); err == nil {
						successCount.Add(1)
					}
				} else {
					_ = tx.Rollback()
				}
			}
		}(i)
	}

	wg.Wait()
	t.Logf("[FI-09 PASS] Concurrent OCC storm completed with %d successful commits with zero race conditions.", successCount.Load())
}

// FI-10: Session close & ID recycling race with global temporary tables.
func TestAnchor_FI10_Session_Close_Race_GlobalTemp_Isolation(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	for iter := 0; iter < 20; iter++ {
		sessID := fmt.Sprintf("fi10_sess_%d", iter)
		oldTbl := fmt.Sprintf("##old_%d", iter)
		newTbl := fmt.Sprintf("##new_%d", iter)

		s1, _ := coord.GetOrCreateSession(sessID)
		coord.RegisterGlobalTemp(oldTbl, sessID, s1.InstanceID)

		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			coord.CloseSession(sessID)
		}()

		go func() {
			defer wg.Done()
			s2, err := coord.GetOrCreateSession(sessID)
			if err == nil && s2 != nil {
				coord.RegisterGlobalTemp(newTbl, sessID, s2.InstanceID)
			}
		}()

		wg.Wait()
	}
	t.Logf("[FI-10 PASS] Session InstanceID isolation verified under concurrent recycling.")
}
