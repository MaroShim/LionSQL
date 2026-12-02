package tds

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"net"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/tlsutil"
)

func TestTDS_E2E_Regressions(t *testing.T) {
	// 1. TypeDateTimeOffsetN (0x2B) binary RPC parameter decoding
	t.Run("DecodeTypeDateTimeOffsetN", func(t *testing.T) {
		// 2026-12-02 is 20789 days after 1970-01-01; 1970-01-01 is 719162 days after 0001-01-01.
		days := uint32(719162 + 20789)
		ticks := uint64(10*3600) * 10000000

		var buf bytes.Buffer
		buf.WriteByte(7)
		buf.WriteByte(10)
		for i := 0; i < 5; i++ {
			buf.WriteByte(byte(ticks >> (8 * i)))
		}
		buf.WriteByte(byte(days))
		buf.WriteByte(byte(days >> 8))
		buf.WriteByte(byte(days >> 16))
		_ = binary.Write(&buf, binary.LittleEndian, int16(0))

		val, err := readRPCValue(bytes.NewReader(buf.Bytes()), TypeDateTimeOffsetN)
		if err != nil {
			t.Fatalf("readRPCValue(TypeDateTimeOffsetN) failed: %v", err)
		}
		if val != "2026-12-02 10:00:00" {
			t.Fatalf("expected '2026-12-02 10:00:00', got %q", val)
		}
	})

	// 2. TDS 7.x Prelogin TLS handshake caps at TLS 1.2 for tedious compatibility
	t.Run("PreloginCapsTLS12", func(t *testing.T) {
		eng := memengine.New()
		cat := catalog.New(eng)
		srv := NewServer("127.0.0.1:0", cat, eng)
		tlsCfg, err := tlsutil.NewSelfSignedTLSConfig()
		if err != nil {
			t.Fatalf("NewSelfSignedTLSConfig failed: %v", err)
		}
		srv.mu.Lock()
		srv.tlsConfig = tlsCfg
		srv.mu.Unlock()

		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		sess := &ConnectionSession{SPID: 1, SessionID: "tds-tls-test"}
		preloginPkt := &Packet{
			Type:    PacketPrelogin,
			Payload: BuildPreloginResponse(EncryptOn),
		}

		serverErrCh := make(chan error, 1)
		go func() {
			_, hErr := srv.handlePrelogin(sConn, preloginPkt, sess)
			serverErrCh <- hErr
		}()

		respPkt, err := ReadPacket(cConn)
		if err != nil {
			t.Fatalf("ReadPacket prelogin resp failed: %v", err)
		}
		if respPkt.Type != PacketTabular {
			t.Fatalf("expected PacketTabular, got 0x%02X", respPkt.Type)
		}

		clientHS := NewTDSHandshakeConn(cConn, 0)
		tlsClient := tls.Client(clientHS, &tls.Config{
			InsecureSkipVerify: true,
			MinVersion:         tls.VersionTLS12,
			MaxVersion:         tls.VersionTLS13,
		})
		if err := tlsClient.Handshake(); err != nil {
			t.Fatalf("client TLS handshake failed: %v", err)
		}
		if ver := tlsClient.ConnectionState().Version; ver != tls.VersionTLS12 {
			t.Fatalf("expected negotiated TLS 1.2 (0x%04x), got 0x%04x", tls.VersionTLS12, ver)
		}
		if sErr := <-serverErrCh; sErr != nil {
			t.Fatalf("server handlePrelogin failed: %v", sErr)
		}
	})
}
