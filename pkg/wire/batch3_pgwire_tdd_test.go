package wire

import (
	"net"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestBatch3_PGWire_TxPortalReexecuteNoError(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer(":0", cat, eng)

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	errCh := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 4096)
		n, _ := c2.Read(buf)
		errCh <- buf[:n]
	}()

	stmt := &PreparedStatement{Name: "s_begin", Query: "BEGIN"}
	portal := &Portal{Name: "p_begin", Statement: stmt}
	payload := append([]byte("p_begin\x00"), 0, 0, 0, 0)
	srv.handleExecute(c1, payload, map[string]*Portal{"p_begin": portal}, "sess_tx_reexec")
	firstResp := <-errCh
	if len(firstResp) == 0 || firstResp[0] != 'C' {
		t.Fatalf("expected CommandComplete ('C') on first BEGIN execute, got %q", firstResp)
	}

	go func() {
		buf := make([]byte, 4096)
		n, _ := c2.Read(buf)
		errCh <- buf[:n]
	}()
	srv.handleExecute(c1, payload, map[string]*Portal{"p_begin": portal}, "sess_tx_reexec")
	secondResp := <-errCh
	if len(secondResp) > 0 && secondResp[0] == 'E' {
		t.Fatalf("expected non-error on second BEGIN portal execute, got ErrorResponse: %q", secondResp)
	}
}
