package virtual

import "testing"

func TestAuditV098_HasSysTypesTAlias(t *testing.T) {
	if hasSysTypesTAlias("SELECT 'SYS.TYPES T' AS lit") {
		t.Fatalf("expected string literal not to match sys.types t")
	}
	if !hasSysTypesTAlias("SELECT * FROM [sys].[types] [t]") {
		t.Fatalf("expected [sys].[types] [t] to match")
	}
	if !hasSysTypesTAlias("SELECT * FROM sys.types AS t") {
		t.Fatalf("expected sys.types AS t to match")
	}
}
