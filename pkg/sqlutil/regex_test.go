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
