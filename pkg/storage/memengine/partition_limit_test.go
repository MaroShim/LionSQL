package memengine

import (
	"errors"
	"fmt"
	"testing"

	"lionsql/pkg/storage"
)

func TestMemEngine_MaxPartitionsPerTableGuardrail(t *testing.T) {
	eng := New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "events",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "bucket", Type: storage.TypeInt},
		},
		Partition: &storage.PartitionDef{
			Column: "bucket",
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

	// Insert up to MaxPartitionsPerTable (1024) distinct partitions
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 1; i <= storage.MaxPartitionsPerTable; i++ {
		if err := tx.InsertRow("events", storage.Row{
			Values: []storage.Value{
				storage.IntValue(int64(i)),
				storage.IntValue(int64(i)),
			},
		}); err != nil {
			t.Fatalf("InsertRow(%d) failed: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit 1024 partitions failed: %v", err)
	}

	// 1025th distinct partition must fail-closed with ErrTooManyPartitions
	txOver, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := txOver.InsertRow("events", storage.Row{
		Values: []storage.Value{
			storage.IntValue(int64(storage.MaxPartitionsPerTable + 1)),
			storage.IntValue(int64(storage.MaxPartitionsPerTable + 1)),
		},
	}); err != nil {
		t.Fatalf("InsertRow(1025) failed before commit: %v", err)
	}
	if err := txOver.Commit(); !errors.Is(err, storage.ErrTooManyPartitions) {
		_ = txOver.Rollback()
		t.Fatalf("Commit 1025th partition got %v, want ErrTooManyPartitions", err)
	}
	_ = txOver.Rollback()

	// Inserting into an existing partition still succeeds
	txSame, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := txSame.InsertRow("events", storage.Row{
		Values: []storage.Value{
			storage.IntValue(999999),
			storage.IntValue(1),
		},
	}); err != nil {
		t.Fatalf("InsertRow(existing partition) failed: %v", err)
	}
	if err := txSame.Commit(); err != nil {
		t.Fatalf("Commit existing partition failed: %v", err)
	}

	// Dropping one partition frees a slot
	if err := eng.DropPartition("events", "1"); err != nil {
		t.Fatalf("DropPartition(1) failed: %v", err)
	}
	txAfterDrop, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := txAfterDrop.InsertRow("events", storage.Row{
		Values: []storage.Value{
			storage.IntValue(int64(storage.MaxPartitionsPerTable + 1)),
			storage.IntValue(int64(storage.MaxPartitionsPerTable + 1)),
		},
	}); err != nil {
		t.Fatalf("InsertRow after DropPartition failed: %v", err)
	}
	if err := txAfterDrop.Commit(); err != nil {
		t.Fatalf("Commit after DropPartition failed: %v", err)
	}

	// ALTER TABLE ... PARTITION BY on >1024 distinct values must fail-closed
	unpartSchema := &storage.TableSchema{
		Name: "unpart_events",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "bucket", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(unpartSchema); err != nil {
		t.Fatalf("CreateTable(unpart_events) failed: %v", err)
	}
	txPop, _ := sess.BeginTx(storage.TxOptions{})
	for i := 1; i <= storage.MaxPartitionsPerTable+1; i++ {
		_ = txPop.InsertRow("unpart_events", storage.Row{
			Values: []storage.Value{
				storage.IntValue(int64(i)),
				storage.IntValue(int64(i)),
			},
		})
	}
	if err := txPop.Commit(); err != nil {
		t.Fatalf("Commit unpart_events failed: %v", err)
	}

	err = eng.AlterTable("unpart_events", func(s *storage.TableSchema) error {
		s.Partition = &storage.PartitionDef{
			Column: "bucket",
		}
		return nil
	})
	if !errors.Is(err, storage.ErrTooManyPartitions) {
		t.Fatalf("AlterTable(>1024 partitions) got %v, want ErrTooManyPartitions (fmt=%s)", err, fmt.Sprint(err))
	}
}
