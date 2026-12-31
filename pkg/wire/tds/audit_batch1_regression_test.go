package tds

import (
	"encoding/binary"
	"testing"
)

func TestBCP_DecodeTDSStringForCol_NonASCIIUTF16LE(t *testing.T) {
	// "가나다" in UTF-16LE (first byte high != 0)
	want := "가나다"
	utf16Bytes := make([]byte, 0, len([]rune(want))*2)
	for _, r := range want {
		var tmp [2]byte
		binary.LittleEndian.PutUint16(tmp[:], uint16(r))
		utf16Bytes = append(utf16Bytes, tmp[:]...)
	}
	got := decodeTDSStringForCol("NVARCHAR(50)", utf16Bytes)
	if got != want {
		t.Fatalf("decodeTDSStringForCol(NVARCHAR, 가나다) = %q, want %q", got, want)
	}
}
