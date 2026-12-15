package tds

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestTDS_BCP_PLPChunkLen_RejectsOversizedAllocation(t *testing.T) {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0xFFFF))             // PLP marker
	_ = binary.Write(&buf, binary.LittleEndian, uint64(0xFFFFFFFFFFFFFFFE)) // unknown total len
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0xFFFFFFFF))         // 4GB chunkLen!

	r := bytes.NewReader(buf.Bytes())
	col := storage.Column{
		Name:    "body",
		Type:    storage.TypeVarChar,
		RawType: "NVARCHAR(MAX)",
	}
	if _, err := readBCPColumnValue(r, col); err == nil {
		t.Fatal("expected readBCPColumnValue to reject oversized PLP chunkLen without allocating 4GB")
	}
}

func TestTDS_RequireSSL_CannotBypassViaDirectLogin7(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	srv := NewServer(":0", cat, eng)
	srv.SetCoordinator(coord)
	srv.SetRequireSSL(true)

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	sess := &ConnectionSession{
		SPID:       1,
		SessionID:  "tds-test-ssl",
		PacketSize: DefaultPacketSize,
	}
	pkt := &Packet{
		Type:    PacketLogin7,
		Status:  StatusEOM,
		Payload: make([]byte, 94),
	}

	done := make(chan bool, 1)
	go func() {
		done <- srv.handleLogin7(serverConn, pkt, sess)
	}()

	resp := make([]byte, 4096)
	_, _ = clientConn.Read(resp)

	if ok := <-done; ok {
		t.Fatal("expected handleLogin7 to reject plaintext connection when requireSSL is true")
	}
}

func TestTDS_BulkLoad_EnforcesRBAC(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	authSvc := auth.NewAuthService(auth.Config{})
	_, _ = authSvc.CreateLogin("readonly_u", "pw")
	_, _ = authSvc.CreateUser("readonly_u", "readonly_u")
	_ = authSvc.DenyTable("readonly_u", "secrets", auth.PrivInsert)

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	coord.SetAuthService(authSvc, true)
	defer coord.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "secrets",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	srv := NewServer(":0", cat, eng)
	srv.SetCoordinator(coord)
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	sess := &ConnectionSession{
		SPID:          1,
		SessionID:     "tds-rbac-test",
		UserName:      "readonly_u",
		authenticated: true,
		bulkTable:     "secrets",
		PacketSize:    DefaultPacketSize,
	}
	cs, _ := coord.GetOrCreateSession(sess.SessionID)
	cs.User = "readonly_u"

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleBulkLoad(serverConn, &Packet{Type: PacketBulkLoad, Payload: []byte{}}, sess)
	}()

	resp := make([]byte, 4096)
	n, _ := clientConn.Read(resp)
	<-done

	stripped := bytes.ToLower(bytes.ReplaceAll(resp[:n], []byte{0}, nil))
	if !bytes.Contains(stripped, []byte("permission")) && !bytes.Contains(stripped, []byte("denied")) {
		t.Fatalf("expected RBAC permission denied error on handleBulkLoad, got %q", string(stripped))
	}
}

func TestTDS_DateTime2RPC_PreservesTimeOfDay_AndMixedUUIDColumnDemotesToNVarChar(t *testing.T) {
	// 1. TypeDateTime2N with scale=7, date=2026-01-02 (days since 0001-01-01 = 739617), time=14:30:45 (52245 * 10^7 ticks)
	// 5 bytes time (scale=7) + 3 bytes date = 8 bytes
	var buf bytes.Buffer
	buf.WriteByte(7) // scale
	buf.WriteByte(8) // actualLen
	ticks := uint64(14*3600+30*60+45) * 10000000
	for i := 0; i < 5; i++ {
		buf.WriteByte(byte(ticks >> (8 * i)))
	}
	days := uint32(739617)
	buf.WriteByte(byte(days))
	buf.WriteByte(byte(days >> 8))
	buf.WriteByte(byte(days >> 16))

	val, err := readRPCValue(bytes.NewReader(buf.Bytes()), TypeDateTime2N)
	if err != nil {
		t.Fatalf("readRPCValue(TypeDateTime2N) failed: %v", err)
	}
	if s, ok := val.(string); !ok || !bytes.Contains([]byte(s), []byte("14:30:45")) {
		t.Fatalf("expected time-of-day 14:30:45 in decoded DATETIME2, got %#v", val)
	}

	// 2. Mixed VARCHAR column: row 0 is UUID string, row 1 is non-UUID string -> must demote to TypeNVarChar
	eng := memengine.New()
	defer eng.Close()
	srv := NewServer(":0", catalog.New(eng), eng)
	res := &engine.QueryResult{
		Columns: []string{"mixed_col"},
		Rows: []map[string]any{
			{"mixed_col": "a92f7112-4b2c-47ca-b2bd-6180145f96a6"},
			{"mixed_col": "legacy-id-42"},
		},
	}
	infos := srv.inferColumnInfosWithQuery(res, "")
	if len(infos) != 1 || infos[0].Type != TypeNVarChar {
		t.Fatalf("expected mixed UUID/non-UUID column to demote to TypeNVarChar (0xE7), got %+v", infos)
	}
}
