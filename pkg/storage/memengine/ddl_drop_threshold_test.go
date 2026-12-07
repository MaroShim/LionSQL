package memengine

import (
	"errors"
	"testing"

	"lionsql/pkg/storage"
)

func TestMemEngine_DropColumn_RowThreshold(t *testing.T) {
	eng := New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	err := eng.CreateTable(&storage.TableSchema{
		Name: "t_drop_limit",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "mid", Type: storage.TypeInt},
			{Name: "tail", Type: storage.TypeVarChar},
		},
	})
	if err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	// Seed 9,999 rows (< MaxDropColumnReencodeRows).
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	batch := make([]storage.Record, 0, storage.MaxDropColumnReencodeRows-1)
	for i := 1; i < storage.MaxDropColumnReencodeRows; i++ {
		batch = append(batch, storage.Record{
			"id":   storage.IntValue(int64(i)),
			"mid":  storage.IntValue(int64(i * 10)),
			"tail": storage.StringValue("ok"),
		})
	}
	if err := tx.BatchInsert("t_drop_limit", batch); err != nil {
		t.Fatalf("BatchInsert failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Dropping middle column at 9,999 rows must succeed.
	err = eng.AlterTable("t_drop_limit", func(sch *storage.TableSchema) error {
		sch.Columns = []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "tail", Type: storage.TypeVarChar},
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected middle DROP COLUMN at 9999 rows to succeed, got: %v", err)
	}

	// Insert 1 more row to reach 10,000 rows.
	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx 2 failed: %v", err)
	}
	if err := tx2.Insert("t_drop_limit", storage.Record{
		"id":   storage.IntValue(storage.MaxDropColumnReencodeRows),
		"tail": storage.StringValue("limit"),
	}); err != nil {
		t.Fatalf("Insert 10000th row failed: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit 2 failed: %v", err)
	}

	// Dropping any column at >= 10,000 rows must fail with ErrDropColumnTooManyRows.
	err = eng.AlterTable("t_drop_limit", func(sch *storage.TableSchema) error {
		sch.Columns = []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		}
		return nil
	})
	if !errors.Is(err, storage.ErrDropColumnTooManyRows) {
		t.Fatalf("expected ErrDropColumnTooManyRows at %d rows, got: %v", storage.MaxDropColumnReencodeRows, err)
	}
}
