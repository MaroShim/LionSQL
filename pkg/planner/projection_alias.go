package planner

import (
	"fmt"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
)

// DeriveProjectionOutputAlias calculates the canonical column output alias for a projection,
// ensuring 100% semantic parity between AST Validator and Binder:
// 1. Explicit alias if specified (e.g. "AS my_col" -> "my_col").
// 2. Unqualified column name if expression is a column reference (e.g. "u.id" -> "id").
// 3. Fallback positional ordinal name (e.g. "col0", "col1") for unaliased compound expressions.
func DeriveProjectionOutputAlias(p proc.Projection, index int) string {
	if p.Alias != "" {
		return sqlutil.CleanIdentifier(p.Alias)
	}
	if colRef, ok := p.Expr.(*proc.ColumnRefExpr); ok {
		if _, leaf, ok := proc.ParseQualifiedIdent(colRef.Name); ok && leaf != "" && leaf != "*" {
			return leaf
		}
		// Quoted reserved-keyword identifiers (e.g. "group", "order") are unquoted
		// by the parser into ColumnRefExpr.Name, causing ParseQualifiedIdent to
		// lex them as keyword tokens rather than TokenIdent.
		parts := sqlutil.SplitTopLevel(colRef.Name, '.')
		if len(parts) > 0 {
			if leaf := sqlutil.CleanIdentifier(parts[len(parts)-1]); leaf != "" && leaf != "*" {
				return leaf
			}
		}
	}
	return fmt.Sprintf("col%d", index)
}
