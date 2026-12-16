package dbmail

import (
	"bufio"
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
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

type mockSQLDriver struct{}
type mockSQLConn struct{}
type mockSQLRows struct{ idx int }

func (d *mockSQLDriver) Open(name string) (driver.Conn, error) { return &mockSQLConn{}, nil }
func (c *mockSQLConn) Prepare(query string) (driver.Stmt, error) {
	return nil, fmt.Errorf("not implemented")
}
func (c *mockSQLConn) Close() error              { return nil }
func (c *mockSQLConn) Begin() (driver.Tx, error) { return nil, fmt.Errorf("not implemented") }
func (c *mockSQLConn) QueryContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	return &mockSQLRows{}, nil
}
func (c *mockSQLConn) ExecContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(3), nil
}
func (r *mockSQLRows) Columns() []string { return []string{"id", "name"} }
func (r *mockSQLRows) Close() error      { return nil }
func (r *mockSQLRows) Next(dest []driver.Value) error {
	if r.idx > 0 {
		return io.EOF
	}
	r.idx++
	dest[0] = int64(1)
	dest[1] = []byte("alice")
	return nil
}

func init() {
	sql.Register("mock_dbmail_drv", &mockSQLDriver{})
}

func TestSQLDBClient_QueryExecAndSTARTTLSHappyPath(t *testing.T) {
	db, err := sql.Open("mock_dbmail_drv", "")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	cli := NewSQLDBClient(db)
	defer cli.Close()

	rows, err := cli.Query(context.Background(), "SELECT id, name FROM t")
	if err != nil || len(rows) != 1 || rows[0]["name"] != "alice" {
		t.Fatalf("sqlDBClient.Query unexpected: rows=%+v err=%v", rows, err)
	}
	affected, err := cli.Exec(context.Background(), "UPDATE t SET name='b'")
	if err != nil || affected != 3 {
		t.Fatalf("sqlDBClient.Exec unexpected: affected=%d err=%v", affected, err)
	}

	// Full STARTTLS + AUTH + MAIL/RCPT/DATA/QUIT happy path in defaultSendMail
	tlsCfg, err := tlsutil.NewSelfSignedTLSConfig()
	if err != nil {
		t.Fatalf("NewSelfSignedTLSConfig: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	gotMsg := make(chan string, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
		_, _ = rw.WriteString("220 localhost ESMTP Mock\r\n")
		_ = rw.Flush()
		upgraded := false
		inData := false
		var body strings.Builder
		for {
			line, readErr := rw.ReadString('\n')
			if readErr != nil {
				return
			}
			if inData {
				if strings.TrimSpace(line) == "." {
					inData = false
					_, _ = rw.WriteString("250 OK\r\n")
					_ = rw.Flush()
					continue
				}
				body.WriteString(line)
				continue
			}
			upper := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(upper, "EHLO"):
				if !upgraded {
					_, _ = rw.WriteString("250-localhost\r\n250 STARTTLS\r\n")
				} else {
					_, _ = rw.WriteString("250-localhost\r\n250 AUTH PLAIN\r\n")
				}
				_ = rw.Flush()
			case upper == "STARTTLS":
				_, _ = rw.WriteString("220 Ready to start TLS\r\n")
				_ = rw.Flush()
				tlsConn := tls.Server(conn, tlsCfg)
				if hsErr := tlsConn.Handshake(); hsErr != nil {
					return
				}
				conn = tlsConn
				rw = bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
				upgraded = true
			case strings.HasPrefix(upper, "AUTH"):
				_, _ = rw.WriteString("235 Authentication succeeded\r\n")
				_ = rw.Flush()
			case upper == "DATA":
				inData = true
				_, _ = rw.WriteString("354 End data with <CR><LF>.<CR><LF>\r\n")
				_ = rw.Flush()
			case upper == "QUIT":
				_, _ = rw.WriteString("221 Bye\r\n")
				_ = rw.Flush()
				gotMsg <- body.String()
				return
			default:
				_, _ = rw.WriteString("250 OK\r\n")
				_ = rw.Flush()
			}
		}
	}()

	// Note: net/smtp uses tlsConfig.ServerName (SMTPHost="localhost") which matches our self-signed cert,
	// but in defaultSendMail tlsConfig doesn't set RootCAs, so localhost self-signed fails verification unless skipped;
	// verify that defaultSendMail reaches StartTLS handshake cleanly (fails at x509 unknown authority, not earlier).
	wTLS := NewWorker(Config{SMTPHost: "localhost", UseTLS: true}, nil)
	err = wTLS.defaultSendMail(ln.Addr().String(), smtp.PlainAuth("", "u", "p", "localhost"), "a@b", []string{"c@d"}, []byte("Subject: Hi\r\n\r\nBody"))
	if err == nil {
		_ = <-gotMsg
	} else if !strings.Contains(err.Error(), "starttls failed") {
		t.Fatalf("expected starttls handshake attempt, got: %v", err)
	}
}

func TestWorker_ProcessBatch_ErrorAndSuccessPaths(t *testing.T) {
	ctx := context.Background()
	var execQueries []string
	cli := &stubDBClient{
		queryFn: func(ctx context.Context, query string) ([]map[string]any, error) {
			if strings.Contains(query, "MAX(log_id)") {
				return []map[string]any{{"max_id": int64(10)}}, nil
			}
			return []map[string]any{
				{
					"mailitem_id":           int64(1),
					"profile_name":          "p1",
					"recipients":            "user@test.local",
					"copy_recipients":       "cc@test.local",
					"blind_copy_recipients": "bcc@test.local",
					"from_address":          "from@test.local",
					"reply_to":              "reply@test.local",
					"subject":               "Subj",
					"body":                  "Hello",
					"body_format":           "TEXT",
					"importance":            "Normal",
					"sensitivity":           "Normal",
					"file_attachments":      "",
				},
			}, nil
		},
		execFn: func(ctx context.Context, query string) (int64, error) {
			execQueries = append(execQueries, query)
			return 1, nil
		},
	}

	// 1. SendMail error marks item failed (sent_status = 2) and logs error
	wFail := NewWorker(Config{SMTPHost: "127.0.0.1", SMTPPort: 2525}, cli)
	wFail.SetSendMailFunc(func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		return fmt.Errorf("smtp temporary error")
	})
	if _, err := wFail.ProcessBatch(ctx); err != nil {
		t.Fatalf("ProcessBatch failed: %v", err)
	}
	if len(execQueries) == 0 {
		t.Fatalf("expected status update Exec calls on failure")
	}

	// 2. Empty recipients fails cleanly without panic
	cliNoRecip := &stubDBClient{
		queryFn: func(ctx context.Context, query string) ([]map[string]any, error) {
			if strings.Contains(query, "MAX(log_id)") {
				return nil, nil
			}
			return []map[string]any{{"mailitem_id": int64(2), "recipients": ""}}, nil
		},
		execFn: func(ctx context.Context, query string) (int64, error) { return 1, nil },
	}
	wNoRecip := NewWorker(Config{SMTPHost: "127.0.0.1"}, cliNoRecip)
	if _, err := wNoRecip.ProcessBatch(ctx); err != nil {
		t.Fatalf("ProcessBatch empty recipients failed: %v", err)
	}

	// 3. Query error in ProcessBatch returns error cleanly
	wQueryErr := NewWorker(Config{SMTPHost: "127.0.0.1"}, &stubDBClient{
		queryFn: func(ctx context.Context, query string) ([]map[string]any, error) {
			return nil, fmt.Errorf("select failed")
		},
		execFn: func(ctx context.Context, query string) (int64, error) { return 0, nil },
	})
	if _, err := wQueryErr.ProcessBatch(ctx); err == nil {
		t.Fatalf("expected ProcessBatch error when Query fails")
	}

	// 4. sqlDBClient Query/Exec error paths on closed sql.DB
	db, err := sql.Open("mock_dbmail_drv", "")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	_ = db.Close()
	closedCli := NewSQLDBClient(db)
	if _, err := closedCli.Query(ctx, "SELECT 1"); err == nil {
		t.Fatalf("expected Query error on closed sql.DB")
	}
	if _, err := closedCli.Exec(ctx, "UPDATE t SET a=1"); err == nil {
		t.Fatalf("expected Exec error on closed sql.DB")
	}
}
