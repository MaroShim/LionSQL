package storage

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

func TestTupleCodec_RoundTripAndNulls(t *testing.T) {
	schema := &TableSchema{
		Name: "users",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
			{Name: "name", Type: TypeVarChar},
			{Name: "balance", Type: TypeFloat},
			{Name: "is_active", Type: TypeBool},
			{Name: "created_at", Type: TypeDateTime},
			{Name: "metadata", Type: TypeJSON},
			{Name: "salary", Type: TypeDecimal},
			{Name: "uuid", Type: TypeUUID},
			{Name: "avatar", Type: TypeBinary},
			{Name: "extra_null", Type: TypeVarChar, Nullable: true},
		},
	}

	now := time.Now().Truncate(time.Millisecond).UTC()
	rec := Record{
		"id":         IntValue(1001),
		"name":       StringValue("Alice Cooper"),
		"balance":    FloatValue(1234.56),
		"is_active":  BoolValue(true),
		"created_at": DateTimeValue(now),
		"metadata":   JSONValue(`{"role":"admin"}`),
		"salary":     DecimalValue("98765.43"),
		"uuid":       UUIDValue("550e8400-e29b-41d4-a716-446655440000"),
		"avatar":     BinaryValue([]byte{0xCA, 0xFE, 0xBA, 0xBE}),
		"extra_null": NullValue(TypeVarChar),
	}

	data, err := EncodeTuple(schema, rec)
	if err != nil {
		t.Fatalf("EncodeTuple failed: %v", err)
	}

	mpkData, _ := msgpack.Marshal(rec)
	jsonData, _ := json.Marshal(rec)

	t.Logf("Sizes -> Binary Tuple: %d bytes | MsgPack: %d bytes | JSON: %d bytes", len(data), len(mpkData), len(jsonData))

	if len(data) >= len(mpkData) {
		t.Errorf("expected binary tuple to be strictly smaller than msgpack: %d vs %d", len(data), len(mpkData))
	}

	decoded, err := DecodeTuple(schema, data)
	if err != nil {
		t.Fatalf("DecodeTuple failed: %v", err)
	}

	for _, col := range schema.Columns {
		orig := rec[col.Name]
		dec := decoded[col.Name]

		if orig.IsNull != dec.IsNull {
			t.Fatalf("column %s: isNull mismatch: %v vs %v", col.Name, orig.IsNull, dec.IsNull)
		}
		if !orig.IsNull && !orig.Equal(dec) {
			t.Fatalf("column %s: value mismatch: %v vs %v", col.Name, orig, dec)
		}
	}
}

func TestRecordAndRowConversion(t *testing.T) {
	schema := &TableSchema{
		Columns: []Column{
			{Name: "id", Type: TypeInt},
			{Name: "name", Type: TypeVarChar},
			{Name: "active", Type: TypeBool},
		},
	}
	rec := Record{
		"id":     IntValue(100),
		"name":   StringValue("Bob"),
		"active": BoolValue(true),
	}

	row := schema.RecordToRow(rec)
	if len(row.Values) != 3 {
		t.Fatalf("expected 3 row values, got %d", len(row.Values))
	}
	if row.Values[0].IVal != 100 || row.Values[1].SVal != "Bob" || !row.Values[2].BVal {
		t.Fatalf("row value mismatch: %+v", row.Values)
	}

	reconstructed := schema.RowToRecord(row)
	if reconstructed["id"].IVal != 100 || reconstructed["name"].SVal != "Bob" || !reconstructed["active"].BVal {
		t.Fatalf("reconstructed record mismatch: %+v", reconstructed)
	}
}

func BenchmarkTupleCodec_Encode(b *testing.B) {
	schema := &TableSchema{
		Columns: []Column{
			{Name: "id", Type: TypeInt},
			{Name: "name", Type: TypeVarChar},
			{Name: "balance", Type: TypeFloat},
			{Name: "created_at", Type: TypeDateTime},
		},
	}
	rec := Record{
		"id":         IntValue(1),
		"name":       StringValue("Alice"),
		"balance":    FloatValue(100.5),
		"created_at": DateTimeValue(time.Now()),
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = EncodeTuple(schema, rec)
	}
}

func BenchmarkTupleCodec_Decode(b *testing.B) {
	schema := &TableSchema{
		Columns: []Column{
			{Name: "id", Type: TypeInt},
			{Name: "name", Type: TypeVarChar},
			{Name: "balance", Type: TypeFloat},
			{Name: "created_at", Type: TypeDateTime},
		},
	}
	rec := Record{
		"id":         IntValue(1),
		"name":       StringValue("Alice"),
		"balance":    FloatValue(100.5),
		"created_at": DateTimeValue(time.Now()),
	}
	data, _ := EncodeTuple(schema, rec)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = DecodeTuple(schema, data)
	}
}

func TestEncodeRow_RoundTrip(t *testing.T) {
	schema := &TableSchema{
		Columns: []Column{
			{Name: "id", Type: TypeInt},
			{Name: "name", Type: TypeVarChar},
			{Name: "balance", Type: TypeFloat},
		},
	}
	row := Row{
		Values: []Value{
			IntValue(42),
			StringValue("Zero-Copy Row"),
			FloatValue(99.9),
		},
	}

	data, err := EncodeRow(schema, row)
	if err != nil {
		t.Fatalf("EncodeRow failed: %v", err)
	}

	decodedRow, err := DecodeTupleToRow(schema, data)
	if err != nil {
		t.Fatalf("DecodeTupleToRow failed: %v", err)
	}

	if len(decodedRow.Values) != 3 {
		t.Fatalf("expected 3 values, got %d", len(decodedRow.Values))
	}
	if decodedRow.Values[0].IVal != 42 || decodedRow.Values[1].SVal != "Zero-Copy Row" || decodedRow.Values[2].FVal != 99.9 {
		t.Fatalf("decoded row mismatch: %+v", decodedRow.Values)
	}
}

func BenchmarkTupleCodec_EncodeRow(b *testing.B) {
	schema := &TableSchema{
		Columns: []Column{
			{Name: "id", Type: TypeInt},
			{Name: "name", Type: TypeVarChar},
			{Name: "balance", Type: TypeFloat},
			{Name: "created_at", Type: TypeDateTime},
		},
	}
	row := Row{
		Values: []Value{
			IntValue(1),
			StringValue("Alice"),
			FloatValue(100.5),
			DateTimeValue(time.Now()),
		},
	}

	buf := make([]byte, 0, 64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = EncodeRowToBuffer(schema, row, buf)
	}
}

func TestLazyTuple_SelectiveAndRandomAccess(t *testing.T) {
	schema := &TableSchema{
		Name: "test_lazy",
		Columns: []Column{
			{Name: "c0_int", Type: TypeInt},
			{Name: "c1_varchar", Type: TypeVarChar},
			{Name: "c2_float", Type: TypeFloat},
			{Name: "c3_bool", Type: TypeBool},
			{Name: "c4_json", Type: TypeJSON},
			{Name: "c5_null", Type: TypeVarChar, Nullable: true},
			{Name: "c6_dec", Type: TypeDecimal},
		},
	}

	row := Row{
		Values: []Value{
			IntValue(999),
			StringValue("Large text content that should be skipped during non-matching where predicate"),
			FloatValue(3.14159),
			BoolValue(true),
			JSONValue(`{"key":"heavy_payload","arr":[1,2,3,4,5]}`),
			NullValue(TypeVarChar),
			DecimalValue("12345.678"),
		},
	}

	data, err := EncodeRow(schema, row)
	if err != nil {
		t.Fatalf("EncodeRow failed: %v", err)
	}

	lazy, err := NewLazyTuple(schema, data)
	if err != nil {
		t.Fatalf("NewLazyTuple failed: %v", err)
	}

	// 1. None should be decoded yet
	for i := 0; i < len(schema.Columns); i++ {
		if lazy.IsDecoded(i) {
			t.Fatalf("col %d should not be decoded yet", i)
		}
	}

	// 2. Access c3_bool (index 3) first (simulating WHERE c3_bool = true)
	v3, err := lazy.Get(3)
	if err != nil {
		t.Fatalf("lazy.Get(3) failed: %v", err)
	}
	if !v3.BVal {
		t.Fatalf("expected true, got %v", v3.BVal)
	}
	if !lazy.IsDecoded(3) {
		t.Fatalf("c3 should be decoded")
	}
	// c4_json, c5_null, c6_dec should still NOT be decoded!
	if lazy.IsDecoded(4) || lazy.IsDecoded(6) {
		t.Fatalf("c4 and c6 should not be decoded yet")
	}

	// 3. Now access c0_int (index 0) - testing out-of-order access for already skipped columns
	v0, err := lazy.Get(0)
	if err != nil {
		t.Fatalf("lazy.Get(0) failed: %v", err)
	}
	if v0.IVal != 999 {
		t.Fatalf("expected 999, got %d", v0.IVal)
	}

	// 4. Access null column c5_null (index 5)
	v5, err := lazy.Get(5)
	if err != nil {
		t.Fatalf("lazy.Get(5) failed: %v", err)
	}
	if !v5.IsNull {
		t.Fatalf("expected c5 to be null")
	}

	// 5. Materialize remaining
	fullRow, err := lazy.MaterializeRow()
	if err != nil {
		t.Fatalf("MaterializeRow failed: %v", err)
	}
	if len(fullRow.Values) != len(schema.Columns) {
		t.Fatalf("expected %d columns, got %d", len(schema.Columns), len(fullRow.Values))
	}
	if fullRow.Values[1].SVal != row.Values[1].SVal {
		t.Fatalf("c1 mismatch: %s vs %s", fullRow.Values[1].SVal, row.Values[1].SVal)
	}
	if fullRow.Values[4].SVal != row.Values[4].SVal {
		t.Fatalf("c4 mismatch: %s vs %s", fullRow.Values[4].SVal, row.Values[4].SVal)
	}
	if fullRow.Values[6].Decimal().String() != row.Values[6].Decimal().String() {
		t.Fatalf("c6 mismatch: %s vs %s", fullRow.Values[6].Decimal().String(), row.Values[6].Decimal().String())
	}
}

func TestDecodeTupleSelected(t *testing.T) {
	schema := &TableSchema{
		Name: "test_sel",
		Columns: []Column{
			{Name: "id", Type: TypeInt},
			{Name: "huge_text", Type: TypeVarChar},
			{Name: "status", Type: TypeInt},
			{Name: "huge_json", Type: TypeJSON},
			{Name: "amount", Type: TypeFloat},
		},
	}

	row := Row{
		Values: []Value{
			IntValue(10),
			StringValue("huge text payload that we want to avoid decoding"),
			IntValue(1),
			JSONValue(`{"heavy":true,"data":[1,2,3]}`),
			FloatValue(456.78),
		},
	}

	data, err := EncodeRow(schema, row)
	if err != nil {
		t.Fatalf("EncodeRow failed: %v", err)
	}

	// Select only id (0) and status (2)
	selRow, err := DecodeTupleSelected(schema, data, []int{0, 2})
	if err != nil {
		t.Fatalf("DecodeTupleSelected failed: %v", err)
	}

	if selRow.Values[0].IVal != 10 {
		t.Fatalf("expected id=10, got %d", selRow.Values[0].IVal)
	}
	if selRow.Values[2].IVal != 1 {
		t.Fatalf("expected status=1, got %d", selRow.Values[2].IVal)
	}
	// Columns 1 and 3 should be null / unpopulated
	if !selRow.Values[1].IsNull || !selRow.Values[3].IsNull {
		t.Fatalf("unselected columns should be marked null")
	}
}

func BenchmarkLazyTuple_SelectiveVsFullDecode(b *testing.B) {
	schema := &TableSchema{
		Columns: []Column{
			{Name: "id", Type: TypeInt},
			{Name: "name", Type: TypeVarChar},
			{Name: "bio", Type: TypeVarChar},
			{Name: "details", Type: TypeJSON},
			{Name: "status", Type: TypeInt},
		},
	}
	row := Row{
		Values: []Value{
			IntValue(1),
			StringValue("Alice Cooper"),
			StringValue("A long biography description with many sentences explaining history and background."),
			JSONValue(`{"profile":{"theme":"dark","settings":{"notifications":true,"nested":{"val":42}}}}`),
			IntValue(100),
		},
	}
	data, _ := EncodeRow(schema, row)

	b.Run("FullDecode", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			r, _ := DecodeTupleToRow(schema, data)
			_ = r.Values[4].IVal
		}
	})

	b.Run("LazySelectiveDecode", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			lt, _ := NewLazyTuple(schema, data)
			v, _ := lt.Get(4) // only evaluate status
			_ = v.IVal
		}
	})

	b.Run("ExtractColumnDirect", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			v, _ := ExtractColumnFromTuple(schema, data, 4)
			_ = v.IVal
		}
	})
}

func TestTupleCodec_BoolNumericCoercion(t *testing.T) {
	schema := &TableSchema{
		Name: "test_bool_coercion",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
			{Name: "is_active", Type: TypeBool},
			{Name: "is_verified", Type: TypeBool},
		},
	}

	rec := Record{
		"id":          IntValue(1),
		"is_active":   IntValue(1),
		"is_verified": IntValue(0),
	}

	data, err := EncodeTuple(schema, rec)
	if err != nil {
		t.Fatalf("EncodeTuple failed: %v", err)
	}

	decoded, err := DecodeTuple(schema, data)
	if err != nil {
		t.Fatalf("DecodeTuple failed: %v", err)
	}

	act := decoded["is_active"]
	if act.Type != TypeBool || !act.BVal {
		t.Errorf("expected is_active to be true TypeBool, got %v (%+v)", act.Type, act)
	}

	ver := decoded["is_verified"]
	if ver.Type != TypeBool || ver.BVal {
		t.Errorf("expected is_verified to be false TypeBool, got %v (%+v)", ver.Type, ver)
	}
}

func TestExtractColumnFromTuple_And_DecodeInto(t *testing.T) {
	schema := &TableSchema{
		Name: "test_extract",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
			{Name: "name", Type: TypeVarChar},
			{Name: "balance", Type: TypeFloat},
			{Name: "tag", Type: TypeVarChar, Nullable: true},
			{Name: "score", Type: TypeInt},
		},
	}

	row := Row{
		Values: []Value{
			IntValue(42),
			StringValue("Antigravity"),
			FloatValue(12345.67),
			NullValue(TypeVarChar),
			IntValue(999),
		},
	}

	data, err := EncodeRow(schema, row)
	if err != nil {
		t.Fatalf("EncodeRow failed: %v", err)
	}

	// Test ExtractColumnFromTuple
	v0, err := ExtractColumnFromTuple(schema, data, 0)
	if err != nil || v0.IVal != 42 {
		t.Fatalf("Extract col 0 failed: %v, val: %v", err, v0)
	}

	v1, err := ExtractColumnFromTuple(schema, data, 1)
	if err != nil || v1.SVal != "Antigravity" {
		t.Fatalf("Extract col 1 failed: %v, val: %v", err, v1)
	}

	v2, err := ExtractColumnFromTuple(schema, data, 2)
	if err != nil || v2.FVal != 12345.67 {
		t.Fatalf("Extract col 2 failed: %v, val: %v", err, v2)
	}

	v3, err := ExtractColumnFromTuple(schema, data, 3)
	if err != nil || !v3.IsNull {
		t.Fatalf("Extract col 3 failed: %v, val: %v (expected null)", err, v3)
	}

	v4, err := ExtractColumnFromTuple(schema, data, 4)
	if err != nil || v4.IVal != 999 {
		t.Fatalf("Extract col 4 failed: %v, val: %v", err, v4)
	}

	// Test DecodeTupleIntoValues
	dest := make([]Value, len(schema.Columns))
	if err := DecodeTupleIntoValues(schema, data, dest); err != nil {
		t.Fatalf("DecodeTupleIntoValues failed: %v", err)
	}
	if dest[0].IVal != 42 || dest[1].SVal != "Antigravity" || dest[2].FVal != 12345.67 || !dest[3].IsNull || dest[4].IVal != 999 {
		t.Fatalf("DecodeTupleIntoValues mismatch: %+v", dest)
	}
}

// TestP1_Batch2_TupleUvarintOverflowGuard verifies that corrupted Uvarint lengths
// that would wrap around signed int arithmetic (e.g. math.MaxUint64) return ErrTupleBufferTooShort instead of panicking (Scope-018).
func TestP1_Batch2_TupleUvarintOverflowGuard(t *testing.T) {
	// 10-byte Uvarint encoding of math.MaxUint64 (0xFFFFFFFFFFFFFFFF)
	corruptData := []byte{
		0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x01,
		0x41, 0x42, 0x43,
	}
	types := []DataType{TypeVarChar, TypeBinary, TypeDecimal, TypeTime, TypeJSON, TypeUUID}
	for _, dt := range types {
		if _, _, err := DecodeTupleValue(dt, corruptData, 0); err != ErrTupleBufferTooShort {
			t.Errorf("DecodeTupleValue(%v) expected ErrTupleBufferTooShort on uvarint overflow, got %v", dt, err)
		}
		if _, err := SkipTupleColumn(dt, corruptData, 0); err != ErrTupleBufferTooShort {
			t.Errorf("SkipTupleColumn(%v) expected ErrTupleBufferTooShort on uvarint overflow, got %v", dt, err)
		}
	}
}

// TestTupleCodec_InstantAddColumnPadding verifies that tuples encoded under an older schema (fewer columns)
// can be safely decoded under a newer schema with added columns, automatically padding defaults and NULLs
// across DecodeTupleToRow, DecodeTupleSelected, NewLazyTuple, ExtractColumnFromTuple, and DecodeTupleIntoValues.
func TestTupleCodec_InstantAddColumnPadding(t *testing.T) {
	schOld := &TableSchema{
		Name: "items",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
			{Name: "name", Type: TypeVarChar},
		},
	}

	recOld := Record{
		"id":   IntValue(101),
		"name": StringValue("Widget"),
	}

	data, err := EncodeTuple(schOld, recOld)
	if err != nil {
		t.Fatalf("EncodeTuple failed: %v", err)
	}

	// Schema after ALTER TABLE ADD COLUMN price FLOAT DEFAULT '9.99', ADD COLUMN note VARCHAR
	schNew := &TableSchema{
		Name: "items",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
			{Name: "name", Type: TypeVarChar},
			{Name: "price", Type: TypeFloat, Default: "9.99"},
			{Name: "note", Type: TypeVarChar, Nullable: true},
		},
	}

	// 1. DecodeTupleToRow
	row, err := DecodeTupleToRow(schNew, data)
	if err != nil {
		t.Fatalf("DecodeTupleToRow with new schema failed: %v", err)
	}
	if len(row.Values) != 4 {
		t.Fatalf("expected 4 values, got %d", len(row.Values))
	}
	if row.Values[0].IVal != 101 || row.Values[1].SVal != "Widget" {
		t.Errorf("base values mismatch: %+v", row.Values[:2])
	}
	if row.Values[2].FVal != 9.99 {
		t.Errorf("expected padded default 9.99 for price, got %v", row.Values[2].FVal)
	}
	if !row.Values[3].IsNull {
		t.Errorf("expected NULL for note, got %v", row.Values[3])
	}

	// 2. DecodeTupleSelected
	selRow, err := DecodeTupleSelected(schNew, data, []int{0, 2, 3})
	if err != nil {
		t.Fatalf("DecodeTupleSelected failed: %v", err)
	}
	if selRow.Values[0].IVal != 101 || selRow.Values[2].FVal != 9.99 || !selRow.Values[3].IsNull {
		t.Errorf("DecodeTupleSelected mismatch: %+v", selRow.Values)
	}

	// 3. NewLazyTuple
	lt, err := NewLazyTuple(schNew, data)
	if err != nil {
		t.Fatalf("NewLazyTuple failed: %v", err)
	}
	valPrice, err := lt.Get(2)
	if err != nil || valPrice.FVal != 9.99 {
		t.Errorf("LazyTuple.Get(2) price mismatch: val=%v, err=%v", valPrice, err)
	}
	valNote, err := lt.Get(3)
	if err != nil || !valNote.IsNull {
		t.Errorf("LazyTuple.Get(3) note mismatch: val=%v, err=%v", valNote, err)
	}
	matRow, err := lt.MaterializeRow()
	if err != nil || matRow.Values[2].FVal != 9.99 {
		t.Errorf("LazyTuple.MaterializeRow mismatch: %+v, err=%v", matRow, err)
	}

	// 4. ExtractColumnFromTuple
	extPrice, err := ExtractColumnFromTuple(schNew, data, 2)
	if err != nil || extPrice.FVal != 9.99 {
		t.Errorf("ExtractColumnFromTuple price mismatch: val=%v, err=%v", extPrice, err)
	}
	extNote, err := ExtractColumnFromTuple(schNew, data, 3)
	if err != nil || !extNote.IsNull {
		t.Errorf("ExtractColumnFromTuple note mismatch: val=%v, err=%v", extNote, err)
	}

	// 5. DecodeTupleIntoValues
	dest := make([]Value, len(schNew.Columns))
	if err := DecodeTupleIntoValues(schNew, data, dest); err != nil {
		t.Fatalf("DecodeTupleIntoValues failed: %v", err)
	}
	if dest[2].FVal != 9.99 || !dest[3].IsNull {
		t.Errorf("DecodeTupleIntoValues mismatch: %+v", dest)
	}

	// 6. Terminal column DROP: schema with only 1 column
	schDropped := &TableSchema{
		Name: "items",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
		},
	}
	dropRow, err := DecodeTupleToRow(schDropped, data)
	if err != nil {
		t.Fatalf("DecodeTupleToRow with dropped schema failed: %v", err)
	}
	if len(dropRow.Values) != 1 || dropRow.Values[0].IVal != 101 {
		t.Fatalf("expected 1 value with id=101, got %+v", dropRow.Values)
	}

	// 7. Fail-Fast rejection of legacy V1 (0x01) and invalid version bytes
	legacyV1Buf := []byte{0x01, 0x00, 0x01, 0x00}
	if _, err := DecodeTupleToRow(schNew, legacyV1Buf); !errors.Is(err, ErrInvalidTupleHeader) {
		t.Fatalf("expected ErrInvalidTupleHeader on legacy V1 0x01 buffer, got %v", err)
	}
	if _, err := ExtractColumnFromTuple(schNew, legacyV1Buf, 0); !errors.Is(err, ErrInvalidTupleHeader) {
		t.Fatalf("expected ErrInvalidTupleHeader on legacy V1 0x01 buffer, got %v", err)
	}
	if _, err := NewLazyTuple(schNew, legacyV1Buf); !errors.Is(err, ErrInvalidTupleHeader) {
		t.Fatalf("expected ErrInvalidTupleHeader on legacy V1 0x01 buffer, got %v", err)
	}
}

func TestRegression_AUDIT_093_011_EncodeRowToBufferUint16OverflowGuard(t *testing.T) {
	// 1. 1025 columns must be rejected with ErrTooManyColumns
	cols1025 := make([]Column, MaxColumnsPerTable+1)
	for i := range cols1025 {
		cols1025[i] = Column{Name: fmt.Sprintf("c%d", i), Type: TypeInt}
	}
	schema1025 := &TableSchema{Name: "big", Columns: cols1025}
	row1025 := Row{Values: make([]Value, MaxColumnsPerTable+1)}
	_, err := EncodeRowToBuffer(schema1025, row1025, nil)
	if !errors.Is(err, ErrTooManyColumns) {
		t.Fatalf("expected ErrTooManyColumns when column count exceeds 1024, got: %v", err)
	}

	// 2. Exact 1024 columns must succeed
	cols1024 := make([]Column, MaxColumnsPerTable)
	for i := range cols1024 {
		cols1024[i] = Column{Name: fmt.Sprintf("c%d", i), Type: TypeInt}
	}
	schema1024 := &TableSchema{Name: "max", Columns: cols1024}
	row1024 := Row{Values: make([]Value, MaxColumnsPerTable)}
	buf, err := EncodeRowToBuffer(schema1024, row1024, nil)
	if err != nil {
		t.Fatalf("expected 1024 columns to succeed, got error: %v", err)
	}

	// 3. Decoding a tuple with encodedCols > 1024 must be rejected as invalid header
	corruptBuf := make([]byte, len(buf))
	copy(corruptBuf, buf)
	binary.LittleEndian.PutUint16(corruptBuf[2:4], uint16(MaxColumnsPerTable+1))
	_, err = DecodeTuple(schema1024, corruptBuf)
	if !errors.Is(err, ErrInvalidTupleHeader) && !errors.Is(err, ErrTooManyColumns) {
		t.Fatalf("expected ErrInvalidTupleHeader or ErrTooManyColumns on corrupt encodedCols > 1024, got: %v", err)
	}
}

func TestRegression_TwoTierRowSizeLimits(t *testing.T) {
	// 1. Layer 1: In-Row Fixed Columns Limit (8,060 Bytes)
	// Create table with 1007 TypeInt columns (8 bytes each).
	// Header = 4 bytes, NullBitmap = (1007 + 7) / 8 = 127 bytes.
	// Fixed size = 4 + 127 + 1007*8 = 8,056 + 131 = 8,187 bytes > 8,060 bytes.
	// Exactly 1000 TypeInt columns: 4 + 125 + 8000 = 8,129 bytes > 8060 bytes.
	// Let's compute precisely: (8060 - 4 - NullBitmap) / 8.
	// For 1000 columns: NullBitmap = 125 bytes, total = 8,129 bytes.
	// For 990 columns: NullBitmap = 124 bytes, fixed = 4 + 124 + 990*8 = 8,048 bytes <= 8060 bytes.
	// For 992 columns: NullBitmap = 124 bytes, fixed = 4 + 124 + 992*8 = 8,064 bytes > 8060 bytes.

	colsValid := make([]Column, 990)
	for i := range colsValid {
		colsValid[i] = Column{Name: fmt.Sprintf("c%d", i), Type: TypeInt}
	}
	schemaValid := &TableSchema{Name: "valid_inrow", Columns: colsValid}
	if err := schemaValid.ValidateRowSize(); err != nil {
		t.Fatalf("expected 990 columns (8,048 bytes) to pass ValidateRowSize, got: %v", err)
	}

	colsExcess := make([]Column, 992)
	for i := range colsExcess {
		colsExcess[i] = Column{Name: fmt.Sprintf("c%d", i), Type: TypeInt}
	}
	schemaExcess := &TableSchema{Name: "excess_inrow", Columns: colsExcess}
	if err := schemaExcess.ValidateRowSize(); !errors.Is(err, ErrInlineRowTooLarge) {
		t.Fatalf("expected ErrInlineRowTooLarge for 992 int columns (8,064 bytes), got: %v", err)
	}

	// 2. Layer 2: Max Logical Row Limit (16 MB)
	// Encode a row whose total payload exceeds MaxRowSize (16MB).
	bigSchema := &TableSchema{
		Name: "big_blob_table",
		Columns: []Column{
			{Name: "id", Type: TypeInt},
			{Name: "payload", Type: TypeVarChar},
		},
	}
	// Create string exceeding 16MB
	hugeStr := make([]byte, MaxRowSize+1024)
	hugeRow := Row{
		Values: []Value{
			IntValue(1),
			StringValue(string(hugeStr)),
		},
	}
	_, err := EncodeRow(bigSchema, hugeRow)
	if !errors.Is(err, ErrRowTooLarge) {
		t.Fatalf("expected ErrRowTooLarge for row exceeding 16MB, got: %v", err)
	}

	// 3. Layer 2: readTupleHeader buffer check
	// A tuple buffer > MaxRowSize must be rejected immediately
	hugeBuf := make([]byte, MaxRowSize+16)
	hugeBuf[0] = TupleCodecVersion
	_, _, _, _, err = readTupleHeader(hugeBuf)
	if !errors.Is(err, ErrRowTooLarge) {
		t.Fatalf("expected ErrRowTooLarge on readTupleHeader for buffer exceeding 16MB, got: %v", err)
	}
}

func TestDecodeV2IntColsInto(t *testing.T) {
	baseSchema := &TableSchema{
		Name: "v2_int_fast",
		Columns: []Column{
			{Name: "aid", Type: TypeInt, PrimaryKey: true},
			{Name: "tag", Type: TypeVarChar, Nullable: true},
			{Name: "bid", Type: TypeInt, Nullable: true},
			{Name: "abalance", Type: TypeInt, Nullable: true},
		},
	}
	data1, err := EncodeRow(baseSchema, Row{Values: []Value{
		IntValue(42),
		StringValue("skip_me"),
		IntValue(7),
		NullValue(TypeInt),
	}})
	if err != nil {
		t.Fatal(err)
	}

	extSchema := &TableSchema{
		Name: "v2_int_fast",
		Columns: append(append([]Column(nil), baseSchema.Columns...), Column{
			Name: "added_col", Type: TypeInt, Nullable: true, Default: "99",
		}),
	}
	slotForCol := []int{-1, -1, 0, 1, 2} // bid->0, abalance->1, added_col->2
	var vals [4]int64
	var nulls [4]bool
	if err := DecodeV2IntColsInto(extSchema, data1, slotForCol, vals[:], nulls[:]); err != nil {
		t.Fatalf("DecodeV2IntColsInto failed: %v", err)
	}
	if nulls[0] || vals[0] != 7 {
		t.Fatalf("expected bid=7, got val=%d null=%v", vals[0], nulls[0])
	}
	if !nulls[1] {
		t.Fatalf("expected abalance=NULL, got val=%d", vals[1])
	}
	if nulls[2] || vals[2] != 99 {
		t.Fatalf("expected added_col=99 default, got val=%d null=%v", vals[2], nulls[2])
	}
}






