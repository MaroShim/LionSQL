package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestBuildDeb_ValidStructure(t *testing.T) {
	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "lionsql-linux-amd64")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho lionsql\n"), 0755); err != nil {
		t.Fatalf("write dummy bin: %v", err)
	}
	outDeb := filepath.Join(tmpDir, "lionsql_0.97.0_amd64.deb")

	if err := buildDeb(debConfig{
		version: "v0.97.0",
		arch:    "amd64",
		binPath: binPath,
		outPath: outDeb,
	}); err != nil {
		t.Fatalf("buildDeb failed: %v", err)
	}

	raw, err := os.ReadFile(outDeb)
	if err != nil {
		t.Fatalf("read deb: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("!<arch>\n")) {
		t.Fatalf("missing ar magic header")
	}

	pos := 8
	members := map[string][]byte{}
	for pos < len(raw) {
		if pos+60 > len(raw) {
			t.Fatalf("truncated ar header at %d", pos)
		}
		hdr := string(raw[pos : pos+60])
		name := strings.TrimSpace(hdr[0:16])
		sizeStr := strings.TrimSpace(hdr[48:58])
		size, err := strconv.Atoi(sizeStr)
		if err != nil {
			t.Fatalf("parse ar size %q: %v", sizeStr, err)
		}
		pos += 60
		members[name] = raw[pos : pos+size]
		pos += size
		if size%2 != 0 {
			pos++
		}
	}

	if string(members["debian-binary"]) != "2.0\n" {
		t.Fatalf("unexpected debian-binary: %q", members["debian-binary"])
	}

	ctrlFiles := readTarGzNames(t, members["control.tar.gz"])
	for _, want := range []string{"./control", "./conffiles", "./postinst", "./prerm", "./postrm"} {
		if !ctrlFiles[want] {
			t.Fatalf("control.tar.gz missing %s (got %v)", want, ctrlFiles)
		}
	}

	dataFiles := readTarGzNames(t, members["data.tar.gz"])
	for _, want := range []string{"./usr/bin/lionsql", "./lib/systemd/system/lionsql.service", "./etc/lionsql/lionsql.env", "./var/lib/lionsql/"} {
		if !dataFiles[want] {
			t.Fatalf("data.tar.gz missing %s (got %v)", want, dataFiles)
		}
	}
}

func readTarGzNames(t *testing.T, gz []byte) map[string]bool {
	t.Helper()
	gr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	names := make(map[string]bool)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		names[hdr.Name] = true
	}
	return names
}
