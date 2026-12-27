//go:build cgo && wiredtiger

package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

func TestWT_ThreeTier_Persistence_Reopen_And_AlterRollback(t *testing.T) {
	dir := t.TempDir()

	// Phase 1: Create two logical DBs, same table name, view, and data on WiredTiger.
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open phase 1 failed: %v", err)
	}
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	sessID := "wt-3tier-persist"

	for _, q := range []string{
		`CREATE DATABASE SalesDB`,
		`CREATE DATABASE AuthDB`,
		`CREATE TABLE SalesDB.dbo.users (id INT PRIMARY KEY, name VARCHAR(50), dept VARCHAR(32))`,
		`CREATE TABLE AuthDB.dbo.users (id INT PRIMARY KEY, role VARCHAR(50))`,
		`INSERT INTO SalesDB.dbo.users (id, name, dept) VALUES (1, 'Alice', 'eng')`,
		`INSERT INTO SalesDB.dbo.users (id, name, dept) VALUES (2, 'Bob', 'sales')`,
		`INSERT INTO AuthDB.dbo.users (id, role) VALUES (1, 'admin')`,
		`CREATE VIEW SalesDB.dbo.v_sales_users AS SELECT id, name FROM SalesDB.dbo.users`,
	} {
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("phase 1 %q failed: %v", q, err)
		}
	}

	// Cross-DB isolation check: ALTER TABLE ... DROP COLUMN + ROLLBACK on SalesDB must not affect AuthDB.
	for _, q := range []string{
		`BEGIN TRAN`,
		`ALTER TABLE SalesDB.dbo.users DROP COLUMN dept`,
		`ROLLBACK`,
	} {
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("cross-db alter rollback %q failed: %v", q, err)
		}
	}
	resSales, err := coord.ExecuteSessionSQL(sessID, `SELECT id, name, dept FROM SalesDB.dbo.users ORDER BY id`)
	if err != nil || len(resSales.Rows) != 2 || resSales.Rows[0]["dept"] != "eng" || resSales.Rows[1]["dept"] != "sales" {
		t.Fatalf("SalesDB.dbo.users after ROLLBACK mismatch: res=%+v err=%v", resSales, err)
	}
	resAuth, err := coord.ExecuteSessionSQL(sessID, `SELECT role FROM AuthDB.dbo.users WHERE id = 1`)
	if err != nil || len(resAuth.Rows) != 1 || resAuth.Rows[0]["role"] != "admin" {
		t.Fatalf("AuthDB.dbo.users isolation mismatch: res=%+v err=%v", resAuth, err)
	}

	coord.Close()
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close phase 1 failed: %v", err)
	}

	// Phase 2: Reopen WiredTiger from disk and verify logical DB tables + data persist.
	eng2 := wiredtiger.New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("Open phase 2 failed: %v", err)
	}
	defer eng2.Close()
	cat2 := catalog.New(eng2)
	coord2 := NewCoordinator(cat2, eng2, Config{})
	defer coord2.Close()

	resSales2, err := coord2.ExecuteSessionSQL(sessID, `SELECT id, name, dept FROM SalesDB.dbo.users ORDER BY id`)
	if err != nil || len(resSales2.Rows) != 2 || resSales2.Rows[0]["name"] != "Alice" || resSales2.Rows[1]["dept"] != "sales" {
		t.Fatalf("SalesDB.dbo.users after reopen mismatch: res=%+v err=%v", resSales2, err)
	}
	resAuth2, err := coord2.ExecuteSessionSQL(sessID, `SELECT role FROM AuthDB.dbo.users WHERE id = 1`)
	if err != nil || len(resAuth2.Rows) != 1 || resAuth2.Rows[0]["role"] != "admin" {
		t.Fatalf("AuthDB.dbo.users after reopen mismatch: res=%+v err=%v", resAuth2, err)
	}
	resJoin, err := coord2.ExecuteSessionSQL(sessID, `SELECT s.name, a.role FROM SalesDB.dbo.users s JOIN AuthDB.dbo.users a ON s.id = a.id`)
	if err != nil || len(resJoin.Rows) != 1 {
		t.Fatalf("cross-DB JOIN after reopen failed: res=%+v err=%v", resJoin, err)
	}
}
