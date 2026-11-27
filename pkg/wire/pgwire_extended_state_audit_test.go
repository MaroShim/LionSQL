package wire

import (
	"encoding/binary"
	"io"
	"testing"
)

// TestPGWire_ExtendedQuery_ErrorSync_StateMachine verifies that when an error occurs
// during extended query processing (e.g. Bind error), the server skips subsequent
// pipeline messages (Execute, Describe, etc.) until a Sync ('S') message arrives,
// emitting exactly ONE ErrorResponse ('E') followed by ReadyForQuery ('Z').
func TestPGWire_ExtendedQuery_ErrorSync_StateMachine(t *testing.T) {
	srv, eng, _ := setupTestWireServer(t)
	defer eng.Close()

	client := connectPGClient(t, srv)
	defer client.Close()

	var extBatch []byte

	// 1. Parse ('P'): valid statement "stmt1"
	qStr := "SELECT 42 AS val;\x00"
	stmtName := "stmt1\x00"
	pLen := 4 + len(stmtName) + len(qStr) + 2
	pBuf := make([]byte, 1+pLen)
	pBuf[0] = 'P'
	binary.BigEndian.PutUint32(pBuf[1:5], uint32(pLen))
	copy(pBuf[5:], []byte(stmtName))
	copy(pBuf[5+len(stmtName):], []byte(qStr))
	binary.BigEndian.PutUint16(pBuf[5+len(stmtName)+len(qStr):], 0)
	extBatch = append(extBatch, pBuf...)

	// 2. Bind ('B'): references non-existent statement "bad_stmt" -> triggers ErrorResponse
	badStmt := "bad_stmt\x00"
	portalName := "portal1\x00"
	bLen := 4 + len(portalName) + len(badStmt) + 2 + 2 + 2
	bBuf := make([]byte, 1+bLen)
	bBuf[0] = 'B'
	binary.BigEndian.PutUint32(bBuf[1:5], uint32(bLen))
	idx := 5
	copy(bBuf[idx:], []byte(portalName))
	idx += len(portalName)
	copy(bBuf[idx:], []byte(badStmt))
	idx += len(badStmt)
	binary.BigEndian.PutUint16(bBuf[idx:], 0)
	binary.BigEndian.PutUint16(bBuf[idx+2:], 0)
	binary.BigEndian.PutUint16(bBuf[idx+4:], 0)
	extBatch = append(extBatch, bBuf...)

	// 3. Execute ('E'): should be SKIPPED due to error state
	eLen := 4 + len(portalName) + 4
	eBuf := make([]byte, 1+eLen)
	eBuf[0] = 'E'
	binary.BigEndian.PutUint32(eBuf[1:5], uint32(eLen))
	copy(eBuf[5:], []byte(portalName))
	binary.BigEndian.PutUint32(eBuf[5+len(portalName):], 0)
	extBatch = append(extBatch, eBuf...)

	// 4. Describe ('D'): should be SKIPPED due to error state
	dLen := 4 + 1 + len(portalName)
	dBuf := make([]byte, 1+dLen)
	dBuf[0] = 'D'
	binary.BigEndian.PutUint32(dBuf[1:5], uint32(dLen))
	dBuf[5] = 'P'
	copy(dBuf[6:], []byte(portalName))
	extBatch = append(extBatch, dBuf...)

	// 5. Sync ('S'): resets error state and returns ReadyForQuery ('Z')
	sBuf := make([]byte, 5)
	sBuf[0] = 'S'
	binary.BigEndian.PutUint32(sBuf[1:5], 4)
	extBatch = append(extBatch, sBuf...)

	go func() {
		_, _ = client.Write(extBatch)
	}()

	// Read response messages until ReadyForQuery ('Z')
	var msgTypes []byte
	for {
		header := make([]byte, 5)
		if _, err := io.ReadFull(client, header); err != nil {
			t.Fatalf("Failed to read header: %v", err)
		}
		msgType := header[0]
		msgLen := binary.BigEndian.Uint32(header[1:5])
		payload := make([]byte, msgLen-4)
		if _, err := io.ReadFull(client, payload); err != nil {
			t.Fatalf("Failed to read payload: %v", err)
		}
		msgTypes = append(msgTypes, msgType)
		if msgType == 'Z' {
			break
		}
	}

	t.Logf("Received message sequence: %c", msgTypes)

	// In PostgreSQL Extended Query with error:
	// ParseComplete ('1'), ErrorResponse ('E'), ReadyForQuery ('Z')
	// The subsequent Execute and Describe MUST NOT emit duplicate ErrorResponses.
	expected := []byte{'1', 'E', 'Z'}
	if len(msgTypes) != len(expected) {
		t.Fatalf("Protocol error sync violation: expected %d messages %c, got %d messages %c",
			len(expected), expected, len(msgTypes), msgTypes)
	}
	for i, exp := range expected {
		if msgTypes[i] != exp {
			t.Errorf("at index %d: expected %c, got %c", i, exp, msgTypes[i])
		}
	}
}
