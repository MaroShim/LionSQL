package memengine

import (
	"errors"
	"testing"

	"lionsql/pkg/storage"
)

func TestUpdateLocked_LocalUnique_PKChangeAndCollision(t *testing.T) {
	eng := New()
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "u_pk_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "email", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_email", TableName: "u_pk_tbl", Columns: []string{"email"}, Unique: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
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
	if err := tx.Insert("u_pk_tbl", storage.Record{"id": storage.IntValue(1), "email": storage.StringValue("a@x.com")}); err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	if err := tx.Insert("u_pk_tbl", storage.Record{"id": storage.IntValue(2), "email": storage.StringValue("b@x.com")}); err != nil {
		t.Fatalf("insert 2: %v", err)
	}

	// Updating row 1's PK to existing local row 2 must fail with ErrKeyExists.
	err = tx.Update("u_pk_tbl", storage.IntValue(1), storage.Record{"id": storage.IntValue(2), "email": storage.StringValue("a@x.com")})
	if !errors.Is(err, storage.ErrKeyExists) {
		t.Fatalf("expected ErrKeyExists on colliding newPkKey, got: %v", err)
	}

	// Change row 1's PK from 1 -> 10 keeping unique email "a@x.com".
	if err := tx.Update("u_pk_tbl", storage.IntValue(1), storage.Record{"id": storage.IntValue(10), "email": storage.StringValue("a@x.com")}); err != nil {
		t.Fatalf("update PK 1->10: %v", err)
	}
	// Inserting a new row with the same unique email "a@x.com" must still be rejected.
	err = tx.Insert("u_pk_tbl", storage.Record{"id": storage.IntValue(3), "email": storage.StringValue("a@x.com")})
	if !errors.Is(err, storage.ErrUniqueViolation) {
		t.Fatalf("expected ErrUniqueViolation after PK change, got: %v", err)
	}
	_ = tx.Rollback()
}

func TestVerifyOCC_UniqueCaseInsensitiveAcrossUpdateAndInsert(t *testing.T) {
	eng := New()
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "u_case_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "code", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "Idx_Code", TableName: "u_case_tbl", Columns: []string{"code"}, Unique: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	txSeed, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx seed: %v", err)
	}
	if err := txSeed.Insert("u_case_tbl", storage.Record{"id": storage.IntValue(1), "code": storage.StringValue("init")}); err != nil {
		t.Fatalf("seed insert: %v", err)
	}
	if err := txSeed.Commit(); err != nil {
		t.Fatalf("seed commit: %v", err)
	}

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if err := tx.Update("u_case_tbl", storage.IntValue(1), storage.Record{"id": storage.IntValue(1), "code": storage.StringValue("Foo")}); err != nil {
		t.Fatalf("update to Foo: %v", err)
	}
	err = tx.Insert("u_case_tbl", storage.Record{"id": storage.IntValue(2), "code": storage.StringValue("foo")})
	if err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	if !errors.Is(err, storage.ErrUniqueViolation) {
		t.Fatalf("expected ErrUniqueViolation for 'Foo' vs 'foo' across update+insert, got: %v", err)
	}
}
