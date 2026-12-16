package cdc

import (
	"bytes"
	"testing"
	"time"

	"lionsql/pkg/storage"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
)

func TestStorageTypeToArrowType(t *testing.T) {
	cases := []struct {
		dt   storage.DataType
		want arrow.DataType
	}{
		{storage.TypeInt, arrow.PrimitiveTypes.Int64},
		{storage.TypeFloat, arrow.PrimitiveTypes.Float64},
		{storage.TypeReal, arrow.PrimitiveTypes.Float32},
		{storage.TypeBool, arrow.FixedWidthTypes.Boolean},
		{storage.TypeDateTime, arrow.FixedWidthTypes.Timestamp_us},
		{storage.TypeDate, arrow.FixedWidthTypes.Date32},
		{storage.TypeTime, arrow.FixedWidthTypes.Time64us},
		{storage.TypeBinary, arrow.BinaryTypes.Binary},
		{storage.TypeVarChar, arrow.BinaryTypes.String},
		{storage.TypeUUID, arrow.BinaryTypes.String},
		{storage.TypeJSON, arrow.BinaryTypes.String},
		{storage.TypeDecimal, arrow.BinaryTypes.String},
	}

	for _, tc := range cases {
		got := StorageTypeToArrowType(tc.dt)
		if !arrow.TypeEqual(got, tc.want) {
			t.Errorf("StorageTypeToArrowType(%v) = %v, want %v", tc.dt, got, tc.want)
		}
	}
}

func TestArrowBatchEncoder_RoundTripIPC(t *testing.T) {
	tbl := storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "customer", Type: storage.TypeVarChar},
			{Name: "amount", Type: storage.TypeFloat},
			{Name: "paid", Type: storage.TypeBool},
			{Name: "created_at", Type: storage.TypeDateTime},
			{Name: "_hidden", Type: storage.TypeInt, Hidden: true},
		},
	}

	enc := NewArrowBatchEncoder(tbl, 2)
	defer enc.Release()

	// Metadata (4) + 5 visible columns (hidden excluded) = 9 fields
	if got := enc.Schema().NumFields(); got != 9 {
		t.Fatalf("expected 9 Arrow fields, got %d", got)
	}

	ts := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)

	full := enc.AppendEvent(ChangeEvent{
		LSN:       101,
		Timestamp: ts.UnixNano(),
		Table:     "orders",
		Op:        OpInsert,
		Key:       "1",
		Data: map[string]any{
			"id":         int64(1),
			"customer":   "Alice",
			"amount":     99.5,
			"paid":       true,
			"created_at": ts.Format(time.RFC3339Nano),
		},
	})
	if full {
		t.Fatalf("expected batch not full after 1 event")
	}

	// Second event is a DELETE with nil Data (must encode nulls cleanly).
	full = enc.AppendEvent(ChangeEvent{
		LSN:       102,
		Timestamp: ts.Add(time.Second).UnixNano(),
		Table:     "orders",
		Op:        OpDelete,
		Key:       "1",
	})
	if !full {
		t.Fatalf("expected batch full after 2 events")
	}

	batch := enc.Flush()
	if batch == nil {
		t.Fatalf("expected non-nil RecordBatch")
	}
	defer batch.Release()

	if batch.NumRows() != 2 {
		t.Fatalf("expected 2 rows in batch, got %d", batch.NumRows())
	}

	var buf bytes.Buffer
	sw := NewArrowStreamWriter(&buf, enc.Schema())
	if err := sw.WriteBatch(batch); err != nil {
		t.Fatalf("WriteBatch failed: %v", err)
	}
	if err := sw.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	reader, err := ipc.NewReader(&buf)
	if err != nil {
		t.Fatalf("ipc.NewReader failed: %v", err)
	}
	defer reader.Release()

	if !reader.Next() {
		t.Fatalf("expected at least 1 RecordBatch from IPC stream, err=%v", reader.Err())
	}
	got := reader.RecordBatch()
	if got.NumRows() != 2 {
		t.Fatalf("decoded batch NumRows = %d, want 2", got.NumRows())
	}

	lsnCol := got.Column(0).(*array.Int64)
	opCol := got.Column(2).(*array.Uint8)
	idCol := got.Column(4).(*array.Int64)
	custCol := got.Column(5).(*array.String)
	amtCol := got.Column(6).(*array.Float64)
	paidCol := got.Column(7).(*array.Boolean)

	if lsnCol.Value(0) != 101 || opCol.Value(0) != ArrowOpInsert || idCol.Value(0) != 1 || custCol.Value(0) != "Alice" || amtCol.Value(0) != 99.5 || !paidCol.Value(0) {
		t.Fatalf("unexpected row 0 values: lsn=%d op=%d id=%d cust=%q amt=%v paid=%v",
			lsnCol.Value(0), opCol.Value(0), idCol.Value(0), custCol.Value(0), amtCol.Value(0), paidCol.Value(0))
	}

	if lsnCol.Value(1) != 102 || opCol.Value(1) != ArrowOpDelete || !idCol.IsNull(1) || !custCol.IsNull(1) {
		t.Fatalf("unexpected row 1 DELETE values: lsn=%d op=%d idNull=%v custNull=%v",
			lsnCol.Value(1), opCol.Value(1), idCol.IsNull(1), custCol.IsNull(1))
	}
}
