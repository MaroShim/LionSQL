package tds

import (
	"bytes"
	"encoding/binary"
	"testing"

	"lionsql/pkg/storage"
)

func TestBatch1_ReadBCPColumnValue_EmptyPLPConsumesTerminatorAndInvalidLengths(t *testing.T) {
	t.Run("empty_plp_consumes_4byte_terminator", func(t *testing.T) {
		var buf bytes.Buffer
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0xFFFF)) // PLP marker
		_ = binary.Write(&buf, binary.LittleEndian, uint64(0))      // total length = 0 (empty string)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0))      // 4-byte chunk terminator
		buf.WriteByte(0x42)                                         // sentinel byte for next column

		r := bytes.NewReader(buf.Bytes())
		col := storage.Column{Name: "notes", Type: storage.TypeVarChar, RawType: "VARCHAR(MAX)"}
		val, err := readBCPColumnValue(r, col)
		if err != nil {
			t.Fatalf("readBCPColumnValue failed: %v", err)
		}
		if val.IsNull || val.SVal != "" {
			t.Fatalf("expected non-null empty string, got IsNull=%v SVal=%q", val.IsNull, val.SVal)
		}
		nextByte, err := r.ReadByte()
		if err != nil || nextByte != 0x42 {
			t.Fatalf("expected trailing sentinel 0x42 after PLP terminator, got 0x%x (err=%v)", nextByte, err)
		}
	})

	t.Run("invalid_int_and_float_lengths_return_error", func(t *testing.T) {
		intBuf := bytes.NewReader([]byte{3, 1, 2, 3})
		if _, err := readBCPColumnValue(intBuf, storage.Column{Name: "i", Type: storage.TypeInt}); err == nil {
			t.Fatalf("expected error for invalid BCP INT length 3")
		}
		fltBuf := bytes.NewReader([]byte{3, 1, 2, 3})
		if _, err := readBCPColumnValue(fltBuf, storage.Column{Name: "f", Type: storage.TypeFloat}); err == nil {
			t.Fatalf("expected error for invalid BCP FLOAT length 3")
		}
	})
}
