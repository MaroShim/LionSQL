package proc

import (
	"lionsql/pkg/storage"
	"testing"
)

// TestJSON_Modify_RootArray_Replacement verifies that JSON_MODIFY on a root JSON array
// (e.g. '$[1]') modifies the element instead of silently returning the original document ([AUDIT-JSON-CACHE-BOUNDS-PATH-MUTATION-1]).
func TestJSON_Modify_RootArray_Replacement(t *testing.T) {
	doc := `[10, 20, 30]`
	path := `$[1]`
	newVal := storage.IntValue(99)

	res, err := modifyJSONByPath(doc, path, newVal)
	if err != nil {
		t.Fatalf("modifyJSONByPath failed: %v", err)
	}
	expected := `[10,99,30]`
	if res != expected {
		t.Fatalf("expected modified array %s, got %s", expected, res)
	}
}

// TestJSON_Modify_NestedArray_Replacement verifies that JSON_MODIFY with nested array indexing
// (e.g. '$.tags[0]') modifies the array element instead of creating a literal key "tags[0]".
func TestJSON_Modify_NestedArray_Replacement(t *testing.T) {
	doc := `{"tags": ["go", "rust"]}`
	path := `$.tags[0]`
	newVal := storage.StringValue("python")

	res, err := modifyJSONByPath(doc, path, newVal)
	if err != nil {
		t.Fatalf("modifyJSONByPath failed: %v", err)
	}
	expected := `{"tags":["python","rust"]}`
	if res != expected {
		t.Fatalf("expected modified nested array %s, got %s", expected, res)
	}
}
