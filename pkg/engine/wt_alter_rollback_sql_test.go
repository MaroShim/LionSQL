//go:build cgo && wiredtiger

package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

func TestWT_SQL_AlterTable_DropColumn_RollbackAndSavepoint(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	sessID := "wt-alter-rb-sql"
	for _, q := range []string{
		`CREATE TABLE items_rb (id INT PRIMARY KEY, mid VARCHAR(32), tail INT)`,
		`INSERT INTO items_rb (id, mid, tail) VALUES (1, 'alpha', 10), (2, 'beta', 20)`,
	} {
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("setup %q failed: %v", q, err)
		}
	}

	// 1. Full ROLLBACK after ALTER TABLE ... DROP COLUMN
	for _, q := range []string{
		`BEGIN TRAN`,
		`ALTER TABLE items_rb DROP COLUMN mid`,
		`ROLLBACK`,
	} {
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("full rollback sequence %q failed: %v", q, err)
		}
	}
	res, err := coord.ExecuteSessionSQL(sessID, `SELECT id, mid, tail FROM items_rb ORDER BY id`)
	if err != nil {
		t.Fatalf("SELECT after full ROLLBACK failed: %v", err)
	}
	if len(res.Rows) != 2 || res.Rows[0]["mid"] != "alpha" || res.Rows[1]["mid"] != "beta" {
		t.Fatalf("unexpected rows after full ROLLBACK: %+v", res.Rows)
	}

	// 2. SAVEPOINT + ALTER TABLE ... DROP COLUMN + ROLLBACK TO + COMMIT
	for _, q := range []string{
		`BEGIN TRAN`,
		`SAVE TRANSACTION sp1`,
		`ALTER TABLE items_rb DROP COLUMN mid`,
		`ROLLBACK TRANSACTION sp1`,
		`COMMIT`,
	} {
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("savepoint rollback sequence %q failed: %v", q, err)
		}
	}
	res2, err := coord.ExecuteSessionSQL(sessID, `SELECT id, mid, tail FROM items_rb ORDER BY id`)
	if err != nil {
		t.Fatalf("SELECT after savepoint ROLLBACK TO failed: %v", err)
	}
	if len(res2.Rows) != 2 || res2.Rows[0]["mid"] != "alpha" || res2.Rows[1]["mid"] != "beta" {
		t.Fatalf("unexpected rows after savepoint ROLLBACK TO: %+v", res2.Rows)
	}
}

func TestWT_SQL_AlterTable_DropColumn_SavepointWithDMLAndNested(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	sessID := "wt-alter-rb-nested"
	for _, q := range []string{
		`CREATE TABLE items_nested (id INT PRIMARY KEY, mid VARCHAR(32), tail INT)`,
		`CREATE INDEX idx_items_nested_mid ON items_nested (mid)`,
		`INSERT INTO items_nested (id, mid, tail) VALUES (1, 'one', 100), (2, 'two', 200)`,
	} {
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("setup %q failed: %v", q, err)
		}
	}

	// Nested savepoints: sp1 -> DROP indexed col mid -> INSERT/UPDATE -> sp2 -> DELETE -> ROLLBACK sp2 -> ROLLBACK sp1 -> COMMIT
	for _, q := range []string{
		`BEGIN TRAN`,
		`SAVE TRANSACTION sp1`,
		`ALTER TABLE items_nested DROP COLUMN mid`,
		`INSERT INTO items_nested (id, tail) VALUES (3, 300)`,
		`UPDATE items_nested SET tail = 999 WHERE id = 1`,
		`SAVE TRANSACTION sp2`,
		`DELETE FROM items_nested WHERE id = 2`,
		`ROLLBACK TRANSACTION sp2`,
		`ROLLBACK TRANSACTION sp1`,
		`COMMIT`,
	} {
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("nested savepoint sequence %q failed: %v", q, err)
		}
	}

	res, err := coord.ExecuteSessionSQL(sessID, `SELECT id, mid, tail FROM items_nested ORDER BY id`)
	if err != nil {
		t.Fatalf("SELECT after nested rollback failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows after nested rollback, got %d: %+v", len(res.Rows), res.Rows)
	}
	if res.Rows[0]["mid"] != "one" || res.Rows[1]["mid"] != "two" {
		t.Fatalf("expected original mid values restored, got: %+v", res.Rows)
	}
}
