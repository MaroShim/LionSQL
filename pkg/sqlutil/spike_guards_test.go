package sqlutil

import (
	"strings"
	"testing"
)

func TestArrayToStringAndTSHeadlineBounds(t *testing.T) {
	elems := make([]string, 2000)
	for i := range elems {
		elems[i] = "1"
	}
	delim := strings.Repeat("x", 10000)
	got := ArrayToString(elems, delim)
	if len(got) > 16*1024*1024 {
		t.Fatalf("ArrayToString exceeded 16MB cap: %d", len(got))
	}

	doc := strings.Repeat("a ", 500)
	opts := "startsel=" + strings.Repeat("x", 50000) + ",maxwords=500"
	hl := TSHeadline(doc, "a", opts)
	if len(hl) > 16*1024*1024 {
		t.Fatalf("TSHeadline exceeded 16MB cap: %d", len(hl))
	}
}
