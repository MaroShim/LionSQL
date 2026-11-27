package sqlutil

import (
	"testing"
)

// TestMatchLike_UnclosedBracket_LiteralFallback verifies that an unclosed opening bracket '['
// without a matching ']' degrades gracefully to literal bracket matching instead of failing unconditionally
// or triggering degenerate backtracking ([AUDIT-LIKE-BRACKET-DECIMAL-MODULO-FAILSAFE-1]).
func TestMatchLike_UnclosedBracket_LiteralFallback(t *testing.T) {
	// 1. Literal unclosed bracket pattern: "[abc" should match "[abc"
	if !MatchLike("[abc", "[abc", false) {
		t.Fatalf("expected '[abc' pattern to match literal '[abc'")
	}

	// 2. Unclosed bracket with wildcard prefix: "%[test" should match "hello[test"
	if !MatchLike("%[test", "hello[test", false) {
		t.Fatalf("expected '%%[test' pattern to match 'hello[test'")
	}
}
