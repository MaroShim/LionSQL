package ast

import "testing"

func TestFormatIdentPath_ReservedKeywords(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"id", "id"},
		{"repo_id", "repo_id"},
		{"*", "*"},
		{"index", `"index"`},
		{"order", `"order"`},
		{"issue.index", `issue."index"`},
		{`"index"`, `"index"`},
		{"a b", `"a b"`},
	}
	for _, tc := range cases {
		if got := FormatIdentPath(tc.in); got != tc.want {
			t.Errorf("FormatIdentPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	col := &ColumnRefExpr{Name: "index"}
	if got := col.String(); got != `"index"` {
		t.Fatalf("ColumnRefExpr{Name: \"index\"}.String() = %q, want %q", got, `"index"`)
	}
}
