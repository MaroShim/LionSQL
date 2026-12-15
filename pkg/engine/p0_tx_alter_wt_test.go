//go:build wiredtiger

package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

func TestWT_InTx_DML_AlterAddColumn_DML(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "tx_alter_wt"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE tx_alter_user (id INT PRIMARY KEY, name VARCHAR(50))"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_alter_user (id, name) VALUES (1, 'alice')"); err != nil {
		t.Fatalf("seed row: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "UPDATE tx_alter_user SET name = 'bob' WHERE id = 1"); err != nil {
		t.Fatalf("first update: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ALTER TABLE tx_alter_user ADD COLUMN role VARCHAR(20)"); err != nil {
		t.Fatalf("alter add column: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "UPDATE tx_alter_user SET role = 'admin' WHERE id = 1"); err != nil {
		t.Fatalf("second update after alter failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT"); err != nil {
		t.Fatalf("commit: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, "SELECT id, name, role FROM tx_alter_user WHERE id = 1")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["name"] != "bob" || res.Rows[0]["role"] != "admin" {
		t.Fatalf("unexpected row after in-tx alter+dml: %+v", res.Rows)
	}
}

func TestWT_InTx_DML_CreateIndex_And_AlterColumn_DML(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "tx_idx_alter_wt"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE tx_mig (id INT PRIMARY KEY, name VARCHAR(50))"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_mig (id, name) VALUES (1, 'm1')"); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE INDEX idx_tx_mig_name ON tx_mig (name)"); err != nil {
		t.Fatalf("create index: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_mig (id, name) VALUES (2, 'm2')"); err != nil {
		t.Fatalf("insert after create index failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ALTER TABLE tx_mig ALTER COLUMN name VARCHAR(100)"); err != nil {
		t.Fatalf("alter column: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO tx_mig (id, name) VALUES (3, 'm3')"); err != nil {
		t.Fatalf("insert after alter column failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT"); err != nil {
		t.Fatalf("commit: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, "SELECT COUNT(*) AS cnt FROM tx_mig")
	if err != nil {
		t.Fatalf("select count: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["cnt"] != int64(3) {
		t.Fatalf("expected 3 rows, got %+v", res.Rows)
	}
}
