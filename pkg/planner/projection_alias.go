package planner

import (
	"fmt"
	"strings"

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
		clean := strings.TrimSpace(colRef.Name)
		parts := strings.Split(clean, ".")
		leaf := sqlutil.CleanIdentifier(parts[len(parts)-1])
		if leaf != "" && leaf != "*" {
			return leaf
		}
	}
	return fmt.Sprintf("col%d", index)
}
