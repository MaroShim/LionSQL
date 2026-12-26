package storage

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	TupleCodecV2      byte = 0x02
	TupleCodecVersion byte = TupleCodecV2

	// Tuple Header Flag Bits (Byte 1)
	TupleFlagNone       byte = 0x00
	TupleFlagNoNulls    byte = 0x01 // Reserved: No NULL values exist (null bitmap omitted)
	TupleFlagCompressed byte = 0x02 // Reserved: Row payload is compressed
	TupleFlagToast      byte = 0x04 // Out-of-line TOAST pointer present
	TupleFlagExtended   byte = 0x08 // Reserved: Extended header metadata present

	// TOAST Chunk Architecture Constants (ARCH-TOAST-OUT-OF-ROW-CHUNKS-1)
	ToastThreshold = 2048 // Maximum inline payload size before considering out-of-line TOAST
	ToastChunkSize = 4000 // Size of each individual chunk stored in _toast_<Table> (4KB page aligned)
)

// ToastPointer represents an out-of-line pointer to a chunked LOB value (16 bytes).
type ToastPointer struct {
	ChunkID    uint64 // Global unique chunk ID
	TotalSize  uint32 // Original uncompressed byte length (max 16MB)
	ChunkCount uint16 // ceil(TotalSize / ToastChunkSize)
	Flags      uint16 // Flags (0x01: LZ4 compressed, 0x00: raw)
}

// EncodeToastPointer encodes a ToastPointer into a fixed 16-byte slice.
func (tp ToastPointer) Encode() [16]byte {
	var buf [16]byte
	binary.LittleEndian.PutUint64(buf[0:8], tp.ChunkID)
	binary.LittleEndian.PutUint32(buf[8:12], tp.TotalSize)
	binary.LittleEndian.PutUint16(buf[12:14], tp.ChunkCount)
	binary.LittleEndian.PutUint16(buf[14:16], tp.Flags)
	return buf
}

// DecodeToastPointer decodes a fixed 16-byte slice into a ToastPointer.
func DecodeToastPointer(buf []byte) (ToastPointer, error) {
	if len(buf) < 16 {
		return ToastPointer{}, ErrTupleBufferTooShort
	}
	return ToastPointer{
		ChunkID:    binary.LittleEndian.Uint64(buf[0:8]),
		TotalSize:  binary.LittleEndian.Uint32(buf[8:12]),
		ChunkCount: binary.LittleEndian.Uint16(buf[12:14]),
		Flags:      binary.LittleEndian.Uint16(buf[14:16]),
	}, nil
}

// IsTupleCodec reports whether the byte matches the LionSQL binary tuple codec header version.
func IsTupleCodec(b byte) bool {
	return b == TupleCodecVersion
}

var (
	ErrInvalidTupleHeader  = errors.New("invalid tuple header or version")
	ErrTupleBufferTooShort = errors.New("tuple buffer truncated or too short")

	tupleBufferPool = sync.Pool{
		New: func() any {
			b := make([]byte, 0, 512)
			return &b
		},
	}
)

// GetTupleBuffer borrows a scratch slice from the global buffer pool.
func GetTupleBuffer() *[]byte {
	return tupleBufferPool.Get().(*[]byte)
}

const maxPooledTupleBufferCap = 64 * 1024

// PutTupleBuffer returns a scratch slice back to the global buffer pool, dropping oversized LOB buffers ([RULE:BoundedBuffers]).
func PutTupleBuffer(buf *[]byte) {
	if buf == nil || cap(*buf) > maxPooledTupleBufferCap {
		return
	}
	*buf = (*buf)[:0]
	tupleBufferPool.Put(buf)
}

// Row represents an ordered sequence of column values aligned with TableSchema.Columns.
type Row struct {
	Values []Value
}

// Clone returns a copy of Row with its Values slice copied.
func (r Row) Clone() Row {
	if r.Values == nil {
		return Row{}
	}
	vals := make([]Value, len(r.Values))
	copy(vals, r.Values)
	return Row{Values: vals}
}

// RecordToRow converts a column-mapped Record into an ordered Row according to schema.
func (s *TableSchema) RecordToRow(rec Record) Row {
	return s.RecordToRowWithArena(rec, nil)
}

// RecordToRowWithArena converts a Record into an ordered Row using arena memory if non-nil.
func (s *TableSchema) RecordToRowWithArena(rec Record, arena *Arena) Row {
	if s == nil {
		return Row{}
	}
	var vals []Value
	if arena != nil {
		vals = arena.AllocValues(len(s.Columns))
	} else {
		vals = make([]Value, len(s.Columns))
	}
	for i, col := range s.Columns {
		if v, ok := rec.Get(col.Name); ok {
			vals[i] = v
		} else {
			vals[i] = NullValue(col.Type)
		}
	}
	return Row{Values: vals}
}

// RowToRecord converts an ordered Row back into a column-mapped Record according to schema.
func (s *TableSchema) RowToRecord(row Row) Record {
	if s == nil {
		return nil
	}
	rec := make(Record, len(s.Columns))
	for i, col := range s.Columns {
		if i < len(row.Values) {
			rec[col.Name] = row.Values[i]
		} else if strings.TrimSpace(col.Default) != "" {
			rec[col.Name] = ParseLiteralDefault(col.Default, col.Type)
		} else {
			rec[col.Name] = NullValue(col.Type)
		}
	}
	return rec
}

// ApplyRecordToRow updates a Row with the fields present in rec according to schema.
func (s *TableSchema) ApplyRecordToRow(row Row, rec Record) Row {
	if s == nil {
		return row
	}
	vals := make([]Value, len(s.Columns))
	if len(row.Values) > 0 {
		copy(vals, row.Values)
	}
	for i, col := range s.Columns {
		if v, ok := rec.Get(col.Name); ok {
			vals[i] = v
		} else if i >= len(row.Values) {
			vals[i] = NullValue(col.Type)
		}
	}
	return Row{Values: vals}
}

// RowMatchesFK checks whether row values for the given columns match the provided target values.
func (s *TableSchema) RowMatchesFK(row Row, cols []string, vals []Value) bool {
	if s == nil || len(cols) != len(vals) {
		return false
	}
	for i, col := range cols {
		_, idx, found := s.FindColumn(col)
		if !found || idx < 0 || idx >= len(row.Values) {
			return false
		}
		v := row.Values[idx]
		if v.IsNull || vals[i].IsNull {
			return false
		}
		if !v.Equal(vals[i]) {
			return false
		}
	}
	return true
}

// EncodeRow encodes an ordered Row into a compact schema-aware binary tuple.
func EncodeRow(schema *TableSchema, row Row) ([]byte, error) {
	if schema == nil {
		return nil, errors.New("nil table schema")
	}

	numCols := len(schema.Columns)
	if numCols > MaxColumnsPerTable {
		return nil, fmt.Errorf("%w: column count %d exceeds maximum limit (%d)", ErrTooManyColumns, numCols, MaxColumnsPerTable)
	}
	nullBitmapLen := (numCols + 7) / 8

	buf := make([]byte, 4+nullBitmapLen, 64)
	return EncodeRowToBuffer(schema, row, buf)
}

// EncodeRowToBuffer encodes an ordered Row into the provided destination slice, reusing its capacity.
func EncodeRowToBuffer(schema *TableSchema, row Row, buf []byte) ([]byte, error) {
	if schema == nil {
		return nil, errors.New("nil table schema")
	}

	numCols := len(schema.Columns)
	if numCols > MaxColumnsPerTable {
		return nil, fmt.Errorf("%w: column count %d exceeds maximum limit (%d)", ErrTooManyColumns, numCols, MaxColumnsPerTable)
	}
	nullBitmapLen := (numCols + 7) / 8

	neededLen := 4 + nullBitmapLen
	if cap(buf) < neededLen {
		buf = make([]byte, neededLen, neededLen+numCols*8)
	} else {
		buf = buf[:neededLen]
		for i := 0; i < neededLen; i++ {
			buf[i] = 0
		}
	}
	buf[0] = TupleCodecVersion
	buf[1] = TupleFlagNone
	binary.LittleEndian.PutUint16(buf[2:4], uint16(numCols))

	var scratch [10]byte

	for i, col := range schema.Columns {
		var val Value
		if i < len(row.Values) {
			val = row.Values[i]
		} else {
			val = NullValue(col.Type)
		}
		if val.IsNull {
			buf[4+(i/8)] |= 1 << (i % 8)
			continue
		}

		switch col.Type {
		case TypeInt:
			n := binary.PutVarint(scratch[:], val.IVal)
			buf = append(buf, scratch[:n]...)

		case TypeReal:
			f := val.FVal
			if val.Type != TypeFloat && val.Type != TypeReal {
				if val.Type == TypeDecimal {
					f = val.DVal.Float64()
				} else if val.Type == TypeInt {
					f = float64(val.IVal)
				} else if val.Type == TypeVarChar {
					if pf, err := strconv.ParseFloat(val.SVal, 64); err == nil {
						f = pf
					}
				}
			}
			bits := math.Float32bits(float32(f))
			binary.LittleEndian.PutUint32(scratch[:4], bits)
			buf = append(buf, scratch[:4]...)

		case TypeFloat:
			f := val.FVal
			if val.Type != TypeFloat && val.Type != TypeReal {
				if val.Type == TypeDecimal {
					f = val.DVal.Float64()
				} else if val.Type == TypeInt {
					f = float64(val.IVal)
				} else if val.Type == TypeVarChar {
					if pf, err := strconv.ParseFloat(val.SVal, 64); err == nil {
						f = pf
					}
				}
			}
			bits := math.Float64bits(f)
			binary.LittleEndian.PutUint64(scratch[:8], bits)
			buf = append(buf, scratch[:8]...)

		case TypeBool:
			bVal := val.BVal
			if val.Type != TypeBool {
				bVal = BoolValueFromAny(val).BVal
			}
			if bVal {
				buf = append(buf, 1)
			} else {
				buf = append(buf, 0)
			}

		case TypeDateTime:
			tVal := val.TVal
			if tVal.IsZero() && val.SVal != "" {
				if t, err := parseTimeFromValue(val); err == nil {
					tVal = t
				}
			}
			binary.LittleEndian.PutUint64(scratch[:8], uint64(tVal.UnixMicro()))
			buf = append(buf, scratch[:8]...)

		case TypeDate:
			tVal := val.TVal
			if tVal.IsZero() && val.SVal != "" {
				if t, err := parseTimeFromValue(val); err == nil {
					tVal = t
				}
			}
			binary.LittleEndian.PutUint64(scratch[:8], uint64(tVal.Unix()))
			buf = append(buf, scratch[:8]...)

		case TypeTime:
			str := val.SVal
			n := binary.PutUvarint(scratch[:], uint64(len(str)))
			if n > MaxRowSize-len(buf) || len(str) > MaxRowSize-len(buf)-n {
				return nil, fmt.Errorf("%w: encoded row size exceeds maximum limit (%d bytes)", ErrRowTooLarge, MaxRowSize)
			}
			buf = append(buf, scratch[:n]...)
			buf = append(buf, str...)

		case TypeBinary:
			raw := val.BinVal
			n := binary.PutUvarint(scratch[:], uint64(len(raw)))
			if n > MaxRowSize-len(buf) || len(raw) > MaxRowSize-len(buf)-n {
				return nil, fmt.Errorf("%w: encoded row size exceeds maximum limit (%d bytes)", ErrRowTooLarge, MaxRowSize)
			}
			buf = append(buf, scratch[:n]...)
			buf = append(buf, raw...)

		case TypeDecimal:
			str := val.Decimal().String()
			n := binary.PutUvarint(scratch[:], uint64(len(str)))
			if n > MaxRowSize-len(buf) || len(str) > MaxRowSize-len(buf)-n {
				return nil, fmt.Errorf("%w: encoded row size exceeds maximum limit (%d bytes)", ErrRowTooLarge, MaxRowSize)
			}
			buf = append(buf, scratch[:n]...)
			buf = append(buf, str...)

		case TypeVarChar, TypeJSON, TypeUUID:
			str := val.SVal
			n := binary.PutUvarint(scratch[:], uint64(len(str)))
			if n > MaxRowSize-len(buf) || len(str) > MaxRowSize-len(buf)-n {
				return nil, fmt.Errorf("%w: encoded row size exceeds maximum limit (%d bytes)", ErrRowTooLarge, MaxRowSize)
			}
			buf = append(buf, scratch[:n]...)
			buf = append(buf, str...)

		default:
			str := val.String()
			n := binary.PutUvarint(scratch[:], uint64(len(str)))
			if n > MaxRowSize-len(buf) || len(str) > MaxRowSize-len(buf)-n {
				return nil, fmt.Errorf("%w: encoded row size exceeds maximum limit (%d bytes)", ErrRowTooLarge, MaxRowSize)
			}
			buf = append(buf, scratch[:n]...)
			buf = append(buf, str...)
		}
	}

	if len(buf) > MaxRowSize {
		return nil, fmt.Errorf("%w: encoded row size %d bytes exceeds maximum limit (%d bytes)", ErrRowTooLarge, len(buf), MaxRowSize)
	}

	return buf, nil
}

// EncodeTuple encodes a Record into a compact schema-aware binary tuple.
// Format Layout:
//   [1 byte Version]
//   [ceil(N/8) bytes NullBitmap]
//   [Sequential Payload for non-null columns]
func EncodeTuple(schema *TableSchema, rec Record) ([]byte, error) {
	if schema == nil {
		return nil, errors.New("nil table schema")
	}
	return EncodeRow(schema, schema.RecordToRow(rec))
}

// EncodeTupleToBuffer encodes a Record into the provided destination slice, reusing its capacity.
func EncodeTupleToBuffer(schema *TableSchema, rec Record, buf []byte) ([]byte, error) {
	if schema == nil {
		return nil, errors.New("nil table schema")
	}
	return EncodeRowToBuffer(schema, schema.RecordToRow(rec), buf)
}


func readTupleHeader(data []byte) (flags byte, encodedCols int, bitmap []byte, offset int, err error) {
	if len(data) < 4 {
		return 0, 0, nil, 0, ErrTupleBufferTooShort
	}
	if len(data) > MaxRowSize {
		return 0, 0, nil, 0, fmt.Errorf("%w: tuple buffer length %d bytes exceeds maximum limit (%d bytes)", ErrRowTooLarge, len(data), MaxRowSize)
	}
	if data[0] != TupleCodecVersion {
		return 0, 0, nil, 0, fmt.Errorf("%w: got 0x%02x, expected 0x%02x", ErrInvalidTupleHeader, data[0], TupleCodecVersion)
	}
	flags = data[1]
	encodedCols = int(binary.LittleEndian.Uint16(data[2:4]))
	if encodedCols > MaxColumnsPerTable {
		return 0, 0, nil, 0, fmt.Errorf("%w: encoded column count %d exceeds maximum limit (%d)", ErrInvalidTupleHeader, encodedCols, MaxColumnsPerTable)
	}
	nullBitmapLen := (encodedCols + 7) / 8
	if len(data) < 4+nullBitmapLen {
		return 0, 0, nil, 0, ErrTupleBufferTooShort
	}
	bitmap = data[4 : 4+nullBitmapLen]
	offset = 4 + nullBitmapLen
	return flags, encodedCols, bitmap, offset, nil
}

// DecodeTupleToRow decodes a compact binary tuple directly into a Row without map allocations.
func DecodeTupleToRow(schema *TableSchema, data []byte) (Row, error) {
	return DecodeTupleToRowWithArena(schema, data, nil)
}

// DecodeTupleToRowWithArena decodes a compact binary tuple directly into a Row using arena-allocated Value slice.
func DecodeTupleToRowWithArena(schema *TableSchema, data []byte, arena *Arena) (Row, error) {
	if schema == nil {
		return Row{}, errors.New("nil table schema")
	}

	_, encodedCols, bitmap, offset, err := readTupleHeader(data)
	if err != nil {
		return Row{}, err
	}

	numCols := len(schema.Columns)
	var vals []Value
	if arena != nil {
		vals = arena.AllocValues(numCols)
	} else {
		vals = make([]Value, numCols)
	}

	for i, col := range schema.Columns {
		if i >= encodedCols {
			if col.Default != "" {
				vals[i] = ParseLiteralDefault(col.Default, col.Type)
			} else {
				vals[i] = NullValue(col.Type)
			}
			continue
		}

		isNull := (bitmap[i/8] & (1 << (i % 8))) != 0
		if isNull {
			vals[i] = NullValue(col.Type)
			continue
		}

		v, nextOffset, err := DecodeTupleValue(col.Type, data, offset)
		if err != nil {
			return Row{}, fmt.Errorf("%w at col %d (%s)", err, i, col.Name)
		}
		vals[i] = v
		offset = nextOffset
	}

	return Row{Values: vals}, nil
}

// DecodeTupleValue decodes a single column value of colType from data starting at offset.
// It returns the decoded Value and the next offset in data.
func DecodeTupleValue(colType DataType, data []byte, offset int) (Value, int, error) {
	if offset < 0 || offset > len(data) {
		return Value{}, offset, ErrTupleBufferTooShort
	}
	switch colType {
	case TypeInt:
		iVal, n := binary.Varint(data[offset:])
		if n <= 0 {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		return IntValue(iVal), offset + n, nil

	case TypeReal:
		if offset+4 > len(data) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		bits := binary.LittleEndian.Uint32(data[offset : offset+4])
		return RealValue(math.Float32frombits(bits)), offset + 4, nil

	case TypeFloat:
		if offset+8 > len(data) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		bits := binary.LittleEndian.Uint64(data[offset : offset+8])
		return FloatValue(math.Float64frombits(bits)), offset + 8, nil

	case TypeBool:
		if offset+1 > len(data) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		bVal := data[offset] != 0
		return BoolValue(bVal), offset + 1, nil

	case TypeDateTime:
		if offset+8 > len(data) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		micro := int64(binary.LittleEndian.Uint64(data[offset : offset+8]))
		return DateTimeValue(time.UnixMicro(micro).UTC()), offset + 8, nil

	case TypeDate:
		if offset+8 > len(data) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		sec := int64(binary.LittleEndian.Uint64(data[offset : offset+8]))
		return DateValue(time.Unix(sec, 0).UTC()), offset + 8, nil

	case TypeTime:
		strLen, n := binary.Uvarint(data[offset:])
		if n <= 0 || strLen > uint64(len(data)) || uint64(offset)+uint64(n)+strLen > uint64(len(data)) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		end := offset + n + int(strLen)
		sVal := string(data[offset+n : end])
		return TimeValueFromString(sVal), end, nil

	case TypeBinary:
		binLen, n := binary.Uvarint(data[offset:])
		if n <= 0 || binLen > uint64(len(data)) || uint64(offset)+uint64(n)+binLen > uint64(len(data)) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		end := offset + n + int(binLen)
		bVal := append([]byte(nil), data[offset+n:end]...)
		return BinaryValue(bVal), end, nil

	case TypeDecimal:
		decLen, n := binary.Uvarint(data[offset:])
		if n <= 0 || decLen > uint64(len(data)) || uint64(offset)+uint64(n)+decLen > uint64(len(data)) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		end := offset + n + int(decLen)
		sVal := string(data[offset+n : end])
		return DecimalValue(sVal), end, nil

	case TypeVarChar:
		strLen, n := binary.Uvarint(data[offset:])
		if n <= 0 || strLen > uint64(len(data)) || uint64(offset)+uint64(n)+strLen > uint64(len(data)) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		end := offset + n + int(strLen)
		sVal := string(data[offset+n : end])
		return StringValue(sVal), end, nil

	case TypeJSON:
		strLen, n := binary.Uvarint(data[offset:])
		if n <= 0 || strLen > uint64(len(data)) || uint64(offset)+uint64(n)+strLen > uint64(len(data)) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		end := offset + n + int(strLen)
		sVal := string(data[offset+n : end])
		return JSONValue(sVal), end, nil

	case TypeUUID:
		strLen, n := binary.Uvarint(data[offset:])
		if n <= 0 || strLen > uint64(len(data)) || uint64(offset)+uint64(n)+strLen > uint64(len(data)) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		end := offset + n + int(strLen)
		sVal := string(data[offset+n : end])
		return UUIDValue(sVal), end, nil

	default:
		strLen, n := binary.Uvarint(data[offset:])
		if n <= 0 || strLen > uint64(len(data)) || uint64(offset)+uint64(n)+strLen > uint64(len(data)) {
			return Value{}, offset, ErrTupleBufferTooShort
		}
		end := offset + n + int(strLen)
		sVal := string(data[offset+n : end])
		return StringValue(sVal), end, nil
	}
}

// SkipTupleColumn skips over the column value at offset without any string or heap allocations.
// It returns the next offset in data.
func SkipTupleColumn(colType DataType, data []byte, offset int) (int, error) {
	if offset < 0 || offset > len(data) {
		return offset, ErrTupleBufferTooShort
	}
	switch colType {
	case TypeInt:
		_, n := binary.Varint(data[offset:])
		if n <= 0 || offset+n > len(data) {
			return offset, ErrTupleBufferTooShort
		}
		return offset + n, nil

	case TypeReal:
		if offset+4 > len(data) {
			return offset, ErrTupleBufferTooShort
		}
		return offset + 4, nil

	case TypeFloat, TypeDateTime, TypeDate:
		if offset+8 > len(data) {
			return offset, ErrTupleBufferTooShort
		}
		return offset + 8, nil

	case TypeBool:
		if offset+1 > len(data) {
			return offset, ErrTupleBufferTooShort
		}
		return offset + 1, nil

	case TypeTime, TypeBinary, TypeDecimal, TypeVarChar, TypeJSON, TypeUUID:
		fallthrough
	default:
		strLen, n := binary.Uvarint(data[offset:])
		if n <= 0 || strLen > uint64(len(data)) || uint64(offset)+uint64(n)+strLen > uint64(len(data)) {
			return offset, ErrTupleBufferTooShort
		}
		return offset + n + int(strLen), nil
	}
}

// DecodeTupleSelected decodes only the specified column indices from a binary tuple,
// skipping unselected columns without allocating strings or heap memory.
func DecodeTupleSelected(schema *TableSchema, data []byte, selectedCols []int) (Row, error) {
	return DecodeTupleSelectedWithArena(schema, data, selectedCols, nil)
}

// DecodeTupleSelectedWithArena decodes only the specified column indices using arena memory.
func DecodeTupleSelectedWithArena(schema *TableSchema, data []byte, selectedCols []int, arena *Arena) (Row, error) {
	if schema == nil {
		return Row{}, errors.New("nil table schema")
	}

	numCols := len(schema.Columns)
	var stackNeeded [64]bool
	var needed []bool
	if numCols <= len(stackNeeded) {
		needed = stackNeeded[:numCols]
	} else {
		needed = make([]bool, numCols)
	}
	maxNeeded := -1
	for _, idx := range selectedCols {
		if idx >= 0 && idx < numCols {
			needed[idx] = true
			if idx > maxNeeded {
				maxNeeded = idx
			}
		}
	}

	var vals []Value
	if arena != nil {
		vals = arena.AllocValues(numCols)
	} else {
		vals = make([]Value, numCols)
	}

	if err := decodeTupleSelectedInto(schema, data, needed, maxNeeded, vals); err != nil {
		return Row{}, err
	}
	return Row{Values: vals}, nil
}

// DecodeTupleSelectedInto decodes only columns marked true in needed (up to maxNeeded)
// directly into caller-provided dest ([]Value of length >= len(schema.Columns)) with zero heap allocations.
func DecodeTupleSelectedInto(schema *TableSchema, data []byte, needed []bool, maxNeeded int, dest []Value) error {
	if schema == nil {
		return errors.New("nil table schema")
	}
	if len(dest) < len(schema.Columns) {
		return fmt.Errorf("destination slice too small: got %d, want %d", len(dest), len(schema.Columns))
	}
	return decodeTupleSelectedInto(schema, data, needed, maxNeeded, dest)
}

func decodeTupleSelectedInto(schema *TableSchema, data []byte, needed []bool, maxNeeded int, vals []Value) error {
	_, encodedCols, bitmap, offset, err := readTupleHeader(data)
	if err != nil {
		return err
	}

	for i, col := range schema.Columns {
		if maxNeeded >= 0 && i > maxNeeded {
			vals[i] = NullValue(col.Type)
			continue
		}
		if i >= encodedCols {
			if i < len(needed) && needed[i] && col.Default != "" {
				vals[i] = ParseLiteralDefault(col.Default, col.Type)
			} else {
				vals[i] = NullValue(col.Type)
			}
			continue
		}

		isNull := (bitmap[i/8] & (1 << (i % 8))) != 0
		if isNull {
			vals[i] = NullValue(col.Type)
			continue
		}

		if i >= len(needed) || !needed[i] {
			nextOffset, err := SkipTupleColumn(col.Type, data, offset)
			if err != nil {
				return fmt.Errorf("%w at col %d (%s)", err, i, col.Name)
			}
			vals[i] = NullValue(col.Type)
			offset = nextOffset
		} else {
			v, nextOffset, err := DecodeTupleValue(col.Type, data, offset)
			if err != nil {
				return fmt.Errorf("%w at col %d (%s)", err, i, col.Name)
			}
			vals[i] = v
			offset = nextOffset
		}
	}
	return nil
}

// DecodeV2IntColsInto decodes selected TypeInt columns directly into caller-provided
// int64/bool slices without allocating Value or any slices.
// slotForCol maps column index i (0..maxNeeded) to destination slot (>= 0), or -1 to skip.
func DecodeV2IntColsInto(schema *TableSchema, data []byte, slotForCol []int, vals []int64, nulls []bool) error {
	if schema == nil {
		return errors.New("nil table schema")
	}
	_, encodedCols, bitmap, offset, err := readTupleHeader(data)
	if err != nil {
		return err
	}
	limit := len(slotForCol)
	if limit > len(schema.Columns) {
		limit = len(schema.Columns)
	}
	for i := 0; i < limit; i++ {
		slot := slotForCol[i]
		col := schema.Columns[i]
		if i >= encodedCols {
			if slot >= 0 {
				if col.Default != "" {
					dv := ParseLiteralDefault(col.Default, col.Type)
					if dv.IsNull {
						nulls[slot] = true
					} else {
						vals[slot] = dv.IVal
						nulls[slot] = false
					}
				} else {
					nulls[slot] = true
				}
			}
			continue
		}
		isNull := (bitmap[i/8] & (1 << (i % 8))) != 0
		if isNull {
			if slot >= 0 {
				nulls[slot] = true
			}
			continue
		}
		if slot < 0 {
			nextOffset, sErr := SkipTupleColumn(col.Type, data, offset)
			if sErr != nil {
				return fmt.Errorf("%w at col %d (%s)", sErr, i, col.Name)
			}
			offset = nextOffset
			continue
		}
		if col.Type != TypeInt {
			return fmt.Errorf("DecodeV2IntColsInto: column %d (%s) is %v, expected TypeInt", i, col.Name, col.Type)
		}
		if offset < 0 || offset > len(data) {
			return ErrTupleBufferTooShort
		}
		iVal, n := binary.Varint(data[offset:])
		if n <= 0 {
			return ErrTupleBufferTooShort
		}
		vals[slot] = iVal
		nulls[slot] = false
		offset += n
	}
	return nil
}

// LazyTuple represents a lazily-decoded binary tuple where columns are decoded on demand.
type LazyTuple struct {
	mu            sync.Mutex
	schema        *TableSchema
	data          []byte
	decoded       []Value
	isDecoded     []bool
	colOffsets    []int
	hasOffset     []bool
	encodedCols   int
	bitmap        []byte
	nextColToScan int
	currOffset    int
}

// NewLazyTuple initializes a LazyTuple from binary tuple data.
func NewLazyTuple(schema *TableSchema, data []byte) (*LazyTuple, error) {
	if schema == nil {
		return nil, errors.New("nil table schema")
	}
	_, encodedCols, bitmap, offset, err := readTupleHeader(data)
	if err != nil {
		return nil, err
	}

	numCols := len(schema.Columns)
	return &LazyTuple{
		schema:        schema,
		data:          data,
		decoded:       make([]Value, numCols),
		isDecoded:     make([]bool, numCols),
		colOffsets:    make([]int, numCols),
		hasOffset:     make([]bool, numCols),
		encodedCols:   encodedCols,
		bitmap:        bitmap,
		nextColToScan: 0,
		currOffset:    offset,
	}, nil
}

// Get returns the decoded Value for column colIdx, decoding it on-demand if not already cached.
func (lt *LazyTuple) Get(colIdx int) (Value, error) {
	if lt == nil || lt.schema == nil {
		return Value{}, errors.New("nil lazy tuple")
	}
	if colIdx < 0 || colIdx >= len(lt.schema.Columns) {
		return Value{}, ErrColumnNotFound
	}

	lt.mu.Lock()
	defer lt.mu.Unlock()

	if lt.isDecoded[colIdx] {
		return lt.decoded[colIdx], nil
	}

	col := lt.schema.Columns[colIdx]
	if colIdx >= lt.encodedCols {
		if col.Default != "" {
			lt.decoded[colIdx] = ParseLiteralDefault(col.Default, col.Type)
		} else {
			lt.decoded[colIdx] = NullValue(col.Type)
		}
		lt.isDecoded[colIdx] = true
		return lt.decoded[colIdx], nil
	}

	// Check null bitmap
	isNull := (lt.bitmap[colIdx/8] & (1 << (colIdx % 8))) != 0
	if isNull {
		lt.decoded[colIdx] = NullValue(col.Type)
		lt.isDecoded[colIdx] = true
		return lt.decoded[colIdx], nil
	}

	// If we already know the exact byte offset for this column:
	if lt.hasOffset[colIdx] {
		val, _, err := DecodeTupleValue(col.Type, lt.data, lt.colOffsets[colIdx])
		if err != nil {
			return Value{}, fmt.Errorf("%w at col %d (%s)", err, colIdx, col.Name)
		}
		lt.decoded[colIdx] = val
		lt.isDecoded[colIdx] = true
		return val, nil
	}

	// Scan forward from nextColToScan up to colIdx
	for c := lt.nextColToScan; c <= colIdx; c++ {
		if c >= lt.encodedCols {
			colC := lt.schema.Columns[c]
			if colC.Default != "" {
				lt.decoded[c] = ParseLiteralDefault(colC.Default, colC.Type)
			} else {
				lt.decoded[c] = NullValue(colC.Type)
			}
			lt.isDecoded[c] = true
			continue
		}

		colIsNull := (lt.bitmap[c/8] & (1 << (c % 8))) != 0
		if colIsNull {
			lt.decoded[c] = NullValue(lt.schema.Columns[c].Type)
			lt.isDecoded[c] = true
			continue
		}

		lt.colOffsets[c] = lt.currOffset
		lt.hasOffset[c] = true

		if c == colIdx {
			val, nextOffset, err := DecodeTupleValue(lt.schema.Columns[c].Type, lt.data, lt.currOffset)
			if err != nil {
				return Value{}, fmt.Errorf("%w at col %d (%s)", err, c, lt.schema.Columns[c].Name)
			}
			lt.decoded[c] = val
			lt.isDecoded[c] = true
			lt.currOffset = nextOffset
		} else {
			nextOffset, err := SkipTupleColumn(lt.schema.Columns[c].Type, lt.data, lt.currOffset)
			if err != nil {
				return Value{}, fmt.Errorf("%w at col %d (%s)", err, c, lt.schema.Columns[c].Name)
			}
			lt.currOffset = nextOffset
		}
	}

	if colIdx >= lt.nextColToScan {
		lt.nextColToScan = colIdx + 1
	}

	return lt.decoded[colIdx], nil
}

// IsDecoded returns true if column colIdx has been decoded.
func (lt *LazyTuple) IsDecoded(colIdx int) bool {
	if lt == nil || colIdx < 0 || colIdx >= len(lt.isDecoded) {
		return false
	}
	lt.mu.Lock()
	defer lt.mu.Unlock()
	return lt.isDecoded[colIdx]
}

// DecodedValues returns a snapshot of currently decoded values.
func (lt *LazyTuple) DecodedValues() []Value {
	if lt == nil {
		return nil
	}
	lt.mu.Lock()
	defer lt.mu.Unlock()
	res := make([]Value, len(lt.decoded))
	copy(res, lt.decoded)
	return res
}

// MaterializeRow ensures all columns are decoded and returns the complete Row.
func (lt *LazyTuple) MaterializeRow() (Row, error) {
	if lt == nil || lt.schema == nil {
		return Row{}, errors.New("nil lazy tuple")
	}
	numCols := len(lt.schema.Columns)
	for c := 0; c < numCols; c++ {
		if _, err := lt.Get(c); err != nil {
			return Row{}, err
		}
	}
	lt.mu.Lock()
	defer lt.mu.Unlock()
	vals := make([]Value, numCols)
	copy(vals, lt.decoded)
	return Row{Values: vals}, nil
}

// DecodeTuple decodes a compact binary tuple back into a Record.
func DecodeTuple(schema *TableSchema, data []byte) (Record, error) {
	row, err := DecodeTupleToRow(schema, data)
	if err != nil {
		return nil, err
	}
	return schema.RowToRecord(row), nil
}

// ExtractColumnFromTuple extracts a single column value from a compact binary tuple
// without decoding the entire row or allocating any value slice.
func ExtractColumnFromTuple(schema *TableSchema, data []byte, targetColIdx int) (Value, error) {
	if schema == nil {
		return Value{}, errors.New("nil table schema")
	}
	if targetColIdx < 0 || targetColIdx >= len(schema.Columns) {
		return Value{}, errors.New("column index out of range")
	}

	_, encodedCols, bitmap, offset, err := readTupleHeader(data)
	if err != nil {
		return Value{}, err
	}

	col := schema.Columns[targetColIdx]
	if targetColIdx >= encodedCols {
		if col.Default != "" {
			return ParseLiteralDefault(col.Default, col.Type), nil
		}
		return NullValue(col.Type), nil
	}

	// 1. Fast check null bitmap
	isNull := (bitmap[targetColIdx/8] & (1 << (targetColIdx % 8))) != 0
	if isNull {
		return NullValue(col.Type), nil
	}

	// 2. Skip preceding non-null columns
	for i := 0; i < targetColIdx; i++ {
		priorNull := (bitmap[i/8] & (1 << (i % 8))) != 0
		if priorNull {
			continue
		}
		nextOffset, err := SkipTupleColumn(schema.Columns[i].Type, data, offset)
		if err != nil {
			return Value{}, fmt.Errorf("%w at col %d (%s)", err, i, schema.Columns[i].Name)
		}
		offset = nextOffset
	}

	// 3. Decode only target column
	val, _, err := DecodeTupleValue(col.Type, data, offset)
	if err != nil {
		return Value{}, fmt.Errorf("%w at col %d (%s)", err, targetColIdx, col.Name)
	}
	return val, nil
}

// DecodeTupleIntoValues decodes a compact binary tuple directly into the destination slice dest,
// avoiding heap slice allocations.
func DecodeTupleIntoValues(schema *TableSchema, data []byte, dest []Value) error {
	if schema == nil {
		return errors.New("nil table schema")
	}
	_, encodedCols, bitmap, offset, err := readTupleHeader(data)
	if err != nil {
		return err
	}

	numCols := len(schema.Columns)
	if len(dest) < numCols {
		return errors.New("dest slice capacity too short for schema columns")
	}

	for i, col := range schema.Columns {
		if i >= encodedCols {
			if col.Default != "" {
				dest[i] = ParseLiteralDefault(col.Default, col.Type)
			} else {
				dest[i] = NullValue(col.Type)
			}
			continue
		}

		isNull := (bitmap[i/8] & (1 << (i % 8))) != 0
		if isNull {
			dest[i] = NullValue(col.Type)
			continue
		}

		v, nextOffset, err := DecodeTupleValue(col.Type, data, offset)
		if err != nil {
			return fmt.Errorf("%w at col %d (%s)", err, i, col.Name)
		}
		dest[i] = v
		offset = nextOffset
	}

	return nil
}
