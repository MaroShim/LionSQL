package backup_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"lionsql/pkg/backup"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestPITR_CorruptWAL_AtomicRollback verifies that when RestorePITR encounters a corrupt
// WAL segment or LSN gap midway through replay, it cleanly and atomically rolls back to
// the exact pre-restore state, preventing partial database corruption ([RULE:AtomicSaves]).
func TestPITR_CorruptWAL_AtomicRollback(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "lionsql_pitr_atomic_rollback_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	archiveDir := filepath.Join(tmpDir, "archive")
	baseBackupPath := filepath.Join(tmpDir, "base_backup.tar.gz")

	// 1. Create a base backup containing "base_table"
	baseEng := memengine.New()
	baseCat := catalog.New(baseEng)
	if err := baseEng.CreateTable(&storage.TableSchema{
		Name: "base_table",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("Failed to create base_table: %v", err)
	}
	sess0, _ := baseEng.NewSession()
	tx0, _ := sess0.BeginTx(storage.TxOptions{})
	_ = tx0.Insert("base_table", storage.Record{"id": storage.IntValue(1), "val": storage.StringValue("base1")})
	_ = tx0.Commit()
	sess0.Close()

	bf, err := os.Create(baseBackupPath)
	if err != nil {
		t.Fatalf("Failed to create base backup file: %v", err)
	}
	if _, err := backup.CreateBackup(bf, baseEng, baseCat); err != nil {
		t.Fatalf("Failed to write base backup: %v", err)
	}
	_ = bf.Close()
	baseEng.Close()

	// 2. Prepare WAL archive with a corrupted segment (LSN gap)
	archiver, err := backup.NewWALArchiver(archiveDir)
	if err != nil {
		t.Fatalf("NewWALArchiver failed: %v", err)
	}
	wal1Path := filepath.Join(tmpDir, "seg1.wal")
	w1, err := memengine.NewWALWriter(wal1Path, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter 1 failed: %v", err)
	}
	t0 := time.Now().UnixNano()
	_ = w1.Append(memengine.WALRecord{
		LSN:       1,
		Timestamp: t0,
		Ops: []memengine.WALOp{
			{
				Type:   memengine.OpInsert,
				Table:  "base_table",
				Key:    "2",
				Record: storage.Record{"id": storage.IntValue(2), "val": storage.StringValue("seg1_row")},
			},
		},
	})
	_ = w1.Close()
	if _, err := archiver.ArchiveSegment(wal1Path); err != nil {
		t.Fatalf("ArchiveSegment 1 failed: %v", err)
	}

	// Create seg2 with an intentional LSN gap (LSN 10 instead of contiguous LSN 2)
	wal2Path := filepath.Join(tmpDir, "seg2.wal")
	w2, err := memengine.NewWALWriter(wal2Path, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter 2 failed: %v", err)
	}
	_ = w2.Append(memengine.WALRecord{
		LSN:       10, // Non-contiguous LSN gap!
		Timestamp: t0 + 1000,
		Ops: []memengine.WALOp{
			{
				Type:   memengine.OpInsert,
				Table:  "base_table",
				Key:    "3",
				Record: storage.Record{"id": storage.IntValue(3), "val": storage.StringValue("seg2_gap_row")},
			},
		},
	})
	_ = w2.Close()
	if _, err := archiver.ArchiveSegment(wal2Path); err != nil {
		t.Fatalf("ArchiveSegment 2 failed: %v", err)
	}

	// 3. Set up Target Engine with pre-existing data
	targetEng := memengine.New()
	targetCat := catalog.New(targetEng)
	if err := targetEng.CreateTable(&storage.TableSchema{
		Name: "pre_existing_table",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "data", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("Failed to create pre_existing_table: %v", err)
	}
	sessT, _ := targetEng.NewSession()
	txT, _ := sessT.BeginTx(storage.TxOptions{})
	_ = txT.Insert("pre_existing_table", storage.Record{"id": storage.IntValue(99), "data": storage.StringValue("important_pre_existing")})
	_ = txT.Commit()
	sessT.Close()

	// 4. Attempt RestorePITR which should fail on seg2 LSN gap
	_, pitrErr := backup.RestorePITR(baseBackupPath, archiveDir, targetEng, targetCat, backup.PITROptions{
		RestoreOptions: backup.RestoreOptions{DropExisting: true, BatchSize: 1000},
	})
	if pitrErr == nil {
		t.Fatalf("Expected RestorePITR to fail on LSN gap, but it succeeded")
	}
	t.Logf("RestorePITR correctly failed with expected error: %v", pitrErr)

	// 5. Verification of Atomic Rollback:
	// The pre-existing database state must be 100% intact!
	sessVerify, _ := targetEng.NewSession()
	txVerify, _ := sessVerify.BeginTx(storage.TxOptions{ReadOnly: true})
	defer func() {
		_ = txVerify.Rollback()
		sessVerify.Close()
	}()

	rec, err := txVerify.Get("pre_existing_table", storage.IntValue(99))
	if err != nil {
		t.Fatalf("Atomic rollback violated: pre_existing_table row was lost after failed PITR! Err: %v", err)
	}
	if rec["data"].SVal != "important_pre_existing" {
		t.Fatalf("Data corruption: expected 'important_pre_existing', got %q", rec["data"].SVal)
	}

	// base_table must NOT exist in the rolled-back engine
	if _, err := targetEng.GetTable("base_table"); err == nil {
		t.Fatalf("Atomic rollback violated: base_table was left in target engine after failed PITR!")
	}
}
