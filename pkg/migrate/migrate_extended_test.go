package migrate

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrate_CreateLoadAndEdgeCases(t *testing.T) {
	// Empty name must fail
	if _, err := Create(t.TempDir(), "   "); err == nil {
		t.Fatalf("expected error for empty migration name")
	}

	// Non-existent dir in Load returns empty slice cleanly
	missingDir := filepath.Join(t.TempDir(), "nonexistent")
	files, err := Load(missingDir)
	if err != nil || len(files) != 0 {
		t.Fatalf("expected empty Load on missing dir, got files=%d err=%v", len(files), err)
	}

	// Non-matching files and directories in Load are ignored
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("ignore"), 0644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "20260101000001_init.up.sql"), []byte("CREATE TABLE m1 (id INT PRIMARY KEY);"), 0644); err != nil {
		t.Fatalf("write up: %v", err)
	}
	loaded, err := Load(dir)
	if err != nil || len(loaded) != 1 || loaded[0].DownPath != "" {
		t.Fatalf("expected 1 loaded migration without DownPath, got %+v err=%v", loaded, err)
	}
}

func TestMigrate_UpDownPartialAndErrorPaths(t *testing.T) {
	ctx := context.Background()
	coord := setupTestCoordinator(t)
	dir := t.TempDir()

	up1 := filepath.Join(dir, "20260101000001_create_items.up.sql")
	down1 := filepath.Join(dir, "20260101000001_create_items.down.sql")
	up2 := filepath.Join(dir, "20260101000002_create_tags.up.sql")
	if err := os.WriteFile(up1, []byte("CREATE TABLE m_items (id INT PRIMARY KEY);"), 0644); err != nil {
		t.Fatalf("write up1: %v", err)
	}
	if err := os.WriteFile(down1, []byte("DROP TABLE m_items;"), 0644); err != nil {
		t.Fatalf("write down1: %v", err)
	}
	if err := os.WriteFile(up2, []byte("CREATE TABLE m_tags (id INT PRIMARY KEY);"), 0644); err != nil {
		t.Fatalf("write up2: %v", err)
	}

	// 1. Apply only 1 step
	applied, err := Up(ctx, coord, dir, 1)
	if err != nil || len(applied) != 1 {
		t.Fatalf("Up(1) failed: applied=%v err=%v", applied, err)
	}
	statuses, err := Status(ctx, coord, dir)
	if err != nil || len(statuses) != 2 || !statuses[0].Applied || statuses[1].Applied {
		t.Fatalf("unexpected Status after 1 step: %+v err=%v", statuses, err)
	}

	// 2. Apply remaining (steps=0 -> all)
	applied2, err := Up(ctx, coord, dir, 0)
	if err != nil || len(applied2) != 1 {
		t.Fatalf("Up(0) failed: applied=%v err=%v", applied2, err)
	}

	// 3. Idempotent Up when already up-to-date
	applied3, err := Up(ctx, coord, dir, 0)
	if err != nil || len(applied3) != 0 {
		t.Fatalf("expected 0 applied on idempotent Up, got %v err=%v", applied3, err)
	}

	// 4. Down on migration 2 (missing down SQL) must fail cleanly
	if _, err := Down(ctx, coord, dir, 1); err == nil {
		t.Fatalf("expected error for Down when down SQL is missing")
	}

	// 5. Add down2 and roll back both migrations
	down2 := filepath.Join(dir, "20260101000002_create_tags.down.sql")
	if err := os.WriteFile(down2, []byte("DROP TABLE m_tags;"), 0644); err != nil {
		t.Fatalf("write down2: %v", err)
	}
	reverted, err := Down(ctx, coord, dir, 5)
	if err != nil || len(reverted) != 2 {
		t.Fatalf("Down(5) failed: reverted=%v err=%v", reverted, err)
	}
}

func TestMigrate_UpSQLFailureRollback(t *testing.T) {
	ctx := context.Background()
	coord := setupTestCoordinator(t)
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "20260101000002_bad.up.sql"), []byte("NOT VALID SQL SYNTAX;;;"), 0644); err != nil {
		t.Fatalf("write bad up: %v", err)
	}
	if _, err := Up(ctx, coord, dir, 0); err == nil {
		t.Fatalf("expected Up error on invalid SQL")
	}
	applied, err := GetAppliedMigrations(ctx, coord)
	if err != nil || len(applied) != 0 {
		t.Fatalf("expected 0 applied migrations after failed Up, got %+v err=%v", applied, err)
	}
}
