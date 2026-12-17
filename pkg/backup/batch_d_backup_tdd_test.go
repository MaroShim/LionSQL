package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestBatchD_Restore_PathTraversalReturnsError(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{Name: "../evil.txt", Mode: 0644, Size: 3})
	_, _ = tw.Write([]byte("bad"))
	_ = tw.Close()
	_ = gw.Close()

	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)

	if _, err := RestoreBackup(bytes.NewReader(buf.Bytes()), eng, cat, RestoreOptions{}); err == nil {
		t.Fatalf("expected path traversal error on ../evil.txt archive entry, got nil")
	}
}
