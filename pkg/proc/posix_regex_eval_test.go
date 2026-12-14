package proc

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestEvalPOSIXRegexOp(t *testing.T) {
	cases := []struct {
		name    string
		op      TokenType
		left    any
		right   any
		want    any
		wantOK  bool
		wantErr bool
	}{
		{"match_cs_true", TokenRegexMatch, "HelloWorld", "^Hello", true, true, false},
		{"match_cs_false", TokenRegexMatch, "HelloWorld", "^hello", false, true, false},
		{"bitwise_not_alias_true", TokenBitwiseNot, "abc123", "[0-9]+", true, true, false},
		{"match_ci_true", TokenRegexMatchCI, "HelloWorld", "^hello", true, true, false},
		{"not_match_cs_true", TokenNotRegexMatch, "HelloWorld", "^hello", true, true, false},
		{"not_match_ci_false", TokenNotRegexMatchCI, "HelloWorld", "^hello", false, true, false},
		{"storage_value_inputs", TokenRegexMatchCI, storage.StringValue("LionSQL"), storage.StringValue("lionsql"), true, true, false},
		{"null_left_nil", TokenRegexMatch, nil, "^a", nil, true, false},
		{"null_right_storage", TokenNotRegexMatchCI, "abc", storage.NullValue(storage.TypeVarChar), nil, true, false},
		{"invalid_regex_returns_error", TokenRegexMatch, "abc", "[unclosed", nil, true, true},
		{"non_regex_op_returns_false", TokenPlus, "a", "b", nil, false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := EvalPOSIXRegexOp(tc.op, tc.left, tc.right)
			if ok != tc.wantOK {
				t.Fatalf("EvalPOSIXRegexOp ok=%v, want %v", ok, tc.wantOK)
			}
			if tc.wantErr {
				if _, isErr := got.(error); !isErr {
					t.Fatalf("expected error result, got %T (%v)", got, got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("EvalPOSIXRegexOp = %v (%T), want %v (%T)", got, got, tc.want, tc.want)
			}
		})
	}
}

func TestEvalJSONBinaryOp(t *testing.T) {
	doc := `{"user":{"name":"Alice","roles":["admin","dev"]},"age":30}`
	cases := []struct {
		name   string
		op     TokenType
		left   any
		right  any
		want   any
		wantOK bool
	}{
		{"extract_field", TokenJSONExtract, doc, "age", "30", true},
		{"extract_text", TokenJSONExtractText, doc, "age", "30", true},
		{"extract_array_idx", TokenJSONExtractText, `["a","b","c"]`, 1, "b", true},
		{"path_text", TokenJSONPathText, doc, "{user,name}", "Alice", true},
		{"path_json", TokenJSONPath, doc, "{user,roles,0}", `"admin"`, true},
		{"contains_true", TokenJSONContains, `{"a":1,"b":2}`, `{"a":1}`, true, true},
		{"contained_true", TokenJSONContained, `{"a":1}`, `{"a":1,"b":2}`, true, true},
		{"key_exists", TokenJSONKeyExists, doc, "user", true, true},
		{"key_exists_any", TokenJSONKeyExistsAny, doc, "{missing,age}", true, true},
		{"key_exists_all", TokenJSONKeyExistsAll, doc, "{user,age}", true, true},
		{"null_propagation_left", TokenJSONExtractText, nil, "age", nil, true},
		{"null_propagation_right", TokenJSONContains, doc, storage.NullValue(storage.TypeVarChar), nil, true},
		{"non_json_op", TokenPlus, doc, "age", nil, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := EvalJSONBinaryOp(tc.op, tc.left, tc.right)
			if ok != tc.wantOK {
				t.Fatalf("EvalJSONBinaryOp ok=%v, want %v", ok, tc.wantOK)
			}
			if got != tc.want {
				t.Fatalf("EvalJSONBinaryOp = %v (%T), want %v (%T)", got, got, tc.want, tc.want)
			}
		})
	}
}
