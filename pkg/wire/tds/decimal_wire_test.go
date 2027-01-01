package tds

import (
	"bytes"
	"math/big"
	"testing"

	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
)

func TestTDS_DecimalWireEncoding(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		scale    int
		wantSign byte
		wantMag  string
	}{
		{"positive", "123.45", 2, 0x01, "12345"},
		{"negative", "-99999999.99", 2, 0x00, "9999999999"},
		{"zero", "0.00", 2, 0x01, "0"},
		{"rescale_pad", "42.5", 4, 0x01, "425000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := storage.ParseDecimal(tc.in)
			if err != nil {
				t.Fatalf("ParseDecimal(%q): %v", tc.in, err)
			}
			col := ColumnInfo{Name: "amt", Type: TypeNumericN, Size: 17, Precision: 38, Scale: tc.scale, Nullable: true}

			var meta bytes.Buffer
			writeTypeInfo(&meta, col)
			if !bytes.Equal(meta.Bytes(), []byte{TypeNumericN, 17, 38, byte(tc.scale)}) {
				t.Fatalf("unexpected TYPE_INFO: %x", meta.Bytes())
			}

			var row bytes.Buffer
			writeTdsDecimalValue(&row, col, d)
			b := row.Bytes()
			if len(b) != 18 || b[0] != 17 {
				t.Fatalf("unexpected decimal wire len/header: len=%d hdr=%d", len(b), b[0])
			}
			if b[1] != tc.wantSign {
				t.Fatalf("sign mismatch: got 0x%02x want 0x%02x", b[1], tc.wantSign)
			}
			// Decode 16-byte little-endian magnitude back to big.Int
			var be [16]byte
			for i := 0; i < 16; i++ {
				be[i] = b[2+15-i]
			}
			gotMag := new(big.Int).SetBytes(be[:]).String()
			if gotMag != tc.wantMag {
				t.Fatalf("magnitude mismatch: got %s want %s", gotMag, tc.wantMag)
			}
		})
	}
}

func TestTDS_DecimalColumnInference_AndMixedDemotion(t *testing.T) {
	srv := &Server{}
	d1, _ := storage.ParseDecimal("12.3")
	d2, _ := storage.ParseDecimal("-99.4567")

	res := &engine.QueryResult{
		Columns: []string{"amt", "mixed"},
		Rows: []map[string]any{
			{"amt": d1, "mixed": d1},
			{"amt": d2, "mixed": "not_a_number"},
		},
	}
	infos := srv.inferColumnInfosWithQuery(res, "SELECT amt, mixed FROM t;")
	if infos[0].Type != TypeNumericN || infos[0].Size != 17 || infos[0].Precision != 38 || infos[0].Scale != 4 {
		t.Fatalf("expected amt TypeNumericN(38,4) size=17, got %+v", infos[0])
	}
	if infos[1].Type != TypeNVarChar {
		t.Fatalf("expected mixed column to demote to TypeNVarChar, got %+v", infos[1])
	}
}
