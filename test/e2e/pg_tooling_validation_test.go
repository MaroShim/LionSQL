package e2e_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"lionsql/test/e2e/harness"
)

type gormToolingAccount struct {
	ID     uint   `gorm:"primaryKey"`
	Code   string `gorm:"size:64;uniqueIndex;not null"`
	Name   string `gorm:"size:120;not null"`
	Active bool   `gorm:"not null"`
	Score  int64  `gorm:"not null"`
}

func (gormToolingAccount) TableName() string {
	return "gorm_tooling_accounts"
}

func TestE2E_PGTooling_GORM(t *testing.T) {
	storageEngines := []harness.StorageType{harness.StorageMemEngine}
	if harness.IsWiredTigerAvailable() {
		storageEngines = append(storageEngines, harness.StorageWiredTiger)
	}

	for _, sType := range storageEngines {
		t.Run(string(sType), func(t *testing.T) {
			srv := harness.StartDualServer(t, sType)
			defer srv.Cleanup()

			dsn := fmt.Sprintf("host=127.0.0.1 user=postgres password=secret dbname=master port=%d sslmode=disable TimeZone=UTC", srv.PGPort)
			db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
				Logger: logger.Default.LogMode(logger.Silent),
			})
			if err != nil {
				t.Fatalf("[%s] gorm.Open failed: %v", sType, err)
			}
			sqlDB, err := db.DB()
			if err != nil {
				t.Fatalf("[%s] db.DB failed: %v", sType, err)
			}
			defer sqlDB.Close()

			if err := db.AutoMigrate(&gormToolingAccount{}); err != nil {
				t.Fatalf("[%s] AutoMigrate failed: %v", sType, err)
			}
			if !db.Migrator().HasTable(&gormToolingAccount{}) {
				t.Fatalf("[%s] Migrator.HasTable returned false after AutoMigrate", sType)
			}

			seed := []gormToolingAccount{
				{ID: 1, Code: "ACC-1", Name: "Alpha", Active: true, Score: 10},
				{ID: 2, Code: "ACC-2", Name: "Beta", Active: false, Score: 20},
				{ID: 3, Code: "ACC-3", Name: "Gamma", Active: true, Score: 30},
				{ID: 4, Code: "ACC-4", Name: "Delta", Active: true, Score: 40},
			}
			if err := db.Create(&seed).Error; err != nil {
				t.Fatalf("[%s] GORM batch Create failed: %v", sType, err)
			}

			var activePage []gormToolingAccount
			if err := db.Where("active = ?", true).Order("id ASC").Offset(1).Limit(2).Find(&activePage).Error; err != nil {
				t.Fatalf("[%s] GORM Where(active=?) paging failed: %v", sType, err)
			}
			if len(activePage) != 2 || activePage[0].Code != "ACC-3" || activePage[1].Code != "ACC-4" {
				t.Fatalf("[%s] unexpected activePage: %+v", sType, activePage)
			}

			// Upsert via ON CONFLICT (code)
			upsert := gormToolingAccount{ID: 1, Code: "ACC-1", Name: "AlphaUpdated", Active: false, Score: 99}
			err = db.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "code"}},
				DoUpdates: clause.AssignmentColumns([]string{"name", "active", "score"}),
			}).Create(&upsert).Error
			if err != nil {
				t.Fatalf("[%s] GORM OnConflict upsert failed: %v", sType, err)
			}

			var updated gormToolingAccount
			if err := db.First(&updated, "code = ?", "ACC-1").Error; err != nil {
				t.Fatalf("[%s] GORM First after upsert failed: %v", sType, err)
			}
			if updated.Name != "AlphaUpdated" || updated.Active || updated.Score != 99 {
				t.Fatalf("[%s] unexpected updated row: %+v", sType, updated)
			}

			// Transaction rollback + commit verification
			rollbackErr := fmt.Errorf("intentional rollback")
			if err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Create(&gormToolingAccount{ID: 5, Code: "ACC-5", Name: "Temp", Active: true, Score: 50}).Error; err != nil {
					return err
				}
				return rollbackErr
			}); err != rollbackErr {
				t.Fatalf("[%s] expected rollbackErr, got %v", sType, err)
			}

			var countAfterRollback int64
			if err := db.Model(&gormToolingAccount{}).Count(&countAfterRollback).Error; err != nil {
				t.Fatalf("[%s] Count after rollback failed: %v", sType, err)
			}
			if countAfterRollback != 4 {
				t.Fatalf("[%s] expected 4 rows after rollback, got %d", sType, countAfterRollback)
			}

			if err := db.Delete(&gormToolingAccount{}, "code = ?", "ACC-2").Error; err != nil {
				t.Fatalf("[%s] Delete failed: %v", sType, err)
			}
			var countAfterDelete int64
			if err := db.Model(&gormToolingAccount{}).Count(&countAfterDelete).Error; err != nil {
				t.Fatalf("[%s] Count after delete failed: %v", sType, err)
			}
			if countAfterDelete != 3 {
				t.Fatalf("[%s] expected 3 rows after delete, got %d", sType, countAfterDelete)
			}
		})
	}
}

func TestE2E_PGTooling_PSQL(t *testing.T) {
	psqlPath, err := exec.LookPath("psql")
	if err != nil {
		t.Skip("psql binary not found in PATH")
	}

	srv := harness.StartDualServer(t, harness.StorageMemEngine)
	defer srv.Cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	connURI := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable", srv.PGPort)
	script := `
\set ON_ERROR_STOP on
SELECT version();
CREATE TABLE psql_tooling_items (id INT PRIMARY KEY, label VARCHAR(64) NOT NULL);
INSERT INTO psql_tooling_items VALUES (1, 'one'), (2, 'two');
BEGIN;
INSERT INTO psql_tooling_items VALUES (3, 'three');
ROLLBACK;
\dt
\d psql_tooling_items
SELECT id, label FROM psql_tooling_items ORDER BY id;
`
	cmd := exec.CommandContext(ctx, psqlPath, connURI, "-X", "-A", "-t")
	cmd.Stdin = strings.NewReader(script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		t.Fatalf("psql execution failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}

	out := stdout.String()
	for _, want := range []string{"psql_tooling_items", "id|integer", "label|character varying(64)", "1|one", "2|two"} {
		if !strings.Contains(out, want) {
			t.Fatalf("psql output missing %q\nfull output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "3|three") {
		t.Fatalf("rolled-back row unexpectedly present in psql output:\n%s", out)
	}
}

func TestE2E_PGTooling_DBeaverIntrospection(t *testing.T) {
	srv := harness.StartDualServer(t, harness.StorageMemEngine)
	defer srv.Cleanup()

	pgDB, tdsDB := srv.OpenClients(t)
	defer pgDB.Close()
	defer tdsDB.Close()

	if _, err := pgDB.Exec(`CREATE TABLE dbeaver_tooling_tbl (id BIGINT PRIMARY KEY, title VARCHAR(100) NOT NULL, amount NUMERIC(12,2))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	var curDB, curSchema, curUser string
	if err := pgDB.QueryRow(`SELECT current_database(), current_schema(), current_user`).Scan(&curDB, &curSchema, &curUser); err != nil {
		t.Fatalf("current_database/schema/user failed: %v", err)
	}
	if curDB == "" || curSchema == "" || curUser == "" {
		t.Fatalf("expected non-empty session context, got db=%q schema=%q user=%q", curDB, curSchema, curUser)
	}

	var relName, relKind string
	if err := pgDB.QueryRow(`
		SELECT c.relname, c.relkind
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relname = 'dbeaver_tooling_tbl' AND n.nspname IN ('public', 'dbo')
		LIMIT 1
	`).Scan(&relName, &relKind); err != nil {
		t.Fatalf("pg_class + pg_namespace lookup failed: %v", err)
	}
	if relName != "dbeaver_tooling_tbl" || relKind != "r" {
		t.Fatalf("unexpected pg_class row: relname=%q relkind=%q", relName, relKind)
	}

	rows, err := pgDB.Query(`
		SELECT a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod)
		FROM pg_attribute a
		JOIN pg_class c ON a.attrelid = c.oid
		WHERE c.relname = 'dbeaver_tooling_tbl'
		  AND a.attnum > 0
		  AND NOT a.attisdropped
		ORDER BY a.attnum
	`)
	if err != nil {
		t.Fatalf("pg_attribute format_type lookup failed: %v", err)
	}
	defer rows.Close()

	var cols []string
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			t.Fatalf("rows.Scan failed: %v", err)
		}
		if name != "" && typ != "" {
			cols = append(cols, name+":"+typ)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err failed: %v", err)
	}
	if len(cols) < 3 {
		t.Fatalf("expected at least 3 columns from pg_attribute JOIN pg_class, got %v", cols)
	}

	// Single-table pg_attribute with ::regclass cast filter
	regRows, err := pgDB.Query(`
		SELECT a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod)
		FROM pg_attribute a
		WHERE a.attrelid = 'dbeaver_tooling_tbl'::regclass
		  AND a.attnum > 0
		  AND NOT a.attisdropped
		ORDER BY a.attnum
	`)
	if err != nil {
		t.Fatalf("pg_attribute ::regclass lookup failed: %v", err)
	}
	defer regRows.Close()

	var regCols []string
	for regRows.Next() {
		var name, typ string
		if err := regRows.Scan(&name, &typ); err != nil {
			t.Fatalf("regRows.Scan failed: %v", err)
		}
		if name != "" && typ != "" {
			regCols = append(regCols, name+":"+typ)
		}
	}
	if err := regRows.Err(); err != nil {
		t.Fatalf("regRows.Err failed: %v", err)
	}
	if len(regCols) < 3 {
		t.Fatalf("expected at least 3 columns from pg_attribute ::regclass, got %v", regCols)
	}

	var colCount int
	if err := pgDB.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_name = 'dbeaver_tooling_tbl'`).Scan(&colCount); err != nil {
		t.Fatalf("information_schema.columns lookup failed: %v", err)
	}
	if colCount < 3 {
		t.Fatalf("expected >= 3 columns in information_schema.columns, got %d", colCount)
	}
}

func TestE2E_PGTooling_Prisma(t *testing.T) {
	prismaBin, err := exec.LookPath("prisma")
	if err != nil {
		t.Skip("prisma CLI not found in PATH; skipping live Prisma E2E")
	}

	srv := harness.StartDualServer(t, harness.StorageMemEngine)
	defer srv.Cleanup()

	tmpDir := t.TempDir()
	schemaPath := filepath.Join(tmpDir, "schema.prisma")
	schema := fmt.Sprintf(`datasource db {
  provider = "postgresql"
  url      = "postgres://postgres:secret@127.0.0.1:%d/master?sslmode=disable"
}

model PrismaToolingItem {
  id    Int    @id
  label String
}
`, srv.PGPort)
	if err := os.WriteFile(schemaPath, []byte(schema), 0644); err != nil {
		t.Fatalf("WriteFile schema.prisma failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, prismaBin, "db", "push", "--skip-generate", "--schema", schemaPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("prisma db push failed: %v\noutput:\n%s", err, string(out))
	}
}
