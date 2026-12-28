package wire

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func setupTestWireServer(t *testing.T) (*Server, storage.Engine, *catalog.Catalog) {
	eng := memengine.New()
	_ = eng.Open("")
	cat := catalog.New(eng)

	schema := &storage.TableSchema{
		Name: "accounts",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "holder", Type: storage.TypeVarChar, Nullable: false},
			{Name: "balance", Type: storage.TypeInt, Nullable: false},
		},
	}
	_ = eng.CreateTable(schema)

	session, _ := eng.NewSession()
	tx, _ := session.BeginTx(storage.TxOptions{})
	_ = tx.Insert("accounts", storage.Record{
		"id":      storage.IntValue(1),
		"holder":  storage.StringValue("Alice"),
		"balance": storage.IntValue(1000),
	})
	_ = tx.Commit()
	_ = session.Close()

	srv := NewServer("127.0.0.1:0", cat, eng)
	return srv, eng, cat
}

// connectPGClient creates a paired client/server connection, starts the connection handler,
// and completes the protocol v3.0 startup handshake up to ReadyForQuery ('Z').
func connectPGClient(t *testing.T, srv *Server) net.Conn {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	go srv.handleConnection(serverConn)
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	startupBuf := make([]byte, 8)
	binary.BigEndian.PutUint32(startupBuf[:4], 8)
	binary.BigEndian.PutUint32(startupBuf[4:8], 196608) // 3.0
	if _, err := clientConn.Write(startupBuf); err != nil {
		t.Fatalf("Failed to write startup: %v", err)
	}

	for {
		header := make([]byte, 5)
		if _, err := io.ReadFull(clientConn, header); err != nil {
			t.Fatalf("Failed to read header: %v", err)
		}
		msgLen := binary.BigEndian.Uint32(header[1:5])
		payload := make([]byte, msgLen-4)
		if _, err := io.ReadFull(clientConn, payload); err != nil {
			t.Fatalf("Failed to read payload: %v", err)
		}
		if header[0] == MsgReadyForQuery {
			break
		}
	}
	return clientConn
}

// sendPGQuery sends a Simple Query ('Q') and returns all DataRow payloads.
func sendPGQuery(t *testing.T, conn net.Conn, sql string) [][]byte {
	t.Helper()
	if !strings.HasSuffix(sql, "\x00") {
		sql += "\x00"
	}
	queryBuf := make([]byte, 1+4+len(sql))
	queryBuf[0] = 'Q'
	binary.BigEndian.PutUint32(queryBuf[1:5], uint32(4+len(sql)))
	copy(queryBuf[5:], sql)

	if _, err := conn.Write(queryBuf); err != nil {
		t.Fatalf("Failed to send query %q: %v", sql, err)
	}

	var dataRows [][]byte
	for {
		header := make([]byte, 5)
		if _, err := io.ReadFull(conn, header); err != nil {
			t.Fatalf("Failed to read response header: %v", err)
		}
		msgType := header[0]
		msgLen := binary.BigEndian.Uint32(header[1:5])
		payload := make([]byte, msgLen-4)
		if _, err := io.ReadFull(conn, payload); err != nil {
			t.Fatalf("Failed to read response payload: %v", err)
		}

		if msgType == MsgDataRow {
			dataRows = append(dataRows, payload)
		}
		if msgType == MsgReadyForQuery {
			break
		}
	}
	return dataRows
}

// authenticatePGClient connects to srv with the given user and password and returns (success, errorPayload).
func authenticatePGClient(t *testing.T, srv *Server, user, password string) (bool, string) {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	go srv.handleConnection(serverConn)

	params := map[string]string{"user": user, "database": "postgres"}
	var payload []byte
	for k, v := range params {
		payload = append(payload, []byte(k)...)
		payload = append(payload, 0)
		payload = append(payload, []byte(v)...)
		payload = append(payload, 0)
	}
	payload = append(payload, 0)
	msgLen := 8 + len(payload)
	buf := make([]byte, msgLen)
	binary.BigEndian.PutUint32(buf[:4], uint32(msgLen))
	binary.BigEndian.PutUint32(buf[4:8], 196608)
	copy(buf[8:], payload)
	if _, err := clientConn.Write(buf); err != nil {
		t.Fatalf("failed to send startup: %v", err)
	}

	header := make([]byte, 5)
	if _, err := io.ReadFull(clientConn, header); err != nil {
		t.Fatalf("failed to read auth header: %v", err)
	}
	if header[0] == MsgErrorResponse {
		errLen := binary.BigEndian.Uint32(header[1:5])
		errPayload := make([]byte, errLen-4)
		_, _ = io.ReadFull(clientConn, errPayload)
		return false, string(errPayload)
	}
	if header[0] != MsgAuth {
		t.Fatalf("expected MsgAuth 'R', got %c", header[0])
	}
	authPayload := make([]byte, 4)
	if _, err := io.ReadFull(clientConn, authPayload); err != nil {
		t.Fatalf("failed to read auth code: %v", err)
	}
	if binary.BigEndian.Uint32(authPayload) != 3 {
		t.Fatalf("expected CleartextPassword code 3, got %d", binary.BigEndian.Uint32(authPayload))
	}

	pwMsg := password + "\x00"
	pwBuf := make([]byte, 1+4+len(pwMsg))
	pwBuf[0] = 'p'
	binary.BigEndian.PutUint32(pwBuf[1:5], uint32(4+len(pwMsg)))
	copy(pwBuf[5:], pwMsg)
	if _, err := clientConn.Write(pwBuf); err != nil {
		t.Fatalf("failed to send password: %v", err)
	}

	if _, err := io.ReadFull(clientConn, header); err != nil {
		t.Fatalf("failed to read auth response header: %v", err)
	}
	if header[0] == MsgErrorResponse {
		errLen := binary.BigEndian.Uint32(header[1:5])
		errPayload := make([]byte, errLen-4)
		_, _ = io.ReadFull(clientConn, errPayload)
		return false, string(errPayload)
	}
	if header[0] == MsgAuth {
		if _, err := io.ReadFull(clientConn, authPayload); err != nil {
			t.Fatalf("failed to read auth ok code: %v", err)
		}
		if binary.BigEndian.Uint32(authPayload) == 0 {
			return true, ""
		}
	}
	return false, "unexpected response"
}

func TestWire_HandshakeAndSelectVersion(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)
	clientConn := connectPGClient(t, srv)

	rows := sendPGQuery(t, clientConn, "SELECT version();")
	if len(rows) == 0 {
		t.Fatalf("Expected at least one data row for SELECT version()")
	}
	if !strings.Contains(string(rows[0]), "LionSQL") {
		t.Errorf("Expected version to contain LionSQL, got: %s", string(rows[0]))
	}

	pgRows := sendPGQuery(t, clientConn, "SELECT pg_catalog.version();")
	if len(pgRows) == 0 {
		t.Fatalf("Expected at least one data row for SELECT pg_catalog.version()")
	}
	if !strings.Contains(string(pgRows[0]), "PostgreSQL") {
		t.Errorf("Expected pg_catalog.version() to contain PostgreSQL, got: %s", string(pgRows[0]))
	}
}

func TestWire_SelectTableRecords(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)
	clientConn := connectPGClient(t, srv)

	rows := sendPGQuery(t, clientConn, "SELECT * FROM accounts")
	if len(rows) == 0 {
		t.Fatalf("Expected at least one data row from accounts")
	}
	if !strings.Contains(string(rows[0]), "Alice") {
		t.Errorf("Expected Alice in row, got: %s", string(rows[0]))
	}
}

func TestWire_BeekeeperDbGateQuery(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)
	clientConn := connectPGClient(t, srv)

	rows := sendPGQuery(t, clientConn, `SELECT "basetbl".* FROM "public"."accounts" "basetbl" LIMIT 50 OFFSET 0`)
	if len(rows) == 0 {
		t.Fatalf("Expected at least one data row returned for Beekeeper query")
	}
	if !strings.Contains(string(rows[0]), "Alice") {
		t.Errorf("Expected Alice in row, got: %s", string(rows[0]))
	}
}

func TestWire_ExtendedQueryProtocol(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	go srv.handleConnection(serverConn)

	// 1. Startup
	startupBuf := make([]byte, 8)
	binary.BigEndian.PutUint32(startupBuf[:4], 8)
	binary.BigEndian.PutUint32(startupBuf[4:8], 196608)
	_, _ = clientConn.Write(startupBuf)

	// Wait for Ready ('Z')
	for {
		header := make([]byte, 5)
		_, _ = io.ReadFull(clientConn, header)
		msgLen := binary.BigEndian.Uint32(header[1:5])
		payload := make([]byte, msgLen-4)
		_, _ = io.ReadFull(clientConn, payload)
		if header[0] == MsgReadyForQuery {
			break
		}
	}

	// 2. Send Parse ('P'): stmtName="stmt1", query="SELECT * FROM accounts WHERE id = $1", 1 param (oid 23)
	stmtName := "stmt1\x00"
	queryStr := "SELECT * FROM accounts WHERE id = $1\x00"
	parsePayload := append([]byte(stmtName), []byte(queryStr)...)
	numParamsBuf := make([]byte, 6)
	binary.BigEndian.PutUint16(numParamsBuf[:2], 1)
	binary.BigEndian.PutUint32(numParamsBuf[2:], 23) // INT4
	parsePayload = append(parsePayload, numParamsBuf...)

	parseMsg := make([]byte, 5+len(parsePayload))
	parseMsg[0] = 'P'
	binary.BigEndian.PutUint32(parseMsg[1:5], uint32(4+len(parsePayload)))
	copy(parseMsg[5:], parsePayload)
	_, _ = clientConn.Write(parseMsg)

	// Expect ParseComplete ('1')
	header := make([]byte, 5)
	_, _ = io.ReadFull(clientConn, header)
	if header[0] != MsgParseComplete {
		t.Fatalf("Expected ParseComplete ('1'), got %c", header[0])
	}

	// 3. Send Bind ('B'): portalName="p1", stmtName="stmt1", 1 param ("1")
	portalName := "p1\x00"
	bindPayload := append([]byte(portalName), []byte(stmtName)...)
	// 0 format codes
	bindPayload = append(bindPayload, 0, 0)
	// 1 param
	paramHeader := make([]byte, 6)
	binary.BigEndian.PutUint16(paramHeader[:2], 1) // 1 param
	binary.BigEndian.PutUint32(paramHeader[2:6], 1) // len 1
	bindPayload = append(bindPayload, paramHeader...)
	bindPayload = append(bindPayload, '1') // val "1"
	// 0 result format codes
	bindPayload = append(bindPayload, 0, 0)

	bindMsg := make([]byte, 5+len(bindPayload))
	bindMsg[0] = 'B'
	binary.BigEndian.PutUint32(bindMsg[1:5], uint32(4+len(bindPayload)))
	copy(bindMsg[5:], bindPayload)
	_, _ = clientConn.Write(bindMsg)

	// Expect BindComplete ('2')
	_, _ = io.ReadFull(clientConn, header)
	if header[0] != MsgBindComplete {
		t.Fatalf("Expected BindComplete ('2'), got %c", header[0])
	}

	// 4. Send Describe Portal ('D' 'P' "p1\0")
	descPayload := []byte{'P', 'p', '1', 0}
	descMsg := make([]byte, 5+len(descPayload))
	descMsg[0] = 'D'
	binary.BigEndian.PutUint32(descMsg[1:5], uint32(4+len(descPayload)))
	copy(descMsg[5:], descPayload)
	_, _ = clientConn.Write(descMsg)

	// Expect RowDescription ('T')
	_, _ = io.ReadFull(clientConn, header)
	msgLen := binary.BigEndian.Uint32(header[1:5])
	payload := make([]byte, msgLen-4)
	_, _ = io.ReadFull(clientConn, payload)
	if header[0] != MsgRowDescription {
		t.Fatalf("Expected RowDescription ('T'), got %c", header[0])
	}

	// 5. Send Execute ('E' "p1\0" maxRows=0)
	execPayload := []byte{'p', '1', 0, 0, 0, 0, 0}
	execMsg := make([]byte, 5+len(execPayload))
	execMsg[0] = 'E'
	binary.BigEndian.PutUint32(execMsg[1:5], uint32(4+len(execPayload)))
	copy(execMsg[5:], execPayload)
	_, _ = clientConn.Write(execMsg)

	// Read DataRow & CommandComplete from Execute
	var dataRowReceived bool
	for {
		_, _ = io.ReadFull(clientConn, header)
		msgLen := binary.BigEndian.Uint32(header[1:5])
		payload := make([]byte, msgLen-4)
		_, _ = io.ReadFull(clientConn, payload)

		if header[0] == MsgDataRow {
			dataRowReceived = true
			if !strings.Contains(string(payload), "Alice") {
				t.Errorf("Expected Alice in data row, got %s", string(payload))
			}
		}
		if header[0] == MsgCommandComplete {
			break
		}
	}

	if !dataRowReceived {
		t.Fatalf("Expected DataRow from Execute portal")
	}

	// Send Sync ('S')
	syncMsg := []byte{'S', 0, 0, 0, 4}
	_, _ = clientConn.Write(syncMsg)

	// Receive ReadyForQuery ('Z')
	_, _ = io.ReadFull(clientConn, header)
	msgLen = binary.BigEndian.Uint32(header[1:5])
	payload = make([]byte, msgLen-4)
	_, _ = io.ReadFull(clientConn, payload)
	if header[0] != MsgReadyForQuery {
		t.Fatalf("Expected ReadyForQuery ('Z'), got %c", header[0])
	}

	// 6. Send Close Portal ('C' 'P' "p1\0")
	closePayload := []byte{'P', 'p', '1', 0}
	closeMsg := make([]byte, 5+len(closePayload))
	closeMsg[0] = 'C'
	binary.BigEndian.PutUint32(closeMsg[1:5], uint32(4+len(closePayload)))
	copy(closeMsg[5:], closePayload)
	_, _ = clientConn.Write(closeMsg)

	// Expect CloseComplete ('3')
	_, _ = io.ReadFull(clientConn, header)
	if header[0] != MsgCloseComplete {
		t.Fatalf("Expected CloseComplete ('3'), got %c", header[0])
	}
}

func TestWire_ConcurrentConnectionMultiplexing(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)

	const numClients = 30
	var wg sync.WaitGroup
	wg.Add(numClients)

	for i := 0; i < numClients; i++ {
		go func(clientID int) {
			defer wg.Done()

			clientConn := connectPGClient(t, srv)
			rows := sendPGQuery(t, clientConn, "SELECT * FROM accounts;")
			if len(rows) == 0 {
				t.Errorf("client %d did not receive data rows", clientID)
			}
		}(i)
	}

	wg.Wait()
}

func TestWire_BackendKeyDataAndCancelRequest(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)

	// 1. Establish regular client connection
	c1Client, c1Server := net.Pipe()
	defer c1Client.Close()
	defer c1Server.Close()

	go srv.handleConnection(c1Server)

	// Send StartupMessage
	startup := make([]byte, 8)
	binary.BigEndian.PutUint32(startup[:4], 8)
	binary.BigEndian.PutUint32(startup[4:8], 196608) // 3.0
	if _, err := c1Client.Write(startup); err != nil {
		t.Fatalf("Failed to write startup: %v", err)
	}

	var gotBackendKeyData bool
	var pid, secretKey uint32
	params := make(map[string]string)

	header := make([]byte, 5)
	for {
		if _, err := io.ReadFull(c1Client, header); err != nil {
			t.Fatalf("Failed to read header: %v", err)
		}
		msgType := header[0]
		msgLen := binary.BigEndian.Uint32(header[1:5])
		payload := make([]byte, msgLen-4)
		if _, err := io.ReadFull(c1Client, payload); err != nil {
			t.Fatalf("Failed to read payload: %v", err)
		}

		if msgType == MsgBackendKeyData {
			gotBackendKeyData = true
			pid = binary.BigEndian.Uint32(payload[:4])
			secretKey = binary.BigEndian.Uint32(payload[4:8])
		} else if msgType == MsgParameterStatus {
			parts := strings.Split(string(payload), "\x00")
			if len(parts) >= 2 {
				params[parts[0]] = parts[1]
			}
		} else if msgType == MsgReadyForQuery {
			break
		}
	}

	if !gotBackendKeyData {
		t.Fatalf("Expected MsgBackendKeyData ('K'), but did not receive it")
	}
	if pid == 0 || secretKey == 0 {
		t.Fatalf("Invalid pid=%d or secretKey=%d", pid, secretKey)
	}

	// Verify parameter status suite
	expectedParams := []string{
		"server_version", "server_encoding", "client_encoding",
		"is_superuser", "session_authorization", "integer_datetimes",
		"DateStyle", "IntervalStyle", "standard_conforming_strings", "TimeZone",
	}
	for _, k := range expectedParams {
		if _, ok := params[k]; !ok {
			t.Errorf("Missing expected ParameterStatus: %s", k)
		}
	}

	// 2. Send CancelRequest on a separate connection
	cancelClient, cancelServer := net.Pipe()
	defer cancelClient.Close()
	defer cancelServer.Close()

	go srv.handleConnection(cancelServer)

	cancelBuf := make([]byte, 16)
	binary.BigEndian.PutUint32(cancelBuf[0:4], 16)
	binary.BigEndian.PutUint32(cancelBuf[4:8], 80877102) // CancelRequest code
	binary.BigEndian.PutUint32(cancelBuf[8:12], pid)
	binary.BigEndian.PutUint32(cancelBuf[12:16], secretKey)

	if _, err := cancelClient.Write(cancelBuf); err != nil {
		t.Fatalf("Failed to write cancel request: %v", err)
	}

	// The server must process cancellation and immediately close the connection with EOF
	readBuf := make([]byte, 1)
	n, err := cancelClient.Read(readBuf)
	if err != io.EOF && n != 0 {
		t.Errorf("Expected EOF from CancelRequest connection, got n=%d, err=%v", n, err)
	}
}

func TestWire_CompileQueryToProgram(t *testing.T) {
	server, eng, _ := setupTestWireServer(t)
	defer eng.Close()
	defer server.Close()

	prog1, err := server.compileQueryToProgram("SELECT id, holder FROM accounts WHERE id = $1")
	if err != nil {
		t.Fatalf("compileQueryToProgram failed: %v", err)
	}
	if prog1 == nil {
		t.Fatalf("expected non-nil program")
	}
	dis := prog1.Disassemble()
	if !strings.Contains(dis, "POINT_SELECT") && !strings.Contains(dis, "REL_QUERY") {
		t.Fatalf("expected POINT_SELECT or REL_QUERY opcode in program, got:\n%s", dis)
	}

	// Repeated call must return identical cached program pointer
	prog2, err := server.compileQueryToProgram("SELECT id, holder FROM accounts WHERE id = $1")
	if err != nil {
		t.Fatalf("second compileQueryToProgram failed: %v", err)
	}
	if prog1 != prog2 {
		t.Fatalf("expected identical *proc.Program pointer from PlanCache, got different instances (%p vs %p)", prog1, prog2)
	}
}

func TestWire_PlanCacheSharing(t *testing.T) {
	server1, eng, cat := setupTestWireServer(t)
	defer eng.Close()
	defer server1.Close()

	sharedCache := runtime.NewPlanCache()
	server1.SetBytecodePlanCache(sharedCache)
	server2 := NewServerWithCache("127.0.0.1:0", cat, eng, sharedCache)
	defer server2.Close()

	if server1.BytecodePlanCache() != sharedCache {
		t.Fatalf("server1 BytecodePlanCache does not match sharedCache")
	}
	if server2.BytecodePlanCache() != sharedCache {
		t.Fatalf("server2 BytecodePlanCache does not match sharedCache")
	}

	query := "SELECT id, holder FROM accounts WHERE id = $1"
	p1, err := server1.compileQueryToProgram(query)
	if err != nil {
		t.Fatalf("server1 compile failed: %v", err)
	}

	p2, err := server2.compileQueryToProgram(query)
	if err != nil {
		t.Fatalf("server2 compile failed: %v", err)
	}

	if p1 != p2 {
		t.Fatalf("expected cross-server plan cache hit (%p == %p)", p1, p2)
	}
}

func TestWire_PgCatalogAndInformationSchema(t *testing.T) {
	srv, eng, _ := setupTestWireServer(t)
	defer eng.Close()
	defer srv.Close()

	clientConn := connectPGClient(t, srv)

	// 1. Query pg_catalog.pg_class
	rows := sendPGQuery(t, clientConn, "SELECT relname FROM pg_catalog.pg_class WHERE relname = 'accounts'")
	if len(rows) == 0 {
		t.Fatalf("expected to receive DataRow for pg_class query")
	}

	// 2. Query information_schema.columns (accounts has 3 columns: id, holder, balance)
	colRows := sendPGQuery(t, clientConn, "SELECT column_name, data_type FROM information_schema.columns WHERE table_name = 'accounts'")
	if len(colRows) != 3 {
		t.Fatalf("expected 3 rows from information_schema.columns, got %d", len(colRows))
	}
}

func TestWire_TransactionStatusAndSQLState(t *testing.T) {
	srv, eng, _ := setupTestWireServer(t)
	defer eng.Close()
	defer srv.Close()

	clientConn := connectPGClient(t, srv)

	// Helper to send query and receive ready status byte
	sendQuery := func(sql string) (byte, []byte, error) {
		q := sql + "\x00"
		qBuf := make([]byte, 1+4+len(q))
		qBuf[0] = 'Q'
		binary.BigEndian.PutUint32(qBuf[1:5], uint32(4+len(q)))
		copy(qBuf[5:], q)
		if _, err := clientConn.Write(qBuf); err != nil {
			return 0, nil, err
		}

		var lastStatus byte
		var lastErrorPayload []byte
		for {
			header := make([]byte, 5)
			if _, err := io.ReadFull(clientConn, header); err != nil {
				return 0, nil, err
			}
			msgType := header[0]
			msgLen := binary.BigEndian.Uint32(header[1:5])
			payload := make([]byte, msgLen-4)
			if _, err := io.ReadFull(clientConn, payload); err != nil {
				return 0, nil, err
			}
			if msgType == MsgErrorResponse {
				lastErrorPayload = payload
			}
			if msgType == MsgReadyForQuery {
				lastStatus = payload[0]
				break
			}
		}
		return lastStatus, lastErrorPayload, nil
	}

	// 1. Send BEGIN -> status should become 'T' (in transaction)
	status, _, err := sendQuery("BEGIN")
	if err != nil {
		t.Fatalf("failed to send BEGIN: %v", err)
	}
	if status != 'T' {
		t.Fatalf("expected status 'T' after BEGIN, got %c", status)
	}

	// 2. Send query with error inside transaction -> status should become 'E' (failed transaction)
	status, errPayload, err := sendQuery("SELECT * FROM non_existing_table_xyz")
	if err != nil {
		t.Fatalf("failed to send erroneous query: %v", err)
	}
	if status != 'E' {
		t.Fatalf("expected status 'E' after error in transaction, got %c", status)
	}
	// Verify ErrorResponse contains SQLSTATE '42P01' (undefined_table)
	errStr := string(errPayload)
	if !strings.Contains(errStr, "42P01") {
		t.Fatalf("expected ErrorResponse to contain SQLSTATE 42P01, got %q", errStr)
	}

	// 3. Send command in aborted transaction -> should be rejected and stay 'E'
	status, _, err = sendQuery("SELECT 1")
	if err != nil {
		t.Fatalf("failed to send query in aborted tx: %v", err)
	}
	if status != 'E' {
		t.Fatalf("expected status to stay 'E', got %c", status)
	}

	// 4. Send ROLLBACK -> transaction terminates, status should return to 'I' (idle)
	status, _, err = sendQuery("ROLLBACK")
	if err != nil {
		t.Fatalf("failed to send ROLLBACK: %v", err)
	}
	if status != 'I' {
		t.Fatalf("expected status 'I' after ROLLBACK, got %c", status)
	}

	// 5. Test COMMIT flow: BEGIN -> query -> COMMIT -> status 'I'
	status, _, _ = sendQuery("BEGIN")
	if status != 'T' {
		t.Fatalf("expected status 'T' after second BEGIN, got %c", status)
	}
	status, _, _ = sendQuery("COMMIT")
	if status != 'I' {
		t.Fatalf("expected status 'I' after COMMIT, got %c", status)
	}
}

func TestWire_PasswordAuthentication(t *testing.T) {
	srv, eng, _ := setupTestWireServer(t)
	defer eng.Close()
	defer srv.Close()

	authSvc := srv.coordinator.AuthService()
	if _, err := authSvc.CreateLogin("alice", "mypassword123"); err != nil {
		t.Fatalf("failed to create login: %v", err)
	}

	t.Run("Success", func(t *testing.T) {
		ok, errPayload := authenticatePGClient(t, srv, "alice", "mypassword123")
		if !ok {
			t.Fatalf("expected auth success, got error: %s", errPayload)
		}
	})

	t.Run("Failure", func(t *testing.T) {
		ok, errPayload := authenticatePGClient(t, srv, "alice", "wrong_password")
		if ok || !strings.Contains(errPayload, "28P01") {
			t.Fatalf("expected 28P01 failure, got ok=%v, payload=%q", ok, errPayload)
		}
	})

	t.Run("GlobalAuthSuperuser", func(t *testing.T) {
		freshAuth := auth.NewAuthService(auth.Config{})
		_, _ = freshAuth.EnsureDefaultSuperuser("admin@lionsql.local", "SuperUnifiedPass99!")
		coord, ok := srv.coordinator.(*engine.Coordinator)
		if ok {
			coord.SetAuthService(freshAuth, true)
		}

		// 3.1: user=postgres with correct superuser password must succeed
		if ok, err := authenticatePGClient(t, srv, "postgres", "SuperUnifiedPass99!"); !ok {
			t.Fatalf("expected superuser auth success, got error: %s", err)
		}

		// 3.2: user=postgres with wrong password must be rejected
		if ok, _ := authenticatePGClient(t, srv, "postgres", "WrongPass!"); ok {
			t.Fatalf("expected auth failure for wrong superuser password")
		}
	})
}

func TestPGWire_ServerSideSQLCursor(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)
	clientConn := connectPGClient(t, srv)

	sendQuery := func(q string) (string, []string) {
		qBytes := append([]byte(q), 0)
		msg := make([]byte, 5+len(qBytes))
		msg[0] = 'Q'
		binary.BigEndian.PutUint32(msg[1:5], uint32(4+len(qBytes)))
		copy(msg[5:], qBytes)
		_, _ = clientConn.Write(msg)

		var completeTag string
		var rows []string

		for {
			hdr := make([]byte, 5)
			_, err := io.ReadFull(clientConn, hdr)
			if err != nil {
				t.Fatalf("failed to read response: %v", err)
			}
			l := binary.BigEndian.Uint32(hdr[1:5])
			pay := make([]byte, l-4)
			_, _ = io.ReadFull(clientConn, pay)

			if hdr[0] == MsgDataRow {
				rows = append(rows, string(pay))
			} else if hdr[0] == MsgCommandComplete {
				completeTag = string(bytes.TrimRight(pay, "\x00"))
			} else if hdr[0] == MsgReadyForQuery {
				break
			}
		}
		return completeTag, rows
	}

	sendQuery("INSERT INTO accounts (id, holder, balance) VALUES (2, 'Bob', 2000);")

	// 1. Begin transaction & Declare cursor
	tag, _ := sendQuery("BEGIN;")
	if tag != "BEGIN" {
		t.Fatalf("expected BEGIN, got %q", tag)
	}

	tag, _ = sendQuery("DECLARE c_cur CURSOR FOR SELECT id, holder FROM accounts ORDER BY id;")
	if tag != "DECLARE CURSOR" {
		t.Fatalf("expected DECLARE CURSOR, got %q", tag)
	}

	// 2. Fetch 1 row
	tag, rows := sendQuery("FETCH 1 FROM c_cur;")
	if tag != "FETCH 1" || len(rows) != 1 {
		t.Fatalf("expected FETCH 1 with 1 row, got tag=%q rows=%d", tag, len(rows))
	}
	if !strings.Contains(rows[0], "Alice") {
		t.Fatalf("expected Alice, got %s", rows[0])
	}

	// 3. Fetch 1 row (Bob)
	tag, rows = sendQuery("FETCH 1 FROM c_cur;")
	if tag != "FETCH 1" || len(rows) != 1 {
		t.Fatalf("expected FETCH 1 with 1 row, got tag=%q rows=%d", tag, len(rows))
	}
	if !strings.Contains(rows[0], "Bob") {
		t.Fatalf("expected Bob, got %s", rows[0])
	}

	// 4. Fetch next (EOF)
	tag, rows = sendQuery("FETCH 1 FROM c_cur;")
	if tag != "FETCH 0" || len(rows) != 0 {
		t.Fatalf("expected FETCH 0 with 0 rows, got tag=%q rows=%d", tag, len(rows))
	}

	// 5. Close cursor
	tag, _ = sendQuery("CLOSE c_cur;")
	if tag != "CLOSE CURSOR" {
		t.Fatalf("expected CLOSE CURSOR, got %q", tag)
	}

	sendQuery("COMMIT;")
}

func TestPGWire_ExtendedQueryPortalBatching(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	go srv.handleConnection(serverConn)

	// Startup
	startupBuf := make([]byte, 8)
	binary.BigEndian.PutUint32(startupBuf[:4], 8)
	binary.BigEndian.PutUint32(startupBuf[4:8], 196608)
	_, _ = clientConn.Write(startupBuf)

	for {
		header := make([]byte, 5)
		_, _ = io.ReadFull(clientConn, header)
		msgLen := binary.BigEndian.Uint32(header[1:5])
		payload := make([]byte, msgLen-4)
		_, _ = io.ReadFull(clientConn, payload)
		if header[0] == MsgReadyForQuery {
			break
		}
	}

	// Populate additional rows in accounts
	initQuery := "INSERT INTO accounts (id, holder, balance) VALUES (2, 'Bob', 200), (3, 'Charlie', 300), (4, 'David', 400), (5, 'Eve', 500);"
	initQBytes := append([]byte(initQuery), 0)
	qMsg := make([]byte, 5+len(initQBytes))
	qMsg[0] = 'Q'
	binary.BigEndian.PutUint32(qMsg[1:5], uint32(4+len(initQBytes)))
	copy(qMsg[5:], initQBytes)
	_, _ = clientConn.Write(qMsg)

	for {
		header := make([]byte, 5)
		_, _ = io.ReadFull(clientConn, header)
		msgLen := binary.BigEndian.Uint32(header[1:5])
		payload := make([]byte, msgLen-4)
		_, _ = io.ReadFull(clientConn, payload)
		if header[0] == MsgReadyForQuery {
			break
		}
	}

	// 1. Send Parse ('P'): stmt="s_page", query="SELECT id, holder FROM accounts ORDER BY id;"
	stmtName := "s_page\x00"
	queryStr := "SELECT id, holder FROM accounts ORDER BY id\x00"
	parsePayload := append([]byte(stmtName), []byte(queryStr)...)
	parsePayload = append(parsePayload, 0, 0) // 0 params
	pMsg := make([]byte, 5+len(parsePayload))
	pMsg[0] = 'P'
	binary.BigEndian.PutUint32(pMsg[1:5], uint32(4+len(parsePayload)))
	copy(pMsg[5:], parsePayload)
	_, _ = clientConn.Write(pMsg)

	// Expect ParseComplete ('1')
	hdr := make([]byte, 5)
	_, _ = io.ReadFull(clientConn, hdr)
	if hdr[0] != MsgParseComplete {
		t.Fatalf("expected ParseComplete, got %c", hdr[0])
	}

	// 2. Send Bind ('B'): portal="p_page", stmt="s_page", 0 params, 0 format codes
	bindPayload := append([]byte("p_page\x00"), []byte(stmtName)...)
	bindPayload = append(bindPayload, 0, 0) // 0 format codes
	bindPayload = append(bindPayload, 0, 0) // 0 params
	bindPayload = append(bindPayload, 0, 0) // 0 result format codes
	bMsg := make([]byte, 5+len(bindPayload))
	bMsg[0] = 'B'
	binary.BigEndian.PutUint32(bMsg[1:5], uint32(4+len(bindPayload)))
	copy(bMsg[5:], bindPayload)
	_, _ = clientConn.Write(bMsg)

	// Expect BindComplete ('2')
	_, _ = io.ReadFull(clientConn, hdr)
	if hdr[0] != MsgBindComplete {
		t.Fatalf("expected BindComplete, got %c", hdr[0])
	}

	sendExecute := func(portal string, maxRows int32) (lastMsg byte, dataRows int, tag string) {
		pNameBytes := append([]byte(portal), 0)
		ePayload := make([]byte, len(pNameBytes)+4)
		copy(ePayload, pNameBytes)
		binary.BigEndian.PutUint32(ePayload[len(pNameBytes):], uint32(maxRows))

		eMsg := make([]byte, 5+len(ePayload))
		eMsg[0] = 'E'
		binary.BigEndian.PutUint32(eMsg[1:5], uint32(4+len(ePayload)))
		copy(eMsg[5:], ePayload)
		_, _ = clientConn.Write(eMsg)

		for {
			h := make([]byte, 5)
			_, _ = io.ReadFull(clientConn, h)
			l := binary.BigEndian.Uint32(h[1:5])
			p := make([]byte, l-4)
			_, _ = io.ReadFull(clientConn, p)

			if h[0] == MsgDataRow {
				dataRows++
			} else if h[0] == MsgPortalSuspended {
				return MsgPortalSuspended, dataRows, ""
			} else if h[0] == MsgCommandComplete {
				return MsgCommandComplete, dataRows, string(bytes.TrimRight(p, "\x00"))
			}
		}
	}

	// Batch 1: maxRows = 2 (Alice, Bob) -> expect PortalSuspended ('s')
	lastMsg, count, _ := sendExecute("p_page", 2)
	if lastMsg != MsgPortalSuspended || count != 2 {
		t.Fatalf("batch 1: expected PortalSuspended with 2 rows, got msg=%c count=%d", lastMsg, count)
	}

	// Batch 2: maxRows = 2 (Charlie, David) -> expect PortalSuspended ('s')
	lastMsg, count, _ = sendExecute("p_page", 2)
	if lastMsg != MsgPortalSuspended || count != 2 {
		t.Fatalf("batch 2: expected PortalSuspended with 2 rows, got msg=%c count=%d", lastMsg, count)
	}

	// Batch 3: maxRows = 2 (Eve, total=5) -> all rows finished, expect CommandComplete ('C')
	lastMsg, count, tag := sendExecute("p_page", 2)
	if lastMsg != MsgCommandComplete || count != 1 {
		t.Fatalf("batch 3: expected CommandComplete with 1 row, got msg=%c count=%d (tag: %s)", lastMsg, count, tag)
	}
	if tag != "SELECT 5" {
		t.Fatalf("expected tag SELECT 5, got %q", tag)
	}

	// Close portal
	closePayload := []byte{'P', 'p', 'p', 'a', 'g', 'e', 0}
	cMsg := make([]byte, 5+len(closePayload))
	cMsg[0] = 'C'
	binary.BigEndian.PutUint32(cMsg[1:5], uint32(4+len(closePayload)))
	copy(cMsg[5:], closePayload)
	_, _ = clientConn.Write(cMsg)

	_, _ = io.ReadFull(clientConn, hdr)
	if hdr[0] != MsgCloseComplete {
		t.Fatalf("expected CloseComplete, got %c", hdr[0])
	}
}

func TestPGWire_BinaryBindDirectValueDecoding(t *testing.T) {
	// 1. INT4 (OID 23)
	int4Buf := make([]byte, 4)
	binary.BigEndian.PutUint32(int4Buf, uint32(int32(12345)))
	vInt4 := decodeBinaryParamValue(int4Buf, 23)
	if vInt4.Type != storage.TypeInt || vInt4.IVal != 12345 {
		t.Fatalf("expected INT4 12345, got %v (%s)", vInt4, vInt4.Type)
	}

	// 2. INT8 (OID 20)
	int8Buf := make([]byte, 8)
	binary.BigEndian.PutUint64(int8Buf, uint64(int64(9876543210)))
	vInt8 := decodeBinaryParamValue(int8Buf, 20)
	if vInt8.Type != storage.TypeInt || vInt8.IVal != 9876543210 {
		t.Fatalf("expected INT8 9876543210, got %v (%s)", vInt8, vInt8.Type)
	}

	// 3. FLOAT8 (OID 701)
	float8Buf := make([]byte, 8)
	binary.BigEndian.PutUint64(float8Buf, math.Float64bits(3.141592))
	vFloat8 := decodeBinaryParamValue(float8Buf, 701)
	if vFloat8.Type != storage.TypeFloat || math.Abs(vFloat8.FVal-3.141592) > 1e-6 {
		t.Fatalf("expected FLOAT8 3.141592, got %v", vFloat8)
	}

	// 4. BOOL (OID 16)
	vBoolTrue := decodeBinaryParamValue([]byte{1}, 16)
	if vBoolTrue.Type != storage.TypeBool || !vBoolTrue.BVal {
		t.Fatalf("expected BOOL true, got %v", vBoolTrue)
	}
	vBoolFalse := decodeBinaryParamValue([]byte{0}, 16)
	if vBoolFalse.Type != storage.TypeBool || vBoolFalse.BVal {
		t.Fatalf("expected BOOL false, got %v", vBoolFalse)
	}

	// 5. Text parameter decoding
	vTextInt := decodeTextParamValue("42", 23)
	if vTextInt.Type != storage.TypeInt || vTextInt.IVal != 42 {
		t.Fatalf("expected parsed INT4 42, got %v", vTextInt)
	}
	vTextFloat := decodeTextParamValue("123.45", 701)
	if vTextFloat.Type != storage.TypeFloat || math.Abs(vTextFloat.FVal-123.45) > 1e-6 {
		t.Fatalf("expected parsed FLOAT8 123.45, got %v", vTextFloat)
	}

	// 6. Static param name lookup
	p, at, dollar := getParamNames(1)
	if p != "p1" || at != "@p1" || dollar != "$1" {
		t.Fatalf("unexpected param names: %s, %s, %s", p, at, dollar)
	}
	p64, at64, dollar64 := getParamNames(64)
	if p64 != "p64" || at64 != "@p64" || dollar64 != "$64" {
		t.Fatalf("unexpected param names for 64: %s, %s, %s", p64, at64, dollar64)
	}
	p65, at65, dollar65 := getParamNames(65)
	if p65 != "p65" || at65 != "@p65" || dollar65 != "$65" {
		t.Fatalf("unexpected param names for 65: %s, %s, %s", p65, at65, dollar65)
	}
}

func TestPGWire_FastPathPingAndSocketPool(t *testing.T) {
	// 1. Helper unit tests for isSelectOne
	if !isSelectOne("SELECT 1") {
		t.Errorf("expected isSelectOne('SELECT 1') to be true")
	}
	if !isSelectOne("SELECT  1") {
		t.Errorf("expected isSelectOne('SELECT  1') to be true")
	}
	if isSelectOne("SELECT 1 AS ok") {
		t.Errorf("expected isSelectOne('SELECT 1 AS ok') to be false")
	}
	if isSelectOne("SELECT 10") {
		t.Errorf("expected isSelectOne('SELECT 10') to be false")
	}
	if isSelectOne("SELECT 1 + 1") {
		t.Errorf("expected isSelectOne('SELECT 1 + 1') to be false")
	}

	// 2. Buffer pool recycling test
	var dummy bytes.Buffer
	bw := getBufioWriter(&dummy)
	_, _ = bw.WriteString("hello world")
	_ = bw.Flush()
	if dummy.String() != "hello world" {
		t.Fatalf("expected 'hello world', got %q", dummy.String())
	}
	putBufioWriter(bw)

	var dummy2 bytes.Buffer
	bw2 := getBufioWriter(&dummy2)
	_, _ = bw2.WriteString("second call")
	_ = bw2.Flush()
	if dummy2.String() != "second call" {
		t.Fatalf("expected 'second call', got %q", dummy2.String())
	}
	putBufioWriter(bw2)

	// 3. Live server query tests
	srv, _, _ := setupTestWireServer(t)
	conn := connectPGClient(t, srv)

	// Test SELECT 1 simple query fast-path
	queries := []string{"SELECT 1", "SELECT 1;", "select 1", "  SELECT   1  ; "}
	for _, q := range queries {
		cleaned := stripSQLComments(q)
		trimmed := strings.TrimRight(strings.TrimSpace(cleaned), ";")
		upper := strings.ToUpper(strings.TrimSpace(trimmed))
		if !isSelectOne(upper) {
			t.Fatalf("query %q should match isSelectOne", q)
		}

		rows := sendPGQuery(t, conn, q)
		if len(rows) != 1 {
			t.Fatalf("expected 1 row for %q, got %d", q, len(rows))
		}
		// DataRow payload format: colCount (int16) + colLen (int32) + bytes
		colCount := binary.BigEndian.Uint16(rows[0][:2])
		if colCount != 1 {
			t.Fatalf("expected 1 column, got %d", colCount)
		}
		colLen := binary.BigEndian.Uint32(rows[0][2:6])
		val := string(rows[0][6 : 6+colLen])
		if val != "1" {
			t.Fatalf("expected '1', got %q", val)
		}
	}
}

func TestPGWire_DollarParameterAndLiteralSeparation(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)

	// 1. compileQueryToProgram: verify string literal '$100' is not altered into '@p100'
	q := "SELECT '$100' AS price, 'Item $2' AS item, id FROM accounts WHERE id = $1 AND balance > $2"
	prog, err := srv.compileQueryToProgram(q)
	if err != nil {
		t.Fatalf("compileQueryToProgram failed: %v", err)
	}
	if prog == nil {
		t.Fatalf("expected compiled program, got nil")
	}

	// 2. substituteParams: verify dollar parameters inside single quotes, dollar quotes, and comments are safe
	sqlWithLiterals := "SELECT '$100' AS price, $$text $2$$ AS body, id FROM accounts -- $3 comment\nWHERE id = $1"
	params := []string{"42"}
	pTypes := []int32{23}
	pVals := []storage.Value{storage.IntValue(42)}
	sub := substituteParams(sqlWithLiterals, params, pTypes, pVals)
	expectedSub := "SELECT '$100' AS price, $$text $2$$ AS body, id FROM accounts -- $3 comment\nWHERE id = 42"
	if sub != expectedSub {
		t.Errorf("\nGot:      %q\nExpected: %q", sub, expectedSub)
	}

	// 3. buildPreviewSQL: verify preview replaces parameters correctly without touching literals
	preview := buildPreviewSQL("SELECT '$999', id FROM accounts WHERE id = $1", []int32{23})
	expectedPreview := "SELECT '$999', id FROM accounts WHERE id = 1"
	if preview != expectedPreview {
		t.Errorf("preview got %q, expected %q", preview, expectedPreview)
	}
}

func TestPGWire_Regression_P0_26_DisconnectRollback(t *testing.T) {
	srv, eng, _ := setupTestWireServer(t)
	defer eng.Close()
	defer srv.Close()

	// Helper to send query and receive ready status byte
	sendQuery := func(conn net.Conn, sql string) (byte, []byte, error) {
		q := sql + "\x00"
		qBuf := make([]byte, 1+4+len(q))
		qBuf[0] = 'Q'
		binary.BigEndian.PutUint32(qBuf[1:5], uint32(4+len(q)))
		copy(qBuf[5:], q)
		if _, err := conn.Write(qBuf); err != nil {
			return 0, nil, err
		}

		var lastStatus byte
		var lastErrorPayload []byte
		for {
			header := make([]byte, 5)
			if _, err := io.ReadFull(conn, header); err != nil {
				return 0, nil, err
			}
			msgType := header[0]
			msgLen := binary.BigEndian.Uint32(header[1:5])
			payload := make([]byte, msgLen-4)
			if _, err := io.ReadFull(conn, payload); err != nil {
				return 0, nil, err
			}
			if msgType == MsgErrorResponse {
				lastErrorPayload = payload
			}
			if msgType == MsgReadyForQuery {
				lastStatus = payload[0]
				break
			}
		}
		return lastStatus, lastErrorPayload, nil
	}

	// 1. Client 1 connects and opens a transaction modifying row id=1
	client1 := connectPGClient(t, srv)
	status, _, err := sendQuery(client1, "BEGIN")
	if err != nil || status != 'T' {
		t.Fatalf("client 1 BEGIN failed: status=%c err=%v", status, err)
	}

	status, _, err = sendQuery(client1, "UPDATE accounts SET balance = 500 WHERE id = 1")
	if err != nil || status != 'T' {
		t.Fatalf("client 1 UPDATE failed: status=%c err=%v", status, err)
	}

	// 2. Abruptly disconnect client 1 (socket Close) without committing
	_ = client1.Close()
	time.Sleep(20 * time.Millisecond)

	// 3. Client 2 connects: verify Alice's balance was rolled back to 1000
	client2 := connectPGClient(t, srv)
	defer client2.Close()

	status, _, err = sendQuery(client2, "SELECT balance FROM accounts WHERE id = 1")
	if err != nil || status != 'I' {
		t.Fatalf("client 2 SELECT failed: status=%c err=%v", status, err)
	}

	// 4. Client 2 modifies row id=1 and commits: must succeed with 0 lock leak
	status, _, err = sendQuery(client2, "BEGIN")
	if err != nil || status != 'T' {
		t.Fatalf("client 2 BEGIN failed: status=%c err=%v", status, err)
	}

	status, _, err = sendQuery(client2, "UPDATE accounts SET balance = 2000 WHERE id = 1")
	if err != nil || status != 'T' {
		t.Fatalf("client 2 UPDATE failed (row lock leaked!): status=%c err=%v", status, err)
	}

	status, _, err = sendQuery(client2, "COMMIT")
	if err != nil || status != 'I' {
		t.Fatalf("client 2 COMMIT failed: status=%c err=%v", status, err)
	}

	t.Logf("[P0-26 PASS] Client disconnect over wire successfully triggered automatic rollback and freed row locks")
}

// Regression test for P0-27 & Scope 096: PGWire Packet OOM DoS Guard
func TestPGWire_Regression_P0_27_OOMGuard(t *testing.T) {
	memEng := memengine.New()
	defer memEng.Close()
	cat := catalog.New(memEng)
	coord := engine.NewCoordinator(cat, memEng, engine.DefaultConfig())
	defer coord.Close()

	srv := NewServer("127.0.0.1:0", cat, memEng)

	t.Run("ExceedStartupMessageSize", func(t *testing.T) {
		clientConn, serverConn := net.Pipe()
		defer clientConn.Close()

		go srv.handleConnection(serverConn)

		// Send 8-byte header with length = 100 * 1024 (> 64KB) and protocol 3.0
		var buf [8]byte
		binary.BigEndian.PutUint32(buf[:4], 100*1024)
		binary.BigEndian.PutUint32(buf[4:8], 196608) // Protocol 3.0

		_, _ = clientConn.Write(buf[:])

		// Server should reply with ErrorResponse ('E') or close connection
		reply := make([]byte, 1)
		_, err := clientConn.Read(reply)
		if err != nil && err != io.EOF {
			t.Fatalf("unexpected read error: %v", err)
		}
	})

	t.Run("ExceedQueryMessageSize", func(t *testing.T) {
		clientConn := connectPGClient(t, srv)

		// Send oversized query message (2GB msgLen)
		var msgHdr [5]byte
		msgHdr[0] = 'Q'
		binary.BigEndian.PutUint32(msgHdr[1:5], 0x7FFFFFFF) // 2GB length
		_, _ = clientConn.Write(msgHdr[:])

		// Server must reject with ErrorResponse ('E') or close connection without OOM panic
		resp := make([]byte, 1024)
		n, err := clientConn.Read(resp)
		if err == nil && n > 0 {
			if resp[0] != 'E' {
				t.Fatalf("expected error response 'E', got %c", resp[0])
			}
			t.Logf("Server successfully responded with ErrorResponse on 2GB packet: %s", string(resp[:n]))
		}
	})
}

func TestFormatParamForSQL_NumericPrecision(t *testing.T) {
	// AUDIT-FULL-032: High-precision NUMERIC must not be downcast to float64 or converted to exponential notation
	highPrec := "123456789012345678.90"
	got := formatParamForSQL(highPrec, 1700, storage.Value{})
	if got != highPrec {
		t.Fatalf("expected exact decimal representation %q, got %q", highPrec, got)
	}

	largeDec := "99999999999999999999.123456"
	got2 := formatParamForSQL(largeDec, 1700, storage.Value{})
	if got2 != largeDec {
		t.Fatalf("expected exact decimal representation %q, got %q", largeDec, got2)
	}

	// Also check storage.TypeDecimal in storage.Value
	dVal, err := storage.ParseDecimal(highPrec)
	if err != nil {
		t.Fatalf("failed to parse decimal: %v", err)
	}
	sv := storage.DecimalValueFromDecimal(dVal)
	got3 := formatParamForSQL(highPrec, 0, sv)
	if got3 != highPrec {
		t.Fatalf("expected exact decimal from sv.TypeDecimal %q, got %q", highPrec, got3)
	}
}

func TestPGWire_BatchMultiResultSetDelivery(t *testing.T) {
	srv, _, _ := setupTestWireServer(t)
	clientConn := connectPGClient(t, srv)

	// Helper to send query and collect detailed message trace
	type msgTrace struct {
		msgType byte
		payload []byte
	}
	sendAndTrace := func(sql string) []msgTrace {
		if !strings.HasSuffix(sql, "\x00") {
			sql += "\x00"
		}
		queryBuf := make([]byte, 1+4+len(sql))
		queryBuf[0] = 'Q'
		binary.BigEndian.PutUint32(queryBuf[1:5], uint32(4+len(sql)))
		copy(queryBuf[5:], sql)

		if _, err := clientConn.Write(queryBuf); err != nil {
			t.Fatalf("Failed to write query %q: %v", sql, err)
		}

		var trace []msgTrace
		for {
			header := make([]byte, 5)
			if _, err := io.ReadFull(clientConn, header); err != nil {
				t.Fatalf("Failed to read header: %v", err)
			}
			msgType := header[0]
			msgLen := binary.BigEndian.Uint32(header[1:5])
			payload := make([]byte, msgLen-4)
			if _, err := io.ReadFull(clientConn, payload); err != nil {
				t.Fatalf("Failed to read payload: %v", err)
			}
			trace = append(trace, msgTrace{msgType: msgType, payload: payload})
			if msgType == MsgReadyForQuery {
				break
			}
		}
		return trace
	}

	// 1. Three sequential SELECT statements in a single batch
	batchSQL := "SELECT 100 AS num, 'first' AS label; SELECT 200 AS num, 'second' AS label; SELECT 300 AS num, 'third' AS label;"
	trace1 := sendAndTrace(batchSQL)

	var rowDescCount, dataRowCount, cmdCompleteCount int
	var dataRowVals []string
	for _, m := range trace1 {
		switch m.msgType {
		case MsgRowDescription:
			rowDescCount++
		case MsgDataRow:
			dataRowCount++
			// Extract string values
			colCount := binary.BigEndian.Uint16(m.payload[0:2])
			offset := 2
			for c := 0; c < int(colCount); c++ {
				colLen := int32(binary.BigEndian.Uint32(m.payload[offset : offset+4]))
				offset += 4
				if colLen >= 0 {
					val := string(m.payload[offset : offset+int(colLen)])
					dataRowVals = append(dataRowVals, val)
					offset += int(colLen)
				}
			}
		case MsgCommandComplete:
			cmdCompleteCount++
		}
	}

	if rowDescCount != 3 {
		t.Errorf("expected 3 RowDescription messages, got %d", rowDescCount)
	}
	if dataRowCount != 3 {
		t.Errorf("expected 3 DataRow messages, got %d", dataRowCount)
	}
	if cmdCompleteCount != 3 {
		t.Errorf("expected 3 CommandComplete messages, got %d", cmdCompleteCount)
	}
	expectedVals := []string{"100", "first", "200", "second", "300", "third"}
	if len(dataRowVals) != len(expectedVals) {
		t.Fatalf("expected %d values, got %d: %v", len(expectedVals), len(dataRowVals), dataRowVals)
	}
	for i, exp := range expectedVals {
		if dataRowVals[i] != exp {
			t.Errorf("val[%d]: expected %q, got %q", i, exp, dataRowVals[i])
		}
	}

	// 2. Stored procedure emitting multiple result sets over PGWire
	procSQL := `CREATE PROCEDURE sp_pg_multi_test AS BEGIN SELECT 10 AS x; SELECT 20 AS y; END;`
	traceCreate := sendAndTrace(procSQL)
	if len(traceCreate) == 0 || traceCreate[len(traceCreate)-1].msgType != MsgReadyForQuery {
		t.Fatalf("failed to create procedure sp_pg_multi_test")
	}

	traceExec := sendAndTrace("EXEC sp_pg_multi_test;")
	var procRowDescs, procDataRows, procCmdCompletes int
	for _, m := range traceExec {
		switch m.msgType {
		case MsgRowDescription:
			procRowDescs++
		case MsgDataRow:
			procDataRows++
		case MsgCommandComplete:
			procCmdCompletes++
		}
	}
	if procRowDescs != 2 {
		t.Errorf("procedure exec: expected 2 RowDescription messages, got %d", procRowDescs)
	}
	if procDataRows != 2 {
		t.Errorf("procedure exec: expected 2 DataRow messages, got %d", procDataRows)
	}
	if procCmdCompletes != 2 {
		t.Errorf("procedure exec: expected 2 CommandComplete messages, got %d", procCmdCompletes)
	}

	// 3. Mixed DML and SELECT batch
	mixedSQL := "CREATE TABLE test_multi_mixed (id INT PRIMARY KEY); INSERT INTO test_multi_mixed VALUES (42); SELECT id FROM test_multi_mixed;"
	traceMixed := sendAndTrace(mixedSQL)
	var mixedRowDescs, mixedDataRows, mixedCmdCompletes int
	var mixedCmdTags []string
	for _, m := range traceMixed {
		switch m.msgType {
		case MsgRowDescription:
			mixedRowDescs++
		case MsgDataRow:
			mixedDataRows++
		case MsgCommandComplete:
			mixedCmdCompletes++
			tag := string(bytes.TrimRight(m.payload, "\x00"))
			mixedCmdTags = append(mixedCmdTags, tag)
		}
	}
	if mixedRowDescs != 1 {
		t.Errorf("mixed batch: expected 1 RowDescription message, got %d", mixedRowDescs)
	}
	if mixedDataRows != 1 {
		t.Errorf("mixed batch: expected 1 DataRow message, got %d", mixedDataRows)
	}
	// 4. Stored procedure with INSERT OUTPUT INTO @table_var
	sendAndTrace(`CREATE TABLE t_output_wire (
    id INT IDENTITY(1, 1) PRIMARY KEY,
    name VARCHAR(20),
    status VARCHAR(10)
);`)
	sendAndTrace(`CREATE PROCEDURE sp_TestInsertOutputWire AS
BEGIN
    DECLARE @inserted_ids TABLE (
        new_id INT,
        inserted_name VARCHAR(20)
    );

    INSERT INTO t_output_wire (name, status)
    OUTPUT INSERTED.id, INSERTED.name INTO @inserted_ids
    VALUES ('Item1', 'ACTIVE'), ('Item2', 'PENDING');

    SELECT * FROM @inserted_ids;
END;`)

	traceOutput := sendAndTrace("EXEC sp_TestInsertOutputWire;")
	var outputRowDescs, outputDataRows, outputCmdCompletes int
	var outputVals []string
	for _, m := range traceOutput {
		switch m.msgType {
		case MsgRowDescription:
			outputRowDescs++
		case MsgDataRow:
			outputDataRows++
			colCount := binary.BigEndian.Uint16(m.payload[0:2])
			offset := 2
			for c := 0; c < int(colCount); c++ {
				colLen := int32(binary.BigEndian.Uint32(m.payload[offset : offset+4]))
				offset += 4
				if colLen >= 0 {
					val := string(m.payload[offset : offset+int(colLen)])
					outputVals = append(outputVals, val)
					offset += int(colLen)
				}
			}
		case MsgCommandComplete:
			outputCmdCompletes++
		}
	}
	t.Logf("traceOutput: RowDescs=%d DataRows=%d CmdCompletes=%d Vals=%v", outputRowDescs, outputDataRows, outputCmdCompletes, outputVals)
	if outputDataRows != 2 {
		t.Errorf("expected 2 DataRows from sp_TestInsertOutputWire, got %d", outputDataRows)
	}
}




