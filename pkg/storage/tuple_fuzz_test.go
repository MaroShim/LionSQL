package storage

import "testing"

func FuzzDecodeTuple(f *testing.F) {
	schema := &TableSchema{
		Name: "fuzz_tbl",
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true},
			{Name: "f", Type: TypeFloat},
			{Name: "s", Type: TypeVarChar},
			{Name: "b", Type: TypeBool},
			{Name: "d", Type: TypeDecimal},
			{Name: "bin", Type: TypeBinary},
			{Name: "dt", Type: TypeDateTime},
			{Name: "j", Type: TypeJSON},
		},
	}

	// Seed with empty, invalid header, and valid V2 headers
	f.Add([]byte{})
	f.Add([]byte{0x01})
	f.Add([]byte{0x02, 0x00, 0x00, 0x00})
	f.Add([]byte{0x02, 0x00, 0x08, 0x00, 0xFF})
	f.Add([]byte{0x02, 0x00, 0xFF, 0xFF, 0x00})
	f.Add([]byte{0x02, 0x04, 0x01, 0x00, 0x00, 0x01, 0x02, 0x03})

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = DecodeTuple(schema, data)
		_, _ = DecodeTupleToRow(schema, data)
		_, _ = DecodeTupleSelected(schema, data, []int{0, 2, 7})
		_, _ = DecodeToastPointer(data)
	})
}
