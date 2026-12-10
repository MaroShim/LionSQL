package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQL_RunSQL_InlineQuery(t *testing.T) {
	tempDir := t.TempDir()

	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	err := runSQL([]string{"-dir=" + tempDir, "-engine=memory", "CREATE TABLE users (id INT, name VARCHAR(50)); INSERT INTO users VALUES (1, 'Alice'); SELECT * FROM users;"})

	w.Close()
	os.Stdout = oldStdout

	if err != nil {
		t.Fatalf("runSQL failed: %v", err)
	}

	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	output := buf.String()

	if !strings.Contains(output, "id") || !strings.Contains(output, "name") {
		t.Errorf("expected columns id and name in output, got:\n%s", output)
	}
	if !strings.Contains(output, "Alice") {
		t.Errorf("expected 'Alice' in output, got:\n%s", output)
	}
}

func TestSQL_RunSQL_FileFlag(t *testing.T) {
	tempDir := t.TempDir()
	sqlFile := filepath.Join(tempDir, "script.sql")
	sqlContent := "CREATE TABLE items (id INT, item_name VARCHAR(100));\nINSERT INTO items VALUES (10, 'Gadget');\nSELECT * FROM items;"
	if err := os.WriteFile(sqlFile, []byte(sqlContent), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	err := runSQL([]string{"-dir=" + tempDir, "-engine=memory", "-f", sqlFile})

	w.Close()
	os.Stdout = oldStdout

	if err != nil {
		t.Fatalf("runSQL -f failed: %v", err)
	}

	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	output := buf.String()

	if !strings.Contains(output, "Gadget") {
		t.Errorf("expected 'Gadget' in output, got:\n%s", output)
	}
}
