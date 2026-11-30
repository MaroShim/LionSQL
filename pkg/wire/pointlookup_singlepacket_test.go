package wire

import (
	"encoding/binary"
	"io"
	"testing"
)

func TestPGWire_CombinedPointLookupSinglePacket(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)
	conn := connectPGClient(t, srv)

	// Send simple query for point lookup: accounts table has id=1
	query := "SELECT balance FROM accounts WHERE id = 1;\x00"
	msg := make([]byte, 5+len(query))
	msg[0] = 'Q'
	binary.BigEndian.PutUint32(msg[1:5], uint32(4+len(query)))
	copy(msg[5:], query)

	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("failed to write query: %v", err)
	}

	// Read all response messages until ReadyForQuery ('Z')
	var msgTypes []byte
	var rowValues []string
	for {
		hdr := make([]byte, 5)
		if _, err := io.ReadFull(conn, hdr); err != nil {
			t.Fatalf("failed to read response header: %v", err)
		}
		mType := hdr[0]
		mLen := binary.BigEndian.Uint32(hdr[1:5])
		payload := make([]byte, mLen-4)
		if _, err := io.ReadFull(conn, payload); err != nil {
			t.Fatalf("failed to read payload for %c: %v", mType, err)
		}
		msgTypes = append(msgTypes, mType)

		if mType == 'D' {
			numCols := binary.BigEndian.Uint16(payload[:2])
			if numCols != 1 {
				t.Fatalf("expected 1 column in DataRow, got %d", numCols)
			}
			valLen := binary.BigEndian.Uint32(payload[2:6])
			rowValues = append(rowValues, string(payload[6:6+valLen]))
		}

		if mType == 'Z' {
			break
		}
	}

	expectedTypes := []byte{'T', 'D', 'C', 'Z'}
	if len(msgTypes) != len(expectedTypes) {
		t.Fatalf("expected sequence [T D C Z], got %s", string(msgTypes))
	}
	for i, exp := range expectedTypes {
		if msgTypes[i] != exp {
			t.Errorf("msg[%d]: expected %c, got %c", i, exp, msgTypes[i])
		}
	}

	if len(rowValues) != 1 || rowValues[0] != "1000" {
		t.Errorf("expected balance '1000', got %v", rowValues)
	}
}
