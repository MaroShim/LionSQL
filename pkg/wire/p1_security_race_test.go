package wire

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

func setupTestPGServerP1(t *testing.T) (*Server, *engine.Coordinator) {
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

func TestPG_RequireSSLWithoutTLSConfig_FailClosed(t *testing.T) {
	srv, _ := setupTestPGServerP1(t)
	srv.mu.Lock()
	srv.requireSSL = true
	srv.tlsConfig = nil
	srv.mu.Unlock()

	if err := srv.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer srv.Close()

	addr := srv.Addr().String()

	// 1. Plain StartupMessage without SSLRequest must be rejected.
	t.Run("StartupWithoutSSLRequest", func(t *testing.T) {
		conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatalf("dial failed: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

		var body bytes.Buffer
		_ = binary.Write(&body, binary.BigEndian, uint32(196608))
		body.WriteString("user\x00admin\x00\x00")
		var pkt bytes.Buffer
		_ = binary.Write(&pkt, binary.BigEndian, uint32(4+body.Len()))
		pkt.Write(body.Bytes())

		if _, err := conn.Write(pkt.Bytes()); err != nil {
			t.Fatalf("write failed: %v", err)
		}
		resp, _ := io.ReadAll(conn)
		if len(resp) == 0 || resp[0] != 'E' {
			t.Fatalf("expected PG ErrorResponse ('E') when requireSSL=true and tlsConfig=nil, got: %x", resp)
		}
		if !bytes.Contains(resp, []byte("SSL is required")) {
			t.Fatalf("expected SSL required message, got: %q", string(resp))
		}
	})

	// 2. SSLRequest when tlsConfig=nil must reply 'N' and close (not continue unencrypted startup).
	t.Run("SSLRequestWithNilTLSConfig", func(t *testing.T) {
		conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatalf("dial failed: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

		var sslReq [8]byte
		binary.BigEndian.PutUint32(sslReq[0:4], 8)
		binary.BigEndian.PutUint32(sslReq[4:8], 80877103)
		if _, err := conn.Write(sslReq[:]); err != nil {
			t.Fatalf("write failed: %v", err)
		}
		var reply [1]byte
		if _, err := io.ReadFull(conn, reply[:]); err != nil {
			t.Fatalf("read reply failed: %v", err)
		}
		if reply[0] != 'N' {
			t.Fatalf("expected 'N' reply for SSLRequest without TLSConfig, got %q", reply[0])
		}
		// Sending StartupMessage after 'N' must fail (connection closed or error), never 'R' (AuthOK).
		var body bytes.Buffer
		_ = binary.Write(&body, binary.BigEndian, uint32(196608))
		body.WriteString("user\x00admin\x00\x00")
		var pkt bytes.Buffer
		_ = binary.Write(&pkt, binary.BigEndian, uint32(4+body.Len()))
		pkt.Write(body.Bytes())
		_, _ = conn.Write(pkt.Bytes())

		rest, _ := io.ReadAll(conn)
		if bytes.Contains(rest, []byte{'R'}) {
			t.Fatalf("expected connection closed/rejected when requireSSL=true and tlsConfig=nil, got Auth response: %x", rest)
		}
	})
}

func TestPG_StartAddrClose_Race(t *testing.T) {
	srv, _ := setupTestPGServerP1(t)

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

func TestPG_CopyAuthEnabledEmptyUser_Denied(t *testing.T) {
	srv, coord := setupTestPGServerP1(t)
	authSvc := auth.NewAuthService(auth.Config{})
	coord.SetAuthService(authSvc, true)

	if err := srv.engine.CreateTable(&storage.TableSchema{
		Name: "copy_sec",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar, Nullable: true},
		},
	}); err != nil {
		t.Fatalf("create table failed: %v", err)
	}

	sessID := "pg-empty-user"
	cs, _ := coord.GetOrCreateSession(sessID)
	cs.Mu.Lock()
	cs.User = ""
	cs.Mu.Unlock()
	defer coord.CloseSession(sessID)

	stmt := &CopyStmt{
		TableName: "copy_sec",
	}

	// Test COPY FROM STDIN with empty user
	var buf bytes.Buffer
	clientRead, serverWrite := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&buf, clientRead)
	}()

	srv.handleCopyIn(serverWrite, stmt, sessID)
	_ = serverWrite.Close()
	<-done

	if !bytes.Contains(buf.Bytes(), []byte("permission denied")) {
		t.Fatalf("expected COPY IN with empty user when auth enabled to fail with permission denied, got: %q", buf.String())
	}

	// Test COPY TO STDOUT with empty user
	buf.Reset()
	clientRead2, serverWrite2 := net.Pipe()
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		_, _ = io.Copy(&buf, clientRead2)
	}()

	srv.handleCopyOut(serverWrite2, stmt, sessID)
	_ = serverWrite2.Close()
	<-done2

	if !bytes.Contains(buf.Bytes(), []byte("permission denied")) {
		t.Fatalf("expected COPY OUT with empty user when auth enabled to fail with permission denied, got: %q", buf.String())
	}
}

func TestPG_HandleConnectionPanicRecovery(t *testing.T) {
	srv, _ := setupTestPGServerP1(t)
	srv.coordinator = nil
	c1, c2 := net.Pipe()
	_ = c1.Close()

	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		srv.handleConnection(c2)
	}()
	if panicked {
		t.Fatalf("handleConnection leaked panic instead of recovering cleanly")
	}
}
