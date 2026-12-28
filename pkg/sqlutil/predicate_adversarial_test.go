package sqlutil

import "testing"

func TestParseBinaryComparison_DoubleDashInsideLiteral(t *testing.T) {
	cmp, ok := ParseBinaryComparison("code = 'A--B'")
	if !ok {
		t.Fatalf("expected ParseBinaryComparison to succeed")
	}
	if cmp.RightRaw != "'A--B'" {
		t.Fatalf("expected RightRaw %q, got %q", "'A--B'", cmp.RightRaw)
	}

	cmp2, ok := ParseBinaryComparison("msg = '--ok'")
	if !ok {
		t.Fatalf("expected ParseBinaryComparison to succeed for '--ok'")
	}
	if cmp2.RightRaw != "'--ok'" {
		t.Fatalf("expected RightRaw %q, got %q", "'--ok'", cmp2.RightRaw)
	}

	// Trailing line comment outside quotes should still be stripped.
	cmp3, ok := ParseBinaryComparison("code = 'A--B' -- trailing comment")
	if !ok {
		t.Fatalf("expected ParseBinaryComparison to succeed with trailing comment")
	}
	if cmp3.RightRaw != "'A--B'" {
		t.Fatalf("expected RightRaw %q, got %q", "'A--B'", cmp3.RightRaw)
	}
}
