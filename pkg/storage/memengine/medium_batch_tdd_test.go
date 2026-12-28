package memengine

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestMedium_Memengine_CaseInsensitiveOwnWriteVisibility(t *testing.T) {
	eng := New()
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "users_ci",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	tx1, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx1: %v", err)
	}
	if err := tx1.Insert("users_ci", storage.Record{"id": storage.IntValue(1), "name": storage.StringValue("alice")}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("commit1: %v", err)
	}

	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx2: %v", err)
	}
	defer tx2.Rollback()

	if err := tx2.Delete("users_ci", storage.IntValue(1)); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// Reading deleted row with UPPERCASE table name must NOT see the deleted row.
	if _, err := tx2.Get("USERS_CI", storage.IntValue(1)); err == nil {
		t.Fatalf("expected ErrKeyNotFound reading deleted row via UPPERCASE table name")
	}
}

func TestMedium_Memengine_PartialIndexFiltersLocalRows(t *testing.T) {
	eng := New()
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "pidx_local",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "active", Type: storage.TypeInt},
			{Name: "code", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_active_code", TableName: "pidx_local", Columns: []string{"code"}, WhereClause: "active = 1"},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback()

	if err := tx.Insert("pidx_local", storage.Record{"id": storage.IntValue(1), "active": storage.IntValue(1), "code": storage.StringValue("a")}); err != nil {
		t.Fatalf("insert active: %v", err)
	}
	if err := tx.Insert("pidx_local", storage.Record{"id": storage.IntValue(2), "active": storage.IntValue(0), "code": storage.StringValue("a")}); err != nil {
		t.Fatalf("insert inactive: %v", err)
	}

	key := storage.StringValue("a")
	cur, err := tx.IndexScan("pidx_local", "idx_active_code", &key, &key)
	if err != nil {
		t.Fatalf("IndexScan: %v", err)
	}
	defer cur.Close()

	count := 0
	for cur.Next() {
		count++
	}
	if count != 1 {
		t.Fatalf("expected 1 active row in partial index scan, got %d", count)
	}
}
