package backup_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lionsql/pkg/backup"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestWALArchiver_Regression_P0_15_ConcurrentWriteTruncateLoss verifies that
// concurrent transaction writes during RotateAndArchive are NEVER truncated or lost.
func TestWALArchiver_Regression_P0_15_ConcurrentWriteTruncateLoss(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "lionsql_p0_15_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	archiveDir := filepath.Join(tmpDir, "wal_archive")
	walPath := filepath.Join(tmpDir, "active.wal")

	archiver, err := backup.NewWALArchiver(archiveDir)
	if err != nil {
		t.Fatalf("NewWALArchiver failed: %v", err)
	}

	writer, err := memengine.NewWALWriter(walPath, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter failed: %v", err)
	}
	defer writer.Close()

	// Initial batch: write 50 records
	t0 := time.Now().UnixNano()
	for i := int64(1); i <= 50; i++ {
		err := writer.Append(memengine.WALRecord{
			LSN:       i,
			Timestamp: t0 + i*1000,
			Ops: []memengine.WALOp{
				{
					Type:  memengine.OpInsert,
					Table: "accounts",
					Key:   fmt.Sprintf("%d", i),
					Record: storage.Record{
						"id":   storage.IntValue(i),
						"name": storage.StringValue(fmt.Sprintf("user_%d", i)),
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("Initial Append failed: %v", err)
		}
	}

	// Now launch concurrent writer while RotateAndArchive is running
	var stopWrite atomic.Bool
	var writtenCount atomic.Int64
	writtenCount.Store(50) // initial 50 records

	var writerWg sync.WaitGroup
	writerWg.Add(1)

	go func() {
		defer writerWg.Done()
		currLSN := int64(51)
		for !stopWrite.Load() {
			err := writer.Append(memengine.WALRecord{
				LSN:       currLSN,
				Timestamp: time.Now().UnixNano(),
				Ops: []memengine.WALOp{
					{
						Type:  memengine.OpInsert,
						Table: "accounts",
						Key:   fmt.Sprintf("%d", currLSN),
						Record: storage.Record{
							"id":   storage.IntValue(currLSN),
							"name": storage.StringValue(fmt.Sprintf("user_%d", currLSN)),
						},
					},
				},
			})
			if err == nil {
				writtenCount.Store(currLSN)
				currLSN++
			}
			time.Sleep(100 * time.Microsecond)
		}
	}()

	// Perform RotateAndArchive
	time.Sleep(2 * time.Millisecond) // let concurrent writer start
	seg, err := archiver.RotateAndArchive(writer, walPath)
	if err != nil {
		t.Fatalf("RotateAndArchive failed: %v", err)
	}

	// Stop concurrent writer
	stopWrite.Store(true)
	writerWg.Wait()

	totalExpected := writtenCount.Load()

	// Now count records:
	// 1. Records in archived segment
	archivedCount := seg.RecordCount

	// 2. Records remaining in active WAL (or secondary archive)
	var activeCount int64
	_, _ = memengine.ReplayWAL(walPath, func(rec memengine.WALRecord) error {
		activeCount++
		return nil
	})

	totalFound := archivedCount + activeCount
	t.Logf("[P0-15 Audit] Expected total: %d, Archived: %d, Active WAL: %d (Sum: %d)",
		totalExpected, archivedCount, activeCount, totalFound)

	if totalFound != totalExpected {
		t.Fatalf("[P0-15 CRITICAL DATA LOSS DETECTED] Total expected transactions=%d, but only found=%d (Archived=%d, Active=%d). Lost %d transactions due to Truncate race!",
			totalExpected, totalFound, archivedCount, activeCount, totalExpected-totalFound)
	}
}

// TestWALArchiver_PreserveRotatedSegmentOnFailure verifies that if ArchiveSegment fails,
// the original rotated WAL file (.frozen.*) is NEVER removed and remains intact on disk.
func TestWALArchiver_PreserveRotatedSegmentOnFailure(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "lionsql_wal_preserve_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	archiveDir := filepath.Join(tmpDir, "wal_archive")
	walPath := filepath.Join(tmpDir, "active.wal")

	archiver, err := backup.NewWALArchiver(archiveDir)
	if err != nil {
		t.Fatalf("NewWALArchiver failed: %v", err)
	}

	writer, err := memengine.NewWALWriter(walPath, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter failed: %v", err)
	}
	defer writer.Close()

	// Write 10 records to active WAL
	t0 := time.Now().UnixNano()
	for i := int64(1); i <= 10; i++ {
		err := writer.Append(memengine.WALRecord{
			LSN:       i,
			Timestamp: t0 + i*1000,
			Ops: []memengine.WALOp{
				{
					Type:  memengine.OpInsert,
					Table: "orders",
					Key:   fmt.Sprintf("%d", i),
					Record: storage.Record{
						"id":    storage.IntValue(i),
						"price": storage.IntValue(i * 100),
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("Append failed: %v", err)
		}
	}

	// Make archive directory read-only so archiving fails when creating temporary copy
	if err := os.Chmod(archiveDir, 0555); err != nil {
		t.Fatalf("Chmod failed: %v", err)
	}
	defer os.Chmod(archiveDir, 0755)

	// Attempt RotateAndArchive - this MUST fail because archiveDir is read-only
	_, err = archiver.RotateAndArchive(writer, walPath)
	if err == nil {
		t.Fatalf("Expected RotateAndArchive to fail on read-only archiveDir, but succeeded")
	}

	// Inspect tmpDir to check if any .frozen file exists
	matches, err := filepath.Glob(filepath.Join(tmpDir, "active.wal.frozen.*"))
	if err != nil {
		t.Fatalf("Glob failed: %v", err)
	}

	if len(matches) == 0 {
		t.Fatalf("[DATA LOSS BUG DETECTED] Rotated WAL segment was deleted even though archiving failed!")
	}

	// Verify that the preserved frozen segment can be replayed completely
	var replayedCount int64
	_, err = memengine.ReplayWAL(matches[0], func(rec memengine.WALRecord) error {
		replayedCount++
		return nil
	})
	if err != nil {
		t.Fatalf("Replay preserved WAL failed: %v", err)
	}
	if replayedCount != 10 {
		t.Fatalf("Expected 10 records in preserved frozen WAL, got %d", replayedCount)
	}
}

// TestRegression_WALArchivePermissions verifies TASK-SEC-04:
// WAL archive segments must be written with strict 0600 permissions to protect sensitive WAL data ([RULE:PathSecurity]).
func TestRegression_WALArchivePermissions(t *testing.T) {
	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "wal_archive")
	walPath := filepath.Join(tmpDir, "active.wal")

	archiver, err := backup.NewWALArchiver(archiveDir)
	if err != nil {
		t.Fatalf("NewWALArchiver failed: %v", err)
	}

	writer, err := memengine.NewWALWriter(walPath, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter failed: %v", err)
	}
	defer writer.Close()

	if err := writer.Append(memengine.WALRecord{
		LSN:       1,
		Timestamp: time.Now().UnixNano(),
		Ops: []memengine.WALOp{
			{
				Type:  memengine.OpInsert,
				Table: "test",
				Key:   "1",
				Record: storage.Record{
					"id": storage.IntValue(1),
				},
			},
		},
	}); err != nil {
		t.Fatalf("Append failed: %v", err)
	}

	seg, err := archiver.RotateAndArchive(writer, walPath)
	if err != nil {
		t.Fatalf("RotateAndArchive failed: %v", err)
	}

	stat, err := os.Stat(seg.Path)
	if err != nil {
		t.Fatalf("failed to stat archived segment: %v", err)
	}
	if stat.Mode().Perm() != 0600 {
		t.Fatalf("expected archived segment permission 0600, got %04o", stat.Mode().Perm())
	}
}

func TestWALArchiver_CorruptManifestFailClosed(t *testing.T) {
	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "wal_archive")
	walPath := filepath.Join(tmpDir, "active.wal")

	archiver, err := backup.NewWALArchiver(archiveDir)
	if err != nil {
		t.Fatalf("NewWALArchiver failed: %v", err)
	}

	manifestPath := filepath.Join(archiveDir, "archive_manifest.json")
	corruptPayload := []byte("{corrupt-json-preserve-me")
	if err := os.WriteFile(manifestPath, corruptPayload, 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	writer, err := memengine.NewWALWriter(walPath, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter failed: %v", err)
	}
	defer writer.Close()

	if err := writer.Append(memengine.WALRecord{
		LSN:       1,
		Timestamp: time.Now().UnixNano(),
		Ops: []memengine.WALOp{
			{
				Type:   memengine.OpInsert,
				Table:  "test",
				Key:    "1",
				Record: storage.Record{"id": storage.IntValue(1)},
			},
		},
	}); err != nil {
		t.Fatalf("Append failed: %v", err)
	}

	if _, err := archiver.RotateAndArchive(writer, walPath); err == nil {
		t.Fatalf("expected error on corrupt archive_manifest.json, got nil")
	}

	after, readErr := os.ReadFile(manifestPath)
	if readErr != nil {
		t.Fatalf("ReadFile after failed update failed: %v", readErr)
	}
	if string(after) != string(corruptPayload) {
		t.Fatalf("expected corrupt manifest to remain untouched, got %q", string(after))
	}
}

func TestWALArchiver_MultiSegmentManifestAccumulation(t *testing.T) {
	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "wal_archive")
	walPath := filepath.Join(tmpDir, "active.wal")

	archiver, err := backup.NewWALArchiver(archiveDir)
	if err != nil {
		t.Fatalf("NewWALArchiver failed: %v", err)
	}

	writer, err := memengine.NewWALWriter(walPath, memengine.FsyncAlways)
	if err != nil {
		t.Fatalf("NewWALWriter failed: %v", err)
	}
	defer writer.Close()

	// Segment 1: LSN 1
	if err := writer.Append(memengine.WALRecord{
		LSN:       1,
		Timestamp: time.Now().UnixNano(),
		Ops:       []memengine.WALOp{{Type: memengine.OpInsert, Table: "t", Key: "1", Record: storage.Record{"id": storage.IntValue(1)}}},
	}); err != nil {
		t.Fatalf("Append 1 failed: %v", err)
	}
	seg1, err := archiver.RotateAndArchive(writer, walPath)
	if err != nil {
		t.Fatalf("RotateAndArchive 1 failed: %v", err)
	}

	// Segment 2: LSN 2
	if err := writer.Append(memengine.WALRecord{
		LSN:       2,
		Timestamp: time.Now().UnixNano(),
		Ops:       []memengine.WALOp{{Type: memengine.OpInsert, Table: "t", Key: "2", Record: storage.Record{"id": storage.IntValue(2)}}},
	}); err != nil {
		t.Fatalf("Append 2 failed: %v", err)
	}
	seg2, err := archiver.RotateAndArchive(writer, walPath)
	if err != nil {
		t.Fatalf("RotateAndArchive 2 failed: %v", err)
	}

	manifestBytes, err := os.ReadFile(filepath.Join(archiveDir, "archive_manifest.json"))
	if err != nil {
		t.Fatalf("ReadFile manifest failed: %v", err)
	}
	var manifest backup.ArchiveManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("Unmarshal manifest failed: %v", err)
	}
	if len(manifest.Segments) != 2 {
		t.Fatalf("expected 2 segments in manifest, got %d (%+v)", len(manifest.Segments), manifest.Segments)
	}
	if manifest.Segments[0].Filename != seg1.Filename || manifest.Segments[1].Filename != seg2.Filename {
		t.Fatalf("unexpected segment order/filenames: got [%s, %s], want [%s, %s]",
			manifest.Segments[0].Filename, manifest.Segments[1].Filename, seg1.Filename, seg2.Filename)
	}
}
