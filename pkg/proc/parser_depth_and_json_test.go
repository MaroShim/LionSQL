package proc

import (
	"strings"
	"testing"

	"lionsql/pkg/storage"
)

func TestParser_ExprDepthLimit_FailClosed(t *testing.T) {
	deep := strings.Repeat("(", 200) + "1" + strings.Repeat(")", 200)
	p := NewParser(NewLexer(deep))
	_ = p.ParseExpr()
	if len(p.Errors()) == 0 {
		t.Fatalf("expected nesting depth error for 200 nested parens, got nil")
	}
	found := false
	for _, e := range p.Errors() {
		if strings.Contains(e, "nesting depth exceeds limit") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected nesting depth limit error, got: %v", p.Errors())
	}

	// Valid shallow nesting must still succeed.
	okExpr := strings.Repeat("(", 16) + "42" + strings.Repeat(")", 16)
	p2 := NewParser(NewLexer(okExpr))
	if expr := p2.ParseExpr(); expr == nil || len(p2.Errors()) > 0 {
		t.Fatalf("expected 16 nested parens to parse cleanly, got expr=%v errors=%v", expr, p2.Errors())
	}
}

func TestEvalJSONBuiltinWithErr_StrictPathReturnsErrorNotPanic(t *testing.T) {
	_, err := EvalBuiltinWithErr("JSON_VALUE", []storage.Value{
		storage.StringValue(`{"a":1}`),
		storage.StringValue(`strict $.missing`),
	})
	if err == nil {
		t.Fatalf("expected error for JSON_VALUE strict missing path, got nil")
	}

	_, err = EvalBuiltinWithErr("JSON_QUERY", []storage.Value{
		storage.StringValue(`{"a":1}`),
		storage.StringValue(`strict $.missing`),
	})
	if err == nil {
		t.Fatalf("expected error for JSON_QUERY strict missing path, got nil")
	}
}
