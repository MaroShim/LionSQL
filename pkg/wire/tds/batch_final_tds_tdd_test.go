package tds

import (
	"encoding/binary"
	"testing"
)

func TestBatchFinal_TDS_ParseRPCRequest_TruncatedParamReturnsError(t *testing.T) {
	// Build minimal RPC header: ALL_HEADERS len=4 (0x04,0x00,0x00,0x00), ProcID marker 0xFFFF + ProcID 10 + OptionFlags 0 + truncated param byte 0x05
	payload := make([]byte, 0, 16)
	payload = binary.LittleEndian.AppendUint32(payload, 4)
	payload = binary.LittleEndian.AppendUint16(payload, 0xFFFF)
	payload = binary.LittleEndian.AppendUint16(payload, 10)
	payload = binary.LittleEndian.AppendUint16(payload, 0)
	payload = append(payload, 0x05, 0x41, 0x00) // truncated param

	if _, err := parseRPCRequest(payload); err == nil {
		t.Fatalf("expected error on truncated RPC parameter, got nil")
	}
}
