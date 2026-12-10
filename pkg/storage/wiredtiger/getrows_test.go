//go:build cgo && wiredtiger

package wiredtiger

import (
	"errors"
	"fmt"
	"testing"

	"lionsql/pkg/storage"
)

func setupWTGetRowsTable(t testing.TB, eng *Engine, count int) {
	t.Helper()
	schema := &storage.TableSchema{
		Name: "items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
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
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	for i := 1; i <= count; i++ {
		if i%5 == 0 {
			continue
		}
		err := tx.InsertRow("items", storage.Row{
			Values: []storage.Value{
				storage.IntValue(int64(i)),
				storage.StringValue(fmt.Sprintf("item_%d", i)),
			},
		})
		if err != nil {
			t.Fatalf("InsertRow(%d) failed: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
}

func TestWT_GetRows(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	setupWTGetRowsTable(t, eng, 20)

	pks := []storage.Value{
		storage.IntValue(1),
		storage.IntValue(5), // missing
		storage.IntValue(3),
		storage.IntValue(10), // missing
		storage.IntValue(7),
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	rows, err := tx.GetRows("items", pks)
	if err != nil {
		t.Fatalf("GetRows failed: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3", len(rows))
	}
	wantIDs := []int64{1, 3, 7}
	for idx, wantID := range wantIDs {
		if rows[idx].Values[0].IVal != wantID {
			t.Errorf("row[%d].id = %d, want %d", idx, rows[idx].Values[0].IVal, wantID)
		}
	}

	emptyRows, err := tx.GetRows("items", nil)
	if err != nil {
		t.Fatalf("GetRows(empty) failed: %v", err)
	}
	if len(emptyRows) != 0 {
		t.Errorf("GetRows(empty) got %d rows, want 0", len(emptyRows))
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if _, err := tx.GetRows("items", pks); !errors.Is(err, storage.ErrTxClosed) {
		t.Errorf("GetRows on closed tx got %v, want ErrTxClosed", err)
	}
}

func BenchmarkWT_GetRow100(b *testing.B) {
	eng := New()
	if err := eng.Open(b.TempDir()); err != nil {
		b.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()
	setupWTGetRowsTable(b, eng, 200)

	pks := make([]storage.Value, 100)
	for i := range pks {
		pks[i] = storage.IntValue(int64(i + 1))
	}

	sess, _ := eng.NewSession()
	defer sess.Close()
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tx, _ := sess.BeginTx(storage.TxOptions{})
		for _, pk := range pks {
			_, _ = tx.GetRow("items", pk)
		}
		_ = tx.Rollback()
	}
}

func BenchmarkWT_GetRows100(b *testing.B) {
	eng := New()
	if err := eng.Open(b.TempDir()); err != nil {
		b.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()
	setupWTGetRowsTable(b, eng, 200)

	pks := make([]storage.Value, 100)
	for i := range pks {
		pks[i] = storage.IntValue(int64(i + 1))
	}

	sess, _ := eng.NewSession()
	defer sess.Close()
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tx, _ := sess.BeginTx(storage.TxOptions{})
		_, _ = tx.GetRows("items", pks)
		_ = tx.Rollback()
	}
}
