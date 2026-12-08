package wire

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
)

func TestPGWire_CursorPortalDescribeAndPgCursors(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)
	conn := connectPGClient(t, srv)

	readUntilReady := func() (gotRowDesc bool, dataRows int, errMsg string) {
		for {
			hdr := make([]byte, 5)
			if _, err := io.ReadFull(conn, hdr); err != nil {
				t.Fatalf("read header failed: %v", err)
			}
			msgType := hdr[0]
			length := int(binary.BigEndian.Uint32(hdr[1:5])) - 4
			body := make([]byte, length)
			if length > 0 {
				if _, err := io.ReadFull(conn, body); err != nil {
					t.Fatalf("read body failed: %v", err)
				}
			}
			switch msgType {
			case 'T':
				gotRowDesc = true
			case 'D':
				dataRows++
			case 'E':
				errMsg = string(body)
			case 'Z':
				return gotRowDesc, dataRows, errMsg
			}
		}
	}

	sendSimple := func(q string) (bool, int, string) {
		var buf bytes.Buffer
		buf.WriteByte('Q')
		_ = binary.Write(&buf, binary.BigEndian, int32(4+len(q)+1))
		buf.WriteString(q)
		buf.WriteByte(0)
		if _, err := conn.Write(buf.Bytes()); err != nil {
			t.Fatalf("write query failed: %v", err)
		}
		return readUntilReady()
	}

	if _, _, errMsg := sendSimple(`CREATE TABLE t_cur (id INT PRIMARY KEY, name VARCHAR(50));`); errMsg != "" {
		t.Fatalf("CREATE TABLE failed: %s", errMsg)
	}
	if _, _, errMsg := sendSimple(`INSERT INTO t_cur VALUES (1, 'a');`); errMsg != "" {
		t.Fatalf("INSERT failed: %s", errMsg)
	}
	if _, _, errMsg := sendSimple(`BEGIN;`); errMsg != "" {
		t.Fatalf("BEGIN failed: %s", errMsg)
	}
	if _, _, errMsg := sendSimple(`DECLARE "_django_curs_1" NO SCROLL CURSOR FOR SELECT id, name FROM t_cur ORDER BY id;`); errMsg != "" {
		t.Fatalf("DECLARE failed: %s", errMsg)
	}

	// Send Describe('P', "_django_curs_1") + Sync
	var desc bytes.Buffer
	desc.WriteByte('D')
	curName := "_django_curs_1"
	_ = binary.Write(&desc, binary.BigEndian, int32(4+1+len(curName)+1))
	desc.WriteByte('P')
	desc.WriteString(curName)
	desc.WriteByte(0)
	desc.WriteByte('S')
	_ = binary.Write(&desc, binary.BigEndian, int32(4))
	if _, err := conn.Write(desc.Bytes()); err != nil {
		t.Fatalf("write Describe+Sync failed: %v", err)
	}
	gotDesc, _, errMsg := readUntilReady()
	if errMsg != "" {
		t.Fatalf("Describe(P, cursor) returned error: %s", errMsg)
	}
	if !gotDesc {
		t.Fatalf("expected RowDescription from Describe(P, cursor)")
	}

	// Query pg_catalog.pg_cursors
	gotDesc, rows, errMsg := sendSimple(`SELECT 1 FROM pg_catalog.pg_cursors WHERE name = '_django_curs_1';`)
	if errMsg != "" {
		t.Fatalf("pg_cursors query failed: %s", errMsg)
	}
	if !gotDesc || rows != 1 {
		t.Fatalf("expected 1 row from pg_cursors, got desc=%v rows=%d", gotDesc, rows)
	}
}
