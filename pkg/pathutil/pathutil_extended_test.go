package pathutil

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestValidateDir_SymlinkLoopAndFIFO(t *testing.T) {
	dir := t.TempDir()

	// Cyclic symlink loop: a -> b -> a
	linkA := filepath.Join(dir, "loop_a")
	linkB := filepath.Join(dir, "loop_b")
	if err := os.Symlink(linkB, linkA); err != nil {
		t.Fatalf("symlink a: %v", err)
	}
	if err := os.Symlink(linkA, linkB); err != nil {
		t.Fatalf("symlink b: %v", err)
	}
	if err := ValidateDir(linkA, false); err == nil {
		t.Fatalf("expected cyclic symlink error in ValidateDir")
	}
	if err := ValidateRegularFile(linkA, true); err == nil {
		t.Fatalf("expected cyclic symlink error in ValidateRegularFile")
	}

	// Valid symlink to directory should succeed
	realSub := filepath.Join(dir, "real_sub")
	if err := os.Mkdir(realSub, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	validLink := filepath.Join(dir, "valid_link")
	if err := os.Symlink(realSub, validLink); err != nil {
		t.Fatalf("symlink valid: %v", err)
	}
	if err := ValidateDir(validLink, false); err != nil {
		t.Fatalf("expected valid dir symlink to pass: %v", err)
	}

	// FIFO named pipe must be rejected by both ValidateDir and ValidateRegularFile
	fifoPath := filepath.Join(dir, "test.fifo")
	if err := syscall.Mkfifo(fifoPath, 0600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	if err := ValidateDir(fifoPath, false); err == nil || !strings.Contains(err.Error(), "FIFO") {
		t.Fatalf("expected FIFO rejection from ValidateDir, got: %v", err)
	}
	if err := ValidateRegularFile(fifoPath, true); err == nil || !strings.Contains(err.Error(), "FIFO") {
		t.Fatalf("expected FIFO rejection from ValidateRegularFile, got: %v", err)
	}
}

func TestValidateRegularFile_SymlinkAndTypeChecks(t *testing.T) {
	dir := t.TempDir()
	regFile := filepath.Join(dir, "data.txt")
	if err := os.WriteFile(regFile, []byte("ok"), 0644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	// Symlink to regular file should pass
	fileLink := filepath.Join(dir, "data_link.txt")
	if err := os.Symlink(regFile, fileLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := ValidateRegularFile(fileLink, true); err != nil {
		t.Fatalf("expected symlink to regular file to pass: %v", err)
	}

	// Regular file passed to ValidateDir must fail
	if err := ValidateDir(regFile, false); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected regular file rejection in ValidateDir, got: %v", err)
	}

	// Directory passed to ValidateRegularFile must fail
	if err := ValidateRegularFile(dir, true); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("expected directory rejection in ValidateRegularFile, got: %v", err)
	}

	// Non-existent file with mustExist=true must fail, with mustExist=false in valid dir must pass
	missing := filepath.Join(dir, "new_file.txt")
	if err := ValidateRegularFile(missing, true); err == nil {
		t.Fatalf("expected error for missing file with mustExist=true")
	}
	if err := ValidateRegularFile(missing, false); err != nil {
		t.Fatalf("expected non-existent file in valid dir with mustExist=false to pass: %v", err)
	}

	// Non-existent dir with autoCreate=false must fail
	if err := ValidateDir(filepath.Join(dir, "no_such_dir"), false); err == nil {
		t.Fatalf("expected error for missing dir with autoCreate=false")
	}

	// Dangling symlink must fail in both ValidateDir and ValidateRegularFile
	dangling := filepath.Join(dir, "dangling_link")
	if err := os.Symlink(filepath.Join(dir, "nonexistent_target"), dangling); err != nil {
		t.Fatalf("symlink dangling: %v", err)
	}
	if err := ValidateDir(dangling, false); err == nil {
		t.Fatalf("expected error for dangling symlink in ValidateDir")
	}
	if err := ValidateRegularFile(dangling, true); err == nil {
		t.Fatalf("expected error for dangling symlink in ValidateRegularFile")
	}

	// Unix domain socket must be rejected by both ValidateDir and ValidateRegularFile
	sockDir, err := os.MkdirTemp("/tmp", "pu_")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	defer os.RemoveAll(sockDir)
	sockPath := filepath.Join(sockDir, "t.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()
	if err := ValidateDir(sockPath, false); err == nil || !strings.Contains(err.Error(), "socket") {
		t.Fatalf("expected socket rejection in ValidateDir, got: %v", err)
	}
	if err := ValidateRegularFile(sockPath, true); err == nil || !strings.Contains(err.Error(), "socket") {
		t.Fatalf("expected socket rejection in ValidateRegularFile, got: %v", err)
	}

	// Read-only dir writeability probe failure (skip if running as root)
	if os.Geteuid() != 0 {
		roDir := filepath.Join(dir, "ro_dir")
		if err := os.Mkdir(roDir, 0555); err != nil {
			t.Fatalf("mkdir ro_dir: %v", err)
		}
		defer func() { _ = os.Chmod(roDir, 0755) }()
		if err := ValidateDir(roDir, false); err == nil || !strings.Contains(err.Error(), "not writeable") {
			t.Fatalf("expected not writeable error for 0555 dir, got: %v", err)
		}
	}
}
