package tds

import (
	"bytes"
	"encoding/binary"
	"net"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/proc"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func setupTestServer(t testing.TB) *Server {
	t.Helper()
	eng := memengine.New()
	cat := catalog.New(eng)

	return NewServer("127.0.0.1:0", cat, eng)
}

func connectClient(t testing.TB, srv *Server) net.Conn {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	go srv.handleConnection(serverConn)
	t.Cleanup(func() {
		_ = clientConn.Close()
	})
	return clientConn
}

// performHandshake sends Prelogin and Login7 packets and verifies the server's responses.
func performHandshake(t testing.TB, conn net.Conn) {
	t.Helper()

	// 1. Send Prelogin
	preloginPayload := BuildPreloginResponse(EncryptNotSup)
	if err := WritePacket(conn, PacketPrelogin, 0, preloginPayload); err != nil {
		t.Fatalf("failed to send Prelogin packet: %v", err)
	}

	// Read Prelogin response
	respPkt, err := ReadPacket(conn)
	if err != nil {
		t.Fatalf("failed to read Prelogin response: %v", err)
	}
	if respPkt.Type != PacketTabular {
		t.Fatalf("expected PacketTabular (0x04) in prelogin response, got 0x%02X", respPkt.Type)
	}
	if len(respPkt.Payload) == 0 {
		t.Fatalf("empty Prelogin response payload")
	}

	// 2. Send Login7
	var loginBuf bytes.Buffer
	// Total length (4B LE) placeholder
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint32(0))
	// TDS Version: 7.4 (0x74000004)
	_ = binary.Write(&loginBuf, binary.BigEndian, uint32(0x74000004))
	// PacketSize: 4096 (4B LE)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint32(4096))
	// ClientProgVer (4B LE)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint32(1))
	// ClientPID (4B LE)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint32(1234))
	// ConnectionID (4B LE)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint32(0))
	// Flags
	loginBuf.WriteByte(0x20)
	loginBuf.WriteByte(0x03)
	loginBuf.WriteByte(0x00)
	loginBuf.WriteByte(0x00)
	// TimeZone & LCID
	_ = binary.Write(&loginBuf, binary.LittleEndian, int32(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint32(1033))

	// Variable length string offsets and lengths
	userName := "sa"
	appName := "sqlcmd"
	dbName := "master"

	// Header size: 94 bytes
	headerLen := uint16(94)

	u16User := EncodeUTF16LE(userName)
	u16App := EncodeUTF16LE(appName)
	u16DB := EncodeUTF16LE(dbName)

	ibUser := headerLen
	cchUser := uint16(len(userName))

	ibApp := ibUser + uint16(len(u16User))
	cchApp := uint16(len(appName))

	ibDB := ibApp + uint16(len(u16App))
	cchDB := uint16(len(dbName))

	// Write string offset/length pairs (36..94)
	// HostName (36..40)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	// UserName (40..44)
	_ = binary.Write(&loginBuf, binary.LittleEndian, ibUser)
	_ = binary.Write(&loginBuf, binary.LittleEndian, cchUser)
	// Password (44..48)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	// AppName (48..52)
	_ = binary.Write(&loginBuf, binary.LittleEndian, ibApp)
	_ = binary.Write(&loginBuf, binary.LittleEndian, cchApp)
	// ServerName (52..56)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	// Extension (56..60)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	// CltIntName (60..64)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	// Language (64..68)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	// Database (68..72)
	_ = binary.Write(&loginBuf, binary.LittleEndian, ibDB)
	_ = binary.Write(&loginBuf, binary.LittleEndian, cchDB)
	// ClientID (72..78 - 6 bytes MAC)
	loginBuf.Write([]byte{0x00, 0x15, 0x5D, 0x12, 0x34, 0x56})
	// SSPI (78..82)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	// AtchDBFile (82..86)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	// ChangePassword (86..90)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint16(0))
	// cbSSPILong (90..94)
	_ = binary.Write(&loginBuf, binary.LittleEndian, uint32(0))

	// Append string payload data
	loginBuf.Write(u16User)
	loginBuf.Write(u16App)
	loginBuf.Write(u16DB)

	// Set actual total length in first 4 bytes
	totalLen := uint32(loginBuf.Len())
	rawLogin := loginBuf.Bytes()
	binary.LittleEndian.PutUint32(rawLogin[:4], totalLen)

	if err := WritePacket(conn, PacketLogin7, 0, rawLogin); err != nil {
		t.Fatalf("failed to send Login7 packet: %v", err)
	}

	// Read Login7 response (Token stream: LOGINACK + ENVCHANGE + DONE)
	loginResp, err := ReadPacket(conn)
	if err != nil {
		t.Fatalf("failed to read Login7 response: %v", err)
	}
	if loginResp.Type != PacketTabular {
		t.Fatalf("expected PacketTabular (0x04) in Login7 response, got 0x%02X", loginResp.Type)
	}

	// Verify LOGINACK token exists in payload
	if !bytes.Contains(loginResp.Payload, []byte{TokenLoginAck}) {
		t.Fatalf("LOGINACK token (0xAD) missing in Login7 response")
	}
	// Verify DONE token exists in payload
	if !bytes.Contains(loginResp.Payload, []byte{TokenDone}) {
		t.Fatalf("DONE token (0xFD) missing in Login7 response")
	}
}

// sendSQLBatch sends a SQL batch command and returns the response payload.
func sendSQLBatch(t testing.TB, conn net.Conn, sql string) []byte {
	t.Helper()
	u16SQL := EncodeUTF16LE(sql)
	if err := WritePacket(conn, PacketSQLBatch, 1, u16SQL); err != nil {
		t.Fatalf("failed to write SQLBatch packet: %v", err)
	}

	resp, err := ReadPacket(conn)
	if err != nil {
		t.Fatalf("failed to read SQLBatch response: %v", err)
	}
	if resp.Type != PacketTabular {
		t.Fatalf("expected PacketTabular response, got 0x%02X", resp.Type)
	}
	return resp.Payload
}

func TestTDS_HandshakeAndVersion(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)

	performHandshake(t, conn)

	// Test SELECT @@VERSION
	payload := sendSQLBatch(t, conn, "SELECT @@VERSION")
	if !bytes.Contains(payload, []byte{TokenColMetaData}) {
		t.Fatalf("COLMETADATA token missing in SELECT @@VERSION response")
	}
	if !bytes.Contains(payload, []byte{TokenRow}) {
		t.Fatalf("ROW token missing in SELECT @@VERSION response")
	}
	if !bytes.Contains(payload, []byte{TokenDone}) {
		t.Fatalf("DONE token missing in SELECT @@VERSION response")
	}
}

func TestTDS_CRUDOperations(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)

	performHandshake(t, conn)

	// 1. CREATE TABLE
	createSQL := `CREATE TABLE employees (id INT PRIMARY KEY, name VARCHAR(50), salary INT, active BIT);`
	p1 := sendSQLBatch(t, conn, createSQL)
	if !bytes.Contains(p1, []byte{TokenDone}) {
		t.Fatalf("DONE token missing in CREATE TABLE response")
	}

	// 2. INSERT
	insertSQL := `INSERT INTO employees (id, name, salary, active) VALUES (1, 'Alice', 100000, 1), (2, 'Bob', 80000, 0);`
	p2 := sendSQLBatch(t, conn, insertSQL)
	if !bytes.Contains(p2, []byte{TokenDone}) {
		t.Fatalf("DONE token missing in INSERT response")
	}

	// 3. SELECT
	selectSQL := `SELECT id, name, salary, active FROM employees ORDER BY id ASC;`
	p3 := sendSQLBatch(t, conn, selectSQL)
	if !bytes.Contains(p3, []byte{TokenColMetaData}) {
		t.Fatalf("COLMETADATA token missing in SELECT response")
	}
	if !bytes.Contains(p3, []byte{TokenRow}) {
		t.Fatalf("ROW token missing in SELECT response")
	}
	if !bytes.Contains(p3, []byte{TokenDone}) {
		t.Fatalf("DONE token missing in SELECT response")
	}

	// 4. UPDATE
	updateSQL := `UPDATE employees SET salary = 120000 WHERE id = 1;`
	p4 := sendSQLBatch(t, conn, updateSQL)
	if !bytes.Contains(p4, []byte{TokenDone}) {
		t.Fatalf("DONE token missing in UPDATE response")
	}

	// 5. DELETE
	deleteSQL := `DELETE FROM employees WHERE id = 2;`
	p5 := sendSQLBatch(t, conn, deleteSQL)
	if !bytes.Contains(p5, []byte{TokenDone}) {
		t.Fatalf("DONE token missing in DELETE response")
	}
}

func TestTDS_StoredProceduresAndRPC(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)

	performHandshake(t, conn)

	// Create table and insert data
	_ = sendSQLBatch(t, conn, `CREATE TABLE accounts (id INT PRIMARY KEY, balance INT);`)
	_ = sendSQLBatch(t, conn, `INSERT INTO accounts (id, balance) VALUES (1, 500);`)

	// Create Stored Procedure
	procSQL := `CREATE PROCEDURE TransferFunds @from INT, @amount INT AS BEGIN UPDATE accounts SET balance = balance - @amount WHERE id = @from; END;`
	p1 := sendSQLBatch(t, conn, procSQL)
	if !bytes.Contains(p1, []byte{TokenDone}) {
		t.Fatalf("DONE token missing in CREATE PROCEDURE response")
	}

	// Execute Stored Procedure via EXEC
	execSQL := `EXEC TransferFunds @from = 1, @amount = 100;`
	p2 := sendSQLBatch(t, conn, execSQL)
	if !bytes.Contains(p2, []byte{TokenDone}) {
		t.Fatalf("DONE token missing in EXEC response")
	}

	// Verify balance updated
	checkSQL := `SELECT balance FROM accounts WHERE id = 1;`
	p3 := sendSQLBatch(t, conn, checkSQL)
	if !bytes.Contains(p3, []byte{TokenRow}) {
		t.Fatalf("ROW token missing in SELECT response after procedure exec")
	}
}

func TestTDS_ErrorHandling(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)

	performHandshake(t, conn)

	// Query invalid table
	errPayload := sendSQLBatch(t, conn, "SELECT * FROM non_existent_table_12345;")
	if !bytes.Contains(errPayload, []byte{TokenError}) {
		t.Fatalf("ERROR token (0xAA) missing in error response")
	}
	if !bytes.Contains(errPayload, []byte{TokenDone}) {
		t.Fatalf("DONE token (0xFD) missing in error response")
	}
}

func TestTDS_ConcurrentConnections(t *testing.T) {
	srv := setupTestServer(t)

	const numClients = 10
	var wg sync.WaitGroup
	wg.Add(numClients)

	for i := 0; i < numClients; i++ {
		go func(clientID int) {
			defer wg.Done()

			conn := connectClient(t, srv)
			performHandshake(t, conn)

			res := sendSQLBatch(t, conn, "SELECT @@VERSION")
			if !bytes.Contains(res, []byte{TokenDone}) {
				t.Errorf("client %d missing DONE token", clientID)
			}
		}(i)
	}

	wg.Wait()
}

func TestTDS_PacketFraming(t *testing.T) {
	// Test chunking of large payload across multiple TDS frames
	var buf bytes.Buffer

	largePayload := make([]byte, 10000)
	for i := range largePayload {
		largePayload[i] = byte(i % 256)
	}

	if err := WritePacket(&buf, PacketSQLBatch, 42, largePayload); err != nil {
		t.Fatalf("WritePacket failed: %v", err)
	}

	// Reassemble using ReadPacket
	pkt, err := ReadPacket(&buf)
	if err != nil {
		t.Fatalf("ReadPacket failed: %v", err)
	}

	if pkt.Type != PacketSQLBatch {
		t.Fatalf("expected PacketSQLBatch, got 0x%02X", pkt.Type)
	}
	if pkt.SPID != 42 {
		t.Fatalf("expected SPID 42, got %d", pkt.SPID)
	}
	if !bytes.Equal(pkt.Payload, largePayload) {
		t.Fatalf("reassembled payload does not match original payload")
	}
}

type callCountingWriter struct {
	writes [][]byte
}

func (w *callCountingWriter) Write(p []byte) (int, error) {
	cp := make([]byte, len(p))
	copy(cp, p)
	w.writes = append(w.writes, cp)
	return len(p), nil
}

func TestTDS_WritePacket_SingleSyscallPerPacket(t *testing.T) {
	// 1. Empty payload: exactly 1 write of 8-byte header
	cw := &callCountingWriter{}
	if err := WritePacket(cw, PacketTabular, 1, nil); err != nil {
		t.Fatalf("WritePacket with nil failed: %v", err)
	}
	if len(cw.writes) != 1 {
		t.Fatalf("expected 1 write call for empty payload, got %d", len(cw.writes))
	}
	if len(cw.writes[0]) != HeaderSize {
		t.Fatalf("expected write length %d, got %d", HeaderSize, len(cw.writes[0]))
	}

	// 2. Single-packet payload (1,000 bytes): exactly 1 write of 1008 bytes (not 2 writes)
	cw2 := &callCountingWriter{}
	payload1k := make([]byte, 1000)
	if err := WritePacket(cw2, PacketTabular, 2, payload1k); err != nil {
		t.Fatalf("WritePacket with 1k failed: %v", err)
	}
	if len(cw2.writes) != 1 {
		t.Fatalf("expected exactly 1 write call for 1k payload, got %d (syscall not consolidated)", len(cw2.writes))
	}
	if len(cw2.writes[0]) != HeaderSize+1000 {
		t.Fatalf("expected write length %d, got %d", HeaderSize+1000, len(cw2.writes[0]))
	}

	// 3. Multi-packet payload (10,000 bytes): 10000 / 4088 = 3 packets -> exactly 3 write calls
	cw3 := &callCountingWriter{}
	payload10k := make([]byte, 10000)
	if err := WritePacket(cw3, PacketTabular, 3, payload10k); err != nil {
		t.Fatalf("WritePacket with 10k failed: %v", err)
	}
	if len(cw3.writes) != 3 {
		t.Fatalf("expected exactly 3 write calls for 10k payload (3 packets), got %d", len(cw3.writes))
	}
}

func sendRPC(t testing.TB, conn net.Conn, procID uint16, optionFlags uint16, paramsPayload []byte) []byte {
	t.Helper()
	var rpcBuf bytes.Buffer

	_ = binary.Write(&rpcBuf, binary.LittleEndian, uint16(0xFFFF))
	_ = binary.Write(&rpcBuf, binary.LittleEndian, procID)
	_ = binary.Write(&rpcBuf, binary.LittleEndian, optionFlags)
	rpcBuf.Write(paramsPayload)

	if err := WritePacket(conn, PacketRPC, 1, rpcBuf.Bytes()); err != nil {
		t.Fatalf("failed to send RPC packet: %v", err)
	}

	resp, err := ReadPacket(conn)
	if err != nil {
		t.Fatalf("failed to read RPC response: %v", err)
	}
	return resp.Payload
}

func buildNVarCharParam(name string, isOutput bool, val string) []byte {
	var buf bytes.Buffer
	if name != "" {
		buf.WriteByte(byte(len(name)))
		buf.Write(EncodeUTF16LE(name))
	} else {
		buf.WriteByte(0)
	}
	if isOutput {
		buf.WriteByte(0x01)
	} else {
		buf.WriteByte(0x00)
	}
	buf.WriteByte(TypeNVarChar)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(4000))
	buf.Write([]byte{0x09, 0x04, 0xD0, 0x00, 0x34})
	u16 := EncodeUTF16LE(val)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(u16)))
	buf.Write(u16)
	return buf.Bytes()
}

func buildIntParam(name string, isOutput bool, val int32) []byte {
	var buf bytes.Buffer
	if name != "" {
		buf.WriteByte(byte(len(name)))
		buf.Write(EncodeUTF16LE(name))
	} else {
		buf.WriteByte(0)
	}
	if isOutput {
		buf.WriteByte(0x01)
	} else {
		buf.WriteByte(0x00)
	}
	buf.WriteByte(TypeInt4)
	_ = binary.Write(&buf, binary.LittleEndian, val)
	return buf.Bytes()
}

func TestTDS_PreparedStatementRPC(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Create test table
	_ = sendSQLBatch(t, conn, `CREATE TABLE items (id INT PRIMARY KEY, name VARCHAR(50));`)

	// 1. sp_prepare (ProcID 11): Prepare INSERT statement
	var prepParams bytes.Buffer
	prepParams.Write(buildIntParam("@handle", true, 0))
	prepParams.Write(buildNVarCharParam("@params", false, "@p1 INT, @p2 VARCHAR(50)"))
	prepParams.Write(buildNVarCharParam("@stmt", false, "INSERT INTO items (id, name) VALUES (@p1, @p2);"))

	respPrep := sendRPC(t, conn, 11, 0, prepParams.Bytes())
	if !bytes.Contains(respPrep, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepare: expected TokenReturnValue (0xAC) for @handle")
	}
	if !bytes.Contains(respPrep, []byte{TokenDoneProc}) {
		t.Fatalf("sp_prepare: expected TokenDoneProc (0xFE)")
	}

	// Extract the handle from ReturnValue payload
	rvIdx := bytes.Index(respPrep, []byte{TokenReturnValue})
	// ReturnValue format: TokenReturnValue(1B) + Ordinal(2B) + BVarChar Name + Status(1B) + UserType(4B) + Flags(2B) + Type(1B: 0x38) + Int4(4B)
	// After @handle (len=7 -> 1+14=15 bytes), status(1), usertype(4), flags(2), type(1), val(4)
	valOffset := rvIdx + 1 + 2 + 1 + 14 + 1 + 4 + 2 + 1
	var handle int32 = 1
	if len(respPrep) >= valOffset+4 {
		handle = int32(binary.LittleEndian.Uint32(respPrep[valOffset : valOffset+4]))
	}

	// 2. sp_execute (ProcID 12): Execute with handle and values
	var execParams bytes.Buffer
	execParams.Write(buildIntParam("@handle", false, handle))
	execParams.Write(buildIntParam("@p1", false, 101))
	execParams.Write(buildNVarCharParam("@p2", false, "Gadget"))

	respExec := sendRPC(t, conn, 12, 0, execParams.Bytes())
	if !bytes.Contains(respExec, []byte{TokenDoneProc}) {
		t.Fatalf("sp_execute: expected TokenDoneProc (0xFE)")
	}

	// Verify insertion
	selResp := sendSQLBatch(t, conn, "SELECT name FROM items WHERE id = 101;")
	if !bytes.Contains(selResp, []byte{TokenRow}) {
		t.Fatalf("sp_execute: inserted record not found")
	}

	// 3. sp_prepexec (ProcID 13): Prepare and execute in one round-trip
	var prepexecParams bytes.Buffer
	prepexecParams.Write(buildIntParam("@handle", true, 0))
	prepexecParams.Write(buildNVarCharParam("@params", false, "@id INT"))
	prepexecParams.Write(buildNVarCharParam("@stmt", false, "SELECT id, name FROM items WHERE id = @id;"))
	prepexecParams.Write(buildIntParam("@id", false, 101))

	respPrepExec := sendRPC(t, conn, 13, 0, prepexecParams.Bytes())
	if !bytes.Contains(respPrepExec, []byte{TokenColMetaData}) {
		t.Fatalf("sp_prepexec: expected TokenColMetaData (0x81)")
	}
	if !bytes.Contains(respPrepExec, []byte{TokenRow}) {
		t.Fatalf("sp_prepexec: expected TokenRow (0xD1)")
	}
	if !bytes.Contains(respPrepExec, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepexec: expected TokenReturnValue (0xAC) for new handle")
	}
	if !bytes.Contains(respPrepExec, []byte{TokenDoneProc}) {
		t.Fatalf("sp_prepexec: expected TokenDoneProc (0xFE)")
	}

	// 4. Parameterized sp_executesql (ProcID 10)
	var execSqlParams bytes.Buffer
	execSqlParams.Write(buildNVarCharParam("@stmt", false, "SELECT name FROM items WHERE id = @p1;"))
	execSqlParams.Write(buildNVarCharParam("@params", false, "@p1 INT"))
	execSqlParams.Write(buildIntParam("@p1", false, 101))

	respExecSql := sendRPC(t, conn, 10, 0, execSqlParams.Bytes())
	if !bytes.Contains(respExecSql, []byte{TokenRow}) {
		t.Fatalf("sp_executesql: expected TokenRow (0xD1)")
	}
	if !bytes.Contains(respExecSql, []byte{TokenDoneProc}) {
		t.Fatalf("sp_executesql: expected TokenDoneProc (0xFE)")
	}

	// 4b. sp_executesql positional fallback when client uses non-@stmt parameter name (e.g. @statement)
	var statementRpcParams bytes.Buffer
	statementRpcParams.Write(buildNVarCharParam("@statement", false, "SELECT @@VERSION as version;"))
	respStatement := sendRPC(t, conn, 10, 0, statementRpcParams.Bytes())
	if !bytes.Contains(respStatement, []byte{TokenColMetaData}) {
		t.Fatalf("sp_executesql with @statement: expected TokenColMetaData (0x81)")
	}
	if !bytes.Contains(respStatement, []byte{TokenRow}) {
		t.Fatalf("sp_executesql with @statement: expected TokenRow (0xD1)")
	}
	if !bytes.Contains(respStatement, []byte{TokenDoneProc}) {
		t.Fatalf("sp_executesql with @statement: expected TokenDoneProc (0xFE)")
	}

	// 5. sp_unprepare (ProcID 15): Unprepare handle
	var unprepParams bytes.Buffer
	unprepParams.Write(buildIntParam("@handle", false, handle))

	respUnprep := sendRPC(t, conn, 15, 0, unprepParams.Bytes())
	if !bytes.Contains(respUnprep, []byte{TokenDoneProc}) {
		t.Fatalf("sp_unprepare: expected TokenDoneProc (0xFE)")
	}

	// 6. Verify subsequent sp_execute on deleted handle returns error 8179
	var invalidExecParams bytes.Buffer
	invalidExecParams.Write(buildIntParam("@handle", false, handle))
	invalidExecParams.Write(buildIntParam("@p1", false, 999))
	invalidExecParams.Write(buildNVarCharParam("@p2", false, "Ghost"))

	respInvalid := sendRPC(t, conn, 12, 0, invalidExecParams.Bytes())
	if !bytes.Contains(respInvalid, []byte{TokenError}) {
		t.Fatalf("sp_execute on unprepared handle: expected TokenError (0xAA)")
	}
}

func TestTDS_PreparedStatement_BytecodeProgram(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	_ = sendSQLBatch(t, conn, "CREATE TABLE items (id INT PRIMARY KEY, name VARCHAR(100));")
	_ = sendSQLBatch(t, conn, "INSERT INTO items (id, name) VALUES (101, 'Mechanical Keyboard');")

	// 1. Prepare a SELECT statement via sp_prepare (ProcID 11)
	var prepParams bytes.Buffer
	prepParams.Write(buildIntParam("@handle", true, 0))
	prepParams.Write(buildNVarCharParam("@params", false, "@id INT"))
	prepParams.Write(buildNVarCharParam("@stmt", false, "SELECT id, name FROM items WHERE id = @id;"))

	respPrep := sendRPC(t, conn, 11, 0, prepParams.Bytes())
	if !bytes.Contains(respPrep, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepare: expected TokenReturnValue (0xAC)")
	}

	rvIdx := bytes.Index(respPrep, []byte{TokenReturnValue})
	if rvIdx < 0 {
		t.Fatalf("sp_prepare: cannot find TokenReturnValue")
	}
	valOffset := rvIdx + 1 + 2 + 1 + 14 + 1 + 4 + 2 + 1
	var handle int32 = 1
	if len(respPrep) >= valOffset+4 {
		handle = int32(binary.LittleEndian.Uint32(respPrep[valOffset : valOffset+4]))
	}

	// 2. Execute via sp_execute (ProcID 12)
	var execParams bytes.Buffer
	execParams.Write(buildIntParam("@handle", false, handle))
	execParams.Write(buildIntParam("@id", false, 101))

	respExec := sendRPC(t, conn, 12, 0, execParams.Bytes())
	if !bytes.Contains(respExec, []byte{TokenColMetaData}) {
		t.Fatalf("sp_execute: expected TokenColMetaData (0x81)")
	}
	if !bytes.Contains(respExec, []byte{TokenRow}) {
		t.Fatalf("sp_execute: expected TokenRow (0xD1)")
	}
	if !bytes.Contains(respExec, []byte{TokenDoneProc}) {
		t.Fatalf("sp_execute: expected TokenDoneProc (0xFE)")
	}
}

func TestTDS_PreparedStatement_StoredProcedureFastPath(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	_ = sendSQLBatch(t, conn, "CREATE TABLE bank (id INT PRIMARY KEY, balance INT);")
	_ = sendSQLBatch(t, conn, "INSERT INTO bank (id, balance) VALUES (1, 1000);")
	_ = sendSQLBatch(t, conn, `
CREATE PROCEDURE TransferFunds
    @acc INT,
    @amount INT
AS
BEGIN
    UPDATE bank SET balance = balance + @amount WHERE id = @acc;
END;
`)

	// 1. Prepare stored procedure invocation via sp_prepare (ProcID 11)
	var prepParams bytes.Buffer
	prepParams.Write(buildIntParam("@handle", true, 0))
	prepParams.Write(buildNVarCharParam("@params", false, "@p1 INT, @p2 INT"))
	prepParams.Write(buildNVarCharParam("@stmt", false, "EXEC TransferFunds @acc=@p1, @amount=@p2;"))

	respPrep := sendRPC(t, conn, 11, 0, prepParams.Bytes())
	if !bytes.Contains(respPrep, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepare: expected TokenReturnValue (0xAC)")
	}

	rvIdx := bytes.Index(respPrep, []byte{TokenReturnValue})
	if rvIdx < 0 {
		t.Fatalf("sp_prepare: cannot find TokenReturnValue")
	}
	valOffset := rvIdx + 1 + 2 + 1 + 14 + 1 + 4 + 2 + 1
	var handle int32 = 1
	if len(respPrep) >= valOffset+4 {
		handle = int32(binary.LittleEndian.Uint32(respPrep[valOffset : valOffset+4]))
	}

	// 2. Execute via sp_execute (ProcID 12) with @p1=1, @p2=50
	var execParams bytes.Buffer
	execParams.Write(buildIntParam("@handle", false, handle))
	execParams.Write(buildIntParam("@p1", false, 1))
	execParams.Write(buildIntParam("@p2", false, 50))

	respExec := sendRPC(t, conn, 12, 0, execParams.Bytes())
	if !bytes.Contains(respExec, []byte{TokenDoneProc}) {
		t.Fatalf("sp_execute: expected TokenDoneProc (0xFE), got: %x", respExec)
	}

	// 3. Verify bank balance updated to 1050
	respQuery := sendSQLBatch(t, conn, "SELECT balance FROM bank WHERE id = 1;")
	if !bytes.Contains(respQuery, []byte{TokenRow}) {
		t.Fatalf("expected TokenRow in SELECT, got: %x", respQuery)
	}
}

func TestTDS_PlanCacheSharing(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)

	sharedCache := runtime.NewPlanCache()
	srv1 := NewServerWithCache("127.0.0.1:0", cat, eng, sharedCache)
	srv2 := NewServer("127.0.0.1:0", cat, eng)
	srv2.SetBytecodePlanCache(sharedCache)

	if srv1.BytecodePlanCache() != sharedCache {
		t.Fatalf("srv1 BytecodePlanCache does not match sharedCache")
	}
	if srv2.BytecodePlanCache() != sharedCache {
		t.Fatalf("srv2 BytecodePlanCache does not match sharedCache")
	}

	conn1 := connectClient(t, srv1)
	performHandshake(t, conn1)
	conn2 := connectClient(t, srv2)
	performHandshake(t, conn2)

	_ = sendSQLBatch(t, conn1, "CREATE TABLE products (id INT PRIMARY KEY, name VARCHAR(100));")
	_ = sendSQLBatch(t, conn1, "INSERT INTO products (id, name) VALUES (1, 'Widget');")

	stmt := "SELECT id, name FROM products WHERE id = @id;"

	// 1. Prepare on srv1
	var prepParams1 bytes.Buffer
	prepParams1.Write(buildIntParam("@handle", true, 0))
	prepParams1.Write(buildNVarCharParam("@params", false, "@id INT"))
	prepParams1.Write(buildNVarCharParam("@stmt", false, stmt))
	resp1 := sendRPC(t, conn1, 11, 0, prepParams1.Bytes())
	if !bytes.Contains(resp1, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepare srv1: expected TokenReturnValue")
	}

	// 2. Prepare identical query on srv2
	var prepParams2 bytes.Buffer
	prepParams2.Write(buildIntParam("@handle", true, 0))
	prepParams2.Write(buildNVarCharParam("@params", false, "@id INT"))
	prepParams2.Write(buildNVarCharParam("@stmt", false, stmt))
	resp2 := sendRPC(t, conn2, 11, 0, prepParams2.Bytes())
	if !bytes.Contains(resp2, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepare srv2: expected TokenReturnValue")
	}

	// Verify that shared PlanCache contains the compiled script
	cachedProg, err := sharedCache.GetOrCompile(stmt)
	if err != nil {
		t.Fatalf("sharedCache.GetOrCompile failed: %v", err)
	}
	if cachedProg == nil {
		t.Fatalf("expected non-nil cached program in shared plan cache")
	}
}

func TestTDS_InferColumnInfos_DateTime(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)

	mockRes := &engine.QueryResult{
		Columns: []string{"id", "name", "create_date", "modify_date"},
		Rows: []map[string]any{
			{
				"id":          1,
				"name":        "Test",
				"create_date": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
				"modify_date": "2026-01-01T00:00:00Z",
			},
		},
	}

	cols := srv.inferColumnInfos(mockRes)
	if len(cols) != 4 {
		t.Fatalf("expected 4 cols, got %d", len(cols))
	}
	if cols[2].Type != TypeDateTimeN || cols[2].Size != 8 {
		t.Fatalf("expected col create_date to be TypeDateTimeN with size 8, got type 0x%X size %d", cols[2].Type, cols[2].Size)
	}
	if cols[3].Type != TypeDateTimeN || cols[3].Size != 8 {
		t.Fatalf("expected col modify_date to be TypeDateTimeN with size 8, got type 0x%X size %d", cols[3].Type, cols[3].Size)
	}
}

func TestTDS_InferColumnInfos_OffsetColumnNameWithNonDateString(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)

	mockRes := &engine.QueryResult{
		Columns: []string{"offset_val"},
		Rows: []map[string]any{
			{"offset_val": "-- comment"},
			{"offset_val": "O'Reilly"},
		},
	}

	cols := srv.inferColumnInfos(mockRes)
	if len(cols) != 1 {
		t.Fatalf("expected 1 col, got %d", len(cols))
	}
	if cols[0].Type == TypeDateTimeOffsetN || cols[0].Type == TypeDateTimeN {
		t.Fatalf("expected string type for non-date offset_val, got 0x%02X", cols[0].Type)
	}
}

func TestTDS_EncodeDateTime_9999(t *testing.T) {
	t9999 := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	days, ticks := encodeDateTime(t9999)
	// Days from 1900-01-01 to 9999-12-31 is 2958463.
	if days != 2958463 {
		t.Fatalf("expected days=2958463 for 9999-12-31, got %d (ticks=%d)", days, ticks)
	}
	if ticks != 25919700 {
		t.Fatalf("expected ticks=25919700 for 23:59:59, got %d", ticks)
	}
}

func TestTDS_InferColumnInfos_MixedIntAndDecimalString(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)

	mockRes := &engine.QueryResult{
		Columns: []string{"sum_val"},
		Rows: []map[string]any{
			{"sum_val": int64(0)},
			{"sum_val": "-100000000000000000000"},
			{"sum_val": "-1999.98"},
		},
	}

	cols := srv.inferColumnInfos(mockRes)
	if len(cols) != 1 {
		t.Fatalf("expected 1 col, got %d", len(cols))
	}
	if cols[0].Type == TypeIntN {
		t.Fatalf("expected sum_val not to be narrowed to TypeIntN when later rows contain decimal/overflow values")
	}
}

func TestTDS_AttentionQueryCancellation(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)

	performHandshake(t, conn)

	// Create a procedure with an infinite loop to cancel
	createProcSQL := `CREATE PROCEDURE SpinCancel AS BEGIN DECLARE @c INT; SET @c = 0; WHILE 1=1 BEGIN SET @c = @c + 1; END; END;`
	payload := sendSQLBatch(t, conn, createProcSQL)
	if !bytes.Contains(payload, []byte{TokenDone}) {
		t.Fatalf("failed to create SpinCancel procedure")
	}

	// 1. Send EXEC SpinCancel;
	execSQL := "EXEC SpinCancel;"
	u16SQL := EncodeUTF16LE(execSQL)
	if err := WritePacket(conn, PacketSQLBatch, 1, u16SQL); err != nil {
		t.Fatalf("failed to write SQLBatch packet: %v", err)
	}

	// Wait briefly so the VM is executing inside the WHILE loop
	time.Sleep(30 * time.Millisecond)

	// 2. Send Attention packet (Type 0x06)
	if err := WritePacket(conn, PacketAttention, 1, nil); err != nil {
		t.Fatalf("failed to write Attention packet: %v", err)
	}

	// 3. Read Attention response
	attnResp, err := ReadPacket(conn)
	if err != nil {
		t.Fatalf("failed to read Attention response: %v", err)
	}
	if attnResp.Type != PacketTabular {
		t.Fatalf("expected PacketTabular (0x04) in attention response, got 0x%02X", attnResp.Type)
	}
	if len(attnResp.Payload) < 3 || attnResp.Payload[0] != TokenDone {
		t.Fatalf("expected TokenDone (0xFD) as first token in attention response, got %x", attnResp.Payload)
	}
	// Check status has DoneAttn (0x0020) bit set
	status := binary.LittleEndian.Uint16(attnResp.Payload[1:3])
	if status&DoneAttn == 0 {
		t.Fatalf("expected DoneAttn flag (0x0020) in token status, got status 0x%04X", status)
	}

	// 4. Verify connection remains functional for subsequent queries
	okPayload := sendSQLBatch(t, conn, "SELECT 123 AS num;")
	if !bytes.Contains(okPayload, []byte{TokenRow}) {
		t.Fatalf("subsequent query failed after attention packet; response: %x", okPayload)
	}
}

func TestTDS_NBCRowEmission(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Query returning NULL column values
	payload := sendSQLBatch(t, conn, "SELECT 100 AS id, NULL AS note;")

	// Must contain TokenNBCRow (0xD2)
	if !bytes.Contains(payload, []byte{TokenNBCRow}) {
		t.Fatalf("expected TokenNBCRow (0xD2) in response with NULLs, got: %x", payload)
	}

	// Must NOT contain TokenRow (0xD1)
	if bytes.Contains(payload, []byte{TokenRow}) {
		t.Fatalf("expected TokenRow (0xD1) to NOT be present when NULLs are compressed via NBCROW")
	}

	// Query returning NO NULL column values
	noNullPayload := sendSQLBatch(t, conn, "SELECT 200 AS id, 'complete' AS note;")

	// Must contain TokenRow (0xD1)
	if !bytes.Contains(noNullPayload, []byte{TokenRow}) {
		t.Fatalf("expected TokenRow (0xD1) in response without NULLs, got: %x", noNullPayload)
	}
}

func TestTDS_GracefulCloseWithActiveConnections(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)

	srv := NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		t.Fatalf("Failed to start server: %v", err)
	}

	addr := srv.Addr().String()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer conn.Close()

	// Keep connection idle without closing from client side.
	// Server.Close() must terminate cleanly within a short duration.
	start := time.Now()
	if err := srv.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	dur := time.Since(start)
	if dur > 1500*time.Millisecond {
		t.Fatalf("Server.Close took too long: %v (expected < 1.5s)", dur)
	}
}

func TestTDS_TolerantUseDatabase(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Send USE [TestAnalyticsDB]
	payload := sendSQLBatch(t, conn, "USE [TestAnalyticsDB];")

	// Verify TokenEnvChange (0xE3) is present in response
	if !bytes.Contains(payload, []byte{TokenEnvChange}) {
		t.Fatalf("expected TokenEnvChange (0xE3) in response to USE [TestAnalyticsDB], got: %x", payload)
	}

	// Verify database change payload contains TestAnalyticsDB
	utf16DB := EncodeUTF16LE("TestAnalyticsDB")
	if !bytes.Contains(payload, utf16DB) {
		t.Fatalf("expected UTF-16LE TestAnalyticsDB in ENVCHANGE token payload")
	}

	// Verify subsequent SELECT DB_NAME() returns the switched database context
	dbPayload := sendSQLBatch(t, conn, "SELECT DB_NAME() AS db;")
	if !bytes.Contains(dbPayload, utf16DB) {
		t.Fatalf("expected SELECT DB_NAME() to return TestAnalyticsDB")
	}
}

func TestTDS_UseDatabase_MultiStatementBatch_EnvChange(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Send multi-statement batch: USE [MultiBatchDB]; SELECT DB_NAME() AS curr_db;
	payload := sendSQLBatch(t, conn, "USE [MultiBatchDB]; SELECT DB_NAME() AS curr_db;")

	// Verify TokenEnvChange (0xE3) is present in the response stream
	if !bytes.Contains(payload, []byte{TokenEnvChange}) {
		t.Fatalf("expected TokenEnvChange (0xE3) in response to multi-statement USE batch, got: %x", payload)
	}

	// Verify database change payload contains MultiBatchDB
	utf16DB := EncodeUTF16LE("MultiBatchDB")
	if !bytes.Contains(payload, utf16DB) {
		t.Fatalf("expected UTF-16LE MultiBatchDB in ENVCHANGE token payload")
	}
}

func TestTDS_UseDatabase_ViaRPCExecuteSQL_EnvChange(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Execute USE via sp_executesql (ProcID 10)
	var execSqlParams bytes.Buffer
	execSqlParams.Write(buildNVarCharParam("@stmt", false, "USE [RpcDb];"))

	payload := sendRPC(t, conn, 10, 0, execSqlParams.Bytes())

	// Verify TokenEnvChange (0xE3) is present in RPC response
	if !bytes.Contains(payload, []byte{TokenEnvChange}) {
		t.Fatalf("expected TokenEnvChange (0xE3) in response to sp_executesql USE, got: %x", payload)
	}

	utf16DB := EncodeUTF16LE("RpcDb")
	if !bytes.Contains(payload, utf16DB) {
		t.Fatalf("expected UTF-16LE RpcDb in ENVCHANGE token payload")
	}
}

func TestTDS_BatchError_DoneTokenGuaranteed(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Send multi-statement batch where statement 1 succeeds and statement 2 fails
	payload := sendSQLBatch(t, conn, "SELECT 100 AS num; SELECT * FROM non_existent_table_9999;")

	// Verify ERROR token (0xAA) is present
	if !bytes.Contains(payload, []byte{TokenError}) {
		t.Fatalf("expected TokenError (0xAA) in response, got: %x", payload)
	}

	// Verify DONE token (0xFD) is present with DoneError (0x02) flag
	if !bytes.Contains(payload, []byte{TokenDone}) {
		t.Fatalf("expected TokenDone (0xFD) in response, got: %x", payload)
	}

	// In TDS [MS-TDS], the DONE token has structure:
	// Byte 0: TokenDone (0xFD)
	// Bytes 1..2: Status (uint16 LittleEndian). Must have DoneError (0x02) bit set!
	idx := bytes.Index(payload, []byte{TokenDone})
	if idx == -1 || idx+3 > len(payload) {
		t.Fatalf("truncated DONE token at index %d, payload len=%d", idx, len(payload))
	}
	status := binary.LittleEndian.Uint16(payload[idx+1 : idx+3])
	if status&DoneError == 0 {
		t.Fatalf("expected DoneError (0x02) flag set in DONE token status, got status=0x%04x", status)
	}
}

func TestTDS_PanicRecovery_DoneErrorToken(t *testing.T) {
	srv := setupTestServer(t)

	// Register a UDF that deliberately panics
	proc.RegisterScalarFunction("tds_panic_test", func(args []storage.Value) storage.Value {
		panic("deliberate catastrophic TDS query panic")
	})

	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Execute the panicking query
	payload := sendSQLBatch(t, conn, "SELECT tds_panic_test();")

	// Must contain ERROR token (0xAA)
	if !bytes.Contains(payload, []byte{TokenError}) {
		t.Fatalf("expected TokenError (0xAA) in response to panicking query, got: %x", payload)
	}

	// Must contain DONE token (0xFD)
	if !bytes.Contains(payload, []byte{TokenDone}) {
		t.Fatalf("expected TokenDone (0xFD) in response to panicking query, got: %x", payload)
	}

	// Verify DoneError (0x02) flag in DONE token
	idx := bytes.Index(payload, []byte{TokenDone})
	if idx == -1 || idx+3 > len(payload) {
		t.Fatalf("truncated DONE token at index %d", idx)
	}
	status := binary.LittleEndian.Uint16(payload[idx+1 : idx+3])
	if status&DoneError == 0 {
		t.Fatalf("expected DoneError (0x02) flag set in DONE token, got status=0x%04x", status)
	}

	// Connection must remain alive and responsive for subsequent queries
	resAfter := sendSQLBatch(t, conn, "SELECT 42 AS val;")
	if !bytes.Contains(resAfter, []byte{TokenDone}) || !bytes.Contains(resAfter, EncodeUTF16LE("val")) {
		t.Fatalf("expected successful subsequent query after recovered panic, got: %x", resAfter)
	}
}

func BenchmarkTDS_BuildBoundSQL(b *testing.B) {
	srv := &Server{}
	query := "SELECT id, name, balance FROM accounts WHERE id = @p1 AND branch_id = @p2 AND status = @p3;"
	paramsDecl := "@p1 INT, @p2 INT, @p3 VARCHAR(20)"
	params := []RPCParam{
		{Name: "@p1", Value: 1001},
		{Name: "@p2", Value: 42},
		{Name: "@p3", Value: "ACTIVE"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bound := srv.buildBoundSQL(query, paramsDecl, params)
		if len(bound) == 0 {
			b.Fatal("empty bound SQL")
		}
	}
}

func BenchmarkTDS_ExecuteSQL_FastPath(b *testing.B) {
	srv := setupTestServer(b)
	conn := connectClient(b, srv)
	performHandshake(b, conn)

	_ = sendSQLBatch(b, conn, `CREATE TABLE bench_items (id INT PRIMARY KEY, name VARCHAR(50), price INT);`)
	_ = sendSQLBatch(b, conn, `INSERT INTO bench_items (id, name, price) VALUES (1, 'Widget', 100);`)

	stmtSQL := "SELECT id, name, price FROM bench_items WHERE id = @p1;"
	var execParams bytes.Buffer
	execParams.Write(buildNVarCharParam("@stmt", false, stmtSQL))
	execParams.Write(buildNVarCharParam("@params", false, "@p1 INT"))
	execParams.Write(buildIntParam("@p1", false, 1))
	payload := execParams.Bytes()

	// Pre-warm single execution to populate plan cache and WireColMeta
	_ = sendRPC(b, conn, 10, 0, payload)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp := sendRPC(b, conn, 10, 0, payload)
		if len(resp) == 0 {
			b.Fatal("empty response")
		}
	}
}

func BenchmarkTDS_ExecuteSQL_FallbackStringSubstitution(b *testing.B) {
	srv := setupTestServer(b)
	conn := connectClient(b, srv)
	performHandshake(b, conn)

	_ = sendSQLBatch(b, conn, `CREATE TABLE bench_items_fallback (id INT PRIMARY KEY, name VARCHAR(50), price INT);`)
	_ = sendSQLBatch(b, conn, `INSERT INTO bench_items_fallback (id, name, price) VALUES (1, 'Widget', 100);`)

	stmtSQL := "SELECT id, name, price FROM bench_items_fallback WHERE id = @p1;"
	paramsDecl := "@p1 INT"
	params := []RPCParam{
		{Name: "@p1", Value: 1},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		boundSQL := srv.buildBoundSQL(stmtSQL, paramsDecl, params)
		resp := sendSQLBatch(b, conn, boundSQL)
		if len(resp) == 0 {
			b.Fatal("empty response")
		}
	}
}

func parseHandleFromTokenReturnValue(resp []byte) int32 {
	rvIdx := bytes.Index(resp, []byte{TokenReturnValue})
	if rvIdx < 0 {
		return 0
	}
	valOffset := rvIdx + 1 + 2 + 1 + 14 + 1 + 4 + 2 + 1
	if len(resp) >= valOffset+4 {
		return int32(binary.LittleEndian.Uint32(resp[valOffset : valOffset+4]))
	}
	return 0
}

func TestTDS_REV_WIRE_001_RPCExecuteSQL_NonStandardParamDecl(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	_ = sendSQLBatch(t, conn, "CREATE TABLE rpc_test_001 (id INT PRIMARY KEY, title VARCHAR(100));")
	_ = sendSQLBatch(t, conn, "INSERT INTO rpc_test_001 (id, title) VALUES (1, 'Book'), (2, 'Pen');")

	// REV-WIRE-001: sp_executesql (ProcID 10) with @statement and @parameters (non-@params),
	// followed by an unnamed parameter (which should bind to @P1 declared in @parameters).
	var execSqlParams bytes.Buffer
	execSqlParams.Write(buildNVarCharParam("@statement", false, "SELECT title FROM rpc_test_001 WHERE id = @P1;"))
	execSqlParams.Write(buildNVarCharParam("@parameters", false, "@P1 INT"))
	execSqlParams.Write(buildIntParam("", false, 1))

	respExecSql := sendRPC(t, conn, 10, 0, execSqlParams.Bytes())
	if !bytes.Contains(respExecSql, []byte{TokenRow}) || !bytes.Contains(respExecSql, EncodeUTF16LE("Book")) {
		t.Fatalf("REV-WIRE-001: sp_executesql with @parameters failed to bind unnamed parameter to @P1")
	}
}

func TestTDS_REV_WIRE_002_RPCPrepare_2Params_ParamsDeclClean(t *testing.T) {
	srv := NewServer("127.0.0.1:0", nil, nil)
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()
	go func() {
		buf := make([]byte, 1024)
		for {
			if _, err := clientConn.Read(buf); err != nil {
				return
			}
		}
	}()

	sess := &ConnectionSession{
		prepared: NewTdsPreparedStatementCache(10),
	}
	rpc := &parsedRPC{
		ProcID: 11, // sp_prepare
		Params: []RPCParam{
			{Name: "@handle", IsOutput: true, Value: int32(0)}, // output handle
			{Name: "@stmt", Value: "SELECT 1;"},
		},
	}
	srv.handleRPCPrepare(serverConn, rpc, sess)
	prep, ok := sess.prepared.Get(1)
	if !ok {
		t.Fatalf("REV-WIRE-002: expected prepared statement to be stored")
	}
	if prep.Params != "" {
		t.Fatalf("REV-WIRE-002: expected prep.Params to be empty for 2-parameter sp_prepare, got %q", prep.Params)
	}
}

func TestTDS_REV_WIRE_003_MatchVersionQuery_NoMultiColHijacking(t *testing.T) {
	query := "SELECT SERVERPROPERTY('ProductVersion') AS pv, SERVERPROPERTY('VersionText') AS vt"
	cols, _, ok := matchVersionQuery(query)
	// matchVersionQuery should not hijack arbitrary multi-column queries returning 4 hardcoded columns.
	if ok && len(cols) == 4 {
		t.Fatalf("REV-WIRE-003: matchVersionQuery hijacked 2-column query and returned 4 hardcoded columns: %v", cols)
	}
}

func TestTDS_REV_WIRE_005_RPC_UnsupportedProcID_ReturnsErrorToken(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// REV-WIRE-005: Unsupported numeric ProcID (e.g. 99) with empty ProcName should return TokenError (Msg 2812)
	respUnsupported := sendRPC(t, conn, 99, 0, nil)
	if !bytes.Contains(respUnsupported, []byte{TokenError}) {
		t.Fatalf("REV-WIRE-005: unsupported ProcID 99: expected TokenError (0xAA)")
	}
}

func TestTDS_FastPathPing(t *testing.T) {
	// 1. Helper unit tests
	if !isTdsSelectOne("SELECT 1") {
		t.Errorf("expected isTdsSelectOne('SELECT 1') to be true")
	}
	if !isTdsSelectOne("SELECT 1;") {
		t.Errorf("expected isTdsSelectOne('SELECT 1;') to be true")
	}
	if !isTdsSelectOne("  select   1  ; ") {
		t.Errorf("expected isTdsSelectOne('  select   1  ; ') to be true")
	}
	if isTdsSelectOne("SELECT 1 AS val") {
		t.Errorf("expected isTdsSelectOne('SELECT 1 AS val') to be false")
	}
	if isTdsSelectOne("SELECT 10") {
		t.Errorf("expected isTdsSelectOne('SELECT 10') to be false")
	}

	// 2. Integration test via SQLBatch
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	payload := sendSQLBatch(t, conn, "SELECT 1;")
	if !bytes.Contains(payload, []byte{TokenColMetaData}) {
		t.Fatalf("expected TokenColMetaData (0x81) in SELECT 1 response")
	}
	if !bytes.Contains(payload, []byte{TokenRow}) {
		t.Fatalf("expected TokenRow (0xD1) in SELECT 1 response")
	}
	if !bytes.Contains(payload, []byte{TokenDone}) {
		t.Fatalf("expected TokenDone (0xFD) in SELECT 1 response")
	}

	// 3. Integration test via sp_executesql RPC
	var rpcParams bytes.Buffer
	rpcParams.Write(buildNVarCharParam("@stmt", false, "SELECT 1;"))
	rpcPayload := sendRPC(t, conn, 10, 0, rpcParams.Bytes())
	if !bytes.Contains(rpcPayload, []byte{TokenColMetaData}) {
		t.Fatalf("expected TokenColMetaData (0x81) in RPC SELECT 1 response")
	}
	if !bytes.Contains(rpcPayload, []byte{TokenRow}) {
		t.Fatalf("expected TokenRow (0xD1) in RPC SELECT 1 response")
	}
	if !bytes.Contains(rpcPayload, []byte{TokenDoneInProc}) {
		t.Fatalf("expected TokenDoneInProc (0xFF) in RPC SELECT 1 response")
	}
	if !bytes.Contains(rpcPayload, []byte{TokenDoneProc}) {
		t.Fatalf("expected TokenDoneProc (0xFE) in RPC SELECT 1 response")
	}
}

func TestTDS_SSMS_EnvironmentBatch(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	ssmsBatch := `DECLARE @edition sysname;
SET @edition = cast(SERVERPROPERTY(N'EDITION') as sysname);
SELECT case when @edition = N'SQL Azure' then 2 else 1 end as 'DatabaseEngineType',
@edition AS Edition,
CONVERT(bigint, SERVERPROPERTY(N'EditionID')) AS EditionID,
SERVERPROPERTY('EngineEdition') AS DatabaseEngineEdition,
SERVERPROPERTY('ProductVersion') AS ProductVersion,
@@MICROSOFTVERSION AS MicrosoftVersion,
case when serverproperty('EngineEdition') = 12 then 1 when serverproperty('EngineEdition') = 11 and @@version like 'Microsoft Azure SQL Data Warehouse%' then 1 else 0 end as IsFabricServer,
convert(sysname, SERVERPROPERTY(N'Collation')) AS Collation;
select host_platform from sys.dm_os_host_info
if @edition = N'SQL Azure'
  select 'TCP' as ConnectionProtocol
else
  exec ('select CONVERT(nvarchar(40),CONNECTIONPROPERTY(''net_transport'')) as ConnectionProtocol')`

	payload := sendSQLBatch(t, conn, ssmsBatch)

	// Verify column names appear in UTF-16LE in the payload for all 3 result sets
	if !bytes.Contains(payload, EncodeUTF16LE("DatabaseEngineType")) {
		t.Fatalf("expected 'DatabaseEngineType' column in result set 1")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("Edition")) {
		t.Fatalf("expected 'Edition' column in result set 1")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("Developer Edition (64-bit)")) {
		t.Fatalf("expected Developer Edition value in result set 1")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("host_platform")) {
		t.Fatalf("expected 'host_platform' column in result set 2")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("Windows")) {
		t.Fatalf("Invariant 11 violation: expected 'Windows' host_platform in result set 2")
	}
	if bytes.Contains(payload, EncodeUTF16LE("macOS")) || bytes.Contains(payload, EncodeUTF16LE("Darwin")) || bytes.Contains(payload, EncodeUTF16LE("Linux")) {
		t.Fatalf("Invariant 11 violation: host_platform must NEVER return macOS, Darwin, or Linux in TDS environment batch")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("ConnectionProtocol")) {
		t.Fatalf("expected 'ConnectionProtocol' column in result set 3")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("TCP")) {
		t.Fatalf("expected 'TCP' ConnectionProtocol in result set 3")
	}

	// Also verify standalone probes
	queryDbEngine := "SELECT SERVERPROPERTY('DatabaseEngineType') AS DatabaseEngineType;"
	respEngine := sendSQLBatch(t, conn, queryDbEngine)
	if !bytes.Contains(respEngine, EncodeUTF16LE("DatabaseEngineType")) {
		t.Fatalf("expected 'DatabaseEngineType' column in standalone query")
	}

	queryMsVer := "SELECT @@MICROSOFTVERSION AS MicrosoftVersion;"
	respMsVer := sendSQLBatch(t, conn, queryMsVer)
	if !bytes.Contains(respMsVer, EncodeUTF16LE("MicrosoftVersion")) {
		t.Fatalf("expected 'MicrosoftVersion' column in @@MICROSOFTVERSION query")
	}
}

func TestTDS_SSMS_ServerInitBatch(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	smoServerInitBatch := `create table #SVer(ID int,  Name  sysname, Internal_Value int, Value nvarchar(512))
          insert #SVer exec master.dbo.xp_msver
          insert #SVer select t.*
          from sys.dm_os_host_info
          CROSS APPLY (
          VALUES
          (1001, 'host_platform', 0, host_platform),
          (1002, 'host_distribution', 0, host_distribution),
          (1003, 'host_release', 0, host_release),
          (1004, 'host_service_pack_level', 0, host_service_pack_level),
          (1005, 'host_sku', host_sku, ''),
          (1006, 'HardwareGeneration', '', ''),
          (1007, 'ServiceTier', '', ''),
          (1008, 'ReservedStorageSizeMB', '0', '0'),
          (1009, 'UsedStorageSizeMB', '0', '0')
          ) t(id, [name], internal_value, [value])

SELECT
CAST(
        serverproperty(N'Servername')
       AS sysname) AS [Server_Name],
'Server[@Name=' + quotename(CAST(
        serverproperty(N'Servername')
       AS sysname),'''') + ']' AS [Server_Urn],
CAST(null AS int) AS [Server_ServerType],
CAST(0x0001 AS int) AS [Server_Status],
0 AS [Server_IsContainedAuthentication],
(@@microsoftversion / 0x1000000) & 0xff AS [VersionMajor],
(@@microsoftversion / 0x10000) & 0xff AS [VersionMinor],
@@microsoftversion & 0xffff AS [BuildNumber],
CAST(SERVERPROPERTY('IsSingleUser') AS bit) AS [IsSingleUser],
CAST(SERVERPROPERTY(N'Edition') AS sysname) AS [Edition],
CAST(SERVERPROPERTY('EngineEdition') AS int) AS [EngineEdition],
CAST(ISNULL(SERVERPROPERTY(N'IsXTPSupported'), 0) AS bit) AS [IsXTPSupported],
SERVERPROPERTY(N'ProductVersion') AS [VersionString],
( select Value from #SVer where Name =N'host_platform') AS [HostPlatform],
CAST(FULLTEXTSERVICEPROPERTY('IsFullTextInstalled') AS bit) AS [IsFullTextInstalled]
ORDER BY
[Server_Name] ASC

        drop table #SVer`

	payload := sendSQLBatch(t, conn, smoServerInitBatch)

	if !bytes.Contains(payload, EncodeUTF16LE("Server_Name")) {
		t.Fatalf("expected 'Server_Name' column in SMO server init response")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("Server_Urn")) {
		t.Fatalf("expected 'Server_Urn' column in SMO server init response")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("HostPlatform")) {
		t.Fatalf("expected 'HostPlatform' column in SMO server init response")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("Windows")) {
		t.Fatalf("expected 'Windows' HostPlatform value in SMO server init response")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("MSSQLSERVER")) {
		t.Fatalf("expected 'MSSQLSERVER' value in SMO server init response")
	}
}

func TestTDS_SSMS_HostPlatformBatch(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	smoHostPlatformBatch := `create table #SVer(ID int,  Name  sysname, Internal_Value int, Value nvarchar(512))
          insert #SVer exec master.dbo.xp_msver
          insert #SVer select t.*
          from sys.dm_os_host_info
          CROSS APPLY (
          VALUES
          (1001, 'host_platform', 0, host_platform)
          ) t(id, [name], internal_value, [value])

SELECT
( select Value from #SVer where Name =N'host_platform') AS [HostPlatform]

        drop table #SVer`

	payload := sendSQLBatch(t, conn, smoHostPlatformBatch)

	if !bytes.Contains(payload, EncodeUTF16LE("HostPlatform")) {
		t.Fatalf("expected 'HostPlatform' column in SMO host platform response")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("Windows")) {
		t.Fatalf("expected 'Windows' HostPlatform value in SMO host platform response")
	}
}

func TestTDS_ADS_ProcessorsBatch(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	adsProcessorsBatch := `create table #SVer(ID int,  Name  sysname, Internal_Value int, Value nvarchar(512))
          insert #SVer exec master.dbo.xp_msver
          insert #SVer select t.*
          from sys.dm_os_host_info
          CROSS APPLY (
          VALUES
          (1001, 'host_platform', 0, host_platform),
          (1002, 'host_distribution', 0, host_distribution),
          (1003, 'host_release', 0, host_release),
          (1004, 'host_service_pack_level', 0, host_service_pack_level),
          (1005, 'host_sku', host_sku, ''),
          (1006, 'HardwareGeneration', '', ''),
          (1007, 'ServiceTier', '', ''),
          (1008, 'ReservedStorageSizeMB', '0', '0'),
          (1009, 'UsedStorageSizeMB', '0', '0')
          ) t(id, [name], internal_value, [value])

          -- Managed Instance-specific properties
          if (SERVERPROPERTY('EngineEdition') = 8)
          begin
          DECLARE @gen4memoryPerCoreMB float = 7168.0
          end

SELECT
(select Internal_Value from #SVer where Name = N'ProcessorCount') AS [Processors]

        drop table #SVer`

	payload := sendSQLBatch(t, conn, adsProcessorsBatch)

	if !bytes.Contains(payload, EncodeUTF16LE("Processors")) {
		t.Fatalf("expected 'Processors' column in ADS processors response, got %v", payload)
	}
	if bytes.Contains(payload, EncodeUTF16LE("HostPlatform")) {
		t.Fatalf("did not expect 'HostPlatform' column in ADS processors response")
	}
}

func TestTDS_SSMS_DacStoreEngineInfo(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	query := `SELECT
CAST(SERVERPROPERTY('EngineEdition') AS int) AS [EngineEdition],
CAST(0 AS bit) AS [IsFabricServer]`

	payload := sendSQLBatch(t, conn, query)

	if !bytes.Contains(payload, EncodeUTF16LE("EngineEdition")) {
		t.Fatalf("expected 'EngineEdition' column")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("IsFabricServer")) {
		t.Fatalf("expected 'IsFabricServer' column")
	}

	// Verify that EngineEdition was inferred as TypeIntN with size 4 (0x04)
	colMetaIdx := bytes.Index(payload, []byte{TokenColMetaData})
	if colMetaIdx == -1 {
		t.Fatalf("missing TokenColMetaData in response")
	}
	metaPayload := payload[colMetaIdx:]
	// TypeIntN is 0x26 (38). Check that 0x26, 0x04 exists for TypeIntN length 4
	if !bytes.Contains(metaPayload, []byte{TypeIntN, 4}) {
		t.Fatalf("expected TypeIntN with size 4 for EngineEdition, got different metadata")
	}
}

func TestTDS_SSMS_HasDbAccess(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	query := `SELECT has_dbaccess('msdb') AS has_access;`
	payload := sendSQLBatch(t, conn, query)

	if !bytes.Contains(payload, EncodeUTF16LE("has_access")) {
		t.Fatalf("expected 'has_access' column in response")
	}

	// Verify that has_access is TypeIntN with size 4
	colMetaIdx := bytes.Index(payload, []byte{TokenColMetaData})
	if colMetaIdx == -1 {
		t.Fatalf("missing TokenColMetaData in response")
	}
	if !bytes.Contains(payload[colMetaIdx:], []byte{TypeIntN, 4}) {
		t.Fatalf("expected TypeIntN with size 4 for has_dbaccess")
	}
}

func TestTDS_SSMS_SecurityBuiltins(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	query := `SELECT IS_SRVROLEMEMBER('sysadmin') AS is_admin, HAS_PERMS_BY_NAME(null, null, 'VIEW SERVER STATE') AS can_view, ORIGINAL_LOGIN() AS orig_user;`
	payload := sendSQLBatch(t, conn, query)

	if !bytes.Contains(payload, EncodeUTF16LE("is_admin")) || !bytes.Contains(payload, EncodeUTF16LE("can_view")) || !bytes.Contains(payload, EncodeUTF16LE("orig_user")) {
		t.Fatalf("expected columns in response: %s", string(payload))
	}
}

func TestTDS_SSMS_DmfPolicyStore(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// SSMS PolicyStore.get_Enabled() query
	query := `SELECT current_value FROM msdb.dbo.syspolicy_configuration WHERE name = 'Enabled';`
	payload := sendSQLBatch(t, conn, query)

	if !bytes.Contains(payload, EncodeUTF16LE("current_value")) {
		t.Fatalf("expected 'current_value' column in response")
	}

	// Verify that current_value for Enabled is TypeBitN with size 1
	colMetaIdx := bytes.Index(payload, []byte{TokenColMetaData})
	if colMetaIdx == -1 {
		t.Fatalf("missing TokenColMetaData in response")
	}
	if !bytes.Contains(payload[colMetaIdx:], []byte{TypeBitN, 1}) {
		t.Fatalf("expected TypeBitN with size 1 for Enabled boolean")
	}
}

func TestTDS_ALL_HEADERS_Validation_AuditFull008(t *testing.T) {
	// 1. Valid ALL_HEADERS with Transaction Descriptor (Type 2, TotalLength = 22, HeaderLength = 18)
	validHdr := make([]byte, 22)
	binary.LittleEndian.PutUint32(validHdr[0:4], 22) // TotalLength
	binary.LittleEndian.PutUint32(validHdr[4:8], 18) // HeaderLength
	binary.LittleEndian.PutUint16(validHdr[8:10], 2) // HeaderType: Transaction Descriptor
	copy(validHdr[10:], []byte("123456789012"))      // Data

	sqlQuery := "SELECT 42;"
	payloadWithHdr := append(validHdr, EncodeUTF16LE(sqlQuery)...)

	totalLen, ok := parseAllHeaders(payloadWithHdr)
	if !ok || totalLen != 22 {
		t.Fatalf("expected valid ALL_HEADERS with len 22, got (%d, %v)", totalLen, ok)
	}

	extracted := extractSQLBatchQuery(payloadWithHdr)
	if extracted != sqlQuery {
		t.Fatalf("expected extracted query %q, got %q", sqlQuery, extracted)
	}

	// 2. AUDIT-FULL-008 Collision Case: Large RPC (e.g. 800KB) with ProcID 10 (sp_executesql)
	// Byte sequence: 0xFFFF (NameLen), 0x000A (ProcID 10)
	// uint32(LittleEndian) = 0x000AFFFF = 720,895 bytes
	largeRPC := make([]byte, 800000)
	binary.LittleEndian.PutUint16(largeRPC[0:2], 0xFFFF) // NameLen = 0xFFFF (ProcID follows)
	binary.LittleEndian.PutUint16(largeRPC[2:4], 0x000A) // ProcID = 10 (sp_executesql)
	binary.LittleEndian.PutUint16(largeRPC[4:6], 0x0000) // OptionFlags = 0
	// Bytes 8:10 are not 1, 2, or 3
	binary.LittleEndian.PutUint16(largeRPC[8:10], 0xCAFE)

	// parseAllHeaders MUST return false!
	_, ok = parseAllHeaders(largeRPC)
	if ok {
		t.Fatalf("AUDIT-FULL-008: parseAllHeaders falsely identified ProcID 0x000AFFFF as ALL_HEADERS!")
	}

	// parseRPCRequest MUST successfully parse ProcID == 10 and not seek forward 720KB
	rpc, err := parseRPCRequest(largeRPC[:6])
	if err != nil {
		t.Fatalf("parseRPCRequest failed on large RPC header: %v", err)
	}
	if rpc.ProcID != 10 {
		t.Fatalf("expected ProcID 10, got %d", rpc.ProcID)
	}
}

func TestTDS_SSMS_ServerPropertiesBatch(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	query := `declare @HkeyLocal nvarchar(18)
        declare @ServicesRegPath nvarchar(34)
        declare @SmoAuditLevel int
        exec master.dbo.xp_instance_regread @HkeyLocal, @InstanceRegPath, N'AuditLevel', @SmoAuditLevel OUTPUT

SELECT
@SmoAuditLevel AS [AuditLevel],
ISNULL(@NumErrorLogs, -1) AS [NumberOfLogFiles],
(case when @SmoLoginMode < 3 then @SmoLoginMode else 9 end) AS [LoginMode],
ISNULL(@SmoMailProfile,N'') AS [MailProfile],
@BackupDirectory AS [BackupDirectory],
@SmoPerfMonMode AS [PerfMonMode],
ISNULL(@InstallSqlDataDir,N'') AS [InstallDataDirectory],
CAST(@@SERVICENAME AS sysname) AS [ServiceName],
@ErrorLogPath AS [ErrorLogPath],
@SmoRoot AS [RootDirectory],
CAST(case when 'a' <> 'A' then 1 else 0 end AS bit) AS [IsCaseSensitive],
CAST(ISNULL(SERVERPROPERTY(N'IsLocalDB'), 0) AS bit) AS [IsLocalDB],
@@MAX_PRECISION AS [MaxPrecision],
CAST(FULLTEXTSERVICEPROPERTY('IsFullTextInstalled') AS bit) AS [IsFullTextInstalled],
SERVERPROPERTY(N'ProductVersion') AS [VersionString],
CAST(SERVERPROPERTY(N'Edition') AS sysname) AS [Edition],
CAST(SERVERPROPERTY(N'ProductLevel') AS sysname) AS [ProductLevel],
CAST(ISNULL(SERVERPROPERTY(N'ProductUpdateLevel'), N'') AS sysname) AS [ProductUpdateLevel],
CAST(SERVERPROPERTY('IsSingleUser') AS bit) AS [IsSingleUser],
CAST(SERVERPROPERTY('EngineEdition') AS int) AS [EngineEdition],
CAST(ISNULL(SERVERPROPERTY('IsClustered'), 0) AS bit) AS [IsClustered],
CAST(ISNULL(SERVERPROPERTY(N'MachineName'), N'') AS sysname) AS [NetName],
ISNULL(SERVERPROPERTY(N'ComputerNamePhysicalNetBIOS'),N'') AS [ComputerNamePhysicalNetBIOS],
ISNULL(@ServiceStartMode,2) AS [ServiceStartMode],
@LogPath AS [MasterDBLogPath],
@MasterPath AS [MasterDBPath],
SERVERPROPERTY('instancedefaultdatapath') AS [DefaultFile],
SERVERPROPERTY('instancedefaultlogpath') AS [DefaultLog],
SERVERPROPERTY(N'ResourceVersion') AS [ResourceVersionString],
SERVERPROPERTY(N'ResourceLastUpdateDateTime') AS [ResourceLastUpdateDateTime],
SERVERPROPERTY(N'CollationID') AS [CollationID],
SERVERPROPERTY(N'ComparisonStyle') AS [ComparisonStyle],
SERVERPROPERTY(N'SqlCharSet') AS [SqlCharSet],
SERVERPROPERTY(N'SqlCharSetName') AS [SqlCharSetName],
SERVERPROPERTY(N'SqlSortOrder') AS [SqlSortOrder],
SERVERPROPERTY(N'SqlSortOrderName') AS [SqlSortOrderName],
SERVERPROPERTY(N'BuildClrVersion') AS [BuildClrVersionString],
ISNULL(@ServiceAccount,N'') AS [ServiceAccount],
CAST(@NamedPipesEnabled AS bit) AS [NamedPipesEnabled],
CAST(@TcpEnabled AS bit) AS [TcpEnabled],
ISNULL(@InstallSharedDirectory,N'') AS [InstallSharedDirectory],
ISNULL(suser_sname(sid_binary(ISNULL(@SqlGroup,N''))),N'') AS [SqlDomainGroup],
@FilestreamLevel AS [FilestreamLevel],
ISNULL(@FilestreamShareName,N'') AS [FilestreamShareName],
-1 AS [TapeLoadWaitTime],
CAST(SERVERPROPERTY(N'IsHadrEnabled') AS bit) AS [IsHadrEnabled],
SERVERPROPERTY(N'HADRManagerStatus') AS [HadrManagerStatus],
ISNULL(@cluster_name, '') AS [ClusterName],
ISNULL(@quorum_type, 4) AS [ClusterQuorumType],
ISNULL(@quorum_state, 3) AS [ClusterQuorumState],
SUSER_SID(@ServiceAccount, 0) AS [ServiceAccountSid],
CAST(SERVERPROPERTY('IsPolyBaseInstalled') AS bit) AS [IsPolyBaseInstalled],
CAST(
        serverproperty(N'Servername')
       AS sysname) AS [Name],
CAST(
        ISNULL(serverproperty(N'instancename'),N'')
       AS sysname) AS [InstanceName],
CAST(0x0001 AS int) AS [Status],
SERVERPROPERTY('PathSeparator') AS [PathSeparator],
0 AS [IsContainedAuthentication],
CAST(null AS int) AS [ServerType]`

	payload := sendSQLBatch(t, conn, query)

	if !bytes.Contains(payload, EncodeUTF16LE("AuditLevel")) {
		t.Fatalf("expected 'AuditLevel' column in response")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("ServiceName")) {
		t.Fatalf("expected 'ServiceName' column in response")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("Edition")) {
		t.Fatalf("expected 'Edition' column in response")
	}
	if !bytes.Contains(payload, EncodeUTF16LE("ServerType")) {
		t.Fatalf("expected 'ServerType' column in response")
	}
}

func TestTDS_ServerProperty_ServerName(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	payload := sendSQLBatch(t, conn, "select SERVERPROPERTY(N'servername')")
	if !bytes.Contains(payload, EncodeUTF16LE("MSSQLSERVER")) {
		t.Fatalf("expected SERVERPROPERTY(N'servername') to return 'MSSQLSERVER'")
	}
	if bytes.Contains(payload, EncodeUTF16LE("15.0.2000.5")) {
		t.Fatalf("SERVERPROPERTY(N'servername') erroneously returned version '15.0.2000.5'")
	}
}

func TestTDS_InferColumnInfos_SmallInt(t *testing.T) {
	s := &Server{}
	res := &engine.QueryResult{
		Columns: []string{"Number", "colid", "object_id", "bigint_col"},
		Rows: []map[string]any{
			{
				"Number":     int16(1),
				"colid":      int32(2),
				"object_id":  int32(100),
				"bigint_col": int64(1000),
			},
		},
	}
	cols := s.inferColumnInfos(res)
	if len(cols) != 4 {
		t.Fatalf("expected 4 columns, got %d", len(cols))
	}

	// Number must be inferred as TypeIntN with size 2 (SmallInt) for SMO DataProvider.GetInt16
	if cols[0].Type != TypeIntN || cols[0].Size != 2 {
		t.Fatalf("expected Number to be TypeIntN size 2, got type=%v, size=%d", cols[0].Type, cols[0].Size)
	}

	// colid must be inferred as TypeIntN with size 2 (SmallInt)
	if cols[1].Type != TypeIntN || cols[1].Size != 2 {
		t.Fatalf("expected colid to be TypeIntN size 2, got type=%v, size=%d", cols[1].Type, cols[1].Size)
	}

	// object_id must be inferred as TypeIntN with size 4 (Int)
	if cols[2].Type != TypeIntN || cols[2].Size != 4 {
		t.Fatalf("expected object_id to be TypeIntN size 4, got type=%v, size=%d", cols[2].Type, cols[2].Size)
	}

	// Test full SSMS parameters query columns
	resSSMS := &engine.QueryResult{
		Columns: []string{
			"Name", "Urn", "DataType", "SystemType", "Length",
			"NumericPrecision", "NumericScale", "DefaultValue",
			"IsOutputParameter", "IsCursorParameter", "IDText",
			"DatabaseName", "ParamName", "ParentSysObj", "Number",
		},
		Rows: []map[string]any{
			{
				"Name":              "@customer_id",
				"Urn":               "Server[@Name='MSSQLSERVER']/...",
				"DataType":          "int",
				"SystemType":        "int",
				"Length":            int32(4),
				"NumericPrecision":  int32(10),
				"NumericScale":      int32(0),
				"DefaultValue":      nil,
				"IsOutputParameter": false,
				"IsCursorParameter": false,
				"IDText":            int32(3000),
				"DatabaseName":      "master",
				"ParamName":         "@customer_id",
				"ParentSysObj":      false,
				"Number":            int16(1),
			},
		},
	}
	ssmsCols := s.inferColumnInfos(resSSMS)
	for _, c := range ssmsCols {
		t.Logf("col: %s -> type=0x%02x, size=%d", c.Name, c.Type, c.Size)
	}
}

func TestTDS_ExecuteSQL_VDBEFastPath_And_MetadataCache(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Create test table and insert data
	_ = sendSQLBatch(t, conn, `CREATE TABLE products (id INT PRIMARY KEY, name VARCHAR(50), price INT);`)
	_ = sendSQLBatch(t, conn, `INSERT INTO products (id, name, price) VALUES (1, 'Widget', 100), (2, 'Gadget', 250);`)

	stmtSQL := "SELECT id, name, price FROM products WHERE id = @p1;"

	// 1. First execution of sp_executesql (ProcID 10): compiles and populates WireColMeta cache
	var execParams1 bytes.Buffer
	execParams1.Write(buildNVarCharParam("@stmt", false, stmtSQL))
	execParams1.Write(buildNVarCharParam("@params", false, "@p1 INT"))
	execParams1.Write(buildIntParam("@p1", false, 1))

	resp1 := sendRPC(t, conn, 10, 0, execParams1.Bytes())
	if !bytes.Contains(resp1, []byte{TokenColMetaData}) {
		t.Fatalf("first sp_executesql: expected TokenColMetaData (0x81)")
	}
	if !bytes.Contains(resp1, []byte{TokenRow}) {
		t.Fatalf("first sp_executesql: expected TokenRow (0xD1)")
	}
	if !bytes.Contains(resp1, []byte{TokenDoneProc}) {
		t.Fatalf("first sp_executesql: expected TokenDoneProc (0xFE)")
	}

	// Verify that VDBE PlanCache has compiled the statement and cached WireColMeta
	cache := srv.BytecodePlanCache()
	if cache == nil {
		t.Fatalf("expected non-nil BytecodePlanCache on server")
	}
	prog, err := cache.GetOrCompile(stmtSQL)
	if err != nil || prog == nil {
		t.Fatalf("expected compiled program in plan cache for %q: err=%v", stmtSQL, err)
	}
	cachedVal := prog.WireColMeta.Load()
	if cachedVal == nil {
		t.Fatalf("expected WireColMeta to be cached on Program after first execution")
	}
	cachedMeta, ok := cachedVal.(*tdsCachedMetadata)
	if !ok || cachedMeta == nil {
		t.Fatalf("expected *tdsCachedMetadata in WireColMeta, got %T", cachedVal)
	}
	if len(cachedMeta.cols) != 3 {
		t.Fatalf("expected 3 cached columns, got %d", len(cachedMeta.cols))
	}
	if len(cachedMeta.metaBytes) == 0 {
		t.Fatalf("expected non-empty cached metaBytes")
	}

	// 2. Second execution with different parameter: hits WireColMeta fast-path with zero re-inferences
	var execParams2 bytes.Buffer
	execParams2.Write(buildNVarCharParam("@stmt", false, stmtSQL))
	execParams2.Write(buildNVarCharParam("@params", false, "@p1 INT"))
	execParams2.Write(buildIntParam("@p1", false, 2))

	resp2 := sendRPC(t, conn, 10, 0, execParams2.Bytes())
	if !bytes.Contains(resp2, []byte{TokenColMetaData}) {
		t.Fatalf("second sp_executesql: expected TokenColMetaData (0x81)")
	}
	if !bytes.Contains(resp2, []byte{TokenRow}) {
		t.Fatalf("second sp_executesql: expected TokenRow (0xD1)")
	}
	if !bytes.Contains(resp2, []byte{TokenDoneProc}) {
		t.Fatalf("second sp_executesql: expected TokenDoneProc (0xFE)")
	}

	// 3. Question mark placeholder query via sp_executesql
	var execParamsQ bytes.Buffer
	execParamsQ.Write(buildNVarCharParam("@stmt", false, "SELECT id, name FROM products WHERE id = ?;"))
	execParamsQ.Write(buildNVarCharParam("@params", false, "@p1 INT"))
	execParamsQ.Write(buildIntParam("@p1", false, 1))

	respQ := sendRPC(t, conn, 10, 0, execParamsQ.Bytes())
	if !bytes.Contains(respQ, []byte{TokenColMetaData}) {
		t.Fatalf("question mark sp_executesql: expected TokenColMetaData (0x81)")
	}
	if !bytes.Contains(respQ, []byte{TokenRow}) {
		t.Fatalf("question mark sp_executesql: expected TokenRow (0xD1)")
	}
	if !bytes.Contains(respQ, []byte{TokenDoneProc}) {
		t.Fatalf("question mark sp_executesql: expected TokenDoneProc (0xFE)")
	}
}

func TestTDS_TruncatedRPCAndBCPFrames(t *testing.T) {
	// 1. parseRPCRequest missing OptionFlags (procID=10, 0 bytes left for 2-byte OptionFlags)
	if _, err := parseRPCRequest([]byte{0xFF, 0xFF, 0x0A, 0x00}); err == nil {
		t.Fatalf("expected error on truncated OptionFlags in parseRPCRequest")
	}

	// 2. readRPCValue truncated TypeVarChar collation
	if _, err := readRPCValue(bytes.NewReader([]byte{0x10, 0x00, 0x01}), TypeVarChar); err == nil {
		t.Fatalf("expected error on truncated TypeVarChar collation in readRPCValue")
	}

	// 3. readRPCValue truncated TypeMoney
	if _, err := readRPCValue(bytes.NewReader([]byte{0x01, 0x02, 0x03}), TypeMoney); err == nil {
		t.Fatalf("expected error on truncated TypeMoney in readRPCValue")
	}

	// 4. skipColMetaDataToken truncated column metadata (colCount=1, only 2 bytes of userType)
	if err := skipColMetaDataToken(bytes.NewReader([]byte{0x01, 0x00, 0x01, 0x02})); err == nil {
		t.Fatalf("expected error on truncated skipColMetaDataToken")
	}
}









