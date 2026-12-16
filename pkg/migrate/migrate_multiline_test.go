package migrate

import "testing"

func TestCleanAndSplitSQL_PreservesMultilineLiteralWithDashDash(t *testing.T) {
	sql := "INSERT INTO notes (body) VALUES ('line1\n-- not a comment\nline3');\n-- trailing comment\nSELECT 1;"
	stmts := cleanAndSplitSQL(sql)
	if len(stmts) < 2 {
		t.Fatalf("expected at least 2 statements, got %d: %v", len(stmts), stmts)
	}
	want := "INSERT INTO notes (body) VALUES ('line1\n-- not a comment\nline3')"
	if stmts[0] != want {
		t.Fatalf("multiline literal corrupted:\ngot:  %q\nwant: %q", stmts[0], want)
	}
}
