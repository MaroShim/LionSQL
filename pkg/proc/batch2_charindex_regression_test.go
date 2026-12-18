package proc

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestBatch2_CHARINDEX_CaseExpandingUnicode_NoPanic(t *testing.T) {
	// U+0390 ('ΐ') expands from 2 UTF-8 bytes to 6 bytes under strings.ToUpper,
	// which previously caused subSlice[:idx] out-of-bounds panic.
	res := evalStringBuiltin("CHARINDEX", []storage.Value{
		storage.StringValue("a"),
		storage.StringValue("ΐa"),
	})
	if res.IVal != 2 {
		t.Fatalf("CHARINDEX('a', 'ΐa') = %d, want 2", res.IVal)
	}
}
