package runtime

import (
	"strings"
	"testing"
)

func TestBindWhereVariables_DoesNotStripHashFromTempTable(t *testing.T) {
	f := &VMFrame{
		sessionTempTables: map[string]string{"#id": "__tmp_sess_id"},
	}
	sql := "SELECT id, name FROM #id WHERE id = 1"
	got := f.bindWhereVariables(sql)
	if !strings.Contains(got, "FROM __tmp_sess_id") {
		t.Fatalf("expected #id table reference to be rewritten, got %q", got)
	}
	if !strings.Contains(got, "SELECT id, name") || !strings.Contains(got, "WHERE id = 1") {
		t.Fatalf("bare column 'id' must not be rewritten to temp table name, got %q", got)
	}
}

func TestReplaceVariableBoundaries_LiteralsAndSystemVars(t *testing.T) {
	// Comment markers inside single-quoted literals must not suppress subsequent bindings.
	got := replaceVariableBoundaries("SELECT * FROM t WHERE note = '--' AND id = @id", "@id", "42")
	if !strings.HasSuffix(got, "AND id = 42") {
		t.Fatalf("expected @id after '--' literal to be replaced, got %q", got)
	}

	got2 := replaceVariableBoundaries("SELECT * FROM t WHERE note = '/*' AND id = @id", "@id", "7")
	if !strings.HasSuffix(got2, "AND id = 7") {
		t.Fatalf("expected @id after '/*' literal to be replaced, got %q", got2)
	}

	// User variable @rowcount must not corrupt @@ROWCOUNT.
	got3 := replaceVariableBoundaries("SELECT @@ROWCOUNT, @rowcount", "@rowcount", "5")
	if got3 != "SELECT @@ROWCOUNT, 5" {
		t.Fatalf("expected @@ROWCOUNT preserved, got %q", got3)
	}
}
