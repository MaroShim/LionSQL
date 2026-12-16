package cdc

import (
	"bytes"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func makeBenchmarkEvents(n int) []ChangeEvent {
	ts := time.Date(2026, 12, 16, 17, 0, 0, 0, time.UTC).UnixNano()
	events := make([]ChangeEvent, n)
	for i := 0; i < n; i++ {
		events[i] = ChangeEvent{
			LSN:       int64(i + 1),
			Timestamp: ts,
			Table:     "orders",
			Op:        OpInsert,
			Key:       "1",
			Data: map[string]any{
				"id":          int64(i + 1),
				"customer_id": int64(1000 + (i % 500)),
				"amount":      float64(i%100) + 10.5,
				"status":      "PAID",
			},
		}
	}
	return events
}

func BenchmarkCDCEncode_JSON_1024(b *testing.B) {
	events := makeBenchmarkEvents(1024)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var buf bytes.Buffer
		for _, ev := range events {
			data, err := ev.ToJSON()
			if err != nil {
				b.Fatal(err)
			}
			buf.Write(data)
			buf.WriteByte('\n')
		}
		b.SetBytes(int64(buf.Len()))
	}
}

func BenchmarkCDCEncode_Arrow_1024(b *testing.B) {
	events := makeBenchmarkEvents(1024)
	tbl := storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "customer_id", Type: storage.TypeInt},
			{Name: "amount", Type: storage.TypeFloat},
			{Name: "status", Type: storage.TypeVarChar},
		},
	}
	enc := NewArrowBatchEncoder(tbl, 1024)
	defer enc.Release()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var buf bytes.Buffer
		sw := NewArrowStreamWriter(&buf, enc.Schema())
		for _, ev := range events {
			enc.AppendEvent(ev)
		}
		batch := enc.Flush()
		if err := sw.WriteBatch(batch); err != nil {
			b.Fatal(err)
		}
		batch.Release()
		if err := sw.Close(); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(int64(buf.Len()))
	}
}
