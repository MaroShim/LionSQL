package wire

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"

	"lionsql/pkg/storage"
)

func TestWriteErrorFromErr_SentinelPriority(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("custom wrapper: %w", storage.ErrSerializationFailure), "40001"},
		{fmt.Errorf("custom wrapper: %w", storage.ErrUniqueViolation), "23505"},
		{fmt.Errorf("custom wrapper: %w", storage.ErrForeignKeyViolation), "23503"},
		{fmt.Errorf("custom wrapper: %w", storage.ErrNotNullViolation), "23502"},
		{fmt.Errorf("custom wrapper: %w", storage.ErrCheckViolation), "23514"},
		{fmt.Errorf("custom wrapper: %w", storage.ErrDivisionByZero), "22012"},
		{fmt.Errorf("custom wrapper: %w", context.DeadlineExceeded), "57014"},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		if err := WriteErrorFromErr(&buf, tc.err); err != nil {
			t.Fatalf("WriteErrorFromErr(%v) failed: %v", tc.err, err)
		}
		if !bytes.Contains(buf.Bytes(), []byte("C"+tc.want+"\x00")) {
			t.Fatalf("WriteErrorFromErr(%v) missing SQLSTATE %s in payload %q", tc.err, tc.want, strings.ReplaceAll(buf.String(), "\x00", "\\0"))
		}
	}
}

func TestWriteError_SQLStateMapping(t *testing.T) {
	cases := []struct {
		msg  string
		want string
	}{
		{"table already exists: django_migrations", "42P07"},
		{"index already exists: idx_foo", "42P07"},
		{`insert error on users: key already exists (primary key constraint): key "1" in table "users"`, "23505"},
		{"duplicate key value violates unique constraint", "23505"},
		{"table does not exist: missing_tbl", "42P01"},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		if err := WriteError(&buf, tc.msg); err != nil {
			t.Fatalf("WriteError(%q) failed: %v", tc.msg, err)
		}
		if !bytes.Contains(buf.Bytes(), []byte("C"+tc.want+"\x00")) {
			t.Fatalf("WriteError(%q) missing SQLSTATE %s in payload %q", tc.msg, tc.want, strings.ReplaceAll(buf.String(), "\x00", "\\0"))
		}
	}
}

func TestWire_TruncatedPackets_ProtocolViolation(t *testing.T) {
	srv := &Server{}
	stmts := NewPreparedStatementCache(16)
	portals := make(map[string]*Portal)

	runTruncated := func(name string, fn func(net.Conn)) {
		t.Helper()
		client, server := net.Pipe()
		done := make(chan []byte, 1)
		go func() {
			var buf [512]byte
			n, _ := client.Read(buf[:])
			_ = client.Close()
			done <- buf[:n]
		}()
		fn(server)
		_ = server.Close()
		resp := <-done
		if !bytes.Contains(resp, []byte("C08P01\x00")) {
			t.Fatalf("%s: expected SQLSTATE 08P01 in response %q", name, strings.ReplaceAll(string(resp), "\x00", "\\0"))
		}
	}

	// Parse missing numParamTypes
	runTruncated("Parse_missing_count", func(c net.Conn) {
		srv.handleParse(c, []byte("s1\x00SELECT 1\x00"), stmts, "sess1")
	})
	// Parse truncated paramTypes array (claims 1 param type, 0 bytes follow)
	runTruncated("Parse_truncated_types", func(c net.Conn) {
		srv.handleParse(c, []byte("s1\x00SELECT $1\x00\x00\x01"), stmts, "sess1")
	})

	stmts.Put("s1", &PreparedStatement{Name: "s1", Query: "SELECT 1"})
	// Bind missing numParams
	runTruncated("Bind_missing_numParams", func(c net.Conn) {
		srv.handleBind(c, []byte("p1\x00s1\x00\x00\x00"), stmts, portals)
	})
	// Bind truncated parameter value (numFormats=0, numParams=1, paramLen=10, 2 bytes follow)
	runTruncated("Bind_truncated_param_val", func(c net.Conn) {
		srv.handleBind(c, []byte("p1\x00s1\x00\x00\x00\x00\x01\x00\x00\x00\x0Aab"), stmts, portals)
	})
	// Execute missing maxRows
	runTruncated("Execute_missing_maxRows", func(c net.Conn) {
		srv.handleExecute(c, []byte("p1\x00\x00"), portals, "sess1")
	})
	_ = io.EOF
}
