package api

import "testing"

func TestSanitizeResetHost_RejectsSQLInjectionAndControlChars(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"example.com:8090", "example.com:8090"},
		{"[::1]:8090", "[::1]:8090"},
		{"127.0.0.1:8090", "127.0.0.1:8090"},
		{"evil.com'; DROP TABLE users; --", "localhost"},
		{"evil.com\r\nX-Injected: 1", "localhost"},
		{"evil.com/path", "localhost"},
		{"", "localhost"},
	}
	for _, tc := range cases {
		if got := sanitizeResetHost(tc.in); got != tc.want {
			t.Fatalf("sanitizeResetHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
