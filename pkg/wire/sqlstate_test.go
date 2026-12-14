package wire

import (
	"bytes"
	"context"
	"fmt"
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
