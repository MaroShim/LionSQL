package test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestArch_WiredTigerBuildTags ensures every WiredTiger implementation and test file
// carries a `//go:build wiredtiger` tag (unless explicitly named *_stub.go or *_nowt.go),
// preventing `go vet ./...` or default builds without `-tags wiredtiger` from breaking.
func TestArch_WiredTigerBuildTags(t *testing.T) {
	root := repoRoot(t)
	wtDir := filepath.Join(root, "pkg", "storage", "wiredtiger")

	err := filepath.WalkDir(wtDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		base := filepath.Base(path)
		if strings.HasSuffix(base, "_stub.go") || strings.HasSuffix(base, "_nowt.go") || strings.HasPrefix(base, "dll_") {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatalf("read %s: %v", path, readErr)
		}
		head := string(raw)
		if len(head) > 512 {
			head = head[:512]
		}
		hasWTTag := false
		for _, line := range strings.Split(head, "\n") {
			if (strings.HasPrefix(line, "//go:build ") || strings.HasPrefix(line, "// +build ")) && strings.Contains(line, "wiredtiger") {
				hasWTTag = true
				break
			}
		}
		if !hasWTTag {
			rel, _ := filepath.Rel(root, path)
			t.Errorf("[BuildHygiene] %s is missing wiredtiger build tag", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", wtDir, err)
	}
}

// TestArch_NoFailOpenSecurityPatterns scans pkg/ and cmd/ for known fail-open anti-patterns:
//  1. Discarding crypto/rand.Read errors (`_, _ = rand.Read` or `_ = rand.Read`).
//  2. Gating `requireSSL` on `tlsConfig != nil` (`requireSSL && ...tlsConfig != nil`).
//  3. Skipping table permission checks when `user == ""` inside `IsAuthEnabled()` blocks.
func TestArch_NoFailOpenSecurityPatterns(t *testing.T) {
	root := repoRoot(t)

	for _, dir := range []string{"pkg", "cmd"} {
		walkNonTestGoFiles(t, filepath.Join(root, dir), func(path string, fset *token.FileSet, f *ast.File) {
			rel, _ := filepath.Rel(root, path)
			raw, _ := os.ReadFile(path)
			src := string(raw)

			// 1. Check for discarded rand.Read error
			ast.Inspect(f, func(n ast.Node) bool {
				assign, ok := n.(*ast.AssignStmt)
				if !ok || len(assign.Rhs) != 1 {
					return true
				}
				call, ok := assign.Rhs[0].(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Read" {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok || id.Name != "rand" {
					return true
				}
				if len(assign.Lhs) == 2 {
					if blank, ok := assign.Lhs[1].(*ast.Ident); ok && blank.Name == "_" {
						pos := fset.Position(assign.Pos())
						t.Errorf("[FailClosed/ExplicitError] %s:%d discards rand.Read error", rel, pos.Line)
					}
				}
				return true
			})

			// 2. Check for `requireSSL && ...tlsConfig != nil`
			if strings.Contains(rel, "pkg/wire") {
				lines := strings.Split(src, "\n")
				for i, line := range lines {
					if strings.Contains(line, "requireSSL") && strings.Contains(line, "tlsConfig != nil") {
						t.Errorf("[FailClosed/TLS] %s:%d gates requireSSL on tlsConfig != nil", rel, i+1)
					}
				}
			}

			// 3. Check for `if user != ""` wrapping HasTablePermission inside IsAuthEnabled()
			if strings.Contains(rel, "pkg/wire") {
				ast.Inspect(f, func(n ast.Node) bool {
					ifStmt, ok := n.(*ast.IfStmt)
					if !ok {
						return true
					}
					condSrc := sliceNode(src, fset, ifStmt.Cond)
					if !strings.Contains(condSrc, "IsAuthEnabled") {
						return true
					}
					bodySrc := sliceNode(src, fset, ifStmt.Body)
					if strings.Contains(bodySrc, "HasTablePermission") && strings.Contains(bodySrc, `user != ""`) {
						pos := fset.Position(ifStmt.Pos())
						t.Errorf("[FailClosed/RBAC] %s:%d skips HasTablePermission when user == \"\"", rel, pos.Line)
					}
					return true
				})
			}
		})
	}
}

func sliceNode(src string, fset *token.FileSet, n ast.Node) string {
	if n == nil {
		return ""
	}
	start := fset.Position(n.Pos()).Offset
	end := fset.Position(n.End()).Offset
	if start < 0 || end > len(src) || start >= end {
		return ""
	}
	return src[start:end]
}

// TestArch_Invariant14_NoDestructiveSeedDDL verifies Invariant 14:
// demo seed SQL scripts must never contain DROP TABLE, DROP PROCEDURE, or TRUNCATE.
func TestArch_Invariant14_NoDestructiveSeedDDL(t *testing.T) {
	root := repoRoot(t)
	candidates := []string{
		filepath.Join(root, "pkg", "seed", "demo_seed.sql"),
		filepath.Join(root, "scripts", "demo_seed.sql"),
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		upper := strings.ToUpper(string(raw))
		for _, bad := range []string{"DROP TABLE", "DROP PROCEDURE", "TRUNCATE "} {
			if strings.Contains(upper, bad) {
				rel, _ := filepath.Rel(root, p)
				t.Errorf("[Invariant 14] %s contains forbidden destructive DDL %q", rel, bad)
			}
		}
	}
}

// TestArch_DDLCheckAllowedParity verifies that sqlexec.go routes DDL statements
// through checkDDLAllowed so read-only replicas/transactions cannot bypass DDL guards.
func TestArch_DDLCheckAllowedParity(t *testing.T) {
	root := repoRoot(t)
	sqlexecPath := filepath.Join(root, "pkg", "engine", "sqlexec.go")
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, sqlexecPath, nil, 0)
	if err != nil {
		t.Fatalf("parse sqlexec.go: %v", err)
	}
	raw, err := os.ReadFile(sqlexecPath)
	if err != nil {
		t.Fatalf("read sqlexec.go: %v", err)
	}
	src := string(raw)

	var foundDispatchDDL bool
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "dispatchDDL" {
			continue
		}
		foundDispatchDDL = true
		bodySrc := sliceNode(src, fset, fn.Body)
		if !strings.Contains(bodySrc, "checkDDLAllowed") {
			t.Errorf("[DDLParity] dispatchDDL must call s.checkDDLAllowed(cs) at entry")
		}
	}
	if !foundDispatchDDL {
		t.Errorf("[DDLParity] pkg/engine/sqlexec.go must route DDL through unified dispatchDDL helper")
	}
}
