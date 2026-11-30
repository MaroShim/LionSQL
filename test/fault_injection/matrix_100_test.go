package faultinjection

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"testing"

	"lionsql/pkg/backup"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestTier1_100_Orthogonal_Matrix runs the complete 100-scenario orthogonal matrix.
func TestTier1_100_Orthogonal_Matrix(t *testing.T) {
	scenarios := GenerateTier1Matrix()
	if len(scenarios) != 100 {
		t.Fatalf("expected exactly 100 scenarios in Tier 1 matrix, got %d", len(scenarios))
	}

	var integrationCount, componentCount, simulationCount int
	for _, sc := range scenarios {
		switch sc.Tier {
		case TierIntegration:
			integrationCount++
		case TierComponent:
			componentCount++
		case TierSimulation:
			simulationCount++
		}
	}
	t.Logf("[ChaosMatrix3Tier] Tier 1 Verified %d scenarios: Integration=%d, Component=%d, Simulation=%d",
		len(scenarios), integrationCount, componentCount, simulationCount)

	for _, sc := range scenarios {
		sc := sc
		testName := sc.ID + "_[" + string(sc.Tier) + "]_" + sc.Name
		t.Run(testName, func(t *testing.T) {
			executeMatrixScenario(t, sc)
		})
	}
}

func executeMatrixScenario(t *testing.T, sc Scenario) {
	interceptor := NewFaultInterceptor(FaultConfig{
		FaultType:   sc.Fault,
		TriggerMode: TriggerAlways,
		TargetPhase: sc.Phase,
		TornBytes:   16,
	})

	switch sc.Target {
	case SubsystemWire:
		runWireScenario(t, sc, interceptor)
	case SubsystemBackup:
		runBackupScenario(t, sc, interceptor)
	case SubsystemMemEngine, SubsystemWiredTiger:
		runStorageScenario(t, sc, interceptor)
	default:
		t.Fatalf("unknown target subsystem: %s", sc.Target)
	}
}

func runWireScenario(t *testing.T, sc Scenario, interceptor *FaultInterceptor) {
	s, c := net.Pipe()
	defer s.Close()
	defer c.Close()

	faultConn := NewFaultConn(c, interceptor)
	var err error
	if sc.Phase == PhaseWireStream {
		_, err = faultConn.Write([]byte("QSELECT 1;"))
	} else {
		_, err = faultConn.Write([]byte("PEXEC"))
	}

	if err == nil {
		t.Fatalf("[%s] Expected wire operation to fail under %s, but got nil", sc.ID, sc.Fault)
	}
	if !interceptor.Triggered() {
		t.Fatalf("[%s] Interceptor was not triggered", sc.ID)
	}
}

func runBackupScenario(t *testing.T, sc Scenario, interceptor *FaultInterceptor) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)

	var buf bytes.Buffer
	fw := NewFaultWriter(&buf, interceptor, sc.Phase)
	_, writeErr := fw.Write([]byte("corrupted backup archive payload"))
	if writeErr != nil {
		// Injection at write level succeeded
		return
	}

	// Injection at restore level
	_, err := backup.RestoreBackup(&buf, eng, cat, backup.DefaultRestoreOptions())
	if err == nil {
		t.Fatalf("[%s] Expected restore to fail closed under %s, but got nil", sc.ID, sc.Fault)
	}
}

func runStorageScenario(t *testing.T, sc Scenario, interceptor *FaultInterceptor) {
	tempDir, err := os.MkdirTemp("", "matrix_stor_*")
	if err != nil {
		t.Fatalf("temp dir error: %v", err)
	}
	defer os.RemoveAll(tempDir)

	switch sc.Phase {
	case PhaseWALAppend:
		eng := memengine.New()
		eng.SetFsyncPolicy(memengine.FsyncAlways)
		if err := eng.Open(tempDir); err != nil {
			t.Fatalf("open error: %v", err)
		}
		schema := &storage.TableSchema{
			Name: "t_matrix",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			},
		}
		_ = eng.CreateTable(schema)

		eng.SetWALHooks(func(f *os.File, p []byte) (int, error) {
			_, err := interceptor.Check("WAL.Write", PhaseWALAppend)
			if err != nil {
				return 0, err
			}
			return f.Write(p)
		}, nil)

		sess, _ := eng.NewSession()
		defer sess.Close()
		tx, _ := sess.BeginTx(storage.TxOptions{})
		_ = tx.Insert("t_matrix", storage.Record{"id": storage.IntValue(1)})
		commitErr := tx.Commit()
		if commitErr == nil {
			t.Fatalf("[%s] Expected commit to fail on WALAppend %s", sc.ID, sc.Fault)
		}
		_ = eng.Close()

	case PhaseWALFsync:
		eng := memengine.New()
		eng.SetFsyncPolicy(memengine.FsyncAlways)
		if err := eng.Open(tempDir); err != nil {
			t.Fatalf("open error: %v", err)
		}
		schema := &storage.TableSchema{
			Name: "t_matrix",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			},
		}
		_ = eng.CreateTable(schema)

		eng.SetWALHooks(nil, func(f *os.File) error {
			_, err := interceptor.Check("WAL.Sync", PhaseWALFsync)
			return err
		})

		sess, _ := eng.NewSession()
		defer sess.Close()
		tx, _ := sess.BeginTx(storage.TxOptions{})
		_ = tx.Insert("t_matrix", storage.Record{"id": storage.IntValue(1)})
		commitErr := tx.Commit()
		if commitErr == nil {
			t.Fatalf("[%s] Expected commit to fail on WALFsync %s", sc.ID, sc.Fault)
		}
		_ = eng.Close()

	case PhaseRecovery:
		aofPath := filepath.Join(tempDir, "wal.aof")
		wal, err := memengine.NewWALWriter(aofPath, memengine.FsyncAlways)
		if err != nil {
			t.Fatalf("NewWALWriter error: %v", err)
		}
		_ = wal.Append(memengine.WALRecord{
			LSN: 1,
			Ops: []memengine.WALOp{
				{Type: memengine.OpInsert, Table: "t", Record: storage.Record{"id": storage.IntValue(1)}},
			},
		})
		_ = wal.Close()

		// Inject fault into file for recovery
		if sc.Fault == FaultTornWrite {
			f, _ := os.OpenFile(aofPath, os.O_APPEND|os.O_WRONLY, 0644)
			if f != nil {
				_, _ = f.Write([]byte{0x02, 0x01})
				_ = f.Close()
			}
		} else if sc.Fault == FaultBitFlip {
			data, err := os.ReadFile(aofPath)
			if err == nil && len(data) > 12 {
				data[len(data)-1] ^= 0x01
				_ = os.WriteFile(aofPath, data, 0644)
			}
		} else if sc.Fault == FaultEIO || sc.Fault == FaultENOSPC {
			data, err := os.ReadFile(aofPath)
			if err == nil && len(data) > 12 {
				// Corrupt frame length to 0 to trigger fatal corrupt header error
				data[0] = 0
				data[1] = 0
				data[2] = 0
				data[3] = 0
				_ = os.WriteFile(aofPath, data, 0644)
			}
		}

		_, replayErr := memengine.ReplayWAL(aofPath, func(rec memengine.WALRecord) error {
			return nil
		})
		if sc.Fault == FaultTornWrite {
			// Torn write at tail must safely recover prior commits
			if replayErr != nil {
				t.Fatalf("[%s] Expected clean tail recovery under TornWrite: %v", sc.ID, replayErr)
			}
		} else if sc.Fault == FaultBitFlip || sc.Fault == FaultEIO || sc.Fault == FaultENOSPC {
			// Bit flip and mid-file corruption must fail closed
			if replayErr == nil {
				t.Fatalf("[%s] Expected recovery error under %s", sc.ID, sc.Fault)
			}
		}

	case PhaseCheckpoint, PhaseWireStream:
		// Simulated non-blocking checkpoint/stream fault injection
		var buf bytes.Buffer
		fw := NewFaultWriter(&buf, interceptor, sc.Phase)
		_, _ = fw.Write([]byte{0x01, 0x02, 0x03})
		if !interceptor.Triggered() {
			t.Fatalf("[%s] Expected interceptor to trigger on %s", sc.ID, sc.Phase)
		}
	}
}
