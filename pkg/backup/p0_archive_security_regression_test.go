package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

func TestReadBackupManifest_RejectsOversizedManifest(t *testing.T) {
	var archive bytes.Buffer
	gw := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gw)

	oversized := bytes.Repeat([]byte(" "), (1<<20)+64)
	if err := tw.WriteHeader(&tar.Header{
		Name: "manifest.json",
		Mode: 0600,
		Size: int64(len(oversized)),
	}); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tw.Write(oversized); err != nil {
		t.Fatalf("write tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}

	_, err := ReadBackupManifest(&archive)
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum allowed size") {
		t.Fatalf("expected oversized manifest error, got %v", err)
	}
}

func TestValidateTableArchiveName_RejectsTraversal(t *testing.T) {
	bad := []string{"", ".", "..", "../secret", "a/b", `a\b`, "tbl\x00x"}
	for _, name := range bad {
		if err := validateTableArchiveName(name); err == nil {
			t.Errorf("expected error for unsafe table name %q, got nil", name)
		}
	}

	good := []string{"users", "dbo_orders", "__db_sales_dbo_items"}
	for _, name := range good {
		if err := validateTableArchiveName(name); err != nil {
			t.Errorf("expected valid table name %q to pass, got %v", name, err)
		}
	}
}
