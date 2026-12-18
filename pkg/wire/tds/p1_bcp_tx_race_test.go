package tds

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func setupTestTDSServerP1(t *testing.T) (*Server, *engine.Coordinator) {
	t.Helper()
	eng := memengine.New()
	_ = eng.Open("")
	t.Cleanup(func() { _ = eng.Close() })
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	t.Cleanup(func() { coord.Close() })
	srv := NewServerWithCoordinator("127.0.0.1:0", cat, eng, nil, coord)
	return srv, coord
}

func TestTDS_StartAddrClose_Race(t *testing.T) {
	srv, _ := setupTestTDSServerP1(t)

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		_ = srv.Start()
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = srv.Addr()
		}
	}()
	go func() {
		defer wg.Done()
		time.Sleep(2 * time.Millisecond)
		_ = srv.Close()
	}()
	wg.Wait()
	_ = srv.Close()
}

func TestTDS_BCP_AuthEnabledEmptyUser_Denied(t *testing.T) {
	srv, coord := setupTestTDSServerP1(t)
	authSvc := auth.NewAuthService(auth.Config{})
	coord.SetAuthService(authSvc, true)

	if err := srv.engine.CreateTable(&storage.TableSchema{
		Name: "bcp_sec",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}); err != nil {
		t.Fatalf("create table failed: %v", err)
	}

	sess := &ConnectionSession{
		SessionID: "tds-bcp-empty-user",
		UserName:  "",
		bulkTable: "bcp_sec",
	}
	cs, _ := coord.GetOrCreateSession(sess.SessionID)
	cs.Mu.Lock()
	cs.User = ""
	cs.Mu.Unlock()
	defer coord.CloseSession(sess.SessionID)

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	var resp bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&resp, clientConn)
	}()

	srv.handleBulkLoad(serverConn, &Packet{Type: PacketBulkLoad, Payload: []byte{}}, sess)
	_ = serverConn.Close()
	<-done

	if !bytes.Contains(resp.Bytes(), EncodeUTF16LE("INSERT permission was denied")) {
		t.Fatalf("expected BCP with empty user when auth enabled to be denied, got: %x", resp.Bytes())
	}
}

func TestTDS_BCP_UnknownToken_FailClosed(t *testing.T) {
	srv, coord := setupTestTDSServerP1(t)

	if err := srv.engine.CreateTable(&storage.TableSchema{
		Name: "bcp_tok",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}); err != nil {
		t.Fatalf("create table failed: %v", err)
	}

	sess := &ConnectionSession{
		SessionID: "tds-bcp-unknown-tok",
		UserName:  "sa",
		bulkTable: "bcp_tok",
	}
	_, _ = coord.GetOrCreateSession(sess.SessionID)
	defer coord.CloseSession(sess.SessionID)

	// Build minimal COLMETADATA (0x81) for 1 INT column + 1 TokenRow + unknown token 0xAA.
	var payload bytes.Buffer
	payload.WriteByte(TokenColMetaData)
	_ = binary.Write(&payload, binary.LittleEndian, uint16(1)) // colCount = 1
	_ = binary.Write(&payload, binary.LittleEndian, uint32(0))
	_ = binary.Write(&payload, binary.LittleEndian, uint16(0))
	payload.WriteByte(0x38) // TypeInt4
	payload.WriteByte(0)    // colNameLen = 0

	// 1 valid row (TokenRow 0xD1 + 4-byte int32 = 42)
	payload.WriteByte(TokenRow)
	_ = binary.Write(&payload, binary.LittleEndian, int32(42))

	// Corrupt/unknown token 0xAA followed by garbage
	payload.WriteByte(0xAA)
	payload.Write([]byte{0x01, 0x02, 0x03})

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	var resp bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&resp, clientConn)
	}()

	srv.handleBulkLoad(serverConn, &Packet{Type: PacketBulkLoad, Payload: payload.Bytes()}, sess)
	_ = serverConn.Close()
	<-done

	if !bytes.Contains(resp.Bytes(), []byte{TokenError}) {
		t.Fatalf("expected TokenError on unknown BCP token, got: %x", resp.Bytes())
	}

	res, err := coord.ExecuteSQL("SELECT * FROM bcp_tok")
	if err != nil {
		t.Fatalf("select failed: %v", err)
	}
	if len(res.Rows) != 0 {
		t.Fatalf("expected 0 committed rows after unknown BCP token fail-closed, got: %d (%v)", len(res.Rows), res.Rows)
	}
}

func TestTDS_TransactionManager_CommitRollbackErrorPreservesInTx(t *testing.T) {
	srv, coord := setupTestTDSServerP1(t)

	sess := &ConnectionSession{
		SessionID:    "tds-tm-err-test",
		UserName:     "sa",
		inTx:         true,
		txDescriptor: 777,
	}
	_, _ = coord.GetOrCreateSession(sess.SessionID)
	defer coord.CloseSession(sess.SessionID)

	// 1. tmCommitXact (requestType = 7) failing must preserve sess.inTx and sess.txDescriptor
	var commitPayload bytes.Buffer
	_ = binary.Write(&commitPayload, binary.LittleEndian, uint32(4))
	_ = binary.Write(&commitPayload, binary.LittleEndian, uint16(7)) // tmCommitXact

	clientConn, serverConn := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, clientConn) }()
	srv.handleTransactionManager(serverConn, &Packet{Type: PacketTransactionManager, Payload: commitPayload.Bytes()}, sess)
	_ = serverConn.Close()
	_ = clientConn.Close()

	if !sess.inTx || sess.txDescriptor != 777 {
		t.Fatalf("expected sess.inTx=true and txDescriptor=777 to be preserved on CommitSessionTx error, got inTx=%v desc=%d", sess.inTx, sess.txDescriptor)
	}

	// 2. tmRollbackXact (requestType = 8) failing must preserve sess.inTx and sess.txDescriptor
	var rbPayload bytes.Buffer
	_ = binary.Write(&rbPayload, binary.LittleEndian, uint32(4))
	_ = binary.Write(&rbPayload, binary.LittleEndian, uint16(8)) // tmRollbackXact

	clientConn2, serverConn2 := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, clientConn2) }()
	srv.handleTransactionManager(serverConn2, &Packet{Type: PacketTransactionManager, Payload: rbPayload.Bytes()}, sess)
	_ = serverConn2.Close()
	_ = clientConn2.Close()

	if !sess.inTx || sess.txDescriptor != 777 {
		t.Fatalf("expected sess.inTx=true and txDescriptor=777 to be preserved on RollbackSessionTx error, got inTx=%v desc=%d", sess.inTx, sess.txDescriptor)
	}
}
