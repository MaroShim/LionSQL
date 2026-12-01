package storage_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCursorNextMustCheckErrGuard is a static go/ast architecture guard (FIX-CURSOR-ERR-SILENT-DROP-1).
// It scans every non-test Go file under pkg/ and fails if any function calls <cursor>.Next()
// without also checking <cursor>.Err() in the same enclosing function/closure.
func TestCursorNextMustCheckErrGuard(t *testing.T) {
	pkgRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("failed to resolve pkg root: %v", err)
	}

	ignoredReceivers := map[string]bool{
		"seq": true, // Sequence.Next()
		"tr":  true, // tar.Reader.Next()
		"pb":  true, // testing.PB.Next()
		"r":   true,
		"s":   true,
		"p":   true,
		"l":   true,
		"sc":  true,
	}

	fset := token.NewFileSet()
	var violations []string

	err = filepath.WalkDir(pkgRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "antlr" || d.Name() == "lib" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}

		checkBody := func(body *ast.BlockStmt) {
			if body == nil {
				return
			}
			nextCalls := make(map[string]token.Pos)
			errCalls := make(map[string]bool)

			ast.Inspect(body, func(n ast.Node) bool {
				// Do not cross into nested function literals; they are checked independently.
				if fl, isLit := n.(*ast.FuncLit); isLit && fl.Body != body {
					return false
				}
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 0 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				recvName := extractCursorRecvName(sel.X)
				if recvName == "" || ignoredReceivers[recvName] {
					return true
				}
				// Only enforce on identifiers that look like storage cursors.
				low := strings.ToLower(recvName)
				if !strings.Contains(low, "cur") {
					return true
				}
				switch sel.Sel.Name {
				case "Next":
					if _, exists := nextCalls[recvName]; !exists {
						nextCalls[recvName] = call.Pos()
					}
				case "Err":
					errCalls[recvName] = true
				}
				return true
			})

			for recv, pos := range nextCalls {
				if !errCalls[recv] {
					p := fset.Position(pos)
					rel, _ := filepath.Rel(pkgRoot, p.Filename)
					violations = append(violations, rel+":"+strconvItoa(p.Line)+": "+recv+".Next() called without "+recv+".Err()")
				}
			}
		}

		ast.Inspect(file, func(n ast.Node) bool {
			switch fn := n.(type) {
			case *ast.FuncDecl:
				checkBody(fn.Body)
			case *ast.FuncLit:
				checkBody(fn.Body)
			}
			return true
		})

		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir failed: %v", err)
	}

	if len(violations) > 0 {
		t.Fatalf("Cursor.Err() guard failed (%d violations):\n  %s", len(violations), strings.Join(violations, "\n  "))
	}
}

func extractCursorRecvName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	default:
		return ""
	}
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
