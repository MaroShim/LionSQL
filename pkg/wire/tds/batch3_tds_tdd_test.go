package tds

import (
	"context"
	"net"
	"testing"
)

func TestBatch3_TDS_TruncatedLogin7AndInvalidRPC(t *testing.T) {
	srv := &Server{}
	sess := &ConnectionSession{}

	if err := srv.parseLogin7([]byte{1, 2, 3, 4}, sess); err == nil {
		t.Fatalf("expected error on truncated Login7 packet (< 94 bytes), got nil")
	}

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	respCh := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 4096)
		n, _ := c2.Read(buf)
		respCh <- buf[:n]
	}()

	srv.handleRPC(c1, &Packet{Type: PacketRPC, Payload: []byte{0x01, 0x02}}, sess, context.Background())
	resp := <-respCh
	// TDS packet header is 8 bytes; token stream starts at byte 8. TokenError is 0xAA.
	if len(resp) <= 8 || resp[8] != TokenError {
		t.Fatalf("expected TokenError (0xAA) on invalid RPC payload, got %x", resp)
	}
}
