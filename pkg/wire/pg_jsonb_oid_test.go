package wire

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestPGWire_JSONAndJSONBOIDs(t *testing.T) {
	if got := typeToPgOID(storage.TypeJSON); got != 3802 {
		t.Fatalf("expected typeToPgOID(TypeJSON) = 3802 (jsonb), got %d", got)
	}
	if got := columnToPgOID(storage.Column{Name: "flags", Type: storage.TypeJSON, RawType: "JSONB"}); got != 3802 {
		t.Fatalf("expected columnToPgOID(JSONB) = 3802, got %d", got)
	}
	if got := columnToPgOID(storage.Column{Name: "meta", Type: storage.TypeJSON, RawType: "JSON"}); got != 114 {
		t.Fatalf("expected columnToPgOID(JSON) = 114, got %d", got)
	}
	if got := inferExprPgOID("array_agg(a.attname)", "column_names", nil, nil, 0); got != 1003 {
		t.Fatalf("expected inferExprPgOID(array_agg(a.attname)) = 1003 (_name), got %d", got)
	}
	if got := inferExprPgOID(`('{"a": {"b": 1}}'::jsonb @> '{"a": {"b": 1}}'::jsonb)`, "has_sub", nil, nil, 0); got != 16 {
		t.Fatalf("expected inferExprPgOID(@>) = 16 (bool), got %d", got)
	}
	if got := inferExprPgOID(`('{"k": 42, "arr": [1, 2]}'::jsonb ->> 'k')`, "kval", nil, nil, 0); got != 25 {
		t.Fatalf("expected inferExprPgOID(->>) = 25 (text), got %d", got)
	}
	if got := inferExprPgOID(`('{"a": {"b": 1}}'::jsonb -> 'a')`, "sub", nil, nil, 0); got != 3802 {
		t.Fatalf("expected inferExprPgOID(->) = 3802 (jsonb), got %d", got)
	}
}

func TestPGWire_ResolveColumnOIDs_WildcardWithJoinAliases(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open: %v", err)
	}
	cat := catalog.New(eng)
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "documents",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeUUID, PrimaryKey: true},
			{Name: "title", Type: storage.TypeVarChar},
			{Name: "createdAt", Type: storage.TypeDateTime},
		},
	}); err != nil {
		t.Fatalf("CreateTable documents: %v", err)
	}
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeUUID, PrimaryKey: true},
			{Name: "flags", Type: storage.TypeJSON, RawType: "JSONB"},
		},
	}); err != nil {
		t.Fatalf("CreateTable users: %v", err)
	}

	srv := NewServer("127.0.0.1:0", cat, eng)
	query := `SELECT "document".*, "createdBy"."id" AS "createdBy.id", "createdBy"."flags" AS "createdBy.flags" FROM (SELECT "document"."id", "document"."title", "document"."createdAt" FROM "documents" AS "document") AS "document" LEFT OUTER JOIN "users" AS "createdBy" ON "document"."id" = "createdBy"."id"`
	colNames := []string{"id", "title", "createdAt", "createdBy.id", "createdBy.flags"}
	oids := srv.resolveColumnOIDsWithTypes(query, colNames, nil, nil, nil)

	// "createdAt" (index 2) MUST be 1114 (TIMESTAMP), NOT 3802 (JSONB) from rawProjExprs[2] ("createdBy"."flags")!
	if oids[2] != 1114 {
		t.Fatalf("expected oids[2] (createdAt) = 1114, got %d (all=%v)", oids[2], oids)
	}
	if oids[4] != 3802 {
		t.Fatalf("expected oids[4] (createdBy.flags) = 3802, got %d (all=%v)", oids[4], oids)
	}
}

func TestPGWire_OutlineBeforeTriggerExtendedQuery(t *testing.T) {
	srv, eng, _ := setupTestWireServer(t)
	defer eng.Close()
	defer srv.Close()

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	go srv.handleConnection(serverConn)

	// Startup handshake
	startupBuf := make([]byte, 8)
	binary.BigEndian.PutUint32(startupBuf[:4], 8)
	binary.BigEndian.PutUint32(startupBuf[4:8], 196608)
	if _, err := clientConn.Write(startupBuf); err != nil {
		t.Fatalf("startup write failed: %v", err)
	}

	readUntilReady := func() (dataRows [][]string, errMsg string) {
		for {
			header := make([]byte, 5)
			if _, err := io.ReadFull(clientConn, header); err != nil {
				t.Fatalf("read header failed: %v", err)
			}
			msgLen := binary.BigEndian.Uint32(header[1:5])
			payload := make([]byte, msgLen-4)
			if _, err := io.ReadFull(clientConn, payload); err != nil {
				t.Fatalf("read payload failed: %v", err)
			}
			switch header[0] {
			case MsgDataRow:
				ncols := int(binary.BigEndian.Uint16(payload[0:2]))
				pos := 2
				row := make([]string, ncols)
				for i := 0; i < ncols; i++ {
					flen := int(int32(binary.BigEndian.Uint32(payload[pos : pos+4])))
					pos += 4
					if flen >= 0 {
						row[i] = string(payload[pos : pos+flen])
						pos += flen
					}
				}
				dataRows = append(dataRows, row)
			case MsgErrorResponse:
				errMsg = string(payload)
			case MsgReadyForQuery:
				return dataRows, errMsg
			}
		}
	}

	if _, errMsg := readUntilReady(); errMsg != "" {
		t.Fatalf("startup error: %s", errMsg)
	}

	sendSimple := func(sql string) [][]string {
		p := append([]byte(sql), 0)
		msg := make([]byte, 5+len(p))
		msg[0] = 'Q'
		binary.BigEndian.PutUint32(msg[1:5], uint32(4+len(p)))
		copy(msg[5:], p)
		if _, err := clientConn.Write(msg); err != nil {
			t.Fatalf("write simple query failed: %v", err)
		}
		rows, errMsg := readUntilReady()
		if errMsg != "" {
			t.Fatalf("simple query %q failed: %s", sql, errMsg)
		}
		return rows
	}

	sendExtended := func(sql string, params ...string) {
		var buf bytes.Buffer
		// Parse ('P')
		var pBuf bytes.Buffer
		pBuf.WriteByte(0) // unnamed stmt
		pBuf.WriteString(sql)
		pBuf.WriteByte(0)
		binary.Write(&pBuf, binary.BigEndian, uint16(0))
		buf.WriteByte('P')
		binary.Write(&buf, binary.BigEndian, uint32(4+pBuf.Len()))
		buf.Write(pBuf.Bytes())

		// Bind ('B')
		var bBuf bytes.Buffer
		bBuf.WriteByte(0) // unnamed portal
		bBuf.WriteByte(0) // unnamed stmt
		binary.Write(&bBuf, binary.BigEndian, uint16(0))
		binary.Write(&bBuf, binary.BigEndian, uint16(len(params)))
		for _, p := range params {
			binary.Write(&bBuf, binary.BigEndian, uint32(len(p)))
			bBuf.WriteString(p)
		}
		binary.Write(&bBuf, binary.BigEndian, uint16(0))
		buf.WriteByte('B')
		binary.Write(&buf, binary.BigEndian, uint32(4+bBuf.Len()))
		buf.Write(bBuf.Bytes())

		// Execute ('E')
		buf.WriteByte('E')
		binary.Write(&buf, binary.BigEndian, uint32(9))
		buf.WriteByte(0)
		binary.Write(&buf, binary.BigEndian, uint32(0))

		// Sync ('S')
		buf.WriteByte('S')
		binary.Write(&buf, binary.BigEndian, uint32(4))

		if _, err := clientConn.Write(buf.Bytes()); err != nil {
			t.Fatalf("write extended query failed: %v", err)
		}
		if _, errMsg := readUntilReady(); errMsg != "" {
			t.Fatalf("extended query %q failed: %s", sql, errMsg)
		}
	}

	sendSimple(`CREATE TABLE "documents" ("id" VARCHAR(64) PRIMARY KEY, "title" VARCHAR(255), "text" TEXT, "previousTitles" TEXT[], "searchVector" tsvector)`)
	sendSimple(`CREATE OR REPLACE FUNCTION documents_search_trigger() RETURNS trigger AS $$
	BEGIN
		new."searchVector" :=
			setweight(to_tsvector('english', coalesce(new.title, '')), 'A') ||
			setweight(to_tsvector('english', coalesce(array_to_string(new."previousTitles", ' , '), '')), 'C') ||
			setweight(to_tsvector('english', substring(coalesce(new.text, ''), 1, 1000000)), 'D');
		return new;
	END
	$$ LANGUAGE plpgsql;`)
	sendSimple(`CREATE OR REPLACE TRIGGER documents_tsvectorupdate BEFORE INSERT OR UPDATE OF title, text, "previousTitles" ON "documents" FOR EACH ROW EXECUTE PROCEDURE documents_search_trigger();`)

	// Extended INSERT + Extended UPDATE (mirrors Sequelize PGWire prepared execution)
	sendExtended(`INSERT INTO "documents" ("id", "title", "text") VALUES ($1, $2, $3)`, "d1", "hello", "draft body")
	sendExtended(`UPDATE "documents" SET "text" = $1 WHERE "id" = $2`, "i am your father", "d1")

	rows := sendSimple(`SELECT "id", numnode(to_tsquery('english', 'father:*')) FROM "documents" WHERE "searchVector" @@ to_tsquery('english', 'father:*')`)
	if len(rows) != 1 || rows[0][0] != "d1" || rows[0][1] != "1" {
		t.Fatalf("expected 1 row [d1, 1] from extended trigger FTS, got %+v", rows)
	}
}
