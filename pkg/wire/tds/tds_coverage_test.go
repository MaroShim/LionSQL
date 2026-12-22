package tds

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestTDS_BCP_PLP_Tokens_And_ServerHelpers(t *testing.T) {
	// decodeDateTime / decodeSmallDateTime
	dt := decodeDateTime(1, 300)
	if dt.Year() != 1900 || dt.Day() != 2 || dt.Second() != 1 {
		t.Fatalf("unexpected decodeDateTime: %v", dt)
	}
	sdt := decodeSmallDateTime(2, 65)
	if sdt.Year() != 1900 || sdt.Day() != 3 || sdt.Hour() != 1 || sdt.Minute() != 5 {
		t.Fatalf("unexpected decodeSmallDateTime: %v", sdt)
	}

	// utf16EncodeSurrogate + writePLPBytesRaw + writePLPUTF16LEBytes
	hi, lo := utf16EncodeSurrogate(0x1F600)
	if hi == 0 || lo == 0 {
		t.Fatal("expected valid surrogate pair")
	}

	var plpRaw bytes.Buffer
	writePLPBytesRaw(&plpRaw, bytes.Repeat([]byte{'A'}, 9000))
	if plpRaw.Len() <= 9000 {
		t.Fatalf("expected multi-chunk PLP raw output > 9000 bytes, got %d", plpRaw.Len())
	}

	var plpASCII bytes.Buffer
	writePLPUTF16LEBytes(&plpASCII, []byte("hello"))
	if plpASCII.Len() == 0 {
		t.Fatal("expected non-empty PLP ASCII output")
	}

	var plpUTF8 bytes.Buffer
	writePLPUTF16LEBytes(&plpUTF8, []byte("안녕😀"))
	if plpUTF8.Len() == 0 {
		t.Fatal("expected non-empty PLP UTF-8 surrogate output")
	}

	// BuildReturnValueInt & writeUSVarchar
	rv := BuildReturnValueInt(1, "@handle", 42)
	if len(rv) == 0 || rv[0] != TokenReturnValue {
		t.Fatalf("unexpected BuildReturnValueInt output: %v", rv)
	}
	var usBuf bytes.Buffer
	writeUSVarchar(&usBuf, "test")
	if usBuf.Len() != 2+8 {
		t.Fatalf("expected 10 bytes for writeUSVarchar(\"test\"), got %d", usBuf.Len())
	}

	// substituteParamOutsideQuotes & ExtractTdsErrorInfoForTest
	sub := substituteParamOutsideQuotes("SELECT '@p', @p FROM t", "@p", "123")
	if sub != "SELECT '@p', 123 FROM t" {
		t.Fatalf("unexpected substituteParamOutsideQuotes: %q", sub)
	}
	num, _, _, msg := ExtractTdsErrorInfoForTest(errors.New("Msg 245: conversion failed"))
	if num != 245 || !strings.Contains(msg, "245") {
		t.Fatalf("unexpected ExtractTdsErrorInfoForTest: num=%d msg=%q", num, msg)
	}

	// Server getters/setters
	srv := NewServer(":0", nil, nil)
	if srv.Coordinator() == nil || srv.TLSConfig() != nil {
		t.Fatal("expected non-nil Coordinator and nil TLSConfig initially")
	}
	srv.SetMaxConnections(128)
	if got := srv.getMaxConnections(); got != 128 {
		t.Fatalf("expected max connections 128, got %d", got)
	}
}

func TestTDS_IsBoolMetadataColName(t *testing.T) {
	for _, col := range []string{"is_nullable", "is_ms_shipped", "has_filter", "issystemobject", "nullable", "identity", "isprimarykey"} {
		if !isBoolMetadataColName(col) {
			t.Errorf("expected isBoolMetadataColName(%q) == true", col)
		}
	}
	for _, col := range []string{"name", "object_id", "table_name", "data_type"} {
		if isBoolMetadataColName(col) {
			t.Errorf("expected isBoolMetadataColName(%q) == false", col)
		}
	}
}
