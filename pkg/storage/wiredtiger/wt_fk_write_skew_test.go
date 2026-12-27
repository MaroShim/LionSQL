//go:build cgo && wiredtiger

package wiredtiger_test

import (
	"errors"
	"sync"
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

func TestWT_FK_WriteSkew_ConcurrentStress_ZeroOrphans(t *testing.T) {
	eng := setupWTFKWriteSkewDB(t)

	// Seed 20 parent rows (id = 1..20).
	seedSess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession seed: %v", err)
	}
	seedTx, err := seedSess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx seed: %v", err)
	}
	for i := int64(2); i <= 20; i++ {
		if err := seedTx.Insert("parent_ws", storage.Record{
			"id":   storage.IntValue(i),
			"code": storage.StringValue("P" + storage.IntValue(i).String()),
			"name": storage.StringValue("p"),
		}); err != nil {
			t.Fatalf("seed parent %d failed: %v", i, err)
		}
	}
	if err := seedTx.Commit(); err != nil {
		t.Fatalf("seed commit failed: %v", err)
	}
	seedSess.Close()

	const numChildWorkers = 4
	const numParentWorkers = 4
	const opsPerWorker = 40

	start := make(chan struct{})
	var wg sync.WaitGroup

	// Child inserters racing against parent deleters on overlapping parent IDs 1..20.
	for w := 0; w < numChildWorkers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			sess, err := eng.NewSession()
			if err != nil {
				return
			}
			defer sess.Close()
			<-start
			for i := 0; i < opsPerWorker; i++ {
				parentID := int64((w*7+i)%20 + 1)
				cid := int64(10000 + w*1000 + i)
				tx, err := sess.BeginTx(storage.TxOptions{})
				if err != nil {
					continue
				}
				if err := tx.Insert("child_ws", storage.Record{
					"cid":       storage.IntValue(cid),
					"parent_id": storage.IntValue(parentID),
				}); err != nil {
					_ = tx.Rollback()
					continue
				}
				if err := tx.Commit(); err != nil {
					_ = tx.Rollback()
				}
			}
		}()
	}

	for w := 0; w < numParentWorkers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			sess, err := eng.NewSession()
			if err != nil {
				return
			}
			defer sess.Close()
			<-start
			for i := 0; i < opsPerWorker; i++ {
				parentID := int64((w*5+i)%20 + 1)
				tx, err := sess.BeginTx(storage.TxOptions{})
				if err != nil {
					continue
				}
				if err := tx.Delete("parent_ws", storage.IntValue(parentID)); err != nil {
					_ = tx.Rollback()
					continue
				}
				if err := tx.Commit(); err != nil {
					_ = tx.Rollback()
				}
			}
		}()
	}

	close(start)
	wg.Wait()

	// Invariant: zero orphan rows in child_ws!
	checkSess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession check: %v", err)
	}
	defer checkSess.Close()
	checkTx, err := checkSess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx check: %v", err)
	}
	defer checkTx.Rollback()

	cur, err := checkTx.Scan("child_ws")
	if err != nil {
		t.Fatalf("Scan child_ws: %v", err)
	}
	defer cur.Close()

	orphans := 0
	for cur.Next() {
		rec, rErr := cur.Record()
		if rErr != nil {
			t.Fatalf("Record child_ws: %v", rErr)
		}
		pID, ok := rec.Get("parent_id")
		if !ok || pID.IsNull {
			continue
		}
		if _, gErr := checkTx.Get("parent_ws", pID); gErr != nil {
			orphans++
			t.Errorf("orphan child row found: %+v (parent lookup err: %v)", rec, gErr)
		}
	}
	if err := cur.Err(); err != nil {
		t.Fatalf("cursor err: %v", err)
	}
	if orphans > 0 {
		t.Fatalf("FK write skew invariant violated: %d orphan child rows", orphans)
	}
}
