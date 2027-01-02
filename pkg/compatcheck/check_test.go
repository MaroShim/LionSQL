package compatcheck

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSplitStatements_BOMCRLFGoAndComments(t *testing.T) {
	script := "\xef\xbb\xbf-- header\r\nCREATE TABLE t (id INT PRIMARY KEY);\r\nGO\r\nINSERT INTO t VALUES (1); /* ; */\r\nSELECT 'a;b' FROM t;\r\n"
	stmts := SplitStatements(script)
	if len(stmts) != 3 {
		t.Fatalf("expected 3 statements, got %d: %+v", len(stmts), stmts)
	}
	if stmts[0].Line != 2 || !strings.HasPrefix(stmts[0].SQL, "CREATE TABLE") {
		t.Fatalf("unexpected stmt[0]: %+v", stmts[0])
	}
	if stmts[1].Line != 4 || !strings.HasPrefix(stmts[1].SQL, "INSERT INTO") {
		t.Fatalf("unexpected stmt[1]: %+v", stmts[1])
	}
	if stmts[2].Line != 5 || !strings.Contains(stmts[2].SQL, "'a;b'") {
		t.Fatalf("unexpected stmt[2]: %+v", stmts[2])
	}

	procScript := "CREATE PROCEDURE p AS\nBEGIN\n  SELECT 1;\n  SELECT 2;\nEND;\nGO\nSELECT 3;"
	procStmts := SplitStatements(procScript)
	if len(procStmts) != 2 || !strings.HasPrefix(procStmts[0].SQL, "CREATE PROCEDURE") || !strings.Contains(procStmts[0].SQL, "END;") {
		t.Fatalf("expected procedural batch to stay intact until GO, got %d: %+v", len(procStmts), procStmts)
	}
}

func TestCheckPaths_ClassifiesNativeAndError(t *testing.T) {
	dir := t.TempDir()
	sqlFile := filepath.Join(dir, "sample.sql")
	content := `
CREATE TABLE users (id INT PRIMARY KEY, name VARCHAR(50));
INSERT INTO users VALUES (1, 'alice');
SELECT id, name FROM users;
SELECT * FROM nonexistent_table_xyz;
`
	if err := os.WriteFile(sqlFile, []byte(content), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	rep, err := CheckPaths([]string{sqlFile}, "tsql")
	if err != nil {
		t.Fatalf("CheckPaths: %v", err)
	}
	if rep.Files != 1 || rep.Total != 4 {
		t.Fatalf("unexpected totals: %+v", rep)
	}
	if rep.Native != 3 || rep.Errors != 1 {
		t.Fatalf("expected native=3 errors=1, got %+v", rep)
	}
	if len(rep.Items) != 1 || rep.Items[0].Status != StatusError || rep.Items[0].Line != 5 {
		t.Fatalf("unexpected findings: %+v", rep.Items)
	}

	var buf bytes.Buffer
	WriteSummary(&buf, rep, 10)
	if !strings.Contains(buf.String(), "native:   3") || !strings.Contains(buf.String(), "error:    1") {
		t.Fatalf("unexpected summary output:\n%s", buf.String())
	}
}
