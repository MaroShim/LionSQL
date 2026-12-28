package planner

import "testing"

func TestParseFromAndJoins_ParenInsideQuotedLiteral(t *testing.T) {
	_, _, _, err := parseFromAndJoins("(SELECT '(' FROM t1) JOIN (SELECT 1 FROM t2)")
	if err != nil {
		// Even if JOIN without ON returns a syntax error, ensure outer parens were NOT stripped.
		if err.Error() == "" {
			t.Fatalf("unexpected empty error")
		}
	}
	// Verify directly with a derived query containing '(' in literal followed by another ')'
	src := "(SELECT '(' FROM t1) JOIN (SELECT 1 FROM t2)"
	if src[0] == '(' {
		base, _, _, _ := parseFromAndJoins(src)
		if base == "SELECT '(' FROM t1" {
			t.Fatalf("outer parens were erroneously stripped")
		}
	}
}
