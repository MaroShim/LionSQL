package sqlutil

import "testing"

func TestMatchPOSIXRegex(t *testing.T) {
	tests := []struct {
		pattern string
		text    string
		ci      bool
		want    bool
		wantErr bool
	}{
		{"^abc", "abcdef", false, true, false},
		{"^abc", "ABCDEF", false, false, false},
		{"^abc", "ABCDEF", true, true, false},
		{"[0-9]+", "hello 123 world", false, true, false},
		{"[0-9]+", "hello world", false, false, false},
		{"[invalid", "test", false, false, true},
	}

	for _, tt := range tests {
		got, err := MatchPOSIXRegex(tt.pattern, tt.text, tt.ci)
		if (err != nil) != tt.wantErr {
			t.Errorf("MatchPOSIXRegex(%q, %q, %v) error = %v, wantErr %v", tt.pattern, tt.text, tt.ci, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("MatchPOSIXRegex(%q, %q, %v) = %v, want %v", tt.pattern, tt.text, tt.ci, got, tt.want)
		}
	}
}

func TestCompileCachedRegex_ReusesCompiledPattern(t *testing.T) {
	a, err := CompileCachedRegex("^reuse[0-9]+$")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b, err := CompileCachedRegex("^reuse[0-9]+$")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if a != b {
		t.Fatalf("expected cached *regexp.Regexp to be reused, got distinct instances")
	}
	if _, err := CompileCachedRegex("[bad"); err == nil {
		t.Fatalf("expected compile error for malformed pattern")
	}
}

func TestCompileCachedRegex_Bounded(t *testing.T) {
	for i := 0; i < MaxRegexCacheEntries*2; i++ {
		if _, err := CompileCachedRegex("^bounded" + string(rune('a'+i%26)) + "x" + itoa(i) + "$"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n := regexCacheLen(); n > MaxRegexCacheEntries {
			t.Fatalf("regex cache exceeded bound: %d > %d", n, MaxRegexCacheEntries)
		}
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(buf[pos:])
}

// regexCacheLen reports the current cache size (test hook).
func regexCacheLen() int {
	regexCacheMu.RLock()
	defer regexCacheMu.RUnlock()
	return len(regexCache)
}
