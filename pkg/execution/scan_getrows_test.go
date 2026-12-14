package execution_test

import (
	"context"
	"fmt"
	"io"
	"testing"

	"lionsql/pkg/execution"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestIndexScanIterator_PKRangeAndMultiSeek_BatchGetRows(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "items",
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
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	// Insert sparse keys including > 1024 gap to verify multi-batch sparse pkRangeMode.
	inserted := []int64{10, 20, 1500, 1505}
	for _, id := range inserted {
		if err := tx.InsertRow("items", storage.Row{
			Values: []storage.Value{
				storage.IntValue(id),
				storage.StringValue(fmt.Sprintf("v_%d", id)),
			},
		}); err != nil {
			t.Fatalf("InsertRow(%d) failed: %v", id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	readTx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginWithOptions failed: %v", err)
	}
	defer readTx.Rollback()

	// 1. Ascending sparse pkRangeMode spanning > 1024 keys
	lo := storage.IntValue(1)
	hi := storage.IntValue(1600)
	iter := execution.NewIndexScanIterator(readTx, "items", "", "__pk__", &lo, &hi, schema)
	if err := iter.Open(context.Background()); err != nil {
		t.Fatalf("Open asc failed: %v", err)
	}
	var gotAsc []int64
	for {
		tup, err := iter.Next(context.Background())
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next asc failed: %v", err)
		}
		gotAsc = append(gotAsc, tup.Get("id").(int64))
	}
	_ = iter.Close()
	if fmt.Sprint(gotAsc) != "[10 20 1500 1505]" {
		t.Fatalf("asc got %v, want [10 20 1500 1505]", gotAsc)
	}

	// 2. Descending pkRangeMode
	descIter := execution.NewIndexScanIterator(readTx, "items", "", "__pk__", &lo, &hi, schema)
	descIter.Desc = true
	if err := descIter.Open(context.Background()); err != nil {
		t.Fatalf("Open desc failed: %v", err)
	}
	var gotDesc []int64
	for {
		tup, err := descIter.Next(context.Background())
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next desc failed: %v", err)
		}
		gotDesc = append(gotDesc, tup.Get("id").(int64))
	}
	_ = descIter.Close()
	if fmt.Sprint(gotDesc) != "[1505 1500 20 10]" {
		t.Fatalf("desc got %v, want [1505 1500 20 10]", gotDesc)
	}

	// 3. multiSeek && pkMode
	seekKeys := []storage.Value{
		storage.IntValue(1505),
		storage.IntValue(999), // missing
		storage.IntValue(10),
	}
	multiIter := execution.NewIndexMultiSeekIterator(readTx, "items", "", "__pk__", seekKeys, schema)
	if err := multiIter.Open(context.Background()); err != nil {
		t.Fatalf("Open multiSeek failed: %v", err)
	}
	var gotMulti []int64
	for {
		tup, err := multiIter.Next(context.Background())
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next multiSeek failed: %v", err)
		}
		gotMulti = append(gotMulti, tup.Get("id").(int64))
	}
	_ = multiIter.Close()
	if fmt.Sprint(gotMulti) != "[1505 10]" {
		t.Fatalf("multiSeek got %v, want [1505 10]", gotMulti)
	}

	// 4. SortIterator passthrough on pkRangeMode
	idxAsc := execution.NewIndexScanIterator(readTx, "items", "", "__pk__", &lo, &hi, schema)
	sortPass := execution.NewSortIterator(idxAsc, "id ASC")
	if err := sortPass.Open(context.Background()); err != nil {
		t.Fatalf("Open sortPass failed: %v", err)
	}
	if sortPass.SortMethod() != "index-order passthrough" {
		t.Fatalf("expected index-order passthrough, got %q", sortPass.SortMethod())
	}
	var gotPass []int64
	for {
		tup, err := sortPass.Next(context.Background())
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next sortPass failed: %v", err)
		}
		gotPass = append(gotPass, tup.Get("id").(int64))
	}
	_ = sortPass.Close()
	if fmt.Sprint(gotPass) != "[10 20 1500 1505]" {
		t.Fatalf("sortPass got %v, want [10 20 1500 1505]", gotPass)
	}

	// 5. Wide range (>= 4096) fallback enforces range and sorts normally
	wideLo, wideHi := storage.IntValue(15), storage.IntValue(5000)
	idxWide := execution.NewIndexScanIterator(readTx, "items", "", "__pk__", &wideLo, &wideHi, schema)
	sortWide := execution.NewSortIterator(idxWide, "id ASC")
	if err := sortWide.Open(context.Background()); err != nil {
		t.Fatalf("Open sortWide failed: %v", err)
	}
	if sortWide.SortMethod() == "index-order passthrough" {
		t.Fatalf("expected wide range fallback to sort normally, got passthrough")
	}
	var gotWide []int64
	for {
		tup, err := sortWide.Next(context.Background())
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next sortWide failed: %v", err)
		}
		gotWide = append(gotWide, tup.Get("id").(int64))
	}
	_ = sortWide.Close()
	if fmt.Sprint(gotWide) != "[20 1500 1505]" {
		t.Fatalf("sortWide got %v, want [20 1500 1505]", gotWide)
	}
}
