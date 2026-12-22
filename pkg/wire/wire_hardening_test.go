package wire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/wire/tds"
)

func TestBatch5B_OIDBinaryAndErrorCodes(t *testing.T) {
	// 1. RowDescription typlen=4 for OID (26)
	var rdBuf bytes.Buffer
	if err := WriteRowDescription(&rdBuf, []ColumnMeta{{Name: "oid_col", DataType: 26}}); err != nil {
		t.Fatalf("WriteRowDescription: %v", err)
	}
	raw := rdBuf.Bytes()
	// RowDescription: 'T'(1) + len(4) + numCols(2) + name("oid_col\0"=8) + tableOID(4) + colAttr(2) + typeOID(4) + typeSize(2)
	typeSizeOff := 1 + 4 + 2 + len("oid_col") + 1 + 4 + 2 + 4
	typeSize := int16(binary.BigEndian.Uint16(raw[typeSizeOff : typeSizeOff+2]))
	if typeSize != 4 {
		t.Fatalf("expected typlen=4 for OID(26), got %d", typeSize)
	}

	// 2. OID(26) & OID[](1028) binary encode/decode roundtrip
	oidBytes := formatColumnValue(uint32(16385), 26, true)
	if len(oidBytes) != 4 || binary.BigEndian.Uint32(oidBytes) != 16385 {
		t.Fatalf("OID(26) binary encode failed: %x", oidBytes)
	}
	decodedOID, err := decodeBinaryParamValueChecked(oidBytes, 26)
	if err != nil || decodedOID.IVal != 16385 {
		t.Fatalf("OID(26) binary decode failed: val=%+v err=%v", decodedOID, err)
	}

	arr1 := formatColumnValue([]uint32{16384, 16385}, 1028, true)
	arr2 := formatColumnValue("{16384,16385}", 1028, true)
	if !bytes.Equal(arr1, arr2) {
		t.Fatalf("OID[](1028) binary encode mismatch between []uint32 and string: %x vs %x", arr1, arr2)
	}
	decArr := decodeBinaryArray(arr1, 1028)
	if decArr != `{"16384","16385"}` {
		t.Fatalf("OID[](1028) binary decode failed: got %q", decArr)
	}

	// 3. WriteErrorFromErr SQLSTATE mappings
	cases := []struct {
		msg      string
		wantCode string
	}{
		{"arithmetic overflow error converting expression", "22003"},
		{"invalid input syntax for type integer: \"abc\"", "22P02"},
		{"prepared statement \"s1\" does not exist", "26000"},
		{"portal \"p1\" does not exist", "34000"},
		{"permission denied for table users", "42501"},
	}
	for _, tc := range cases {
		var eb bytes.Buffer
		if err := WriteErrorFromErr(&eb, errors.New(tc.msg)); err != nil {
			t.Fatalf("WriteErrorFromErr(%q): %v", tc.msg, err)
		}
		if !bytes.Contains(eb.Bytes(), []byte("C"+tc.wantCode+"\x00")) {
			t.Fatalf("expected SQLSTATE %s for %q, got %q", tc.wantCode, tc.msg, eb.String())
		}
	}

	// 4. handleBind / handleDescribe / handleExecute emit 26000 and 34000
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)
	defer srv.Close()

	checkWireCode := func(fn func(net.Conn), wantCode string) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()
		got := make(chan []byte, 1)
		go func() {
			buf := make([]byte, 1024)
			n, _ := c2.Read(buf)
			got <- append([]byte(nil), buf[:n]...)
		}()
		fn(c1)
		resp := <-got
		if !bytes.Contains(resp, []byte("C"+wantCode+"\x00")) {
			t.Fatalf("expected SQLSTATE %s, got %q", wantCode, string(resp))
		}
	}

	stmts := NewPreparedStatementCache(16)
	portals := make(map[string]*Portal)

	// Bind missing prepared statement -> 26000
	var bindPayload bytes.Buffer
	bindPayload.WriteString("p0\x00missing_stmt\x00")
	_ = binary.Write(&bindPayload, binary.BigEndian, uint16(0))
	_ = binary.Write(&bindPayload, binary.BigEndian, uint16(0))
	_ = binary.Write(&bindPayload, binary.BigEndian, uint16(0))
	checkWireCode(func(c net.Conn) {
		srv.handleBind(c, bindPayload.Bytes(), stmts, portals)
	}, "26000")

	// Describe missing portal -> 34000
	checkWireCode(func(c net.Conn) {
		srv.handleDescribe(c, []byte("Pmissing_portal\x00"), stmts, portals, "s1")
	}, "34000")

	// Execute missing portal -> 34000
	var execPayload bytes.Buffer
	execPayload.WriteString("missing_portal\x00")
	_ = binary.Write(&execPayload, binary.BigEndian, uint32(0))
	checkWireCode(func(c net.Conn) {
		srv.handleExecute(c, execPayload.Bytes(), portals, "s1")
	}, "34000")

	// 5. TDS extractTdsErrorInfo mappings (229, 208, 245, 8115)
	if num, _, _, _ := tds.ExtractTdsErrorInfoForTest(errors.New("permission denied for table t")); num != 229 {
		t.Fatalf("expected TDS 229 for permission denied, got %d", num)
	}
	if num, _, _, _ := tds.ExtractTdsErrorInfoForTest(errors.New("Invalid object name 'missing_tbl'")); num != 208 {
		t.Fatalf("expected TDS 208 for invalid object name, got %d", num)
	}
	if num, _, _, _ := tds.ExtractTdsErrorInfoForTest(errors.New(`Msg 245, Level 16, State 1: Conversion failed when converting the varchar value "abc" to data type int.`)); num != 245 {
		t.Fatalf("expected TDS 245 for conversion failed, got %d", num)
	}
	if num, _, _, _ := tds.ExtractTdsErrorInfoForTest(errors.New("Arithmetic overflow error")); num != 8115 {
		t.Fatalf("expected TDS 8115 for arithmetic overflow, got %d", num)
	}
}
