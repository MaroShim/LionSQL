package wire

import (
	"bytes"
	"strings"
	"testing"
)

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
