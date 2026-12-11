package wire

import (
	"encoding/binary"
	"io"
	"net"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestPGWire_BooleanWireFormat_StrictByteInspection verifies that PostgreSQL boolean values
// are strictly serialized as 1-byte 't' (0x74) or 'f' (0x66) on the wire, as mandated by
// PostgreSQL Documentation (Section 8.6 Boolean Type) and expected by pgjdbc PgResultSet.getBoolean().
func TestPGWire_BooleanWireFormat_StrictByteInspection(t *testing.T) {
	// 1. Direct Codec Unit Verification (appendColumnValueFast & formatColumnValue)
	t.Run("DirectCodec_BoolTrue", func(t *testing.T) {
		dst, handled, isNull := appendColumnValueFast(nil, true, 16, false)
		if !handled || isNull {
			t.Fatalf("expected handled=true, isNull=false, got handled=%v, isNull=%v", handled, isNull)
		}
		if len(dst) != 1 || dst[0] != 't' {
			t.Fatalf("expected appendColumnValueFast to return exactly 1 byte 't', got %q (len=%d)", string(dst), len(dst))
		}

		raw := formatColumnValue(true, 16, false)
		if len(raw) != 1 || raw[0] != 't' {
			t.Fatalf("expected formatColumnValue to return exactly 1 byte 't', got %q (len=%d)", string(raw), len(raw))
		}
	})

	t.Run("DirectCodec_BoolFalse", func(t *testing.T) {
		dst, handled, isNull := appendColumnValueFast(nil, false, 16, false)
		if !handled || isNull {
			t.Fatalf("expected handled=true, isNull=false, got handled=%v, isNull=%v", handled, isNull)
		}
		if len(dst) != 1 || dst[0] != 'f' {
			t.Fatalf("expected appendColumnValueFast to return exactly 1 byte 'f', got %q (len=%d)", string(dst), len(dst))
		}

		raw := formatColumnValue(false, 16, false)
		if len(raw) != 1 || raw[0] != 'f' {
			t.Fatalf("expected formatColumnValue to return exactly 1 byte 'f', got %q (len=%d)", string(raw), len(raw))
		}
	})

	t.Run("DirectCodec_StorageBoolValue", func(t *testing.T) {
		sValTrue := storage.BoolValue(true)
		dst, handled, isNull := appendColumnValueFast(nil, sValTrue, 16, false)
		if !handled || isNull {
			t.Fatalf("expected handled=true, isNull=false")
		}
		if len(dst) != 1 || dst[0] != 't' {
			t.Fatalf("expected 1 byte 't', got %q (len=%d)", string(dst), len(dst))
		}

		sValFalse := storage.BoolValue(false)
		dstF, handledF, isNullF := appendColumnValueFast(nil, sValFalse, 16, false)
		if !handledF || isNullF {
			t.Fatalf("expected handled=true, isNull=false")
		}
		if len(dstF) != 1 || dstF[0] != 'f' {
			t.Fatalf("expected 1 byte 'f', got %q (len=%d)", string(dstF), len(dstF))
		}
	})

	// 2. Full Wire Pipeline Inspection via In-Memory net.Pipe()
	t.Run("WirePipeline_AdvisoryLockAndLiterals", func(t *testing.T) {
		eng := memengine.New()
		_ = eng.Open("")
		defer eng.Close()
		cat := catalog.New(eng)

		srv := NewServer("127.0.0.1:0", cat, eng)
		defer srv.Close()

		cClient, cServer := net.Pipe()
		defer cClient.Close()
		defer cServer.Close()

		go srv.handleConnection(cServer)

		// Send StartupMessage: length 8, protocol version 3.0 (196608)
		startup := make([]byte, 8)
		binary.BigEndian.PutUint32(startup[:4], 8)
		binary.BigEndian.PutUint32(startup[4:8], 196608)
		if _, err := cClient.Write(startup); err != nil {
			t.Fatalf("failed to write startup: %v", err)
		}

		// Read handshake messages until ReadyForQuery ('Z')
		header := make([]byte, 5)
		for {
			if _, err := io.ReadFull(cClient, header); err != nil {
				t.Fatalf("failed to read handshake header: %v", err)
			}
			msgType := header[0]
			msgLen := binary.BigEndian.Uint32(header[1:5])
			payload := make([]byte, msgLen-4)
			if _, err := io.ReadFull(cClient, payload); err != nil {
				t.Fatalf("failed to read handshake payload: %v", err)
			}
			if msgType == MsgReadyForQuery {
				break
			}
		}

		// Helper to execute a simple query ('Q') and extract raw bytes of column 0 from DataRow ('D')
		queryAndGetRawCol0 := func(sql string) []byte {
			// Query packet: 'Q' + uint32(len) + sql + '\0'
			qLen := 4 + len(sql) + 1
			qBuf := make([]byte, 1+qLen)
			qBuf[0] = 'Q'
			binary.BigEndian.PutUint32(qBuf[1:5], uint32(qLen))
			copy(qBuf[5:], sql)
			qBuf[len(qBuf)-1] = 0

			if _, err := cClient.Write(qBuf); err != nil {
				t.Fatalf("failed to write query %q: %v", sql, err)
			}

			var rawBytes []byte
			for {
				if _, err := io.ReadFull(cClient, header); err != nil {
					t.Fatalf("failed to read msg header: %v", err)
				}
				mType := header[0]
				mLen := binary.BigEndian.Uint32(header[1:5])
				mPayload := make([]byte, mLen-4)
				if _, err := io.ReadFull(cClient, mPayload); err != nil {
					t.Fatalf("failed to read msg payload: %v", err)
				}

				if mType == MsgDataRow {
					numCols := binary.BigEndian.Uint16(mPayload[:2])
					if numCols < 1 {
						t.Fatalf("expected at least 1 column, got %d", numCols)
					}
					col0Len := binary.BigEndian.Uint32(mPayload[2:6])
					if col0Len == 0xFFFFFFFF {
						rawBytes = nil
					} else {
						rawBytes = make([]byte, col0Len)
						copy(rawBytes, mPayload[6:6+col0Len])
					}
				} else if mType == MsgReadyForQuery {
					break
				}
			}
			return rawBytes
		}

		// Case A: SELECT pg_try_advisory_lock(1, 2)
		lockBytes := queryAndGetRawCol0("SELECT pg_try_advisory_lock(1, 2);")
		if len(lockBytes) != 1 || lockBytes[0] != 't' {
			t.Fatalf("SELECT pg_try_advisory_lock raw wire bytes must be exactly 1 byte 't' (0x74), got len=%d, bytes=%+v (%q)", len(lockBytes), lockBytes, string(lockBytes))
		}

		// Case B: SELECT true;
		trueBytes := queryAndGetRawCol0("SELECT true;")
		if len(trueBytes) != 1 || trueBytes[0] != 't' {
			t.Fatalf("SELECT true raw wire bytes must be exactly 1 byte 't' (0x74), got len=%d, bytes=%+v (%q)", len(trueBytes), trueBytes, string(trueBytes))
		}

		// Case C: SELECT false;
		falseBytes := queryAndGetRawCol0("SELECT false;")
		if len(falseBytes) != 1 || falseBytes[0] != 'f' {
			t.Fatalf("SELECT false raw wire bytes must be exactly 1 byte 'f' (0x66), got len=%d, bytes=%+v (%q)", len(falseBytes), falseBytes, string(falseBytes))
		}
	})
}

func TestPGWire_NormalizedTimestampString(t *testing.T) {
	dst, handled, isNull := appendColumnValueFast(nil, "2026-12-11 10:48:19.03765 +0000 UTC", 1114, false)
	if !handled || isNull || string(dst) != "2026-12-11 10:48:19.03765" {
		t.Fatalf("unexpected timestamp text: handled=%v isNull=%v got=%q", handled, isNull, string(dst))
	}
	dstTZ, handledTZ, _ := appendColumnValueFast(nil, "2026-12-11 19:53:59.994851 +0900 KST m=+229.566005126", 1184, false)
	if !handledTZ || string(dstTZ) != "2026-12-11 19:53:59.994851+09" {
		t.Fatalf("unexpected timestamptz text: handled=%v got=%q", handledTZ, string(dstTZ))
	}
}
