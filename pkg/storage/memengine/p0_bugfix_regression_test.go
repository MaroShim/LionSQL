package memengine

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestMemengine_ScanPartitions_NonPartitioned_NoSelfDeadlock(t *testing.T) {
	eng := New()
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "plain_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	wtx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := wtx.Insert("plain_tbl", storage.Record{
		"id":  storage.IntValue(1),
		"val": storage.StringValue("ok"),
	}); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}
	if err := wtx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx read failed: %v", err)
	}
	defer rtx.Rollback()

	type scanResult struct {
		cur storage.Cursor
		err error
	}
	ch := make(chan scanResult, 1)
	go func() {
		c, e := rtx.(*Transaction).ScanPartitions("plain_tbl", []string{"p0"})
		ch <- scanResult{cur: c, err: e}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("ScanPartitions failed: %v", res.err)
		}
		defer res.cur.Close()
		count := 0
		for res.cur.Next() {
			count++
		}
		if count != 1 {
			t.Fatalf("expected 1 row, got %d", count)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("ScanPartitions on non-partitioned table deadlocked on tx.mu")
	}
}

func TestMemengine_InsertRow_DeleteThenInsert_Commits(t *testing.T) {
	eng := New()
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "del_ins_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, _ := eng.NewSession()
	defer sess.Close()

	tx1, _ := sess.BeginTx(storage.TxOptions{})
	if err := tx1.Insert("del_ins_tbl", storage.Record{"id": storage.IntValue(1), "name": storage.StringValue("old")}); err != nil {
		t.Fatalf("initial insert failed: %v", err)
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("initial commit failed: %v", err)
	}

	tx2, _ := sess.BeginTx(storage.TxOptions{})
	if err := tx2.Delete("del_ins_tbl", storage.IntValue(1)); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if err := tx2.InsertRow("del_ins_tbl", storage.Row{Values: []storage.Value{storage.IntValue(1), storage.StringValue("new")}}); err != nil {
		t.Fatalf("InsertRow failed: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit after Delete+InsertRow failed: %v", err)
	}

	rtx, _ := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	defer rtx.Rollback()
	rec, err := rtx.Get("del_ins_tbl", storage.IntValue(1))
	if err != nil || rec["name"].SVal != "new" {
		t.Fatalf("expected name='new', got err=%v rec=%+v", err, rec)
	}
}

func TestMemengine_LocalUnique_SavepointRollbackAndFailedInsert(t *testing.T) {
	eng := New()
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "uniq_sp_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "email", Type: storage.TypeVarChar, Nullable: false},
			{Name: "req", Type: storage.TypeVarChar, Nullable: false},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_email", Columns: []string{"email"}, Unique: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, _ := eng.NewSession()
	defer sess.Close()

	tx, _ := sess.BeginTx(storage.TxOptions{})
	defer tx.Rollback()

	// 1. Failed NOT NULL insert must not pollute localUnique
	err := tx.Insert("uniq_sp_tbl", storage.Record{
		"id":    storage.IntValue(1),
		"email": storage.StringValue("a@b.com"),
		"req":   storage.NullValue(storage.TypeVarChar),
	})
	if !errors.Is(err, storage.ErrNotNullViolation) {
		t.Fatalf("expected ErrNotNullViolation, got %v", err)
	}
	if err := tx.Insert("uniq_sp_tbl", storage.Record{
		"id":    storage.IntValue(2),
		"email": storage.StringValue("a@b.com"),
		"req":   storage.StringValue("ok"),
	}); err != nil {
		t.Fatalf("insert after failed NOT NULL insert should succeed, got %v", err)
	}

	// 2. Savepoint rollback must clear localUnique entries created after savepoint
	if err := tx.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint failed: %v", err)
	}
	if err := tx.Insert("uniq_sp_tbl", storage.Record{
		"id":    storage.IntValue(3),
		"email": storage.StringValue("sp@b.com"),
		"req":   storage.StringValue("ok"),
	}); err != nil {
		t.Fatalf("insert inside savepoint failed: %v", err)
	}
	if err := tx.RollbackTo("sp1"); err != nil {
		t.Fatalf("RollbackTo failed: %v", err)
	}
	if err := tx.Insert("uniq_sp_tbl", storage.Record{
		"id":    storage.IntValue(4),
		"email": storage.StringValue("sp@b.com"),
		"req":   storage.StringValue("ok"),
	}); err != nil {
		t.Fatalf("insert with rolled-back unique email should succeed, got %v", err)
	}
}

func TestMemengine_ConcurrentUniqueCommit_WALRemainsBootable(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	schema := &storage.TableSchema{
		Name: "uniq_wal_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "email", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_email", Columns: []string{"email"}, Unique: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	for iter := 0; iter < 15; iter++ {
		s1, _ := eng.NewSession()
		s2, _ := eng.NewSession()
		tx1, _ := s1.BeginTx(storage.TxOptions{})
		tx2, _ := s2.BeginTx(storage.TxOptions{})

		email := storage.StringValue("dup_" + string(rune('a'+iter)) + "@example.com")
		_ = tx1.Insert("uniq_wal_tbl", storage.Record{"id": storage.IntValue(int64(iter*2 + 1)), "email": email})
		_ = tx2.Insert("uniq_wal_tbl", storage.Record{"id": storage.IntValue(int64(iter*2 + 2)), "email": email})

		var wg sync.WaitGroup
		wg.Add(2)
		var e1, e2 error
		start := make(chan struct{})
		go func() {
			defer wg.Done()
			<-start
			e1 = tx1.Commit()
		}()
		go func() {
			defer wg.Done()
			<-start
			e2 = tx2.Commit()
		}()
		close(start)
		wg.Wait()
		s1.Close()
		s2.Close()

		if (e1 == nil && e2 == nil) || (e1 != nil && e2 != nil) {
			t.Fatalf("iter %d: expected exactly 1 commit success and 1 failure, got e1=%v e2=%v", iter, e1, e2)
		}
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, "tables.mpk"))

	// Reopen from WAL: must boot cleanly without ErrUniqueViolation
	eng2 := New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("Reopen after concurrent unique commits failed: %v", err)
	}
	defer eng2.Close()
}

func TestMemengine_AlterTableDropColumn_ConcurrentCommit_WALMatchesMemory(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	schema := &storage.TableSchema{
		Name: "alter_wal_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "a", Type: storage.TypeVarChar, Nullable: true},
			{Name: "b", Type: storage.TypeInt, Nullable: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, _ := eng.NewSession()
	tx, _ := sess.BeginTx(storage.TxOptions{})
	if err := tx.Insert("alter_wal_tbl", storage.Record{
		"id": storage.IntValue(1),
		"a":  storage.StringValue("hello"),
		"b":  storage.IntValue(42),
	}); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Concurrent DROP COLUMN a before tx commits
	if err := eng.AlterTable("alter_wal_tbl", func(s *storage.TableSchema) error {
		s.Columns = []storage.Column{s.Columns[0], s.Columns[2]}
		return nil
	}); err != nil {
		t.Fatalf("AlterTable drop column failed: %v", err)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	sess.Close()
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, "tables.mpk"))

	// Reopen and verify WAL replayed b == 42 (not 0)
	eng2 := New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	defer eng2.Close()

	s2, _ := eng2.NewSession()
	defer s2.Close()
	rtx, _ := s2.BeginTx(storage.TxOptions{ReadOnly: true})
	defer rtx.Rollback()
	rec, err := rtx.Get("alter_wal_tbl", storage.IntValue(1))
	if err != nil {
		t.Fatalf("Get after reopen failed: %v", err)
	}
	if rec["b"].IVal != 42 {
		t.Fatalf("WAL data corruption: expected b=42 after reopen, got %+v", rec["b"])
	}
}

func TestMemengine_RenameTable_ConcurrentCommit_WALRemainsBootable(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	schema := &storage.TableSchema{
		Name: "old_ren_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, _ := eng.NewSession()
	tx, _ := sess.BeginTx(storage.TxOptions{})
	if err := tx.Insert("old_ren_tbl", storage.Record{"id": storage.IntValue(7)}); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	if err := eng.RenameTable("old_ren_tbl", "new_ren_tbl"); err != nil {
		t.Fatalf("RenameTable failed: %v", err)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	sess.Close()
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, "tables.mpk"))

	eng2 := New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("Reopen after RenameTable+Commit failed: %v", err)
	}
	defer eng2.Close()

	s2, _ := eng2.NewSession()
	defer s2.Close()
	rtx, _ := s2.BeginTx(storage.TxOptions{ReadOnly: true})
	defer rtx.Rollback()
	rec, err := rtx.Get("new_ren_tbl", storage.IntValue(7))
	if err != nil || rec["id"].IVal != 7 {
		t.Fatalf("expected row id=7 in new_ren_tbl after reopen, got err=%v rec=%+v", err, rec)
	}
}
