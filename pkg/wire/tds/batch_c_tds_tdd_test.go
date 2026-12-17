package tds

import (
	"bytes"
	"testing"

	"lionsql/pkg/storage"
)

func TestBatchC_TDS_InvalidLengthsReturnError(t *testing.T) {
	// 1. readRPCValue TypeIntN with invalid length 3 must return error (not nil, nil)
	r := bytes.NewReader([]byte{0x04, 0x03, 0x01, 0x02, 0x03})
	if _, err := readRPCValue(r, TypeIntN); err == nil {
		t.Fatalf("expected error for invalid TypeIntN length 3, got nil")
	}

	// 2. readBCPColumnValue TypeDateTime with invalid length 3 must return error (not time.Now())
	bcpR := bytes.NewReader([]byte{0x03, 0x01, 0x02, 0x03})
	if _, err := readBCPColumnValue(bcpR, storage.Column{Name: "dt", Type: storage.TypeDateTime, Nullable: true}); err == nil {
		t.Fatalf("expected error for invalid BCP DateTime length 3, got nil")
	}

	// 3. writeColumnValue TypeBigVarBin > 65534 bytes with !IsPLP must not wrap uint16 length to small value
	var buf bytes.Buffer
	oversized := make([]byte, 70000)
	writeColumnValue(&buf, ColumnInfo{Name: "bin", Type: TypeBigVarBin, Size: 8000}, storage.BinaryValue(oversized))
	out := buf.Bytes()
	if len(out) < 2 {
		t.Fatalf("unexpected empty output")
	}
	writtenLen := int(out[0]) | int(out[1])<<8
	if writtenLen < 65534 {
		t.Fatalf("uint16 length wrapped around! got writtenLen=%d", writtenLen)
	}
}
