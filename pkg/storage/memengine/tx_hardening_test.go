package memengine

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestMemTx_UniqueCaseInsensitive_PreWALReject(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultOptions(dir)
	opts.FsyncPolicy = FsyncAlways
	eng := NewWithOptions(opts)
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	schema := storage.TableSchema{
		Name: "users_uq",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
			{Name: "email", Type: storage.TypeVarChar, Nullable: false},
		},
		Indexes: []storage.IndexSchema{
			{Name: "UQ_Users_Email", Columns: []string{"email"}, Unique: true},
		},
	}
	if err := eng.CreateTable(&schema); err != nil {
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
	if err := tx.Insert("users_uq", storage.Record{
		"id":    storage.IntValue(1),
		"email": storage.StringValue("Foo@Bar.com"),
	}); err != nil {
		t.Fatalf("first Insert: %v", err)
	}
	err = tx.Insert("users_uq", storage.Record{
		"id":    storage.IntValue(2),
		"email": storage.StringValue("foo@bar.com "),
	})
	if !errors.Is(err, storage.ErrUniqueViolation) {
		t.Fatalf("expected ErrUniqueViolation on case/trailing-space duplicate in same tx, got: %v", err)
	}
	_ = tx.Rollback()
}

func TestMemTx_CommitWALError_AdvancesHookLSN(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultOptions(dir)
	opts.FsyncPolicy = FsyncAlways
	eng := NewWithOptions(opts)
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	schema := storage.TableSchema{
		Name: "items_wal_err",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
		},
	}
	if err := eng.CreateTable(&schema); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	hookCh := make(chan int64, 4)
	eng.SetWALHook(func(rec WALRecord) {
		hookCh <- rec.LSN
	})

	var failWrite atomic.Bool
	failWrite.Store(true)
	eng.SetWALHooks(func(f *os.File, b []byte) (int, error) {
		if failWrite.Swap(false) {
			return 0, errors.New("injected write error")
		}
		return f.Write(b)
	}, nil)

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	tx1, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx tx1: %v", err)
	}
	if err := tx1.Insert("items_wal_err", storage.Record{"id": storage.IntValue(1)}); err != nil {
		t.Fatalf("Insert tx1: %v", err)
	}
	if err := tx1.Commit(); err == nil {
		t.Fatal("expected tx1.Commit to fail due to injected sync error")
	}

	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx tx2: %v", err)
	}
	if err := tx2.Insert("items_wal_err", storage.Record{"id": storage.IntValue(2)}); err != nil {
		t.Fatalf("Insert tx2: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit tx2: %v", err)
	}

	select {
	case <-hookCh:
	case <-time.After(2 * time.Second):
		t.Fatal("WAL hook stalled after prior Commit WAL sync failure (skipWALHookLSN missing)")
	}
}

func TestMemTx_RollbackTo_TableVariableDeletePreserved(t *testing.T) {
	eng := New()
	defer eng.Close()

	tvName := "@tv_orders"
	schema := storage.TableSchema{
		Name: tvName,
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
			{Name: "val", Type: storage.TypeVarChar, Nullable: false},
		},
	}
	if err := eng.CreateTable(&schema); err != nil {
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

	if err := tx.Insert(tvName, storage.Record{
		"id":  storage.IntValue(1),
		"val": storage.StringValue("before_sp"),
	}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := tx.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint: %v", err)
	}
	if err := tx.Delete(tvName, storage.IntValue(1)); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := tx.RollbackTo("sp1"); err != nil {
		t.Fatalf("RollbackTo: %v", err)
	}

	_, err = tx.GetRow(tvName, storage.IntValue(1))
	if !errors.Is(err, storage.ErrKeyNotFound) {
		t.Fatalf("expected deleted @tv row to stay deleted after RollbackTo, got err=%v", err)
	}
}

func TestMemWAL_MarshalBinary_OversizedKeyError(t *testing.T) {
	oversized := strings.Repeat("k", 70000)
	_, err := MarshalWALRecordBinary(WALRecord{
		LSN: 1,
		Ops: []WALOp{
			{Type: OpInsert, Table: "t", Key: oversized},
		},
	})
	if err == nil {
		t.Fatal("expected MarshalWALRecordBinary to return error for oversized key (> 65535 bytes)")
	}

	_, err = MarshalWALRecordBinary(WALRecord{
		LSN: 2,
		Ops: []WALOp{
			{Type: OpInsert, Table: oversized, Key: "1"},
		},
	})
	if err == nil {
		t.Fatal("expected MarshalWALRecordBinary to return error for oversized table name (> 65535 bytes)")
	}
}

func TestMemPersistence_ApplyWAL_ConcurrentRead_Race(t *testing.T) {
	eng := New()
	defer eng.Close()

	schema := storage.TableSchema{
		Name: "wal_race_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
			{Name: "grp", Type: storage.TypeInt, Nullable: false},
		},
		Partition: &storage.PartitionDef{
			Column: "grp",
			Func:   "COLUMN",
		},
	}
	if err := eng.CreateTable(&schema); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= 40; i++ {
			select {
			case <-stop:
				return
			default:
			}
			rec := storage.Record{
				"id":  storage.IntValue(int64(i)),
				"grp": storage.IntValue(int64(i % 3)),
			}
			_ = eng.ApplyWALRecord(WALRecord{
				LSN: int64(i),
				Ops: []WALOp{{Type: OpInsert, Table: "wal_race_tbl", Key: fmt.Sprintf("%d", i), Record: rec}},
			})
			if i == 15 {
				_ = eng.ApplyWALRecord(WALRecord{
					LSN: int64(100 + i),
					Ops: []WALOp{{
						Type: OpCreateIndex,
						IndexSchema: &storage.IndexSchema{
							Name:      "idx_wal_grp",
							TableName: "wal_race_tbl",
							Columns:   []string{"grp"},
						},
					}},
				})
			}
			if i == 30 {
				_ = eng.ApplyWALRecord(WALRecord{
					LSN: int64(200 + i),
					Ops: []WALOp{{Type: OpDropIndex, Table: "wal_race_tbl", IndexName: "idx_wal_grp"}},
				})
			}
		}
	}()

	for r := 0; r < 2; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sess, err := eng.NewSession()
			if err != nil {
				return
			}
			defer sess.Close()
			for i := 0; i < 40; i++ {
				tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
				if err != nil {
					continue
				}
				_, _ = tx.GetRow("wal_race_tbl", storage.IntValue(1))
				if cur, err := tx.Scan("wal_race_tbl"); err == nil {
					for cur.Next() {
					}
					_ = cur.Close()
				}
				if cur, err := tx.IndexScan("wal_race_tbl", "idx_wal_grp", nil, nil); err == nil {
					for cur.Next() {
					}
					_ = cur.Close()
				}
				_, _ = eng.GetPartitions("wal_race_tbl")
				_ = tx.Rollback()
			}
		}()
	}

	wg.Wait()
	close(stop)
}

func TestMemEngine_Close_ConcurrentCommit_Race(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultOptions(dir)
	opts.AOFThreshold = 1
	eng := NewWithOptions(opts)
	if err := eng.Open(dir); err != nil {
		t.Fatalf("Open: %v", err)
	}

	schema := storage.TableSchema{
		Name: "close_race_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
		},
	}
	if err := eng.CreateTable(&schema); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	var wg sync.WaitGroup
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			sess, err := eng.NewSession()
			if err != nil {
				return
			}
			defer sess.Close()
			for i := 0; i < 20; i++ {
				tx, err := sess.BeginTx(storage.TxOptions{})
				if err != nil {
					return
				}
				_ = tx.Insert("close_race_tbl", storage.Record{"id": storage.IntValue(int64(base*100 + i))})
				_ = tx.Commit()
				_, _ = eng.ListTables()
			}
		}(w)
	}
	_ = eng.Close()
	wg.Wait()
}

func TestMemTx_RemapRowToSchema_IncompatibleTypeError(t *testing.T) {
	eng := New()
	defer eng.Close()

	src := &storage.TableSchema{
		Name: "remap_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
			{Name: "val", Type: storage.TypeVarChar, Nullable: false},
		},
	}
	dst := &storage.TableSchema{
		Name: "remap_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
			{Name: "val", Type: storage.TypeInt, Nullable: false},
		},
	}

	_, err := remapRowToSchema(
		storage.Row{Values: []storage.Value{storage.IntValue(1), storage.StringValue("not_an_int")}},
		src,
		dst,
	)
	if err == nil {
		t.Fatal("expected remapRowToSchema to return error on incompatible VARCHAR -> INT conversion")
	}
}

func TestMemEngine_AddColumn_Limits(t *testing.T) {
	eng := New()
	defer eng.Close()

	cols := make([]storage.Column, storage.MaxColumnsPerTable)
	cols[0] = storage.Column{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false}
	for i := 1; i < storage.MaxColumnsPerTable; i++ {
		cols[i] = storage.Column{Name: fmt.Sprintf("c%d", i), Type: storage.TypeBool, Nullable: true}
	}
	if err := eng.CreateTable(&storage.TableSchema{Name: "max_cols_tbl", Columns: cols}); err != nil {
		t.Fatalf("CreateTable(1024 cols): %v", err)
	}
	err := eng.AddColumn("max_cols_tbl", &storage.Column{Name: "c_over", Type: storage.TypeBool, Nullable: true})
	if !errors.Is(err, storage.ErrTooManyColumns) {
		t.Fatalf("expected ErrTooManyColumns on 1025th column, got: %v", err)
	}

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "inline_limit_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
		},
	}); err != nil {
		t.Fatalf("CreateTable(inline_limit_tbl): %v", err)
	}
	err = eng.AddColumn("inline_limit_tbl", &storage.Column{Name: "big", Type: storage.TypeVarChar, RawType: "CHAR", Precision: 8100, IsFixed: true, Nullable: true})
	if !errors.Is(err, storage.ErrInlineRowTooLarge) {
		t.Fatalf("expected ErrInlineRowTooLarge when AddColumn exceeds 8060B, got: %v", err)
	}
}
