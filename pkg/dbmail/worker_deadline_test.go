package dbmail

import (
	"errors"
	"net"
	"testing"
	"time"
)

func TestDefaultSendMail_StalledServerHitsIODeadline(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	// Accept connection and never send SMTP greeting so SetDeadline must abort it.
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	defer func() {
		select {
		case c := <-accepted:
			_ = c.Close()
		default:
		}
	}()

	origTimeout := smtpIOTimeout
	smtpIOTimeout = 50 * time.Millisecond
	defer func() { smtpIOTimeout = origTimeout }()

	w := &Worker{cfg: Config{SMTPHost: "127.0.0.1", UseTLS: false}}
	sendErr := w.defaultSendMail(ln.Addr().String(), nil, "a@b.com", []string{"c@d.com"}, []byte("Subject: hi\r\n\r\nhi"))
	if sendErr == nil {
		t.Fatalf("expected timeout error from stalled SMTP server")
	}
	var netErr net.Error
	if !errors.As(sendErr, &netErr) || !netErr.Timeout() {
		t.Fatalf("expected net.Error timeout, got: %v", sendErr)
	}
}
