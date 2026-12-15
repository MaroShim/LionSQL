package proc

import (
	"strings"
	"testing"
)

func TestParser_DeepExprNesting_Bounded(t *testing.T) {
	deep := strings.Repeat("(", 160) + "1" + strings.Repeat(")", 160)
	p := NewParser(NewLexer(deep))
	_ = p.ParseExpr()
	if len(p.Errors()) == 0 {
		t.Fatal("expected recursion depth error for 160 nested parens")
	}
}
