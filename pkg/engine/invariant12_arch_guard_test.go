package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestArchGuard_Invariant12_NoNewContainsAnyOrLastIndexDot enforces GEMINI.md Invariant 12
// across pkg/engine, pkg/planner, pkg/execution, and pkg/wire:
// new calls to strings.ContainsAny(...) or strings.LastIndex(..., ".") in non-test Go files
// are rejected unless explicitly allowlisted, steering new code to proc.ParseQualifiedIdent,
// proc.NewLexer, and pkg/sqlutil primitives.
func TestArchGuard_Invariant12_NoNewContainsAnyOrLastIndexDot(t *testing.T) {
	// Relative to repo root (cwd during `go test ./pkg/engine` is <repo>/pkg/engine).
	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	targetDirs := []string{
		"pkg/engine",
		"pkg/planner",
		"pkg/execution",
		"pkg/wire",
		"pkg/wire/tds",
	}

	// Per-file ceiling of existing allowlisted calls (line-number independent).
	// Ratchet down as remaining legacy sites are refactored; never increase without review.
	allowlistMax := map[string]int{
		"pkg/engine/dml_validator.go":        1,
		"pkg/engine/evaluator.go":            1, // "eE" float exponent check
		"pkg/engine/sqlexec.go":              3,
		"pkg/engine/sqlexec_derived.go":      1, // ".eE" float literal check
		"pkg/engine/sqlexec_eval.go":         1,
		"pkg/engine/sqlexec_explain.go":      1,
		"pkg/engine/sqlexec_merge.go":        1,
		"pkg/engine/sqlexec_openjson.go":     1,
		"pkg/engine/sqlexec_procs.go":        3,
		"pkg/engine/sqlexec_select.go":       3,
		"pkg/engine/sqlexec_string_split.go": 1,
		"pkg/engine/wire_routing.go":         1,
		"pkg/planner/bounds.go":              3,
		"pkg/planner/planner.go":             1,
		"pkg/planner/validator.go":           1,
		"pkg/execution/iterator.go":          3,
		"pkg/execution/project.go":           1,
		"pkg/execution/scan.go":              1,
		"pkg/execution/sort.go":              2,
		"pkg/wire/tds/token.go":              1,
	}

	fset := token.NewFileSet()
	for _, relDir := range targetDirs {
		absDir := filepath.Join(repoRoot, relDir)
		entries, err := os.ReadDir(absDir)
		if err != nil {
			t.Fatalf("failed to read %s: %v", absDir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			relPath := filepath.ToSlash(filepath.Join(relDir, name))
			absPath := filepath.Join(absDir, name)
			f, err := parser.ParseFile(fset, absPath, nil, 0)
			if err != nil {
				t.Fatalf("failed to parse %s: %v", relPath, err)
			}

			var hits []string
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
				switch sel.Sel.Name {
				case "ContainsAny":
					pos := fset.Position(call.Pos())
					hits = append(hits, filepath.ToSlash(pos.Filename)+":"+strconv.Itoa(pos.Line)+": strings.ContainsAny")
				case "LastIndex":
					if len(call.Args) == 2 {
						if lit, ok := call.Args[1].(*ast.BasicLit); ok && lit.Value == `"."` {
							pos := fset.Position(call.Pos())
							hits = append(hits, filepath.ToSlash(pos.Filename)+":"+strconv.Itoa(pos.Line)+": strings.LastIndex(..., \".\")")
						}
					}
				}
				return true
			})

			maxAllowed := allowlistMax[relPath]
			if len(hits) > maxAllowed {
				t.Errorf("[ARCH-GUARD][Invariant 12] %s has %d strings.ContainsAny / LastIndex(\".\") calls (max allowed %d); use proc.ParseQualifiedIdent, proc.NewLexer, or pkg/sqlutil instead:\n  %s",
					relPath, len(hits), maxAllowed, strings.Join(hits, "\n  "))
			}
		}
	}
}
