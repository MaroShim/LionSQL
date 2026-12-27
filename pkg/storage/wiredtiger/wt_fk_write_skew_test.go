//go:build cgo && wiredtiger

package wiredtiger_test

import (
	"errors"
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/wiredtiger"
)

func setupWTFKWriteSkewDB(t *testing.T) *wiredtiger.Engine {
	t.Helper()
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	parentSchema := &storage.TableSchema{
		Name: "parent_ws",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "code", Type: storage.TypeVarChar},
			{Name: "name", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_parent_ws_code", Columns: []string{"code"}, Unique: true},
		},
	}
	if err := eng.CreateTable(parentSchema); err != nil {
		t.Fatalf("CreateTable parent_ws failed: %v", err)
	}

	childSchema := &storage.TableSchema{
		Name: "child_ws",
		Columns: []storage.Column{
			{Name: "cid", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "parent_id", Type: storage.TypeInt},
		},
		ForeignKeys: []storage.ForeignKeySchema{
			{
				Name:          "fk_child_ws_parent",
				ChildTable:    "child_ws",
				ChildColumns:  []string{"parent_id"},
				ParentTable:   "parent_ws",
				ParentColumns: []string{"id"},
				OnDelete:      storage.ActionRestrict,
				OnUpdate:      storage.ActionRestrict,
			},
		},
	}
	if err := eng.CreateTable(childSchema); err != nil {
		t.Fatalf("CreateTable child_ws failed: %v", err)
	}

	childCodeSchema := &storage.TableSchema{
		Name: "child_ws_code",
		Columns: []storage.Column{
			{Name: "cid", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "parent_code", Type: storage.TypeVarChar},
		},
		ForeignKeys: []storage.ForeignKeySchema{
			{
				Name:          "fk_child_ws_code_parent",
				ChildTable:    "child_ws_code",
				ChildColumns:  []string{"parent_code"},
				ParentTable:   "parent_ws",
				ParentColumns: []string{"code"},
				OnDelete:      storage.ActionRestrict,
				OnUpdate:      storage.ActionRestrict,
			},
		},
	}
	if err := eng.CreateTable(childCodeSchema); err != nil {
		t.Fatalf("CreateTable child_ws_code failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession seed failed: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx seed failed: %v", err)
	}
	if err := tx.Insert("parent_ws", storage.Record{
		"id":   storage.IntValue(1),
		"code": storage.StringValue("P1"),
		"name": storage.StringValue("alice"),
	}); err != nil {
		t.Fatalf("seed parent_ws failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("seed commit failed: %v", err)
	}
	return eng
}

func TestWT_FK_WriteSkew_ChildInsert_vs_ParentDelete(t *testing.T) {
	eng := setupWTFKWriteSkewDB(t)

	s1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s1: %v", err)
	}
	defer s1.Close()
	s2, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s2: %v", err)
	}
	defer s2.Close()

	txChild, err := s1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txChild: %v", err)
	}
	defer txChild.Rollback()

	if err := txChild.Insert("child_ws", storage.Record{
		"cid":       storage.IntValue(100),
		"parent_id": storage.IntValue(1),
	}); err != nil {
		t.Fatalf("txChild.Insert failed: %v", err)
	}

	txParent, err := s2.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txParent: %v", err)
	}
	defer txParent.Rollback()

	err = txParent.Delete("parent_ws", storage.IntValue(1))
	if err == nil || !errors.Is(err, storage.ErrSerializationFailure) {
		t.Fatalf("expected ErrSerializationFailure on concurrent parent DELETE while child holds refLock, got: %v", err)
	}
}

func TestWT_FK_WriteSkew_ParentDelete_vs_ChildInsert(t *testing.T) {
	eng := setupWTFKWriteSkewDB(t)

	s1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s1: %v", err)
	}
	defer s1.Close()
	s2, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s2: %v", err)
	}
	defer s2.Close()

	txParent, err := s1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txParent: %v", err)
	}
	defer txParent.Rollback()

	if err := txParent.Delete("parent_ws", storage.IntValue(1)); err != nil {
		t.Fatalf("txParent.Delete failed: %v", err)
	}

	txChild, err := s2.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txChild: %v", err)
	}
	defer txChild.Rollback()

	err = txChild.Insert("child_ws", storage.Record{
		"cid":       storage.IntValue(101),
		"parent_id": storage.IntValue(1),
	})
	if err == nil || (!errors.Is(err, storage.ErrSerializationFailure) && !errors.Is(err, storage.ErrForeignKeyViolation)) {
		t.Fatalf("expected ErrSerializationFailure or ErrForeignKeyViolation on child INSERT while parent DELETE holds write lock, got: %v", err)
	}
}

func TestWT_FK_WriteSkew_ChildInsert_vs_ParentPKUpdate(t *testing.T) {
	eng := setupWTFKWriteSkewDB(t)

	s1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s1: %v", err)
	}
	defer s1.Close()
	s2, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s2: %v", err)
	}
	defer s2.Close()

	txChild, err := s1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txChild: %v", err)
	}
	defer txChild.Rollback()

	if err := txChild.Insert("child_ws", storage.Record{
		"cid":       storage.IntValue(102),
		"parent_id": storage.IntValue(1),
	}); err != nil {
		t.Fatalf("txChild.Insert failed: %v", err)
	}

	txParent, err := s2.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txParent: %v", err)
	}
	defer txParent.Rollback()

	err = txParent.Update("parent_ws", storage.IntValue(1), storage.Record{
		"id":   storage.IntValue(999),
		"code": storage.StringValue("P1"),
		"name": storage.StringValue("alice_renamed"),
	})
	if err == nil || !errors.Is(err, storage.ErrSerializationFailure) {
		t.Fatalf("expected ErrSerializationFailure on parent PK UPDATE while child holds refLock, got: %v", err)
	}
}

func TestWT_FK_WriteSkew_NonPKUniqueRef_ChildInsert_vs_ParentDelete(t *testing.T) {
	eng := setupWTFKWriteSkewDB(t)

	s1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s1: %v", err)
	}
	defer s1.Close()
	s2, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s2: %v", err)
	}
	defer s2.Close()

	txChild, err := s1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txChild: %v", err)
	}
	defer txChild.Rollback()

	if err := txChild.Insert("child_ws_code", storage.Record{
		"cid":         storage.IntValue(200),
		"parent_code": storage.StringValue("P1"),
	}); err != nil {
		t.Fatalf("txChild.Insert child_ws_code failed: %v", err)
	}

	txParent, err := s2.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txParent: %v", err)
	}
	defer txParent.Rollback()

	err = txParent.Delete("parent_ws", storage.IntValue(1))
	if err == nil || !errors.Is(err, storage.ErrSerializationFailure) {
		t.Fatalf("expected ErrSerializationFailure on parent DELETE while unique-index FK child holds refLock, got: %v", err)
	}
}

func TestWT_FK_WriteSkew_NonReferencedColumnUpdate_AllowedConcurrently(t *testing.T) {
	eng := setupWTFKWriteSkewDB(t)

	s1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s1: %v", err)
	}
	defer s1.Close()
	s2, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s2: %v", err)
	}
	defer s2.Close()

	txChild, err := s1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txChild: %v", err)
	}
	defer txChild.Rollback()

	if err := txChild.Insert("child_ws", storage.Record{
		"cid":       storage.IntValue(103),
		"parent_id": storage.IntValue(1),
	}); err != nil {
		t.Fatalf("txChild.Insert failed: %v", err)
	}

	txParent, err := s2.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txParent: %v", err)
	}
	defer txParent.Rollback()

	if err := txParent.Update("parent_ws", storage.IntValue(1), storage.Record{
		"id":   storage.IntValue(1),
		"code": storage.StringValue("P1"),
		"name": storage.StringValue("alice_updated"),
	}); err != nil {
		t.Fatalf("non-referenced column UPDATE should succeed concurrently with child insert, got: %v", err)
	}
	if err := txParent.Commit(); err != nil {
		t.Fatalf("txParent.Commit failed: %v", err)
	}
	if err := txChild.Commit(); err != nil {
		t.Fatalf("txChild.Commit failed: %v", err)
	}
}

func TestWT_FK_WriteSkew_RefLock_ReleasedOnRollbackAndSavepoint(t *testing.T) {
	eng := setupWTFKWriteSkewDB(t)

	s1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s1: %v", err)
	}
	defer s1.Close()
	s2, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s2: %v", err)
	}
	defer s2.Close()

	txChild, err := s1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txChild: %v", err)
	}
	if err := txChild.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint sp1 failed: %v", err)
	}
	if err := txChild.Insert("child_ws", storage.Record{
		"cid":       storage.IntValue(104),
		"parent_id": storage.IntValue(1),
	}); err != nil {
		t.Fatalf("txChild.Insert failed: %v", err)
	}
	if err := txChild.RollbackTo("sp1"); err != nil {
		t.Fatalf("RollbackTo sp1 failed: %v", err)
	}

	txParent, err := s2.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx txParent: %v", err)
	}
	defer txParent.Rollback()

	if err := txParent.Delete("parent_ws", storage.IntValue(1)); err != nil {
		t.Fatalf("parent DELETE failed after child RollbackTo savepoint (refLock leaked): %v", err)
	}
	if err := txChild.Rollback(); err != nil {
		t.Fatalf("txChild.Rollback failed: %v", err)
	}
	if err := txParent.Commit(); err != nil {
		t.Fatalf("txParent.Commit failed: %v", err)
	}
}
