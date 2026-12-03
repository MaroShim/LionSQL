package sqlutil

import "testing"

func TestExtractEqualityFilterDeep(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		cols []string
		want string
		ok   bool
	}{
		{"TopLevel", "SELECT * FROM t WHERE ct.relname = 'users'", []string{"ct.relname"}, "users", true},
		{"DerivedTable", "SELECT r.a FROM (SELECT 1 AS a FROM pg_class ct WHERE n.nspname = 'public' AND ct.relname = 'users') r", []string{"ct.relname"}, "users", true},
		{"NestedTwice", "SELECT * FROM (SELECT * FROM (SELECT 1 FROM x WHERE ct.relname = 'deep') a) b", []string{"ct.relname"}, "deep", true},
		{"NotPresent", "SELECT * FROM (SELECT 1 FROM x WHERE other = 'v') a", []string{"ct.relname"}, "", false},
		{"LiteralParenIgnored", "SELECT * FROM t WHERE note = '(SELECT' AND ct.relname = 'ok'", []string{"ct.relname"}, "ok", true},
		{"Empty", "", []string{"ct.relname"}, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ExtractEqualityFilterDeep(tc.sql, tc.cols...)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}
