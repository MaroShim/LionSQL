package proc

import (
	"bytes"
	"compress/gzip"
	"math"
	"testing"

	"lionsql/pkg/storage"
)

func TestStringBuiltins_BoundedOutput_NoOOMOrPanic(t *testing.T) {
	// 1. REPLICATE / REPEAT with huge total byte length (len(str)*n > MaxRowSize)
	v := evalStringBuiltin("REPLICATE", []storage.Value{
		storage.StringValue("AAAAAAAAAA"),
		storage.IntValue(64 * 1024 * 1024),
	})
	if !v.IsNull {
		t.Fatalf("expected NULL for oversized REPLICATE, got len=%d", len(v.SVal))
	}

	vb := evalStringBuiltin("REPEAT", []storage.Value{
		storage.BinaryValue([]byte("0123456789")),
		storage.IntValue(64 * 1024 * 1024),
	})
	if !vb.IsNull {
		t.Fatalf("expected NULL for oversized binary REPEAT, got len=%d", len(vb.BinVal))
	}

	// Normal REPLICATE still works
	okV := evalStringBuiltin("REPLICATE", []storage.Value{
		storage.StringValue("ab"),
		storage.IntValue(3),
	})
	if okV.IsNull || okV.SVal != "ababab" {
		t.Fatalf("expected 'ababab', got %+v", okV)
	}

	// 2. LPAD / RPAD with massive targetLen
	lpad := evalStringBuiltin("LPAD", []storage.Value{
		storage.StringValue("a"),
		storage.IntValue(1_000_000_000),
		storage.StringValue("x"),
	})
	if !lpad.IsNull {
		t.Fatalf("expected NULL for oversized LPAD, got len=%d", len(lpad.SVal))
	}

	rpad := evalStringBuiltin("RPAD", []storage.Value{
		storage.StringValue("a"),
		storage.IntValue(1_000_000_000),
		storage.StringValue("x"),
	})
	if !rpad.IsNull {
		t.Fatalf("expected NULL for oversized RPAD, got len=%d", len(rpad.SVal))
	}

	// 3. DECOMPRESS gzip bomb exceeding storage.MaxRowSize
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	chunk := make([]byte, 64*1024)
	for written := 0; written <= storage.MaxRowSize; written += len(chunk) {
		if _, err := gw.Write(chunk); err != nil {
			t.Fatalf("gzip write failed: %v", err)
		}
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close failed: %v", err)
	}

	dec := evalStringBuiltin("DECOMPRESS", []storage.Value{
		storage.BinaryValue(gzBuf.Bytes()),
	})
	if !dec.IsNull {
		t.Fatalf("expected NULL for oversized DECOMPRESS payload, got len=%d", len(dec.BinVal))
	}
}

func TestMathBuiltins_DivMinInt64ByMinusOne_NoNegativeWrap(t *testing.T) {
	v := evalMathBuiltin("DIV", []storage.Value{
		storage.IntValue(math.MinInt64),
		storage.IntValue(-1),
	})
	if v.IsNull || v.Type != storage.TypeFloat || v.FVal <= 0 {
		t.Fatalf("expected positive float64 promotion for DIV(MinInt64, -1), got %+v", v)
	}
}

func TestFormatNumberCustom_Coverage(t *testing.T) {
	cases := []struct {
		num  float64
		fmt  string
		want string
	}{
		{1234.567, "N2", "1,234.57"},
		{-1234.5, "N1", "-1,234.5"},
		{1234.5, "C2", "$1,234.50"},
		{0.256, "P1", "25.6%"},
		{42, "D5", "00042"},
		{7, "000", "007"},
		{3.14, "G", "3.14"},
	}
	for _, tc := range cases {
		if got := formatNumberCustom(tc.num, tc.fmt); got != tc.want {
			t.Errorf("formatNumberCustom(%v, %q) = %q, want %q", tc.num, tc.fmt, got, tc.want)
		}
	}
}
