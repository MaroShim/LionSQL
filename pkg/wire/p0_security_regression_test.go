package wire

import (
	"bytes"
	"io"
	"net"
	"testing"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestPGWire_CopyOut_EnforcesRBAC(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	authSvc := auth.NewAuthService(auth.Config{})
	_, _ = authSvc.CreateLogin("bob", "pw")
	_, _ = authSvc.CreateUser("bob", "bob")
	_ = authSvc.DenyTable("bob", "secrets", auth.PrivSelect)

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

	sessID := "pg-rbac-copy"
	cs, _ := coord.GetOrCreateSession(sessID)
	cs.User = "bob"

	srv := NewServer(":0", cat, eng)
	srv.SetCoordinator(coord)
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer serverConn.Close()
		srv.handleCopy(serverConn, "COPY secrets TO STDOUT", sessID)
	}()

	resp, _ := io.ReadAll(clientConn)
	<-done

	if len(resp) == 0 || resp[0] != 'E' || !bytes.Contains(bytes.ToLower(resp), []byte("permission")) {
		t.Fatalf("expected PGWire ErrorResponse with permission denied on COPY TO STDOUT, got %q", string(resp))
	}
}

func TestPGWire_TextParamLiteralNullString_NotConvertedToSQLNull(t *testing.T) {
	sv := decodeTextParamValue("null", 25) // TEXT OID
	if sv.IsNull || sv.SVal != "null" {
		t.Fatalf("expected non-NULL string 'null', got IsNull=%v SVal=%q", sv.IsNull, sv.SVal)
	}
	sqlLit := formatParamForSQL("null", 25, sv)
	if sqlLit != "'null'" {
		t.Fatalf("expected SQL literal `'null'`, got %q", sqlLit)
	}
}
