package proc_test

import (
	"testing"

	"lionsql/pkg/proc"
)

func TestTrim_CommaAndFromSyntax(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{
			name: "single_arg_whitespace",
			sql:  "SELECT TRIM('  hello  ');",
			want: "hello",
		},
		{
			name: "comma_separated_cutset_str",
			sql:  "SELECT TRIM('x', 'xxhelloxx');",
			want: "hello",
		},
		{
			name: "btrim_str_cutset",
			sql:  "SELECT BTRIM('xxhelloxx', 'x');",
			want: "hello",
		},
		{
			name: "ansi_from_cutset_from_str",
			sql:  "SELECT TRIM('x' FROM 'xxhelloxx');",
			want: "hello",
		},
		{
			name: "ansi_both_cutset_from_str",
			sql:  "SELECT TRIM(BOTH 'x' FROM 'xxhelloxx');",
			want: "hello",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stmt, err := proc.ParseSQL(tc.sql)
			if err != nil {
				t.Fatalf("ParseSQL(%q) failed: %v", tc.sql, err)
			}
			sel, ok := stmt.(*proc.GeneralSelectStmt)
			if !ok || len(sel.Projections) != 1 {
				t.Fatalf("unexpected AST for %q: %T", tc.sql, stmt)
			}
			val, err := proc.EvalRowExpr(sel.Projections[0].Expr, nil, nil)
			if err != nil {
				t.Fatalf("EvalRowExpr(%q) failed: %v", tc.sql, err)
			}
			got, ok := val.(string)
			if !ok || got != tc.want {
				t.Fatalf("EvalRowExpr(%q) = %#v (%T), want %q", tc.sql, val, val, tc.want)
			}
		})
	}
}
