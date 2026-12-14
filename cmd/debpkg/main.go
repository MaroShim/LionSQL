package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const systemdServiceTemplate = `[Unit]
Description=LionSQL High-Concurrency Embedded OLTP Database Server
Documentation=https://github.com/MaroShim/LionSQL
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=lionsql
Group=lionsql
EnvironmentFile=-/etc/lionsql/lionsql.env
ExecStart=/usr/bin/lionsql $LIONSQL_OPTS
Restart=on-failure
RestartSec=3
LimitNOFILE=65536
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
`

const defaultEnvFile = `# LionSQL systemd service options
# Data directory, wire listeners (PGWire :5433, TDS :1433, HTTP/Studio :8090)
LIONSQL_OPTS="-data-dir /var/lib/lionsql -pg :5433 -tds :1433 -http :8090"
`

const postinstScript = `#!/bin/sh
set -e
if [ "$1" = "configure" ]; then
    if ! getent group lionsql >/dev/null 2>&1; then
        groupadd --system lionsql
    fi
    if ! getent passwd lionsql >/dev/null 2>&1; then
        useradd --system --gid lionsql --home-dir /var/lib/lionsql --no-create-home --shell /usr/sbin/nologin lionsql
    fi
    mkdir -p /var/lib/lionsql
    chown -R lionsql:lionsql /var/lib/lionsql
    chmod 0750 /var/lib/lionsql
    if command -v systemctl >/dev/null 2>&1; then
        systemctl daemon-reload >/dev/null 2>&1 || true
    fi
fi
exit 0
`

const prermScript = `#!/bin/sh
set -e
if [ "$1" = "remove" ] || [ "$1" = "deconfigure" ]; then
    if command -v systemctl >/dev/null 2>&1; then
        systemctl stop lionsql.service >/dev/null 2>&1 || true
        systemctl disable lionsql.service >/dev/null 2>&1 || true
    fi
fi
exit 0
`

const postrmScript = `#!/bin/sh
set -e
if command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload >/dev/null 2>&1 || true
fi
exit 0
`

type debConfig struct {
	version string
	arch    string
	binPath string
	outPath string
}

func main() {
	var cfg debConfig
	flag.StringVar(&cfg.version, "version", "", "Semantic version (e.g. 0.97.0)")
	flag.StringVar(&cfg.arch, "arch", "amd64", "Debian architecture (e.g. amd64, arm64)")
	flag.StringVar(&cfg.binPath, "bin", "", "Path to compiled linux binary")
	flag.StringVar(&cfg.outPath, "out", "", "Output .deb file path")
	flag.Parse()

	if cfg.version == "" || cfg.binPath == "" || cfg.outPath == "" {
		fmt.Fprintf(os.Stderr, "usage: debpkg -version <ver> -bin <binary> -out <file.deb> [-arch amd64]\n")
		os.Exit(2)
	}
	if err := buildDeb(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "debpkg error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Built %s\n", cfg.outPath)
}

func buildDeb(cfg debConfig) error {
	cleanVer := strings.TrimPrefix(strings.TrimSpace(cfg.version), "v")
	binBytes, err := os.ReadFile(filepath.Clean(cfg.binPath))
	if err != nil {
		return fmt.Errorf("read binary %s: %w", cfg.binPath, err)
	}

	now := time.Now().UTC()
	installedKB := (len(binBytes) + len(systemdServiceTemplate) + len(defaultEnvFile) + 1023) / 1024

	controlText := fmt.Sprintf(`Package: lionsql
Version: %s
Section: database
Priority: optional
Architecture: %s
Maintainer: LionSQL Team <dev@lionsql.io>
Installed-Size: %d
Description: Autonomous high-concurrency embedded OLTP database engine
 LionSQL is a standalone static OLTP database engine in Go featuring
 PostgreSQL Wire v3 (:5433), SQL Server TDS 7.x/8.0 (:1433), HTTP/Web Studio (:8090),
 T-SQL VDBE stored procedures, and WiredTiger MVCC / In-Memory OCC storage.
`, cleanVer, cfg.arch, installedKB)

	controlTarGz, err := makeTarGz([]tarEntry{
		{name: "./", mode: 0755, isDir: true},
		{name: "./control", mode: 0644, data: []byte(controlText)},
		{name: "./conffiles", mode: 0644, data: []byte("/etc/lionsql/lionsql.env\n")},
		{name: "./postinst", mode: 0755, data: []byte(postinstScript)},
		{name: "./prerm", mode: 0755, data: []byte(prermScript)},
		{name: "./postrm", mode: 0755, data: []byte(postrmScript)},
	}, now)
	if err != nil {
		return fmt.Errorf("build control.tar.gz: %w", err)
	}

	dataTarGz, err := makeTarGz([]tarEntry{
		{name: "./", mode: 0755, isDir: true},
		{name: "./usr/", mode: 0755, isDir: true},
		{name: "./usr/bin/", mode: 0755, isDir: true},
		{name: "./usr/bin/lionsql", mode: 0755, data: binBytes},
		{name: "./lib/", mode: 0755, isDir: true},
		{name: "./lib/systemd/", mode: 0755, isDir: true},
		{name: "./lib/systemd/system/", mode: 0755, isDir: true},
		{name: "./lib/systemd/system/lionsql.service", mode: 0644, data: []byte(systemdServiceTemplate)},
		{name: "./etc/", mode: 0755, isDir: true},
		{name: "./etc/lionsql/", mode: 0755, isDir: true},
		{name: "./etc/lionsql/lionsql.env", mode: 0644, data: []byte(defaultEnvFile)},
		{name: "./var/", mode: 0755, isDir: true},
		{name: "./var/lib/", mode: 0755, isDir: true},
		{name: "./var/lib/lionsql/", mode: 0750, isDir: true},
	}, now)
	if err != nil {
		return fmt.Errorf("build data.tar.gz: %w", err)
	}

	var arBuf bytes.Buffer
	arBuf.WriteString("!<arch>\n")
	writeArMember(&arBuf, "debian-binary", []byte("2.0\n"), now, 0644)
	writeArMember(&arBuf, "control.tar.gz", controlTarGz, now, 0644)
	writeArMember(&arBuf, "data.tar.gz", dataTarGz, now, 0644)

	outClean := filepath.Clean(cfg.outPath)
	if err := os.MkdirAll(filepath.Dir(outClean), 0755); err != nil {
		return err
	}
	tmpPath := outClean + ".tmp"
	if err := os.WriteFile(tmpPath, arBuf.Bytes(), 0644); err != nil {
		return fmt.Errorf("write temp deb: %w", err)
	}
	if err := os.Rename(tmpPath, outClean); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename deb: %w", err)
	}
	return nil
}

type tarEntry struct {
	name  string
	mode  int64
	data  []byte
	isDir bool
}

func makeTarGz(entries []tarEntry, modTime time.Time) ([]byte, error) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)

	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     e.mode,
			Uid:      0,
			Gid:      0,
			Uname:    "root",
			Gname:    "root",
			ModTime:  modTime,
			Typeflag: tar.TypeReg,
			Size:     int64(len(e.data)),
		}
		if e.isDir {
			hdr.Typeflag = tar.TypeDir
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if !e.isDir && len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
				return nil, err
			}
		}
	}

	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeArMember(dst *bytes.Buffer, name string, data []byte, modTime time.Time, mode int) {
	// Standard POSIX/Debian ar header (60 bytes):
	// name(16) mtime(12) uid(6) gid(6) mode(8) size(10) magic(2)
	hdr := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n",
		name, modTime.Unix(), 0, 0, 0100000|mode, len(data))
	dst.WriteString(hdr)
	dst.Write(data)
	if len(data)%2 != 0 {
		dst.WriteByte('\n')
	}
}
