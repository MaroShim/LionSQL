package ast

import "testing"

func TestP2_FormatIdentPath_QuotedDot(t *testing.T) {
	in := `"my.schema"."my.table"`
	got := FormatIdentPath(in)
	if got != in {
		t.Fatalf("expected %q to remain intact, got %q", in, got)
	}
}
