package storage_test

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestBinary_CorruptHex_FailsClosed(t *testing.T) {
	// 1. ParseBinaryBytes on invalid hex characters must return error
	_, err := storage.ParseBinaryBytes("0xZZ")
	if err == nil {
		t.Fatalf("expected error on corrupt hex literal '0xZZ', got nil")
	}

	_, err = storage.ParseBinaryBytes("0x12G4")
	if err == nil {
		t.Fatalf("expected error on corrupt hex literal '0x12G4', got nil")
	}

	// 2. BinaryValueFromString must NOT silently convert corrupt hex into raw ASCII '0xZZ' -> '0x30785a5a'
	val := storage.BinaryValueFromString("0xZZ")
	if !val.IsNull {
		t.Fatalf("expected NullValue for corrupt hex '0xZZ', got non-null value with SVal=%q, BinVal=%q", val.SVal, val.BinVal)
	}

	val2 := storage.BinaryValueFromString("0x12G4")
	if !val2.IsNull {
		t.Fatalf("expected NullValue for corrupt hex '0x12G4', got non-null value with SVal=%q, BinVal=%q", val2.SVal, val2.BinVal)
	}
}

func TestBinary_OversizedBinary_FailsClosed(t *testing.T) {
	// Payload exceeding storage.MaxRowSize (16MB) must fail closed to protect against memory exhaustion
	oversized := make([]byte, storage.MaxRowSize+1024)
	val := storage.BinaryValue(oversized)
	if !val.IsNull {
		t.Fatalf("expected NullValue for oversized binary payload > 16MB, got non-null value")
	}

	oversizedStr := "0x" + string(make([]byte, (storage.MaxRowSize+1024)*2))
	valStr := storage.BinaryValueFromString(oversizedStr)
	if !valStr.IsNull {
		t.Fatalf("expected NullValue for oversized binary string > 16MB, got non-null value")
	}
}

func TestBinary_OddLengthHex_Normalized(t *testing.T) {
	val := storage.BinaryValueFromString("0x1")
	if val.IsNull {
		t.Fatalf("expected valid binary value for '0x1', got NullValue")
	}
	bytes := val.Bytes()
	if len(bytes) != 1 || bytes[0] != 0x01 {
		t.Fatalf("expected bytes [0x01], got: %v", bytes)
	}
}
