package test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"lionsql/pkg/storage"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return abs
}

func walkNonTestGoFiles(t *testing.T, rootDir string, fn func(path string, fset *token.FileSet, f *ast.File)) {
	t.Helper()
	fset := token.NewFileSet()
	err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", path, parseErr)
		}
		fn(path, fset, f)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", rootDir, err)
	}
}

// TestArch_LayerDependencies enforces the package dependency DAG across pkg/
// so lower-level packages never import higher-level orchestration or protocol packages.
func TestArch_LayerDependencies(t *testing.T) {
	root := repoRoot(t)

	rules := []struct {
		dir       string
		skipDirs  []string
		forbidden []string
	}{
		{
			dir: "pkg/ast",
			forbidden: []string{
				"lionsql/pkg/proc",
				"lionsql/pkg/catalog", "lionsql/pkg/planner", "lionsql/pkg/execution",
				"lionsql/pkg/engine", "lionsql/pkg/wire", "lionsql/pkg/api",
			},
		},
		{
			dir: "pkg/sqlutil",
			forbidden: []string{
				"lionsql/pkg/storage", "lionsql/pkg/proc", "lionsql/pkg/catalog",
				"lionsql/pkg/planner", "lionsql/pkg/execution", "lionsql/pkg/engine",
				"lionsql/pkg/wire", "lionsql/pkg/api",
			},
		},
		{
			dir: "pkg/storage",
			forbidden: []string{
				"lionsql/pkg/planner", "lionsql/pkg/execution",
				"lionsql/pkg/engine", "lionsql/pkg/wire", "lionsql/pkg/api",
			},
		},
		{
			dir:      "pkg/proc",
			skipDirs: []string{filepath.Join(root, "pkg", "proc", "runtime")},
			forbidden: []string{
				"lionsql/pkg/planner", "lionsql/pkg/execution",
				"lionsql/pkg/engine", "lionsql/pkg/wire", "lionsql/pkg/api",
			},
		},
		{
			dir: "pkg/catalog",
			forbidden: []string{
				"lionsql/pkg/execution", "lionsql/pkg/engine",
				"lionsql/pkg/wire", "lionsql/pkg/api",
			},
		},
		{
			dir: "pkg/planner",
			forbidden: []string{
				"lionsql/pkg/execution", "lionsql/pkg/engine",
				"lionsql/pkg/wire", "lionsql/pkg/api",
			},
		},
		{
			dir: "pkg/execution",
			forbidden: []string{
				"lionsql/pkg/engine", "lionsql/pkg/wire", "lionsql/pkg/api",
			},
		},
	}

	for _, rule := range rules {
		base := filepath.Join(root, rule.dir)
		walkNonTestGoFiles(t, base, func(path string, _ *token.FileSet, f *ast.File) {
			for _, skip := range rule.skipDirs {
				if strings.HasPrefix(path, skip+string(filepath.Separator)) || path == skip {
					return
				}
			}
			for _, imp := range f.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range rule.forbidden {
					if impPath == bad || strings.HasPrefix(impPath, bad+"/") {
						rel, _ := filepath.Rel(root, path)
						t.Errorf("[ARCH-LAYER] %s imports forbidden higher-layer package %q", rel, impPath)
					}
				}
			}
		})
	}
}

// TestArch_NoRegexpInCoreSQLPackages enforces Invariant 7: regexp must never be
// imported in core SQL planning, execution, storage, transaction, or wire packages.
func TestArch_NoRegexpInCoreSQLPackages(t *testing.T) {
	root := repoRoot(t)
	dirs := []string{
		"pkg/planner",
		"pkg/execution",
		"pkg/engine",
		"pkg/wire",
		"pkg/storage",
		"pkg/catalog",
		"pkg/tx",
		"pkg/cdc",
		"pkg/replication",
		"pkg/api",
	}

	for _, dir := range dirs {
		walkNonTestGoFiles(t, filepath.Join(root, dir), func(path string, _ *token.FileSet, f *ast.File) {
			for _, imp := range f.Imports {
				if strings.Trim(imp.Path.Value, `"`) == "regexp" {
					rel, _ := filepath.Rel(root, path)
					t.Errorf("[Invariant 7] %s imports forbidden \"regexp\" package", rel)
				}
			}
		})
	}
}

// TestArch_TDSWindowsParityGuard enforces Invariant 11: TDS must never inspect
// runtime.GOOS or emit "macOS" as host_platform.
func TestArch_TDSWindowsParityGuard(t *testing.T) {
	root := repoRoot(t)
	tdsDir := filepath.Join(root, "pkg", "wire", "tds")

	walkNonTestGoFiles(t, tdsDir, func(path string, fset *token.FileSet, f *ast.File) {
		rel, _ := filepath.Rel(root, path)
		ast.Inspect(f, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.SelectorExpr:
				if id, ok := node.X.(*ast.Ident); ok && id.Name == "runtime" && node.Sel.Name == "GOOS" {
					pos := fset.Position(node.Pos())
					t.Errorf("[Invariant 11] %s:%d references runtime.GOOS in TDS", rel, pos.Line)
				}
			case *ast.BasicLit:
				if node.Kind == token.STRING {
					if unq, err := strconv.Unquote(node.Value); err == nil && strings.EqualFold(unq, "macOS") {
						pos := fset.Position(node.Pos())
						t.Errorf("[Invariant 11] %s:%d contains forbidden %q literal in TDS", rel, pos.Line, unq)
					}
				}
			}
			return true
		})
	})
}

// TestArch_WiredTigerNoTransactionSyncConfig enforces Invariant 10:
// transaction_sync must never be configured in WiredTiger open/session strings.
func TestArch_WiredTigerNoTransactionSyncConfig(t *testing.T) {
	root := repoRoot(t)
	wtDir := filepath.Join(root, "pkg", "storage", "wiredtiger")

	walkNonTestGoFiles(t, wtDir, func(path string, fset *token.FileSet, f *ast.File) {
		rel, _ := filepath.Rel(root, path)
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			unq, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			if strings.Contains(unq, "transaction_sync=") {
				pos := fset.Position(lit.Pos())
				t.Errorf("[Invariant 10] %s:%d configures forbidden transaction_sync setting", rel, pos.Line)
			}
			return true
		})
	})
}

// TestArch_NoShellExec enforces [RULE:ExecveSafety]: never invoke processes via
// raw shell strings (sh -c, bash -c).
func TestArch_NoShellExec(t *testing.T) {
	root := repoRoot(t)
	for _, dir := range []string{"pkg", "cmd"} {
		walkNonTestGoFiles(t, filepath.Join(root, dir), func(path string, fset *token.FileSet, f *ast.File) {
			rel, _ := filepath.Rel(root, path)
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) < 2 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok || id.Name != "exec" || (sel.Sel.Name != "Command" && sel.Sel.Name != "CommandContext") {
					return true
				}
				argIdx := 0
				if sel.Sel.Name == "CommandContext" {
					argIdx = 1
				}
				if len(call.Args) <= argIdx+1 {
					return true
				}
				cmdLit, ok1 := call.Args[argIdx].(*ast.BasicLit)
				flagLit, ok2 := call.Args[argIdx+1].(*ast.BasicLit)
				if !ok1 || !ok2 || cmdLit.Kind != token.STRING || flagLit.Kind != token.STRING {
					return true
				}
				cmdVal, _ := strconv.Unquote(cmdLit.Value)
				flagVal, _ := strconv.Unquote(flagLit.Value)
				baseCmd := filepath.Base(cmdVal)
				if (baseCmd == "sh" || baseCmd == "bash" || baseCmd == "zsh") && flagVal == "-c" {
					pos := fset.Position(call.Pos())
					t.Errorf("[RULE:ExecveSafety] %s:%d invokes shell via %s %s", rel, pos.Line, cmdVal, flagVal)
				}
				return true
			})
		})
	}
}

// TestArch_ErrorCodeMappingParity verifies that every canonical sentinel error
// registered in storage.ErrorCodeMappings has valid PG SQLSTATE and MSSQL TDS codes.
func TestArch_ErrorCodeMappingParity(t *testing.T) {
	if len(storage.ErrorCodeMappings) == 0 {
		t.Fatal("storage.ErrorCodeMappings must not be empty")
	}
	seen := make(map[error]bool, len(storage.ErrorCodeMappings))
	for i, spec := range storage.ErrorCodeMappings {
		if spec.Target == nil {
			t.Errorf("ErrorCodeMappings[%d] has nil Target", i)
			continue
		}
		if seen[spec.Target] {
			t.Errorf("ErrorCodeMappings[%d] duplicate Target %v", i, spec.Target)
		}
		seen[spec.Target] = true
		if len(spec.PGSQLState) != 5 {
			t.Errorf("ErrorCodeMappings[%d] (%v) invalid PGSQLState %q", i, spec.Target, spec.PGSQLState)
		}
		if spec.MSSQLNumber <= 0 {
			t.Errorf("ErrorCodeMappings[%d] (%v) invalid MSSQLNumber %d", i, spec.Target, spec.MSSQLNumber)
		}
		if spec.MSSQLClass == 0 {
			t.Errorf("ErrorCodeMappings[%d] (%v) MSSQLClass must be > 0", i, spec.Target)
		}
	}
}
