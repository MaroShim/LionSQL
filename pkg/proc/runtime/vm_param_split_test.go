package runtime

import (
	"reflect"
	"testing"
)

func TestParseSpParamNames_DecimalAndCommaDefault(t *testing.T) {
	decl := "@a DECIMAL(10, 2), @b VARCHAR(20) = 'x,y', @c INT = 1, @d NUMERIC(18,4) OUTPUT"
	got := parseSpParamNames(decl)
	want := []string{"@a", "@b", "@c", "@d"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseSpParamNames(%q) = %v, want %v", decl, got, want)
	}
}
