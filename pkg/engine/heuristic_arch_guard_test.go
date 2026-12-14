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

// heuristicCallMatcher reports a human-readable label when call is a forbidden heuristic call.
type heuristicCallMatcher func(call *ast.CallExpr) (string, bool)

// scanHeuristicCalls walks non-test Go files in dirs (relative to the repo root) and
// returns per-file hit lists for calls accepted by match.
func scanHeuristicCalls(t *testing.T, dirs []string, match heuristicCallMatcher) map[string][]string {
	t.Helper()
	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	fset := token.NewFileSet()
	out := make(map[string][]string)
	for _, relDir := range dirs {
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
			f, err := parser.ParseFile(fset, filepath.Join(absDir, name), nil, 0)
			if err != nil {
				t.Fatalf("failed to parse %s: %v", relPath, err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if label, hit := match(call); hit {
					pos := fset.Position(call.Pos())
					out[relPath] = append(out[relPath], relPath+":"+strconv.Itoa(pos.Line)+": "+label)
				}
				return true
			})
		}
	}
	return out
}

// pkgCall returns (pkg, fn) when call is of the form pkg.fn(...).
func pkgCall(call *ast.CallExpr) (string, string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", "", false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", "", false
	}
	return id.Name, sel.Sel.Name, true
}

func assertHeuristicCeiling(t *testing.T, tag string, hits map[string][]string, allow map[string]int, hint string) {
	t.Helper()
	for file, list := range hits {
		if max := allow[file]; len(list) > max {
			t.Errorf("[ARCH-GUARD][%s] %s has %d forbidden calls (max allowed %d); %s:\n  %s",
				tag, file, len(list), max, hint, strings.Join(list, "\n  "))
		}
	}
}

// TestArchGuard_NoPerCallRegexpCompile forbids dynamic regexp.Compile / regexp.MatchString in
// evaluation paths. Patterns must go through sqlutil.CompileCachedRegex (bounded, shared cache).
// Package-level regexp.MustCompile of static patterns remains permitted (HEUR-REGEX-CACHE-1).
func TestArchGuard_NoPerCallRegexpCompile(t *testing.T) {
	dirs := []string{
		"pkg/engine", "pkg/planner", "pkg/execution", "pkg/wire", "pkg/wire/tds",
		"pkg/proc", "pkg/proc/runtime", "pkg/catalog/virtual",
	}
	hits := scanHeuristicCalls(t, dirs, func(call *ast.CallExpr) (string, bool) {
		pkg, fn, ok := pkgCall(call)
		if !ok || pkg != "regexp" {
			return "", false
		}
		if fn == "Compile" || fn == "MatchString" || fn == "CompilePOSIX" {
			return "regexp." + fn, true
		}
		return "", false
	})
	assertHeuristicCeiling(t, "HEUR-REGEX-CACHE-1", hits, map[string]int{},
		"use sqlutil.CompileCachedRegex or sqlutil.MatchPOSIXRegex")
}

// isErrorStringExpr reports whether e is X.Error() or strings.ToLower/ToUpper(X.Error()).
func isErrorStringExpr(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" && len(call.Args) == 0 {
		return true
	}
	if pkg, fn, ok := pkgCall(call); ok && pkg == "strings" && (fn == "ToLower" || fn == "ToUpper") && len(call.Args) == 1 {
		return isErrorStringExpr(call.Args[0])
	}
	return false
}

// TestArchGuard_NoNewErrorStringMatching ratchets substring matching on err.Error().
// New code must classify errors with errors.Is / errors.As against storage sentinels
// (storage.ErrDivisionByZero, storage.ErrArithmeticOverflow, storage.ErrObjectAlreadyExists, ...)
// ([RULE:ExplicitError], HEUR-ERR-SENTINEL-1). Ceilings may only go down.
func TestArchGuard_NoNewErrorStringMatching(t *testing.T) {
	dirs := []string{
		"pkg/engine", "pkg/planner", "pkg/execution", "pkg/wire", "pkg/wire/tds",
		"pkg/proc", "pkg/proc/runtime", "pkg/catalog", "pkg/catalog/virtual",
		"pkg/storage", "pkg/storage/wiredtiger", "pkg/storage/memengine", "pkg/backup",
	}
	hits := scanHeuristicCalls(t, dirs, func(call *ast.CallExpr) (string, bool) {
		pkg, fn, ok := pkgCall(call)
		if !ok || pkg != "strings" || len(call.Args) < 1 {
			return "", false
		}
		switch fn {
		case "Contains", "HasPrefix", "HasSuffix", "Index", "EqualFold":
			if isErrorStringExpr(call.Args[0]) {
				return "strings." + fn + "(err.Error(), ...)", true
			}
		}
		return "", false
	})
	assertHeuristicCeiling(t, "HEUR-ERR-SENTINEL-1", hits, errorStringMatchCeiling,
		"classify with errors.Is / errors.As against storage sentinels instead")
}

// errorStringMatchCeiling is now empty (HEUR-ERR-SENTINEL-2): zero err.Error() substring matching allowed.
var errorStringMatchCeiling = map[string]int{}

// isKeywordLiteral reports whether lit is a quoted, pure upper-case SQL keyword phrase such as
// "SELECT", "MERGE INTO " or "NOT MATCHED".
func isKeywordLiteral(e ast.Expr) bool {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil || len(s) < 2 {
		return false
	}
	prevSpace := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c == '_' && !prevSpace:
			prevSpace = false
		case c == ' ' && !prevSpace:
			prevSpace = true
		default:
			return false
		}
	}
	return s[0] >= 'A' && s[0] <= 'Z'
}

// TestArchGuard_NoNewHasPrefixKeyword ratchets strings.HasPrefix(sql, "KEYWORD") in SQL routing
// code. New code must use sqlutil.HasPrefixKeyword / HasAnyPrefixKeyword / TrimPrefixKeyword, which
// skip leading comments and enforce word boundaries (Invariant 12, HEUR-HASPREFIX-KEYWORD-1).
// Remaining entries either slice the input by fixed offsets right after the check or compare
// normalized enum tags (join types, command tags); ceilings may only go down.
func TestArchGuard_NoNewHasPrefixKeyword(t *testing.T) {
	dirs := []string{"pkg/engine", "pkg/planner", "pkg/execution", "pkg/wire", "pkg/wire/tds"}
	hits := scanHeuristicCalls(t, dirs, func(call *ast.CallExpr) (string, bool) {
		pkg, fn, ok := pkgCall(call)
		if !ok || pkg != "strings" || fn != "HasPrefix" || len(call.Args) != 2 {
			return "", false
		}
		if isKeywordLiteral(call.Args[1]) {
			return "strings.HasPrefix(..., " + call.Args[1].(*ast.BasicLit).Value + ")", true
		}
		return "", false
	})
	assertHeuristicCeiling(t, "HEUR-HASPREFIX-KEYWORD-1", hits, hasPrefixKeywordCeiling,
		"use sqlutil.HasPrefixKeyword / HasAnyPrefixKeyword / TrimPrefixKeyword")
}

// hasPrefixKeywordCeiling lists legacy keyword HasPrefix calls still pending conversion.
var hasPrefixKeywordCeiling = map[string]int{
	"pkg/engine/dml_parser.go":      2,
	"pkg/engine/sqlexec.go":         1,
	"pkg/engine/sqlexec_apply.go":   1,
	"pkg/engine/sqlexec_dbcc.go":    2,
	"pkg/engine/sqlexec_derived.go": 19,
	"pkg/engine/sqlexec_dml.go":     2,
	"pkg/engine/sqlexec_merge.go":   11,
	"pkg/engine/sqlexec_pivot.go":   1,
	"pkg/engine/sqlexec_prepare.go": 5,
	"pkg/execution/aggregate.go":    1,
	"pkg/execution/join.go":         10,
	"pkg/execution/project.go":      1,
	"pkg/planner/explain.go":        5,
	"pkg/planner/planner.go":        12,
	"pkg/planner/pushdown.go":       4,
	"pkg/wire/server.go":            3,
}

// TestArchGuard_NoBlankIgnoredEvalErrors prevents silently discarding the error return
// of *WithContextErr evaluation helpers via `, _ :=` / `, _ =` ([RULE:ExplicitError]).
// Legacy non-Err wrappers in eval.go and filter.go are allowlisted at 1 each.
func TestArchGuard_NoBlankIgnoredEvalErrors(t *testing.T) {
	dirs := []string{"pkg/execution", "pkg/engine", "pkg/planner"}
	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	fset := token.NewFileSet()
	guarded := map[string]bool{
		"EvalTupleBoolExprWithContextErr":  true,
		"EvalConditionTupleWithContextErr": true,
	}
	allowlist := map[string]int{
		"pkg/execution/eval.go":   1, // EvalTupleBoolExprWithContext legacy wrapper
		"pkg/execution/filter.go": 1, // EvalConditionTupleWithContext legacy wrapper
	}
	hits := make(map[string][]string)
	for _, relDir := range dirs {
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
			f, err := parser.ParseFile(fset, filepath.Join(absDir, name), nil, 0)
			if err != nil {
				t.Fatalf("failed to parse %s: %v", relPath, err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				as, ok := n.(*ast.AssignStmt)
				if !ok || len(as.Lhs) != 2 || len(as.Rhs) != 1 {
					return true
				}
				blank, ok := as.Lhs[1].(*ast.Ident)
				if !ok || blank.Name != "_" {
					return true
				}
				call, ok := as.Rhs[0].(*ast.CallExpr)
				if !ok {
					return true
				}
				var fnName string
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					fnName = fun.Name
				case *ast.SelectorExpr:
					fnName = fun.Sel.Name
				}
				if guarded[fnName] {
					pos := fset.Position(as.Pos())
					hits[relPath] = append(hits[relPath], relPath+":"+strconv.Itoa(pos.Line)+": _, _ = "+fnName)
				}
				return true
			})
		}
	}
	assertHeuristicCeiling(t, "EXPLICIT-ERROR-EVAL", hits, allowlist,
		"propagate the evaluation error instead of discarding it with _")
}

// TestArchGuard_NoNewSplitComma prevents new context-blind strings.Split / SplitN / SplitAfter(..., ",")
// calls in SQL routing/planner/execution/proc/virtual packages; SQL comma lists must use
// sqlutil.SplitTopLevel(s, ',') (Invariant 12, HEUR-DOT-COMMA-SPLIT-1).
func TestArchGuard_NoNewSplitComma(t *testing.T) {
	dirs := []string{
		"pkg/engine", "pkg/planner", "pkg/execution", "pkg/wire", "pkg/wire/tds",
		"pkg/proc", "pkg/catalog/virtual",
	}
	hits := scanHeuristicCalls(t, dirs, func(call *ast.CallExpr) (string, bool) {
		pkg, fn, ok := pkgCall(call)
		if !ok || pkg != "strings" {
			return "", false
		}
		if (fn == "Split" || fn == "SplitN" || fn == "SplitAfter") && len(call.Args) >= 2 {
			if lit, ok := call.Args[1].(*ast.BasicLit); ok && lit.Value == `","` {
				return "strings." + fn + `(..., ",")`, true
			}
		}
		return "", false
	})
	allow := map[string]int{
		"pkg/planner/planner.go":      1, // internal composite chosenCol key
		"pkg/execution/merge_join.go": 3, // internal composite join key
		"pkg/proc/builtins_json.go":   2, // JSON array literal fallback
	}
	assertHeuristicCeiling(t, "HEUR-DOT-COMMA-SPLIT-1", hits, allow,
		"use sqlutil.SplitTopLevel(s, ',') for SQL comma lists")
}
