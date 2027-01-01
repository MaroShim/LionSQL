package runtime

import "testing"

func TestAdversarialV0993_ExtractLogicalDBFromTableName(t *testing.T) {
	// #17: non-dbo/non-public schemas with underscore DB names must not truncate to first segment.
	cases := []struct {
		in   string
		want string
	}{
		{"__db_my_db_dbo_orders", "my_db"},
		{"__db_my_db_public_orders", "my_db"},
		{"__db_my_db_custom_orders", ""},
		{"plain_orders", ""},
	}
	for _, tc := range cases {
		if got := extractLogicalDBFromTableName(tc.in); got != tc.want {
			t.Errorf("extractLogicalDBFromTableName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
