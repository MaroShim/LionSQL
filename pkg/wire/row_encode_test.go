package wire

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestPGWire_ZeroAllocRowEncodeParity(t *testing.T) {
	colNames := []string{"id", "score", "name", "active", "ts", "dec", "bin", "empty"}
	colOIDs := []int32{20, 701, 25, 16, 1114, 1700, 17, 25}
	now := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)

	rows := []map[string]any{
		{
			"id":     storage.IntValue(42),
			"score":  storage.FloatValue(3.14159),
			"name":   storage.StringValue("LionSQL"),
			"active": storage.BoolValue(true),
			"ts":     storage.DateTimeValue(now),
			"dec":    storage.DecimalValue("123.45"),
			"bin":    storage.BinaryValue([]byte{0xDE, 0xAD, 0xBE, 0xEF}),
			"empty":  nil,
		},
		{
			"id":     int64(-9001),
			"score":  float64(99.5),
			"name":   "raw-string",
			"active": false,
			"ts":     now,
			"dec":    int32(77),
			"bin":    []byte{0x01, 0x02},
			"empty":  nil,
		},
	}

	rowVals := [][]any{
		{rows[0]["id"], rows[0]["score"], rows[0]["name"], rows[0]["active"], rows[0]["ts"], rows[0]["dec"], rows[0]["bin"], rows[0]["empty"]},
		{rows[1]["id"], rows[1]["score"], rows[1]["name"], rows[1]["active"], rows[1]["ts"], rows[1]["dec"], rows[1]["bin"], rows[1]["empty"]},
	}

	for _, formats := range [][]int16{nil, {0}, {1}, {1, 1, 0, 1, 0, 0, 1, 0}} {
		var legacyBuf bytes.Buffer
		scratch := make([][]byte, len(colNames))
		for rIdx, row := range rows {
			for i, colName := range colNames {
				isBinary := (len(formats) == 1 && formats[0] == 1) || (i < len(formats) && formats[i] == 1)
				scratch[i] = formatColumnValue(rowVals[rIdx][i], colOIDs[i], isBinary)
				_ = row[colName]
			}
			if err := WriteDataRowBytes(&legacyBuf, scratch); err != nil {
				t.Fatalf("legacy WriteDataRowBytes failed: %v", err)
			}
		}

		var fastBuf bytes.Buffer
		if err := writePgDataRows(&fastBuf, colNames, colOIDs, formats, rows, rowVals, false); err != nil {
			t.Fatalf("writePgDataRows failed: %v", err)
		}

		if !bytes.Equal(legacyBuf.Bytes(), fastBuf.Bytes()) {
			t.Fatalf("formats=%v parity mismatch:\nlegacy=%x\nfast  =%x", formats, legacyBuf.Bytes(), fastBuf.Bytes())
		}
	}

	// Verify typed NULLs encode as SQL NULL (-1) in both text and binary modes.
	nullRow := [][]any{{storage.NullValue(storage.TypeVarChar), storage.NullValue(storage.TypeInt)}}
	for _, fmts := range [][]int16{{0, 0}, {1, 1}} {
		var buf bytes.Buffer
		if err := writePgDataRows(&buf, []string{"a", "b"}, []int32{25, 23}, fmts, nil, nullRow, false); err != nil {
			t.Fatalf("writePgDataRows null failed: %v", err)
		}
		want := []byte{'D', 0, 0, 0, 14, 0, 2, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
		if !bytes.Equal(buf.Bytes(), want) {
			t.Fatalf("fmts=%v typed NULL mismatch: got %x want %x", fmts, buf.Bytes(), want)
		}
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func makeBenchPgRows(n int) ([]string, []int32, []map[string]any, [][]any) {
	colNames := []string{"id", "balance", "name", "active"}
	colOIDs := []int32{20, 701, 25, 16}
	rows := make([]map[string]any, n)
	vals := make([][]any, n)
	for i := 0; i < n; i++ {
		v0 := storage.IntValue(int64(i + 1))
		v1 := storage.FloatValue(float64(i) * 1.25)
		v2 := storage.StringValue("Customer_Record_Payload")
		v3 := storage.BoolValue(i%2 == 0)
		vals[i] = []any{v0, v1, v2, v3}
		rows[i] = map[string]any{
			"id":      v0,
			"balance": v1,
			"name":    v2,
			"active":  v3,
		}
	}
	return colNames, colOIDs, rows, vals
}

func BenchmarkPGWire_LegacyDataRows_100k(b *testing.B) {
	colNames, colOIDs, rows, vals := makeBenchPgRows(100000)
	scratch := make([][]byte, len(colNames))
	b.ReportAllocs()
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		for rIdx := range rows {
			rv := vals[rIdx]
			for i := range colNames {
				scratch[i] = formatColumnValue(rv[i], colOIDs[i], false)
			}
			_ = WriteDataRowBytes(discardWriter{}, scratch)
		}
	}
}

func BenchmarkPGWire_ZeroAllocStream_100k(b *testing.B) {
	colNames, colOIDs, rows, vals := makeBenchPgRows(100000)
	b.ReportAllocs()
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		if err := writePgDataRows(discardWriter{}, colNames, colOIDs, nil, rows, vals, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPGWire_ZeroAllocStream_Binary_100k(b *testing.B) {
	colNames, colOIDs, rows, vals := makeBenchPgRows(100000)
	formats := []int16{1}
	b.ReportAllocs()
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		if err := writePgDataRows(discardWriter{}, colNames, colOIDs, formats, rows, vals, false); err != nil {
			b.Fatal(err)
		}
	}
}

type mockChunkFlusher struct {
	writes   [][]byte
	flushes  int
	totalLen int
}

func (m *mockChunkFlusher) Write(p []byte) (int, error) {
	cp := make([]byte, len(p))
	copy(cp, p)
	m.writes = append(m.writes, cp)
	m.totalLen += len(p)
	return len(p), nil
}

func (m *mockChunkFlusher) Flush() error {
	m.flushes++
	return nil
}

func TestPGWire_10k_StreamingChunkFlush(t *testing.T) {
	colNames, colOIDs, rows, vals := makeBenchPgRows(10000)
	flusher := &mockChunkFlusher{}

	err := writePgDataRows(flusher, colNames, colOIDs, nil, rows, vals, false)
	if err != nil {
		t.Fatalf("writePgDataRows failed: %v", err)
	}

	// 10,000 rows with 512-row chunks should trigger at least 19 flushes (19 * 512 = 9728 + final flush)
	expectedMinFlushes := 10000 / pgStreamFlushRows
	if flusher.flushes < expectedMinFlushes {
		t.Fatalf("expected at least %d flushes, got %d", expectedMinFlushes, flusher.flushes)
	}

	// Verify total row count across all chunks by counting MsgDataRow ('D') headers
	totalDataRows := 0
	for _, chunk := range flusher.writes {
		idx := 0
		for idx < len(chunk) {
			if chunk[idx] != MsgDataRow {
				t.Fatalf("expected MsgDataRow 'D' at index %d, got %c", idx, chunk[idx])
			}
			msgLen := int(binary.BigEndian.Uint32(chunk[idx+1 : idx+5]))
			totalDataRows++
			idx += 1 + msgLen
		}
	}

	if totalDataRows != 10000 {
		t.Fatalf("expected 10000 DataRows decoded, got %d", totalDataRows)
	}
}

func BenchmarkPGWire_ZeroAllocStream_10k(b *testing.B) {
	colNames, colOIDs, rows, vals := makeBenchPgRows(10000)
	b.ReportAllocs()
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		if err := writePgDataRows(discardWriter{}, colNames, colOIDs, nil, rows, vals, false); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPGWire_FarFutureDateTimeBinaryRoundTrip(t *testing.T) {
	targets := []time.Time{
		time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
		time.Date(1753, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(1600, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	for _, want := range targets {
		raw := formatColumnValue(storage.DateTimeValue(want), 1114, true)
		if len(raw) != 8 {
			t.Fatalf("expected 8 bytes for timestamp %v, got %d", want, len(raw))
		}
		decoded := decodeBinaryParamValue(raw, 1114)
		if !decoded.TVal.UTC().Equal(want) {
			t.Fatalf("timestamp %v binary round-trip mismatch: got %v", want, decoded.TVal.UTC())
		}

		rawDate := formatColumnValue(storage.DateValue(want), 1082, true)
		if len(rawDate) != 4 {
			t.Fatalf("expected 4 bytes for date %v, got %d", want, len(rawDate))
		}
		decodedDate := decodeBinaryParamValue(rawDate, 1082)
		wantDate := time.Date(want.Year(), want.Month(), want.Day(), 0, 0, 0, 0, time.UTC)
		if !decodedDate.TVal.UTC().Equal(wantDate) {
			t.Fatalf("date %v binary round-trip mismatch: got %v", wantDate, decodedDate.TVal.UTC())
		}

		// Text format for both value and pointer storage.DateValue
		dv := storage.DateValue(want)
		wantStr := want.Format("2006-01-02")
		if got := string(formatColumnValue(dv, 1082, false)); got != wantStr {
			t.Fatalf("date value text mismatch: got %q, want %q", got, wantStr)
		}
		if got := string(formatColumnValue(&dv, 1082, false)); got != wantStr {
			t.Fatalf("date pointer text mismatch: got %q, want %q", got, wantStr)
		}
	}
}

func TestPGWire_JoinAliasQualifiedColumnOID(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "jb_p",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "c4", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("create jb_p failed: %v", err)
	}
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "jb_s",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "t1_id", Type: storage.TypeInt},
			{Name: "c4", Type: storage.TypeBool},
		},
	}); err != nil {
		t.Fatalf("create jb_s failed: %v", err)
	}

	query := "SELECT p.id AS p_id, p.c4 AS p_c4, s.id AS s_id, s.c4 AS s_c4 FROM jb_p p INNER JOIN jb_s s ON p.id = s.t1_id ORDER BY p.id, s.id"
	oids := srv.resolveColumnOIDsWithVals(query, []string{"p_id", "p_c4", "s_id", "s_c4"}, nil, []any{int64(1), int64(10), int64(3), true})
	if len(oids) != 4 {
		t.Fatalf("expected 4 oids, got %d", len(oids))
	}
	// s_c4 comes from jb_s (alias s), which is BOOL (OID 16), NOT jb_p.c4 (INT4/INT8)!
	if oids[3] != 16 {
		t.Fatalf("expected s_c4 OID=16 (BOOL), got %d (full oids=%v)", oids[3], oids)
	}
}

func TestPGWire_WindowSumBigintOverflowNumericOID(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "win_big",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "c4", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("create win_big failed: %v", err)
	}

	query := "SELECT id, SUM(c4) OVER (PARTITION BY id) AS win_sum FROM win_big"
	oids := srv.resolveColumnOIDsWithVals(query, []string{"id", "win_sum"}, nil, []any{int64(1), "18446744073709551616"})
	if oids[1] != 1700 {
		t.Fatalf("expected win_sum OID=1700 (NUMERIC) for >int64 SUM result, got %d", oids[1])
	}
}
