package dbmail

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"testing"

	"lionsql/pkg/tlsutil"
)

func TestHelpers_ToInt64AndToString(t *testing.T) {
	if toInt64(int(5)) != 5 || toInt64(int32(6)) != 6 || toInt64(int64(7)) != 7 || toInt64(float64(8.9)) != 8 || toInt64("42") != 42 {
		t.Fatalf("unexpected toInt64 conversion")
	}
	if toInt64("not-a-number") != 0 || toInt64(struct{}{}) != 0 {
		t.Fatalf("expected 0 for invalid toInt64 inputs")
	}
	if toString(nil) != "" || toString("abc") != "abc" || toString(123) != "123" {
		t.Fatalf("unexpected toString conversion")
	}
}

func TestDefaultSendMail_PlainSMTPFlowAndErrors(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	received := make(chan string, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		_, _ = fmt.Fprintf(conn, "220 localhost ESMTP Mock\r\n")
		var body strings.Builder
		inData := false
		for {
			line, readErr := r.ReadString('\n')
			if readErr != nil {
				break
			}
			if inData {
				if strings.TrimSpace(line) == "." {
					inData = false
					_, _ = fmt.Fprintf(conn, "250 OK\r\n")
					continue
				}
				body.WriteString(line)
				continue
			}
			upper := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO"):
				_, _ = fmt.Fprintf(conn, "250-localhost\r\n250 OK\r\n")
			case strings.HasPrefix(upper, "MAIL FROM"):
				_, _ = fmt.Fprintf(conn, "250 OK\r\n")
			case strings.HasPrefix(upper, "RCPT TO"):
				_, _ = fmt.Fprintf(conn, "250 OK\r\n")
			case upper == "DATA":
				inData = true
				_, _ = fmt.Fprintf(conn, "354 End data with <CR><LF>.<CR><LF>\r\n")
			case upper == "QUIT":
				_, _ = fmt.Fprintf(conn, "221 Bye\r\n")
				received <- body.String()
				return
			default:
				_, _ = fmt.Fprintf(conn, "250 OK\r\n")
			}
		}
	}()

	w := NewWorker(Config{
		SMTPHost: "127.0.0.1",
		UseTLS:   false,
	}, nil)
	msg := []byte("Subject: Test\r\n\r\nHello World")
	if err := w.defaultSendMail(ln.Addr().String(), nil, "from@test.local", []string{"to@test.local"}, msg); err != nil {
		t.Fatalf("defaultSendMail plain failed: %v", err)
	}
	gotBody := <-received
	if !strings.Contains(gotBody, "Hello World") {
		t.Fatalf("expected mock SMTP server to receive body, got %q", gotBody)
	}

	// Non-listening port with UseTLS=true should fail closed on dial
	wTLS := NewWorker(Config{SMTPHost: "127.0.0.1", UseTLS: true}, nil)
	if err := wTLS.defaultSendMail("127.0.0.1:1", smtp.PlainAuth("", "u", "p", "127.0.0.1"), "a@b", []string{"c@d"}, msg); err == nil {
		t.Fatalf("expected dial error on closed port")
	}

	// Start/Stop lifecycle when already running
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wLoop := NewWorker(Config{SMTPHost: "127.0.0.1"}, nil)
	if err := wLoop.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := wLoop.Start(ctx); err == nil {
		t.Fatalf("expected error starting already-running worker")
	}
	wLoop.Stop()

	// sqlDBClient.Close idempotency on nil db
	sqlCli := NewSQLDBClient(nil)
	if err := sqlCli.Close(); err != nil {
		t.Fatalf("expected nil Close error on nil sql.DB, got %v", err)
	}
}

func TestDefaultSendMail_STARTTLSFailureOnInvalidUpgrade(t *testing.T) {
	// Server advertises STARTTLS, then sends invalid TLS bytes -> defaultSendMail fails on StartTLS
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		_, _ = fmt.Fprintf(conn, "220 localhost ESMTP Mock\r\n")
		for {
			line, readErr := r.ReadString('\n')
			if readErr != nil {
				return
			}
			upper := strings.ToUpper(strings.TrimSpace(line))
			if strings.HasPrefix(upper, "EHLO") {
				_, _ = fmt.Fprintf(conn, "250-localhost\r\n250 STARTTLS\r\n")
			} else if upper == "STARTTLS" {
				_, _ = fmt.Fprintf(conn, "220 Ready to start TLS\r\n")
				_, _ = conn.Write([]byte("NOT_A_VALID_TLS_SERVER_HELLO\r\n"))
				return
			}
		}
	}()

	// Also verify tlsutil self-signed cert can be constructed cleanly
	if _, tlsErr := tlsutil.NewSelfSignedTLSConfig(); tlsErr != nil {
		t.Fatalf("NewSelfSignedTLSConfig: %v", tlsErr)
	}
	_ = tls.VersionTLS12

	w := NewWorker(Config{SMTPHost: "127.0.0.1", UseTLS: true}, nil)
	if err := w.defaultSendMail(ln.Addr().String(), nil, "a@b", []string{"c@d"}, []byte("hi")); err == nil {
		t.Fatalf("expected starttls failure on invalid TLS handshake")
	}
}

type stubDBClient struct {
	queryFn func(ctx context.Context, query string) ([]map[string]any, error)
	execFn  func(ctx context.Context, query string) (int64, error)
}

func (s *stubDBClient) Query(ctx context.Context, query string) ([]map[string]any, error) {
	return s.queryFn(ctx, query)
}

func (s *stubDBClient) Exec(ctx context.Context, query string) (int64, error) {
	return s.execFn(ctx, query)
}

func (s *stubDBClient) Close() error { return nil }

func TestWorker_NextLogIDParseAndDispatchErrors(t *testing.T) {
	ctx := context.Background()

	// nextLogID initializes from MAX(log_id) query
	w := NewWorker(Config{SMTPHost: "127.0.0.1"}, &stubDBClient{
		queryFn: func(ctx context.Context, query string) ([]map[string]any, error) {
			return []map[string]any{{"max_id": int64(50)}}, nil
		},
		execFn: func(ctx context.Context, query string) (int64, error) { return 1, nil },
	})
	if id := w.nextLogID(ctx); id != 51 {
		t.Fatalf("expected nextLogID 51, got %d", id)
	}
	if id := w.nextLogID(ctx); id != 52 {
		t.Fatalf("expected nextLogID 52, got %d", id)
	}

	// nextLogID handles query error gracefully
	wErr := NewWorker(Config{SMTPHost: "127.0.0.1"}, &stubDBClient{
		queryFn: func(ctx context.Context, query string) ([]map[string]any, error) {
			return nil, fmt.Errorf("db error")
		},
		execFn: func(ctx context.Context, query string) (int64, error) { return 0, nil },
	})
	if id := wErr.nextLogID(ctx); id != 1 {
		t.Fatalf("expected nextLogID fallback to 1 on query error, got %d", id)
	}

	// parseMailItem + parseEmailList with header injection sanitization
	item := parseMailItem(map[string]any{
		"mailitem_id":           int64(7),
		"profile_name":          "default",
		"recipients":            "a@b.com; c@d.com\r\nBcc: evil@x.com",
		"copy_recipients":       "cc@b.com",
		"blind_copy_recipients": "bcc@b.com",
		"from_address":          "noreply@b.com",
		"reply_to":              "reply@b.com",
		"subject":               "Alert",
		"body":                  "<b>Hi</b>",
		"body_format":           "HTML",
		"importance":            "High",
		"sensitivity":           "Private",
		"file_attachments":      "",
	})
	if item.ID != 7 || item.BodyFormat != "HTML" || item.Importance != "High" {
		t.Fatalf("unexpected parseMailItem result: %+v", item)
	}
	recips := parseEmailList(item.Recipients)
	if len(recips) != 2 || strings.Contains(recips[1], "\r") || strings.Contains(recips[1], "\n") {
		t.Fatalf("expected sanitized 2 recipients, got %v", recips)
	}
}
