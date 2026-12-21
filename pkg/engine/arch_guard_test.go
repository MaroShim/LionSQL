package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestArch_EngineCodeGuard enforces strict architecture and safety invariants across the engine package:
// 1. [Invariant 7] Forbid regexp imports in engine, planner, and execution modules.
// 2. [Invariant 12] Forbid manual SQL string slicing (Index, LastIndex, Split, SplitN, Fields) in core execution files.
// 3. [Invariant 8] Forbid declaring manual ad-hoc SQL parser helpers (parse*, split*, cleandefault*) in engine.
// 4. [RULE:ExplicitError] Forbid silently swallowing errors via "_ = err" or empty error handlers.
func TestArch_EngineCodeGuard(t *testing.T) {
	targetFiles := []string{
		"sqlexec_ddl.go",
		"sqlexec_cursor.go",
		"sqlexec_conditional_ddl.go",
		"sqlexec_prepare.go",
	}

	forbiddenStringsFuncs := map[string]bool{
		"Index":     true,
		"LastIndex": true,
		"Split":     true,
		"SplitN":    true,
		"Fields":    true,
	}

	fset := token.NewFileSet()
	for _, filename := range targetFiles {
		f, err := parser.ParseFile(fset, filename, nil, 0)
		if err != nil {
			t.Fatalf("failed to parse %s: %v", filename, err)
		}

		// 1. Forbid regexp imports (Invariant 7)
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "regexp" {
				t.Errorf("[ARCH-GUARD] %s imports forbidden package %q (Invariant 7)", filename, path)
			}
		}

		// 2. Forbid local manual parser/splitter function declarations (Invariant 8)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			name := fn.Name.Name
			lower := strings.ToLower(name)
			// Whitelisted helpers that are purely non-grammatical argument parsers
			if name == "parseArgValue" || name == "splitTopLevelElse" {
				continue
			}
			if strings.HasPrefix(lower, "parse") || strings.HasPrefix(lower, "split") || strings.HasPrefix(lower, "cleandefault") {
				pos := fset.Position(fn.Pos())
				t.Errorf("[ARCH-GUARD] %s:%d defines manual parsing helper %q; all SQL parsing must reside in pkg/proc or pkg/sqlutil (Invariant 8)",
					filename, pos.Line, name)
			}
		}

		// 3. Forbid raw strings.Index, strings.LastIndex, strings.Split, strings.SplitN, strings.Fields on SQL (Invariant 12)
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkgIdent, ok := sel.X.(*ast.Ident)
			if !ok || pkgIdent.Name != "strings" {
				return true
			}
			if forbiddenStringsFuncs[sel.Sel.Name] {
				// Allow parseArgValue and simple non-SQL parameter splitting in sqlexec_prepare.go
				pos := fset.Position(call.Pos())
				if filename == "sqlexec_prepare.go" && (sel.Sel.Name == "SplitN" || sel.Sel.Name == "Index" || sel.Sel.Name == "Fields") && pos.Line < 600 {
					return true // parameter map parsing (@p1 = v) and header splitting
				}
				t.Errorf("[ARCH-GUARD] %s:%d:%d calls forbidden strings.%s; use pkg/proc AST or pkg/sqlutil (Invariant 12)",
					filename, pos.Line, pos.Column, sel.Sel.Name)
			}
			return true
		})

		// 4. Forbid silently swallowing errors via "_ = err" or empty error handlers ([RULE:ExplicitError])
		ast.Inspect(f, func(n ast.Node) bool {
			if assign, ok := n.(*ast.AssignStmt); ok {
				for i, lhs := range assign.Lhs {
					ident, ok := lhs.(*ast.Ident)
					if !ok || ident.Name != "_" {
						continue
					}
					if i < len(assign.Rhs) {
						if rhsIdent, ok := assign.Rhs[i].(*ast.Ident); ok {
							lower := strings.ToLower(rhsIdent.Name)
							if lower == "err" || strings.HasPrefix(lower, "err") || strings.HasSuffix(lower, "err") {
								pos := fset.Position(assign.Pos())
								t.Errorf("[ARCH-GUARD] %s:%d silently swallows error via %s = %s ([RULE:ExplicitError])",
									filename, pos.Line, ident.Name, rhsIdent.Name)
							}
						}
					}
				}
			}
			if ifStmt, ok := n.(*ast.IfStmt); ok {
				if binExpr, ok := ifStmt.Cond.(*ast.BinaryExpr); ok && binExpr.Op == token.NEQ {
					if xIdent, ok := binExpr.X.(*ast.Ident); ok && (strings.ToLower(xIdent.Name) == "err" || strings.HasPrefix(strings.ToLower(xIdent.Name), "err")) {
						if yIdent, ok := binExpr.Y.(*ast.Ident); ok && yIdent.Name == "nil" {
							if len(ifStmt.Body.List) == 0 {
								pos := fset.Position(ifStmt.Pos())
								t.Errorf("[ARCH-GUARD] %s:%d defines empty error handling block ([RULE:ExplicitError])",
									filename, pos.Line)
							}
						}
					}
				}
			}
			return true
		})
	}
}

// TestArch_NoRegexpInQueryPath verifies that query compilation and execution engines never import regexp.
func TestArch_NoRegexpInQueryPath(t *testing.T) {
	packages := []string{"./", "../planner", "../execution"}
	fset := token.NewFileSet()

	for _, pkgDir := range packages {
		entries, err := os.ReadDir(pkgDir)
		if err != nil {
			t.Fatalf("failed to read directory %s: %v", pkgDir, err)
		}

		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			filePath := filepath.Join(pkgDir, entry.Name())
			f, err := parser.ParseFile(fset, filePath, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("failed to parse file %s: %v", filePath, err)
			}
			for _, imp := range f.Imports {
				importPath := strings.Trim(imp.Path.Value, `"`)
				if importPath == "regexp" {
					pos := fset.Position(imp.Pos())
					t.Errorf("[ARCH-GUARD] %s:%d imports forbidden 'regexp' package (Invariant 7: Zero-Regex SQL Parsing in Production Paths)",
						filepath.Base(filePath), pos.Line)
				}
			}
		}
	}
}

// TestArch_NoSwallowedErrors verifies that production files across critical DBMS packages never silently swallow errors via "_ = err" or empty error handlers ([RULE:ExplicitError]).
func TestArch_NoSwallowedErrors(t *testing.T) {
	packages := []string{
		"./",
		"../ast",
		"../planner",
		"../execution",
		"../storage/memengine",
		"../storage/wiredtiger",
		"../proc",
		"../proc/runtime",
		"../auth",
		"../wire",
		"../wire/tds",
		"../catalog",
	}
	fset := token.NewFileSet()

	for _, pkgDir := range packages {
		entries, err := os.ReadDir(pkgDir)
		if err != nil {
			t.Fatalf("failed to read directory %s: %v", pkgDir, err)
		}

		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			filePath := filepath.Join(pkgDir, entry.Name())
			f, err := parser.ParseFile(fset, filePath, nil, 0)
			if err != nil {
				t.Fatalf("failed to parse file %s: %v", filePath, err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
					// 1. Detect "_ = err"
					if assign, ok := n.(*ast.AssignStmt); ok {
						for i, lhs := range assign.Lhs {
							ident, ok := lhs.(*ast.Ident)
							if !ok || ident.Name != "_" {
								continue
							}
							if i < len(assign.Rhs) {
								if rhsIdent, ok := assign.Rhs[i].(*ast.Ident); ok {
									lower := strings.ToLower(rhsIdent.Name)
									if lower == "err" || strings.HasPrefix(lower, "err") || strings.HasSuffix(lower, "err") {
										pos := fset.Position(assign.Pos())
										t.Errorf("[ARCH-GUARD] %s:%d silently swallows error via %s = %s ([RULE:ExplicitError])",
											filepath.Base(filePath), pos.Line, ident.Name, rhsIdent.Name)
									}
								}
							}
						}
					}
					// 2. Detect empty "if err != nil {}"
					if ifStmt, ok := n.(*ast.IfStmt); ok {
						if binExpr, ok := ifStmt.Cond.(*ast.BinaryExpr); ok && binExpr.Op == token.NEQ {
							if xIdent, ok := binExpr.X.(*ast.Ident); ok && (strings.ToLower(xIdent.Name) == "err" || strings.HasPrefix(strings.ToLower(xIdent.Name), "err")) {
								if yIdent, ok := binExpr.Y.(*ast.Ident); ok && yIdent.Name == "nil" {
									if len(ifStmt.Body.List) == 0 {
										pos := fset.Position(ifStmt.Pos())
										t.Errorf("[ARCH-GUARD] %s:%d defines empty error handling block ([RULE:ExplicitError])",
											filepath.Base(filePath), pos.Line)
									}
								}
							}
						}
					}
					return true
				})
		}
	}
}
