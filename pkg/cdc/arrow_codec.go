package cdc

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"lionsql/pkg/storage"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

const (
	// ArrowMIMEType is the standard content type for Apache Arrow IPC streams.
	ArrowMIMEType = "application/vnd.apache.arrow.stream"

	// DefaultArrowBatchSize matches DuckDB's standard vector size for micro-batching.
	DefaultArrowBatchSize = 1024

	// ArrowOpInsert..ArrowOpDDL are compact numeric opcodes for the _op metadata column.
	ArrowOpInsert   uint8 = 1
	ArrowOpUpdate   uint8 = 2
	ArrowOpDelete   uint8 = 3
	ArrowOpSnapshot uint8 = 4
	ArrowOpDDL      uint8 = 5
)

// OpTypeToArrowCode converts a CDC OpType into its compact uint8 Arrow opcode.
func OpTypeToArrowCode(op OpType) uint8 {
	switch op {
	case OpInsert:
		return ArrowOpInsert
	case OpUpdate:
		return ArrowOpUpdate
	case OpDelete:
		return ArrowOpDelete
	case OpSnapshot:
		return ArrowOpSnapshot
	case OpDDL:
		return ArrowOpDDL
	default:
		return 0
	}
}

// StorageTypeToArrowType maps a LionSQL storage.DataType to its corresponding Apache Arrow DataType.
func StorageTypeToArrowType(dt storage.DataType) arrow.DataType {
	switch dt {
	case storage.TypeInt:
		return arrow.PrimitiveTypes.Int64
	case storage.TypeFloat:
		return arrow.PrimitiveTypes.Float64
	case storage.TypeReal:
		return arrow.PrimitiveTypes.Float32
	case storage.TypeBool:
		return arrow.FixedWidthTypes.Boolean
	case storage.TypeDateTime:
		return arrow.FixedWidthTypes.Timestamp_us
	case storage.TypeDate:
		return arrow.FixedWidthTypes.Date32
	case storage.TypeTime:
		return arrow.FixedWidthTypes.Time64us
	case storage.TypeBinary:
		return arrow.BinaryTypes.Binary
	default:
		// TypeVarChar, TypeUUID, TypeJSON, TypeDecimal, and unknown types map to UTF-8 String.
		return arrow.BinaryTypes.String
	}
}

// TableSchemaToArrowSchema builds an Arrow Schema with CDC metadata columns (_lsn, _ts, _op, _key)
// followed by all visible columns from the given LionSQL TableSchema.
func TableSchemaToArrowSchema(tbl storage.TableSchema) *arrow.Schema {
	fields := make([]arrow.Field, 0, 4+len(tbl.Columns))
	fields = append(fields,
		arrow.Field{Name: "_lsn", Type: arrow.PrimitiveTypes.Int64, Nullable: false},
		arrow.Field{Name: "_ts", Type: arrow.FixedWidthTypes.Timestamp_us, Nullable: false},
		arrow.Field{Name: "_op", Type: arrow.PrimitiveTypes.Uint8, Nullable: false},
		arrow.Field{Name: "_key", Type: arrow.BinaryTypes.String, Nullable: true},
	)
	for _, col := range tbl.Columns {
		if col.Hidden {
			continue
		}
		// CDC data columns are always nullable in the Arrow stream so DELETE events
		// (which only carry _key) can omit row payloads without violating Arrow nullability.
		fields = append(fields, arrow.Field{
			Name:     col.Name,
			Type:     StorageTypeToArrowType(col.Type),
			Nullable: true,
		})
	}
	meta := arrow.NewMetadata([]string{"lionsql.table"}, []string{tbl.Name})
	return arrow.NewSchema(fields, &meta)
}

// ArrowBatchEncoder encodes CDC ChangeEvents into Apache Arrow RecordBatches for a single table.
type ArrowBatchEncoder struct {
	alloc       memory.Allocator
	tableSchema storage.TableSchema
	arrowSchema *arrow.Schema
	columns     []storage.Column
	builder     *array.RecordBuilder
	batchSize   int
	pending     int
}

// NewArrowBatchEncoder creates a reusable ArrowBatchEncoder for the given table schema.
func NewArrowBatchEncoder(tbl storage.TableSchema, batchSize int) *ArrowBatchEncoder {
	if batchSize <= 0 {
		batchSize = DefaultArrowBatchSize
	}
	alloc := memory.DefaultAllocator
	aSchema := TableSchemaToArrowSchema(tbl)
	visibleCols := make([]storage.Column, 0, len(tbl.Columns))
	for _, col := range tbl.Columns {
		if !col.Hidden {
			visibleCols = append(visibleCols, col)
		}
	}
	builder := array.NewRecordBuilder(alloc, aSchema)
	builder.Reserve(batchSize)
	return &ArrowBatchEncoder{
		alloc:       alloc,
		tableSchema: tbl,
		arrowSchema: aSchema,
		columns:     visibleCols,
		builder:     builder,
		batchSize:   batchSize,
	}
}

// Schema returns the Arrow schema produced by this encoder.
func (e *ArrowBatchEncoder) Schema() *arrow.Schema {
	return e.arrowSchema
}

// Pending returns the number of rows currently buffered in the RecordBuilder.
func (e *ArrowBatchEncoder) Pending() int {
	return e.pending
}

// BatchSize returns the configured micro-batch flush threshold.
func (e *ArrowBatchEncoder) BatchSize() int {
	return e.batchSize
}

// AppendEvent appends a ChangeEvent to the current micro-batch.
// It returns true if the batch has reached BatchSize and should be flushed.
func (e *ArrowBatchEncoder) AppendEvent(ev ChangeEvent) bool {
	e.builder.Field(0).(*array.Int64Builder).Append(ev.LSN)
	e.builder.Field(1).(*array.TimestampBuilder).Append(arrow.Timestamp(ev.Timestamp / 1000)) // ns -> us
	e.builder.Field(2).(*array.Uint8Builder).Append(OpTypeToArrowCode(ev.Op))
	keyBuilder := e.builder.Field(3).(*array.StringBuilder)
	if ev.Key == "" {
		keyBuilder.AppendNull()
	} else {
		keyBuilder.Append(ev.Key)
	}

	for i, col := range e.columns {
		fb := e.builder.Field(4 + i)
		if ev.Data == nil {
			fb.AppendNull()
			continue
		}
		val, ok := ev.Data[col.Name]
		if !ok || val == nil {
			fb.AppendNull()
			continue
		}
		appendAnyToArrowBuilder(fb, col.Type, val)
	}

	e.pending++
	return e.pending >= e.batchSize
}

// Flush materializes the buffered rows into an Arrow RecordBatch and resets the builder.
// The caller is responsible for calling Release() on the returned RecordBatch.
func (e *ArrowBatchEncoder) Flush() arrow.RecordBatch {
	if e.pending == 0 {
		return nil
	}
	rec := e.builder.NewRecordBatch()
	e.pending = 0
	e.builder.Reserve(e.batchSize)
	return rec
}

// Release frees all underlying builder memory.
func (e *ArrowBatchEncoder) Release() {
	if e.builder != nil {
		e.builder.Release()
		e.builder = nil
	}
}

// ArrowStreamWriter writes Arrow RecordBatches in IPC streaming format to an io.Writer.
type ArrowStreamWriter struct {
	writer *ipc.Writer
}

// NewArrowStreamWriter creates an IPC stream writer initialized with the given Arrow schema.
func NewArrowStreamWriter(w io.Writer, schema *arrow.Schema) *ArrowStreamWriter {
	return &ArrowStreamWriter{
		writer: ipc.NewWriter(w, ipc.WithSchema(schema)),
	}
}

// WriteBatch writes a single RecordBatch to the IPC stream.
func (w *ArrowStreamWriter) WriteBatch(rec arrow.RecordBatch) error {
	if rec == nil {
		return nil
	}
	return w.writer.Write(rec)
}

// Close finalizes the Arrow IPC stream by writing the end-of-stream marker.
func (w *ArrowStreamWriter) Close() error {
	if w.writer == nil {
		return nil
	}
	err := w.writer.Close()
	w.writer = nil
	return err
}

func appendAnyToArrowBuilder(fb array.Builder, dt storage.DataType, val any) {
	switch b := fb.(type) {
	case *array.Int64Builder:
		if v, ok := coerceInt64(val); ok {
			b.Append(v)
		} else {
			b.AppendNull()
		}
	case *array.Float64Builder:
		if v, ok := coerceFloat64(val); ok {
			b.Append(v)
		} else {
			b.AppendNull()
		}
	case *array.Float32Builder:
		if v, ok := coerceFloat64(val); ok {
			b.Append(float32(v))
		} else {
			b.AppendNull()
		}
	case *array.BooleanBuilder:
		if v, ok := coerceBool(val); ok {
			b.Append(v)
		} else {
			b.AppendNull()
		}
	case *array.TimestampBuilder:
		if t, ok := coerceTime(val); ok {
			b.Append(arrow.Timestamp(t.UnixMicro()))
		} else {
			b.AppendNull()
		}
	case *array.Date32Builder:
		if t, ok := coerceTime(val); ok {
			b.Append(arrow.Date32FromTime(t))
		} else {
			b.AppendNull()
		}
	case *array.Time64Builder:
		if t, ok := coerceTime(val); ok {
			us := int64(t.Hour())*3600_000_000 + int64(t.Minute())*60_000_000 + int64(t.Second())*1_000_000 + int64(t.Nanosecond()/1000)
			b.Append(arrow.Time64(us))
		} else {
			b.AppendNull()
		}
	case *array.BinaryBuilder:
		switch v := val.(type) {
		case []byte:
			b.Append(v)
		case string:
			b.Append([]byte(v))
		default:
			b.Append([]byte(fmt.Sprint(v)))
		}
	case *array.StringBuilder:
		if dt == storage.TypeJSON || dt == storage.TypeDecimal || dt == storage.TypeUUID || dt == storage.TypeVarChar {
			b.Append(fmt.Sprint(val))
		} else {
			b.Append(fmt.Sprint(val))
		}
	default:
		fb.AppendNull()
	}
}

func coerceInt64(val any) (int64, bool) {
	switch v := val.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case float64:
		return int64(v), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func coerceFloat64(val any) (float64, bool) {
	switch v := val.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int64:
		return float64(v), true
	case int:
		return float64(v), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func coerceBool(val any) (bool, bool) {
	switch v := val.(type) {
	case bool:
		return v, true
	case int64:
		return v != 0, true
	case int:
		return v != 0, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		return b, err == nil
	default:
		return false, false
	}
}

func coerceTime(val any) (time.Time, bool) {
	switch v := val.(type) {
	case time.Time:
		return v.UTC(), true
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, v); err == nil {
				return t.UTC(), true
			}
		}
		return time.Time{}, false
	default:
		return time.Time{}, false
	}
}
