package sqlutil

import "testing"

func TestScanAndRewriteOutsideQuotes(t *testing.T) {
	input := `SELECT 'a := b', "c := d", [e := f], /* := */ x := 1 -- := end` + "\n" + `y := 2`

	var positions []int
	ScanOutsideQuotes(input, func(i int) (int, bool) {
		if i+1 < len(input) && input[i] == ':' && input[i+1] == '=' {
			positions = append(positions, i)
			return 2, false
		}
		return 0, false
	})
	if len(positions) != 2 {
		t.Fatalf("expected 2 := occurrences outside quotes/comments/brackets, got %d: %v", len(positions), positions)
	}

	out, changed := RewriteOutsideQuotes(input, func(i int) (string, int, bool) {
		if i+1 < len(input) && input[i] == ':' && input[i+1] == '=' {
			return "=", 2, true
		}
		return "", 0, false
	})
	want := `SELECT 'a := b', "c := d", [e := f], /* := */ x = 1 -- := end` + "\n" + `y = 2`
	if !changed || out != want {
		t.Fatalf("RewriteOutsideQuotes:\ngot:  %q\nwant: %q\nchanged=%v", out, want, changed)
	}

	// Escaped quotes must not prematurely close literal mode.
	esc := `'it''s := ok' x := 3`
	escOut, escChanged := RewriteOutsideQuotes(esc, func(i int) (string, int, bool) {
		if i+1 < len(esc) && esc[i] == ':' && esc[i+1] == '=' {
			return "=", 2, true
		}
		return "", 0, false
	})
	if !escChanged || escOut != `'it''s := ok' x = 3` {
		t.Fatalf("escaped quote rewrite failed: %q (changed=%v)", escOut, escChanged)
	}
}
