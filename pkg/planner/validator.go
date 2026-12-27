package planner

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// ClauseScope identifies the syntactic SQL clause being validated.
type ClauseScope int

const (
	ScopeWhere ClauseScope = 1 << iota
	ScopeJoinOn
	ScopeGroupBy
	ScopeHaving
	ScopeOrderBy
	ScopeReturning
	ScopeValues
	ScopeUpdateSet
)

func scopeName(scope ClauseScope) string {
	switch scope {
	case ScopeWhere:
		return "WHERE"
	case ScopeJoinOn:
		return "JOIN ON"
	case ScopeGroupBy:
		return "GROUP BY"
	case ScopeHaving:
		return "HAVING"
	case ScopeOrderBy:
		return "ORDER BY"
	case ScopeReturning:
		return "RETURNING"
	case ScopeValues:
		return "VALUES"
	case ScopeUpdateSet:
		return "UPDATE SET"
	default:
		return "clause"
	}
}

// WalkAST recursively traverses an expression AST executing fn on each node.
// It stops traversal and returns error if fn returns an error.
// Subqueries are visited as boundary nodes, but their inner clauses are not walked
// as belonging to the outer scope.
func WalkAST(expr proc.Expr, fn func(node proc.Expr) error) error {
	if expr == nil {
		return nil
	}
	if err := fn(expr); err != nil {
		return err
	}
	switch e := expr.(type) {
	case *proc.FunctionCallExpr:
		fnUpper := strings.ToUpper(e.Name)
		isDatePartFn := fnUpper == "DATEPART" || fnUpper == "DATE_PART" || fnUpper == "DATENAME" ||
			fnUpper == "DATEADD" || fnUpper == "DATEDIFF" || fnUpper == "DATEDIFF_BIG" ||
			fnUpper == "DATE_BUCKET" || fnUpper == "DATEBUCKET" || fnUpper == "DATETRUNC" || fnUpper == "DATE_TRUNC"
		for idx, arg := range e.Args {
			if idx == 0 && isDatePartFn {
				if colRef, ok := arg.(*proc.ColumnRefExpr); ok && proc.IsDatePart(colRef.Name) {
					continue
				}
			}
			if err := WalkAST(arg, fn); err != nil {
				return err
			}
		}
		if e.Filter != nil {
			if err := WalkAST(e.Filter, fn); err != nil {
				return err
			}
		}
	case *proc.BinaryExpr:
		if err := WalkAST(e.Left, fn); err != nil {
			return err
		}
		return WalkAST(e.Right, fn)
	case *proc.UnaryExpr:
		return WalkAST(e.Expr, fn)
	case *proc.CastExpr:
		return WalkAST(e.Expr, fn)
	case *proc.IsNullExpr:
		return WalkAST(e.Expr, fn)
	case *proc.IsDistinctExpr:
		if err := WalkAST(e.Left, fn); err != nil {
			return err
		}
		return WalkAST(e.Right, fn)
	case *proc.CaseExpr:
		if err := WalkAST(e.Operand, fn); err != nil {
			return err
		}
		if err := WalkAST(e.Else, fn); err != nil {
			return err
		}
		for _, b := range e.Whens {
			if err := WalkAST(b.Condition, fn); err != nil {
				return err
			}
			if err := WalkAST(b.Result, fn); err != nil {
				return err
			}
		}
	case *proc.InExpr:
		if err := WalkAST(e.Expr, fn); err != nil {
			return err
		}
		for _, itm := range e.List {
			if err := WalkAST(itm, fn); err != nil {
				return err
			}
		}
		// Subquery boundary: e.Query is evaluated in inner scope
		return nil
	case *proc.BetweenExpr:
		if err := WalkAST(e.Expr, fn); err != nil {
			return err
		}
		if err := WalkAST(e.Low, fn); err != nil {
			return err
		}
		return WalkAST(e.High, fn)
	case *proc.LikeExpr:
		if err := WalkAST(e.Expr, fn); err != nil {
			return err
		}
		if err := WalkAST(e.Pattern, fn); err != nil {
			return err
		}
		if e.Escape != nil {
			return WalkAST(e.Escape, fn)
		}
	case *proc.CollateExpr:
		return WalkAST(e.Expr, fn)
	case *proc.TupleExpr:
		for _, elem := range e.Elements {
			if err := WalkAST(elem, fn); err != nil {
				return err
			}
		}
	case *proc.WithinGroupExpr:
		if e.Function != nil {
			if err := WalkAST(e.Function, fn); err != nil {
				return err
			}
		}
		if e.OrderBy != nil {
			if err := WalkAST(e.OrderBy, fn); err != nil {
				return err
			}
		}
	case *proc.QuantifiedComparisonExpr:
		if err := WalkAST(e.Expr, fn); err != nil {
			return err
		}
		for _, itm := range e.List {
			if err := WalkAST(itm, fn); err != nil {
				return err
			}
		}
		// Subquery boundary: e.Query is evaluated in inner scope
		return nil
	case *proc.ScalarSubqueryExpr, *proc.ExistsExpr:
		// Subquery boundary: do not traverse inner clauses as outer scope
		return nil
	}
	return nil
}

// CheckDisallowedExprs walks an expression AST to detect disallowed constructs in the given scope.
func CheckDisallowedExprs(expr proc.Expr, scope ClauseScope) error {
	if expr == nil {
		return nil
	}
	return WalkAST(expr, func(node proc.Expr) error {
		switch n := node.(type) {
		case *proc.FunctionCallExpr:
			if n.HasOver {
				// Window functions are disallowed in WHERE, HAVING, GROUP BY, JOIN ON, UPDATE SET, and VALUES
				if scope&(ScopeWhere|ScopeHaving|ScopeGroupBy|ScopeJoinOn|ScopeUpdateSet|ScopeValues) != 0 {
					return fmt.Errorf("window functions are not allowed in %s", scopeName(scope))
				}
			} else if proc.IsAggregateFunctionName(n.Name) {
				// Aggregate functions are disallowed in WHERE, JOIN ON, GROUP BY, UPDATE SET, and VALUES
				if scope&(ScopeWhere|ScopeJoinOn|ScopeGroupBy|ScopeUpdateSet|ScopeValues) != 0 {
					return fmt.Errorf("aggregate functions are not allowed in %s", scopeName(scope))
				}
			}
		}
		return nil
	})
}

// ValidateQueryAST validates semantic invariants on a parsed GeneralSelectStmt.
func ValidateQueryAST(stmt *proc.GeneralSelectStmt, schemas map[string]*storage.TableSchema) error {
	return ValidateQueryASTWithParent(stmt, schemas, nil)
}

// ValidateQueryASTWithArithAbort validates an AST with explicit ARITHABORT option awareness.
func ValidateQueryASTWithArithAbort(stmt *proc.GeneralSelectStmt, schemas map[string]*storage.TableSchema, arithAbortOff bool) error {
	return validateQueryASTInternal(stmt, schemas, nil, 0, arithAbortOff)
}

// ValidateQueryASTWithParent validates semantic rules and column references for a query within an optional parent scope.
func ValidateQueryASTWithParent(stmt *proc.GeneralSelectStmt, schemas map[string]*storage.TableSchema, parentScope *TableScope) error {
	arithOff := false
	if parentScope != nil {
		arithOff = parentScope.arithAbortOff
	}
	return validateQueryASTInternal(stmt, schemas, parentScope, 0, arithOff)
}

func validateQueryASTInternal(stmt *proc.GeneralSelectStmt, schemas map[string]*storage.TableSchema, parentScope *TableScope, depth int, arithAbortOff bool) error {
	if stmt == nil {
		return nil
	}
	if depth > 64 {
		return fmt.Errorf("subquery nesting depth exceeds maximum limit of 64")
	}

	// 1. LIMIT and OFFSET Clause Validation
	if err := validateLimitOffset(stmt.LimitExpr, stmt.OffsetExpr); err != nil {
		return err
	}

	// 2. FROM and JOIN Clauses Validation & TableScope Initialization
	scope, err := setupTableScopeAndValidateJoins(stmt, schemas, parentScope)
	if err != nil {
		return err
	}
	if scope != nil {
		scope.arithAbortOff = arithAbortOff
		scope.hasCatalog = schemas != nil
	}

	// 3. WHERE Clause Validation
	if err := validateWhereClause(stmt.Where, scope, schemas); err != nil {
		return err
	}

	// 4. GROUP BY Clause Validation (with Table Column Primacy)
	resolvedGroupBy, err := validateGroupByClause(stmt, scope, schemas)
	if err != nil {
		return err
	}

	hasGroupBy := len(stmt.GroupBy) > 0
	hasHavingOnly := !hasGroupBy && stmt.Having != nil

	// 5. HAVING Clause Validation (with unaggregated column validation)
	if err := validateHavingClause(stmt.Having, resolvedGroupBy, hasGroupBy, hasHavingOnly, scope, schemas, stmt.Projections); err != nil {
		return err
	}

	// 6. PROJECTIONS Clause Validation
	if err := validateProjections(stmt.Projections, resolvedGroupBy, hasGroupBy, hasHavingOnly, scope, schemas); err != nil {
		return err
	}

	// 7. ORDER BY Clause Validation
	if err := validateOrderByClause(stmt.OrderBy, stmt.Projections, stmt.Distinct, stmt.DistinctOn, resolvedGroupBy, hasGroupBy, hasHavingOnly, scope, schemas); err != nil {
		return err
	}

	// 8. Recursive Subquery AST Validation
	childSubqueries := collectSubqueriesFromQuery(stmt)
	for _, sub := range childSubqueries {
		childParent := scope
		if !sub.allowOuter {
			childParent = nil
		}
		if err := validateQueryASTInternal(sub.stmt, schemas, childParent, depth+1, arithAbortOff); err != nil {
			return err
		}
	}

	return nil
}

// -----------------------------------------------------------------------------
// Consolidated Clause-Level Validation Contracts
// -----------------------------------------------------------------------------

func validateLimitOffsetExpr(expr proc.Expr, clause string, allowAll bool) error {
	if expr == nil {
		return nil
	}
	if isNegativeLiteral(expr) {
		if clause == "LIMIT" {
			return fmt.Errorf("LIMIT must not be negative (SQLSTATE 2201W)")
		}
		return fmt.Errorf("OFFSET must not be negative (SQLSTATE 2201X)")
	}
	switch e := expr.(type) {
	case *proc.ColumnRefExpr:
		if allowAll && strings.EqualFold(e.Name, "ALL") {
			return nil
		}
		return fmt.Errorf("syntax error: argument of %s must be type bigint, not column %q", clause, e.Name)
	case *proc.LiteralExpr:
		if !e.Val.IsNull && e.Val.Type != storage.TypeInt {
			return fmt.Errorf("syntax error: argument of %s must be an integer", clause)
		}
	}
	return nil
}

func validateLimitOffset(limit, offset proc.Expr) error {
	if err := validateLimitOffsetExpr(limit, "LIMIT", true); err != nil {
		return err
	}
	if err := validateLimitOffsetExpr(offset, "OFFSET", false); err != nil {
		return err
	}
	return nil
}

// DeriveSubquerySchema computes the projected TableSchema and open/closed state of a subquery.
func DeriveSubquerySchema(alias string, subquery *proc.GeneralSelectStmt, schemas map[string]*storage.TableSchema) (*storage.TableSchema, bool) {
	return deriveSubquerySchema(alias, subquery, schemas)
}

func deriveSubquerySchema(alias string, subquery *proc.GeneralSelectStmt, schemas map[string]*storage.TableSchema) (*storage.TableSchema, bool) {
	if subquery == nil {
		return nil, false
	}
	var cols []storage.Column
	isOpen := false

	// Build map of subquery's tables/aliases -> TableSchema, and track which are open
	subTables := make(map[string]*storage.TableSchema)
	subTablesOpen := make(map[string]bool)
	var fromSubSch *storage.TableSchema
	fromSubIsOpen := false

	if subquery.From.Subquery != nil {
		fromSubSch, fromSubIsOpen = deriveSubquerySchema(subquery.From.Alias, subquery.From.Subquery, schemas)
		if fromSubSch != nil && subquery.From.Alias != "" {
			cleanAlias := strings.ToLower(sqlutil.CleanIdentifier(subquery.From.Alias))
			subTables[cleanAlias] = fromSubSch
			if fromSubIsOpen {
				subTablesOpen[cleanAlias] = true
			}
		}
	} else if subquery.From.Name != "" {
		tSch := findSchemaFromMap(schemas, subquery.From.Name)
		if tSch != nil {
			cleanName := strings.ToLower(sqlutil.CleanIdentifier(subquery.From.Name))
			subTables[cleanName] = tSch
			bare := strings.ToLower(proc.CleanSchemaPrefix(subquery.From.Name))
			subTables[bare] = tSch
			if subquery.From.Alias != "" {
				cleanAlias := strings.ToLower(sqlutil.CleanIdentifier(subquery.From.Alias))
				subTables[cleanAlias] = tSch
			}
		}
	}

	for _, j := range flattenASTJoins(subquery.Joins) {
		if j.Table.Subquery != nil {
			jSubSch, jSubIsOpen := deriveSubquerySchema(j.Table.Alias, j.Table.Subquery, schemas)
			if jSubSch != nil && j.Table.Alias != "" {
				cleanAlias := strings.ToLower(sqlutil.CleanIdentifier(j.Table.Alias))
				subTables[cleanAlias] = jSubSch
				if jSubIsOpen {
					subTablesOpen[cleanAlias] = true
				}
			}
		} else if j.Table.Name != "" {
			tSch := findSchemaFromMap(schemas, j.Table.Name)
			if tSch != nil {
				cleanName := strings.ToLower(sqlutil.CleanIdentifier(j.Table.Name))
				subTables[cleanName] = tSch
				bare := strings.ToLower(proc.CleanSchemaPrefix(j.Table.Name))
				subTables[bare] = tSch
				if j.Table.Alias != "" {
					cleanAlias := strings.ToLower(sqlutil.CleanIdentifier(j.Table.Alias))
					subTables[cleanAlias] = tSch
				}
			}
		}
	}

	for i, p := range subquery.Projections {
		// Check for wildcard: * or qual.*
		isStar := false
		var starQualifier string

		if colRef, ok := p.Expr.(*proc.ColumnRefExpr); ok {
			trimmed := strings.TrimSpace(colRef.Name)
			if trimmed == "*" {
				isStar = true
			} else {
				parts := sqlutil.SplitTopLevel(trimmed, '.')
				if len(parts) > 1 && sqlutil.CleanIdentifier(parts[len(parts)-1]) == "*" {
					isStar = true
					starQualifier = strings.ToLower(sqlutil.CleanIdentifier(parts[len(parts)-2]))
				}
			}
		}

		if isStar {
			if starQualifier == "" {
				// Bare *
				// Check if all tables in FROM and all JOINs have known, closed schemas
				allKnown := true
				var starCols []storage.Column

				// 1. FROM table
				if subquery.From.Subquery != nil {
					if fromSubSch != nil && !fromSubIsOpen {
						starCols = append(starCols, fromSubSch.Columns...)
					} else {
						allKnown = false
					}
				} else if subquery.From.Name != "" {
					if tSch := findSchemaFromMap(schemas, subquery.From.Name); tSch != nil {
						starCols = append(starCols, tSch.Columns...)
					} else {
						allKnown = false
					}
				} else {
					allKnown = false
				}

				// 2. JOIN tables
				if allKnown {
					for _, j := range flattenASTJoins(subquery.Joins) {
						if j.Table.Subquery != nil {
							cleanAlias := strings.ToLower(sqlutil.CleanIdentifier(j.Table.Alias))
							jSubSch, found := subTables[cleanAlias]
							if found && jSubSch != nil && !subTablesOpen[cleanAlias] {
								starCols = append(starCols, jSubSch.Columns...)
							} else {
								allKnown = false
								break
							}
						} else if j.Table.Name != "" {
							if tSch := findSchemaFromMap(schemas, j.Table.Name); tSch != nil {
								starCols = append(starCols, tSch.Columns...)
							} else {
								allKnown = false
								break
							}
						} else {
							allKnown = false
							break
						}
					}
				}

				if allKnown {
					cols = append(cols, starCols...)
				} else {
					isOpen = true
				}
			} else {
				// Qualified wildcard: qual.*
				if tSch, found := subTables[starQualifier]; found && tSch != nil {
					cols = append(cols, tSch.Columns...)
					if subTablesOpen[starQualifier] {
						isOpen = true
					}
				} else {
					isOpen = true
				}
			}
			continue
		}

		// Named / regular projection
		colName := DeriveProjectionOutputAlias(p, i)
		cols = append(cols, storage.Column{
			Name: colName,
			Type: storage.TypeUnknown,
		})
	}

	return &storage.TableSchema{
		Name:    alias,
		Columns: cols,
	}, isOpen
}

func setupTableScopeAndValidateJoins(stmt *proc.GeneralSelectStmt, schemas map[string]*storage.TableSchema, parentScope *TableScope) (*TableScope, error) {
	// Base Structural Invariant: Subqueries in FROM or JOIN must have an alias (SQLSTATE 42601)
	if stmt.From.Subquery != nil && strings.TrimSpace(stmt.From.Alias) == "" {
		return nil, storage.ClassErrorf(storage.ErrSemanticError, "subquery in FROM must have an alias (SQLSTATE 42601)")
	}
	for _, j := range flattenASTJoins(stmt.Joins) {
		if j.Table.Subquery != nil && strings.TrimSpace(j.Table.Alias) == "" {
			return nil, storage.ClassErrorf(storage.ErrSemanticError, "subquery in FROM must have an alias (SQLSTATE 42601)")
		}
	}

	scope := NewTableScopeWithParent(parentScope)
	if len(schemas) > 0 {
		if stmt.From.Subquery != nil {
			subSch, isOpen := deriveSubquerySchema(stmt.From.Alias, stmt.From.Subquery, schemas)
			if err := scope.RegisterWithOpen("", stmt.From.Alias, subSch, isOpen); err != nil {
				return nil, err
			}
		} else if stmt.From.Name != "" {
			var sch *storage.TableSchema
			if stmt.From.RawName != "" && strings.Count(stmt.From.RawName, ".") >= 2 {
				sch = findSchemaFromMap(schemas, stmt.From.RawName)
			}
			if sch == nil {
				sch = findSchemaFromMap(schemas, stmt.From.Name)
			}
			if sch == nil {
				if stmt.From.IsTVF || isScalarFromBuiltin(stmt.From.Name) || strings.HasPrefix(strings.ToLower(stmt.From.Name), "sys.") || isOpenRowsetBuiltin(stmt.From.Name) {
					if err := scope.RegisterWithOpen(stmt.From.Name, stmt.From.Alias, nil, true); err != nil {
						return nil, err
					}
				} else {
					return nil, fmt.Errorf("table not found: %s", stmt.From.Name)
				}
			} else {
				if err := scope.Register(stmt.From.Name, stmt.From.Alias, sch); err != nil {
					return nil, err
				}
			}
		}

		for _, j := range flattenASTJoins(stmt.Joins) {
			if j.Table.Subquery != nil {
				subSch, isOpen := deriveSubquerySchema(j.Table.Alias, j.Table.Subquery, schemas)
				if err := scope.RegisterWithOpen("", j.Table.Alias, subSch, isOpen); err != nil {
					return nil, err
				}
			} else if j.Table.Name != "" {
				var sch *storage.TableSchema
				if j.Table.RawName != "" && strings.Count(j.Table.RawName, ".") >= 2 {
					sch = findSchemaFromMap(schemas, j.Table.RawName)
				}
				if sch == nil {
					sch = findSchemaFromMap(schemas, j.Table.Name)
				}
				if sch == nil {
					if j.Table.IsTVF || isScalarFromBuiltin(j.Table.Name) || strings.HasPrefix(strings.ToLower(j.Table.Name), "sys.") || isOpenRowsetBuiltin(j.Table.Name) {
						if err := scope.RegisterWithOpen(j.Table.Name, j.Table.Alias, nil, true); err != nil {
							return nil, err
						}
					} else {
						return nil, fmt.Errorf("table not found: %s", j.Table.Name)
					}
				} else {
					if err := scope.Register(j.Table.Name, j.Table.Alias, sch); err != nil {
						return nil, err
					}
				}
			}
		}

		for _, p := range stmt.Projections {
			if p.Alias != "" {
				scope.AddProjectionAlias(p.Alias)
			} else if colRef, ok := p.Expr.(*proc.ColumnRefExpr); ok {
				scope.AddProjectionOutputName(colRef.Name)
			}
		}

		// Incremental JOIN ON Scope validation: each join ON condition can only see tables declared up to that join
		joinScope := NewTableScopeWithParent(parentScope)
		if stmt.From.Subquery != nil {
			subSch, isOpen := deriveSubquerySchema(stmt.From.Alias, stmt.From.Subquery, schemas)
			if err := joinScope.RegisterWithOpen("", stmt.From.Alias, subSch, isOpen); err != nil {
				return nil, err
			}
		} else if stmt.From.Name != "" {
			var sch *storage.TableSchema
			if stmt.From.RawName != "" && strings.Count(stmt.From.RawName, ".") >= 2 {
				sch = findSchemaFromMap(schemas, stmt.From.RawName)
			}
			if sch == nil {
				sch = findSchemaFromMap(schemas, stmt.From.Name)
			}
			isOpen := (sch == nil)
			if err := joinScope.RegisterWithOpen(stmt.From.Name, stmt.From.Alias, sch, isOpen); err != nil {
				return nil, err
			}
		}
		for _, j := range flattenASTJoins(stmt.Joins) {
			if j.Table.Subquery != nil {
				subSch, isOpen := deriveSubquerySchema(j.Table.Alias, j.Table.Subquery, schemas)
				if err := joinScope.RegisterWithOpen("", j.Table.Alias, subSch, isOpen); err != nil {
					return nil, err
				}
			} else if j.Table.Name != "" {
				var sch *storage.TableSchema
				if j.Table.RawName != "" && strings.Count(j.Table.RawName, ".") >= 2 {
					sch = findSchemaFromMap(schemas, j.Table.RawName)
				}
				if sch == nil {
					sch = findSchemaFromMap(schemas, j.Table.Name)
				}
				isOpen := (sch == nil)
				if err := joinScope.RegisterWithOpen(j.Table.Name, j.Table.Alias, sch, isOpen); err != nil {
					return nil, err
				}
			}
			if j.On != nil {
				if err := ValidateCommonFilterExprWithParent(j.On, ScopeJoinOn, schemas, joinScope); err != nil {
					return nil, err
				}
				if err := joinScope.ValidateExpr(j.On); err != nil {
					return nil, err
				}
			}
		}
	} else {
		// Non-catalog syntactic verification for JOIN ON
		for _, j := range flattenASTJoins(stmt.Joins) {
			if j.On != nil {
				if err := ValidateCommonFilterExprWithParent(j.On, ScopeJoinOn, schemas, scope); err != nil {
					return nil, err
				}
			}
		}
	}

	return scope, nil
}

func validateWhereClause(where proc.Expr, scope *TableScope, schemas map[string]*storage.TableSchema) error {
	if where == nil {
		return nil
	}
	if err := ValidateCommonFilterExprWithParent(where, ScopeWhere, schemas, scope); err != nil {
		return err
	}
	arithOff := false
	if scope != nil {
		arithOff = scope.arithAbortOff
	}
	if err := ValidateConstantDomainBoundsWithArithAbort(where, arithOff); err != nil {
		return err
	}
	if scope != nil && scope.HasSchemas() {
		if err := scope.ValidateExpr(where); err != nil {
			return err
		}
	}
	return nil
}

func validateGroupByClause(stmt *proc.GeneralSelectStmt, scope *TableScope, schemas map[string]*storage.TableSchema) ([]proc.Expr, error) {
	if len(stmt.GroupBy) == 0 {
		return nil, nil
	}

	arithOff := false
	if scope != nil {
		arithOff = scope.arithAbortOff
	}
	for _, g := range stmt.GroupBy {
		if err := CheckDisallowedExprs(g, ScopeGroupBy); err != nil {
			return nil, err
		}
		if err := ValidateConstantDomainBoundsWithArithAbort(g, arithOff); err != nil {
			return nil, err
		}
		if err := ValidateNoNestedAggregates(g); err != nil {
			return nil, err
		}
		if err := ValidateSubqueryExprsWithParent(g, schemas, scope); err != nil {
			return nil, err
		}
		// Negative integer position check (e.g. GROUP BY -1)
		if un, ok := g.(*proc.UnaryExpr); ok && un.Op == proc.TokenMinus {
			if lit, ok := un.Expr.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt {
				ord := -int(lit.Val.IVal)
				return nil, fmt.Errorf("GROUP BY position %d is not in select list", ord)
			}
		}
		if lit, ok := g.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && !lit.Val.IsNull {
			ord := int(lit.Val.IVal)
			hasNonAggTableCol := false
			for _, p := range stmt.Projections {
				if !hasTopLevelAggregateExpr(p.Expr) && !proc.IsConstantExpr(p.Expr) {
					hasNonAggTableCol = true
					break
				}
			}
			if !hasNonAggTableCol {
				// Pure aggregate/constant select list (e.g. SELECT count(*) FROM t GROUP BY 1):
				// treat literal as single-group constant key, do not treat as projection ordinal position!
				continue
			}

			if ord < 1 || ord > len(stmt.Projections) {
				return nil, fmt.Errorf("GROUP BY position %d is not in select list", ord)
			}
			proj := stmt.Projections[ord-1]
			if hasTopLevelAggregateExpr(proj.Expr) {
				return nil, fmt.Errorf("aggregate functions are not allowed in GROUP BY (cannot group by aggregate column position %d)", ord)
			}
			if hasTopLevelWindowExpr(proj.Expr) {
				return nil, fmt.Errorf("window functions are not allowed in GROUP BY (cannot group by window column position %d)", ord)
			}
		}
	}

	if scope != nil && scope.HasSchemas() {
		for _, g := range stmt.GroupBy {
			if err := scope.ValidateGroupByExpr(g); err != nil {
				return nil, err
			}
		}
	}

	// Resolve GROUP BY expressions for Projections and OrderBy validation
	// Enforcing Table Column Primacy: physical table column strictly takes precedence over projection alias!
	var resolvedGroupBy []proc.Expr
	for _, g := range stmt.GroupBy {
		resolvedGroupBy = append(resolvedGroupBy, g)
		if colExpr, ok := g.(*proc.CollateExpr); ok {
			resolvedGroupBy = append(resolvedGroupBy, colExpr.Expr)
		}
		if lit, ok := g.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && !lit.Val.IsNull {
			ord := int(lit.Val.IVal)
			if ord >= 1 && ord <= len(stmt.Projections) {
				resolvedGroupBy = append(resolvedGroupBy, stmt.Projections[ord-1].Expr)
			}
		}
		if colRef, ok := g.(*proc.ColumnRefExpr); ok {
			cleanName := strings.ToLower(sqlutil.CleanIdentifier(colRef.Name))
			isTableCol := false
			if scope != nil {
				for _, inst := range scope.instances {
					if inst.Schema != nil {
						if _, _, found := inst.Schema.FindColumn(cleanName); found {
							isTableCol = true
							break
						}
					}
				}
			}
			if !isTableCol {
				for _, p := range stmt.Projections {
					if p.Alias != "" && strings.EqualFold(sqlutil.CleanIdentifier(p.Alias), cleanName) {
						resolvedGroupBy = append(resolvedGroupBy, p.Expr)
					}
				}
			}
		}
	}

	return resolvedGroupBy, nil
}

func validateHavingClause(having proc.Expr, resolvedGroupBy []proc.Expr, hasGroupBy bool, hasHavingOnly bool, scope *TableScope, schemas map[string]*storage.TableSchema, projections []proc.Projection) error {
	if having == nil {
		return nil
	}
	if err := ValidateCommonFilterExprWithParent(having, ScopeHaving, schemas, scope); err != nil {
		return err
	}
	if scope != nil && scope.HasSchemas() {
		if err := scope.ValidateHavingExpr(having); err != nil {
			return err
		}
	}
	if hasGroupBy {
		if err := ValidateProjectionUnderGroupByWithProjectionsAndScope(having, resolvedGroupBy, false, projections, scope); err != nil {
			return err
		}
	} else if hasHavingOnly {
		if err := ValidateProjectionUnderHavingWithProjectionsAndScope(having, false, projections, scope); err != nil {
			return err
		}
	}
	return nil
}

func validateProjections(projections []proc.Projection, resolvedGroupBy []proc.Expr, hasGroupBy bool, hasHavingOnly bool, scope *TableScope, schemas map[string]*storage.TableSchema) error {
	arithOff := false
	if scope != nil {
		arithOff = scope.arithAbortOff
	}
	for _, p := range projections {
		if p.Expr == nil {
			continue
		}
		if err := ValidateConstantDomainBoundsWithArithAbort(p.Expr, arithOff); err != nil {
			return err
		}
		if err := ValidateNoNestedAggregates(p.Expr); err != nil {
			return err
		}
		if err := ValidateNoNestedWindowFunctions(p.Expr); err != nil {
			return err
		}
		if err := ValidateSubqueryExprsWithParent(p.Expr, schemas, scope); err != nil {
			return err
		}

		if hasHavingOnly {
			if !proc.IsConstantExpr(p.Expr) {
				if err := ValidateProjectionUnderHaving(p.Expr, false); err != nil {
					return err
				}
			}
		}

		if scope != nil && scope.HasSchemas() {
			if hasGroupBy {
				if !proc.IsConstantExpr(p.Expr) {
					if err := ValidateProjectionUnderGroupBy(p.Expr, resolvedGroupBy, false); err != nil {
						return err
					}
				}
			}

			if err := scope.ValidateExpr(p.Expr); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateOrderByClause(orderBy []proc.OrderByItem, projections []proc.Projection, isDistinct bool, distinctOn []proc.Expr, resolvedGroupBy []proc.Expr, hasGroupBy bool, hasHavingOnly bool, scope *TableScope, schemas map[string]*storage.TableSchema) error {
	if len(orderBy) == 0 {
		return nil
	}

	// 1. DISTINCT ORDER BY invariant (SQLSTATE 42P10)
	if isDistinct {
		if err := ValidateDistinctOrderBy(projections, orderBy); err != nil {
			return err
		}
	}
	if len(distinctOn) > 0 {
		if err := ValidateDistinctOnOrderBy(distinctOn, projections, orderBy); err != nil {
			return err
		}
	}

	arithOff := false
	if scope != nil {
		arithOff = scope.arithAbortOff
	}
	for _, ob := range orderBy {
		if ob.Expr == nil {
			continue
		}
		if err := ValidateConstantDomainBoundsWithArithAbort(ob.Expr, arithOff); err != nil {
			return err
		}
		if err := ValidateNoNestedAggregates(ob.Expr); err != nil {
			return err
		}
		if err := ValidateNoNestedWindowFunctions(ob.Expr); err != nil {
			return err
		}
		if err := ValidateSubqueryExprsWithParent(ob.Expr, schemas, scope); err != nil {
			return err
		}

		// Positional ORDER BY integer literal (e.g. ORDER BY 1, 2)
		isPositional := false
		if lit, ok := ob.Expr.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && !lit.Val.IsNull {
			ord := int(lit.Val.IVal)
			if ord >= 1 && ord <= len(projections) {
				isPositional = true
			}
		}

		if scope != nil && scope.HasSchemas() {
			if hasGroupBy && !isPositional && !proc.IsConstantExpr(ob.Expr) {
				// In GROUP BY, allow projection aliases in ORDER BY if not conflicting with a table column
				if colRef, ok := ob.Expr.(*proc.ColumnRefExpr); ok {
					cleanName := strings.ToLower(sqlutil.CleanIdentifier(colRef.Name))
					isTableCol := false
					for _, inst := range scope.instances {
						if inst.Schema != nil {
							if _, _, found := inst.Schema.FindColumn(cleanName); found {
								isTableCol = true
								break
							}
						}
					}
					if !isTableCol {
						isAlias := false
						for _, p := range projections {
							if p.Alias != "" && strings.EqualFold(sqlutil.CleanIdentifier(p.Alias), cleanName) {
								isAlias = true
								break
							}
						}
						if isAlias {
							goto validateScope
						}
					}
				}
				if err := ValidateProjectionUnderGroupBy(ob.Expr, resolvedGroupBy, false); err != nil {
					return err
				}
			} else if hasHavingOnly && !isPositional && !proc.IsConstantExpr(ob.Expr) {
				if err := ValidateProjectionUnderHaving(ob.Expr, false); err != nil {
					return err
				}
			}

		validateScope:
			if err := scope.ValidateOrderByExpr(ob.Expr); err != nil {
				return err
			}
		}
	}
	return nil
}

// TableInstance represents a specific reference to a table in a query (FROM or JOIN clause).
type TableInstance struct {
	Alias        string
	OriginalName string
	Schema       *storage.TableSchema
	IsAliased    bool
	IsOpen       bool
}

// TableScope manages visible table schemas and aliases within a query scope.
type TableScope struct {
	parent            *TableScope
	schemas           map[string]*storage.TableSchema
	instances         []TableInstance
	projectionAliases map[string]bool
	projectionNames   map[string]int
	openTables        map[string]bool
	arithAbortOff     bool
	isPostgres        bool
	hasCatalog        bool
}

func findSchemaFromMap(schemas map[string]*storage.TableSchema, name string) *storage.TableSchema {
	if schemas == nil {
		return nil
	}
	clean := strings.ToLower(sqlutil.CleanIdentifier(name))
	if sch, ok := schemas[clean]; ok {
		return sch
	}
	bare := strings.ToLower(proc.CleanSchemaPrefix(name))
	if sch, ok := schemas[bare]; ok {
		return sch
	}
	return nil
}

// NewTableScope creates an empty TableScope.
func NewTableScope() *TableScope {
	return NewTableScopeWithParent(nil)
}

// NewTableScopeWithParent creates an empty TableScope linked to a parent scope for subquery resolution.
func NewTableScopeWithParent(parent *TableScope) *TableScope {
	return &TableScope{
		parent:            parent,
		schemas:           make(map[string]*storage.TableSchema),
		projectionAliases: make(map[string]bool),
		projectionNames:   make(map[string]int),
		openTables:        make(map[string]bool),
	}
}

// isTableOpen checks whether the table or alias is marked as open/dynamic in this scope or parent scopes.
func (s *TableScope) isTableOpen(tblName string) bool {
	clean := strings.ToLower(sqlutil.CleanIdentifier(tblName))
	for cur := s; cur != nil; cur = cur.parent {
		if cur.openTables != nil && cur.openTables[clean] {
			return true
		}
		for _, inst := range cur.instances {
			if strings.EqualFold(inst.Alias, clean) || strings.EqualFold(inst.OriginalName, clean) {
				if inst.IsOpen {
					return true
				}
			}
		}
	}
	return false
}

// NewTableScopeFromMap constructs a TableScope from a map of table/alias names to schemas.
func NewTableScopeFromMap(schemas map[string]*storage.TableSchema) *TableScope {
	scope := NewTableScope()
	if schemas == nil {
		return scope
	}
	for name, sch := range schemas {
		_ = scope.Register(name, "", sch)
	}
	return scope
}

// Register registers a table name and optional alias into the scope as a closed schema.
func (s *TableScope) Register(table, alias string, schema *storage.TableSchema) error {
	return s.RegisterWithOpen(table, alias, schema, false)
}

// RegisterWithOpen registers a table name and optional alias into the scope with an open/closed flag.
// Enforces table alias shadowing: when an alias is specified, the original table name
// is shadowed and hidden from the scope.
// Rejects duplicate table names or duplicate aliases in the same scope.
func (s *TableScope) RegisterWithOpen(table, alias string, schema *storage.TableSchema, isOpen bool) error {
	if s == nil {
		return nil
	}
	if s.openTables == nil {
		s.openTables = make(map[string]bool)
	}
	cleanTbl := strings.ToLower(sqlutil.CleanIdentifier(table))
	bareTbl := strings.ToLower(proc.CleanSchemaPrefix(table))
	cleanAlias := strings.ToLower(sqlutil.CleanIdentifier(alias))

	if cleanAlias != "" {
		if _, exists := s.schemas[cleanAlias]; exists {
			return fmt.Errorf("table name or alias %q specified more than once", alias)
		}
		s.schemas[cleanAlias] = schema
		if isOpen {
			s.openTables[cleanAlias] = true
		}
		// Original table name is shadowed!
		s.instances = append(s.instances, TableInstance{
			Alias:        cleanAlias,
			OriginalName: cleanTbl,
			Schema:       schema,
			IsAliased:    true,
			IsOpen:       isOpen,
		})
	} else if cleanTbl != "" {
		if _, exists := s.schemas[cleanTbl]; exists {
			return fmt.Errorf("table name %q specified more than once", table)
		}
		s.schemas[cleanTbl] = schema
		if isOpen {
			s.openTables[cleanTbl] = true
		}
		if bareTbl != "" && bareTbl != cleanTbl {
			if _, exists := s.schemas[bareTbl]; !exists {
				s.schemas[bareTbl] = schema
				if isOpen {
					s.openTables[bareTbl] = true
				}
			}
		}
		s.instances = append(s.instances, TableInstance{
			Alias:        cleanTbl,
			OriginalName: cleanTbl,
			Schema:       schema,
			IsAliased:    false,
			IsOpen:       isOpen,
		})
	}
	return nil
}

// AddProjectionAlias registers a projection alias (allowed in ORDER BY).
func (s *TableScope) AddProjectionAlias(alias string) {
	if s == nil {
		return
	}
	clean := strings.ToLower(sqlutil.CleanIdentifier(alias))
	if clean != "" {
		s.projectionAliases[clean] = true
		if s.projectionNames == nil {
			s.projectionNames = make(map[string]int)
		}
		s.projectionNames[clean]++
	}
}

// AddProjectionOutputName records an unaliased projection column name for ORDER BY ambiguity checks.
func (s *TableScope) AddProjectionOutputName(raw string) {
	if s == nil {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "*" || strings.HasSuffix(trimmed, ".*") {
		return
	}
	// Only record simple column references (e.g. "id" or "t.id"), not arbitrary expressions.
	_, ident, ok := proc.ParseQualifiedIdent(trimmed)
	if !ok || ident == "*" {
		return
	}
	clean := strings.ToLower(ident)
	if clean != "" {
		if s.projectionNames == nil {
			s.projectionNames = make(map[string]int)
		}
		s.projectionNames[clean]++
	}
}

// HasSchemas returns whether any schemas are known in this scope or any ancestor scopes.
func (s *TableScope) HasSchemas() bool {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.hasCatalog || len(cur.schemas) > 0 || len(cur.instances) > 0 {
			return true
		}
	}
	return false
}

// ValidateExpr checks all column references within an expression against the table scope.
func (s *TableScope) ValidateExpr(expr proc.Expr) error {
	return s.validateExprInternal(expr, false)
}

// SetPostgres configures whether this scope uses PostgreSQL resolution rules.
func (s *TableScope) SetPostgres(isPG bool) {
	if s != nil {
		s.isPostgres = isPG
	}
}

// ValidateOrderByExpr checks all column references within an ORDER BY expression against the table scope,
// permitting projection aliases.
func (s *TableScope) ValidateOrderByExpr(expr proc.Expr) error {
	if s != nil && s.projectionNames != nil {
		if colRef, ok := expr.(*proc.ColumnRefExpr); ok && !strings.Contains(colRef.Name, ".") {
			clean := strings.ToLower(sqlutil.CleanIdentifier(colRef.Name))
			if s.projectionNames[clean] > 1 {
				if !s.isPostgres {
					return fmt.Errorf("ambiguous column name %q in ORDER BY", colRef.Name)
				}
				// PostgreSQL: ORDER BY unqualified name is ambiguous only if it does not
				// unambiguously resolve to a single input table column in FROM.
				if res, err := s.ResolveUnqualifiedColumn(colRef.Name, false); err != nil || res != ResolveDefinite {
					return storage.ClassErrorf(storage.ErrSemanticError, "ORDER BY %q is ambiguous", colRef.Name)
				}
			}
		}
	}
	return s.validateExprInternal(expr, true)
}

// ValidateHavingExpr checks all column references within a HAVING expression against the table scope,
// permitting projection aliases.
func (s *TableScope) ValidateHavingExpr(expr proc.Expr) error {
	return s.validateExprInternal(expr, true)
}

// ValidateGroupByExpr checks all column references within a GROUP BY expression against the table scope,
// permitting projection aliases as fallback.
func (s *TableScope) ValidateGroupByExpr(expr proc.Expr) error {
	return s.validateExprInternal(expr, true)
}

// ColumnResolution represents the tri-state resolution outcome for a column reference during AST validation:
// 1. ResolveDefinite: The column is definitively proven to exist in the schema (존재 확정).
// 2. ResolveNotFound: The schema is closed and the column is definitively proven NOT to exist (부존재 확정 -> Fail-Closed).
// 3. ResolveIndeterminate: The schema is open or dynamic (wildcards, multi-table joins, or nil metadata),
//    so column presence cannot be statically proven or disproven from current metadata (현재 메타데이터로 판단 불가 -> Defer to Binder).
type ColumnResolution int

const (
	// ResolveDefinite indicates that the column was definitively found in the catalog or scope.
	ResolveDefinite ColumnResolution = iota
	// ResolveNotFound indicates that all candidate tables are closed and the column is definitively absent.
	ResolveNotFound
	// ResolveIndeterminate indicates that presence cannot be determined from current metadata; deferred to Binder.
	ResolveIndeterminate
)

// String returns the canonical human-readable label for the resolution state.
func (r ColumnResolution) String() string {
	switch r {
	case ResolveDefinite:
		return "Definite"
	case ResolveNotFound:
		return "NotFound"
	case ResolveIndeterminate:
		return "Indeterminate"
	default:
		return fmt.Sprintf("Unknown(%d)", int(r))
	}
}

// ResolveQualifiedColumn evaluates a qualified column reference (tblPart.colPart) against the scope.
// It returns:
// - (ResolveDefinite, nil) if the column is confirmed to exist.
// - (ResolveNotFound, err) if the table does not exist or the table is closed and the column is confirmed NOT to exist.
// - (ResolveIndeterminate, nil) if the table's schema is open/dynamic or nil, deferring resolution to the Binder.
func (s *TableScope) ResolveQualifiedColumn(tblPart, colPart string) (ColumnResolution, error) {
	if s == nil || !s.HasSchemas() {
		return ResolveIndeterminate, nil
	}
	cleanTbl := strings.ToLower(sqlutil.CleanIdentifier(tblPart))
	sch, ok := s.schemas[cleanTbl]
	targetScope := s
	if !ok {
		foundInParent := false
		for p := s.parent; p != nil; p = p.parent {
			if psch, pok := p.schemas[cleanTbl]; pok {
				sch = psch
				targetScope = p
				foundInParent = true
				break
			}
		}
		if !foundInParent {
			if s.isTableOpen(cleanTbl) {
				return ResolveIndeterminate, nil
			}
			// Check if "tblPart.colPart" is a literal unqualified column name (e.g. derived column alias "group.id")
			fullLiteral := strings.ToLower(sqlutil.CleanIdentifier(tblPart) + "." + sqlutil.CleanIdentifier(colPart))
			for _, inst := range s.instances {
				if inst.Schema != nil {
					if _, _, ok := inst.Schema.FindColumn(fullLiteral); ok {
						return ResolveDefinite, nil
					}
				}
			}
			return ResolveNotFound, storage.ClassErrorf(storage.ErrObjectNotFound, "table or alias %q does not exist in query scope", tblPart)
		}
	}

	if colPart == "*" {
		return ResolveDefinite, nil
	}

	if sch == nil {
		return ResolveIndeterminate, nil
	}

	if _, _, found := sch.FindColumn(colPart); found {
		return ResolveDefinite, nil
	}

	if targetScope.isTableOpen(cleanTbl) {
		return ResolveIndeterminate, nil
	}

	return ResolveNotFound, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table or alias %q", colPart, tblPart)
}

// ResolveUnqualifiedColumn evaluates an unqualified column reference against all table instances in the scope.
// It returns:
// - (ResolveDefinite, nil) if the column is confirmed to exist uniquely, or (ResolveDefinite, err) if ambiguous.
// - (ResolveNotFound, err) if all instances are closed and the column is confirmed NOT to exist in any table.
// - (ResolveIndeterminate, nil) if the column is not found in known columns but an open/dynamic or nil-schema instance exists.
func (s *TableScope) ResolveUnqualifiedColumn(raw string, allowProjectionAlias bool) (ColumnResolution, error) {
	if s == nil || !s.HasSchemas() {
		return ResolveIndeterminate, nil
	}
	if sqlutil.IsSubqueryHashSetToken(raw) {
		return ResolveDefinite, nil
	}
	cleanCol := strings.ToLower(sqlutil.CleanIdentifier(raw))

	matchCount := 0
	hasNilSchemaInstance := false
	hasOpenInstance := false
	for _, inst := range s.instances {
		if inst.Schema == nil {
			hasNilSchemaInstance = true
			continue
		}
		if inst.IsOpen {
			hasOpenInstance = true
		}
		if _, _, ok := inst.Schema.FindColumn(cleanCol); ok {
			matchCount++
		}
	}

	if matchCount > 1 {
		return ResolveDefinite, storage.ClassErrorf(storage.ErrSemanticError, "column reference %q is ambiguous", raw)
	}
	if matchCount == 1 {
		// If there is an open or nil-schema table in scope, its full columns are unknown.
		// It might also produce this column, causing ambiguity, so uniqueness cannot be confirmed.
		if hasOpenInstance || hasNilSchemaInstance {
			return ResolveIndeterminate, nil
		}
		return ResolveDefinite, nil
	}

	// matchCount == 0: check projection aliases if permitted
	if allowProjectionAlias && s.projectionAliases[cleanCol] {
		if hasOpenInstance || hasNilSchemaInstance {
			return ResolveIndeterminate, nil
		}
		return ResolveDefinite, nil
	}

	// If the current inner scope has open or nil-schema tables, we cannot confirm whether
	// the column belongs to an inner open table (shadowing parent) or a parent scope.
	if hasOpenInstance || hasNilSchemaInstance {
		return ResolveIndeterminate, nil
	}

	// Inner scope is completely closed and does not have the column.
	// Check parent scopes in ascending order.
	for p := s.parent; p != nil; p = p.parent {
		pmatchCount := 0
		phasNil := false
		phasOpen := false
		for _, pinst := range p.instances {
			if pinst.Schema == nil {
				phasNil = true
				continue
			}
			if pinst.IsOpen {
				phasOpen = true
			}
			if _, _, ok := pinst.Schema.FindColumn(cleanCol); ok {
				pmatchCount++
			}
		}
		if pmatchCount > 1 {
			return ResolveDefinite, storage.ClassErrorf(storage.ErrSemanticError, "column reference %q is ambiguous", raw)
		}
		if pmatchCount == 1 {
			// Found in parent, but if parent itself has open/nil instances,
			// parent uniqueness is not confirmed.
			if phasOpen || phasNil {
				return ResolveIndeterminate, nil
			}
			return ResolveDefinite, nil
		}
		if phasNil || phasOpen {
			// Parent has open table which might produce this column.
			return ResolveIndeterminate, nil
		}
	}

	// All scopes (inner and all parents) are closed, and column was not found anywhere.
	return ResolveNotFound, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", raw)
}

func (s *TableScope) validateExprInternal(expr proc.Expr, allowProjectionAlias bool) error {
	if s == nil || expr == nil || !s.HasSchemas() {
		return nil
	}
	return WalkAST(expr, func(node proc.Expr) error {
		// 1. Static validation: Arithmetic operators must not operate on non-numeric string literals
		if bin, ok := node.(*proc.BinaryExpr); ok {
			switch bin.Op {
			case proc.TokenSlash, proc.TokenAsterisk, proc.TokenPercent, proc.TokenDiv:
				if isNonNumericStringLiteral(bin.Left) || isNonNumericStringLiteral(bin.Right) {
					var nonNum string
					if isNonNumericStringLiteral(bin.Left) {
						nonNum = bin.Left.(*proc.LiteralExpr).Val.SVal
					} else {
						nonNum = bin.Right.(*proc.LiteralExpr).Val.SVal
					}
					return fmt.Errorf("conversion failed when converting the varchar value %q to data type numeric", nonNum)
				}
			case proc.TokenMinus:
				if isNonNumericStringLiteral(bin.Left) {
					nonNum := bin.Left.(*proc.LiteralExpr).Val.SVal
					return fmt.Errorf("conversion failed when converting the varchar value %q to data type numeric", nonNum)
				}
				// In PostgreSQL / pragmatic SQL, jsonb - text / jsonb - int is the delete-key operator.
				// Only reject if left expression is known to be numeric and right is a non-numeric string literal.
				if s.isNumericExpr(bin.Left) && isNonNumericStringLiteral(bin.Right) {
					nonNum := bin.Right.(*proc.LiteralExpr).Val.SVal
					return fmt.Errorf("conversion failed when converting the varchar value %q to data type numeric", nonNum)
				}
			}
		}

		// 2. Static validation: COALESCE / ISNULL / NULLIF argument type compatibility
		if fn, ok := node.(*proc.FunctionCallExpr); ok {
			if err := s.validateCoalesceNullifTypes(fn); err != nil {
				return err
			}
		}

		// 3. T-SQL dialect rule: IS NULL / IS NOT NULL cannot wrap a boolean predicate expression (Msg 156).
		if !s.isPostgres {
			if isNull, ok := node.(*proc.IsNullExpr); ok && isBooleanPredicateExpr(isNull.Expr) {
				return fmt.Errorf("Msg 156, Level 15, State 1: Incorrect syntax near the keyword 'IS'.")
			}
		}

		col, ok := node.(*proc.ColumnRefExpr)
		if !ok {
			return nil
		}
		raw := strings.TrimSpace(col.Name)
		if raw == "" || raw == "*" {
			return nil
		}
		if strings.HasPrefix(raw, "@") {
			return nil
		}
		if sqlutil.IsSubqueryHashSetToken(raw) {
			return nil
		}
		if proc.IsBuiltinFunction(raw) {
			return nil
		}

		parts := sqlutil.SplitTopLevel(raw, '.')
		if len(parts) > 1 {
			// Qualified column reference: e.g. tbl.col or db.tbl.col
			last := len(parts) - 1
			colPart := sqlutil.CleanIdentifier(parts[last])
			tblPart := strings.ToLower(sqlutil.CleanIdentifier(parts[last-1]))

			res, err := s.ResolveQualifiedColumn(tblPart, colPart)
			if err != nil {
				return err
			}
			_ = res // ResolveDefinite or ResolveIndeterminate passes
			return nil
		}

		// Unqualified column reference
		res, err := s.ResolveUnqualifiedColumn(raw, allowProjectionAlias)
		if err != nil {
			return err
		}
		_ = res // ResolveDefinite or ResolveIndeterminate passes
		return nil
	})
}

func (s *TableScope) inferExprType(expr proc.Expr) storage.DataType {
	if s == nil || expr == nil {
		return storage.TypeUnknown
	}
	switch e := expr.(type) {
	case *proc.LiteralExpr:
		if e.Val.IsNull {
			return storage.TypeUnknown
		}
		return e.Val.Type
	case *proc.UnaryExpr:
		if e.Op == proc.TokenMinus || e.Op == proc.TokenPlus {
			return s.inferExprType(e.Expr)
		}
	case *proc.ColumnRefExpr:
		raw := strings.TrimSpace(e.Name)
		if raw == "" || raw == "*" || strings.HasPrefix(raw, "@") {
			return storage.TypeUnknown
		}
		parts := sqlutil.SplitTopLevel(raw, '.')
		if len(parts) > 1 {
			colPart := strings.ToLower(sqlutil.CleanIdentifier(parts[len(parts)-1]))
			tblPart := strings.ToLower(sqlutil.CleanIdentifier(parts[len(parts)-2]))
			for cur := s; cur != nil; cur = cur.parent {
				for _, inst := range cur.instances {
					if inst.Schema == nil {
						continue
					}
					if strings.EqualFold(inst.Alias, tblPart) || (!inst.IsAliased && strings.EqualFold(inst.OriginalName, tblPart)) {
						if colSch, _, ok := inst.Schema.FindColumn(colPart); ok {
							return colSch.Type
						}
					}
				}
			}
			return storage.TypeUnknown
		}
		cleanCol := strings.ToLower(sqlutil.CleanIdentifier(raw))
		for cur := s; cur != nil; cur = cur.parent {
			for _, inst := range cur.instances {
				if inst.Schema == nil {
					continue
				}
				if colSch, _, ok := inst.Schema.FindColumn(cleanCol); ok {
					return colSch.Type
				}
			}
		}
	}
	return storage.TypeUnknown
}

func isNumericDataType(t storage.DataType) bool {
	return t == storage.TypeInt || t == storage.TypeFloat || t == storage.TypeReal || t == storage.TypeDecimal
}

func isTemporalDataType(t storage.DataType) bool {
	return t == storage.TypeDateTime || t == storage.TypeDate || t == storage.TypeTime
}

func isBooleanPredicateExpr(expr proc.Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *proc.InExpr, *proc.BetweenExpr, *proc.LikeExpr, *proc.ExistsExpr, *proc.IsNullExpr, *proc.IsDistinctExpr:
		return true
	case *proc.UnaryExpr:
		return e.Op == proc.TokenNot
	case *proc.BinaryExpr:
		switch e.Op {
		case proc.TokenEq, proc.TokenNeq, proc.TokenLt, proc.TokenLte, proc.TokenGt, proc.TokenGte,
			proc.TokenAnd, proc.TokenOr:
			return true
		}
	}
	return false
}

func (s *TableScope) validateCoalesceNullifTypes(fn *proc.FunctionCallExpr) error {
	if fn == nil || len(fn.Args) < 2 {
		return nil
	}
	uName := strings.ToUpper(strings.TrimSpace(fn.Name))
	switch uName {
	case "COALESCE", "ISNULL", "IFNULL", "NVL", "NULLIF":
	default:
		return nil
	}

	var firstType storage.DataType
	for _, arg := range fn.Args {
		t := s.inferExprType(arg)
		if t == storage.TypeUnknown {
			continue
		}
		if firstType == storage.TypeUnknown {
			firstType = t
			continue
		}
		if firstType == t {
			continue
		}
		// Numeric types are mutually compatible (INT, FLOAT, REAL, DECIMAL).
		if isNumericDataType(firstType) && isNumericDataType(t) {
			continue
		}
		// Temporal types (DATETIME, DATE) are mutually compatible.
		if (firstType == storage.TypeDateTime || firstType == storage.TypeDate) && (t == storage.TypeDateTime || t == storage.TypeDate) {
			continue
		}
		// In PostgreSQL, temporal vs numeric/bool and bool vs numeric are incompatible.
		// In T-SQL, BIT (BOOL) and DATETIME implicitly convert with INT (e.g. COALESCE(bit_col, 1), NULLIF(dt, 0)).
		if s.isPostgres && ((isTemporalDataType(firstType) && (isNumericDataType(t) || t == storage.TypeBool)) ||
			(isTemporalDataType(t) && (isNumericDataType(firstType) || firstType == storage.TypeBool)) ||
			(firstType == storage.TypeBool && isNumericDataType(t)) ||
			(t == storage.TypeBool && isNumericDataType(firstType))) {
			return fmt.Errorf("ERROR 42883: %s types %s and %s cannot be matched", uName, firstType.String(), t.String())
		}
		// In PostgreSQL, VARCHAR/TEXT cannot implicitly match Numeric/Temporal/Bool in COALESCE/NULLIF.
		if s.isPostgres && ((firstType == storage.TypeVarChar && t != storage.TypeVarChar) || (t == storage.TypeVarChar && firstType != storage.TypeVarChar)) {
			return fmt.Errorf("ERROR 42883: %s types %s and %s cannot be matched", uName, firstType.String(), t.String())
		}
	}
	return nil
}

func (s *TableScope) isNumericExpr(expr proc.Expr) bool {
	if expr == nil || s == nil {
		return false
	}
	if lit, ok := expr.(*proc.LiteralExpr); ok {
		return isNumericType(lit.Val.Type)
	}
	if col, ok := expr.(*proc.ColumnRefExpr); ok {
		cleanCol := sqlutil.CleanIdentifier(col.Name)
		var qual string
		if q, bare, hasQual := proc.ParseQualifiedIdent(col.Name); hasQual {
			qual = strings.ToLower(sqlutil.CleanIdentifier(q))
			cleanCol = sqlutil.CleanIdentifier(bare)
		}
		for cur := s; cur != nil; cur = cur.parent {
			if qual != "" {
				if sch, exists := cur.schemas[qual]; exists && sch != nil {
					if c, _, found := sch.FindColumn(cleanCol); found {
						return isNumericType(c.Type)
					}
					return false
				}
				continue
			}
			for _, inst := range cur.instances {
				if inst.Schema != nil {
					if c, _, found := inst.Schema.FindColumn(cleanCol); found {
						return isNumericType(c.Type)
					}
				}
			}
		}
	}
	if bin, ok := expr.(*proc.BinaryExpr); ok {
		switch bin.Op {
		case proc.TokenSlash, proc.TokenAsterisk, proc.TokenPercent, proc.TokenDiv:
			return true
		case proc.TokenMinus, proc.TokenPlus:
			return s.isNumericExpr(bin.Left)
		}
	}
	return false
}

func isNonNumericStringLiteral(expr proc.Expr) bool {
	if expr == nil {
		return false
	}
	lit, ok := expr.(*proc.LiteralExpr)
	if !ok || lit.Val.Type != storage.TypeVarChar || lit.Val.IsNull {
		return false
	}
	str := strings.TrimSpace(lit.Val.SVal)
	if _, err := strconv.ParseFloat(str, 64); err != nil {
		return true
	}
	return false
}

// ValidateAmbiguousExpr checks whether any unqualified column in the expression exists in multiple table schemas.
func ValidateAmbiguousExpr(expr proc.Expr, schemas map[string]*storage.TableSchema) error {
	if expr == nil || len(schemas) == 0 {
		return nil
	}
	scope := NewTableScopeFromMap(schemas)
	return scope.ValidateExpr(expr)
}

// ValidateNoNestedAggregates ensures that aggregate functions are not nested within other aggregate functions.
func ValidateNoNestedAggregates(expr proc.Expr) error {
	if expr == nil {
		return nil
	}
	return WalkAST(expr, func(node proc.Expr) error {
		fn, ok := node.(*proc.FunctionCallExpr)
		if !ok || !proc.IsAggregateFunctionName(fn.Name) || fn.HasOver {
			return nil
		}
		for _, arg := range fn.Args {
			if err := WalkAST(arg, func(inner proc.Expr) error {
				if innerFn, isFn := inner.(*proc.FunctionCallExpr); isFn {
					if proc.IsAggregateFunctionName(innerFn.Name) {
						return fmt.Errorf("aggregate function calls cannot be nested (SQLSTATE 42803)")
					}
					if innerFn.HasOver {
						return fmt.Errorf("aggregate function calls cannot contain window function calls (SQLSTATE 42P20)")
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
		if fn.Filter != nil {
			if err := WalkAST(fn.Filter, func(inner proc.Expr) error {
				if innerFn, isFn := inner.(*proc.FunctionCallExpr); isFn {
					if proc.IsAggregateFunctionName(innerFn.Name) {
						return fmt.Errorf("aggregate function calls cannot be nested (SQLSTATE 42803)")
					}
					if innerFn.HasOver {
						return fmt.Errorf("aggregate function calls cannot contain window function calls (SQLSTATE 42P20)")
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// ValidateCommonFilterExpr performs unified semantic validation for filter expressions across SELECT and DML:
// 1. Prohibits expressions disallowed for the clause scope (e.g. aggregates and window functions in WHERE/ON).
// 2. Prohibits nested aggregate functions (SQLSTATE 42803).
// 3. Prohibits nested window functions (SQLSTATE 42P20).
// 4. Enforces unified subquery validation (single-column arity for scalar/IN/quantified subqueries, nil safety, recursive schema validation).
func ValidateCommonFilterExpr(expr proc.Expr, scope ClauseScope, schemas map[string]*storage.TableSchema) error {
	return ValidateCommonFilterExprWithParent(expr, scope, schemas, nil)
}

// ValidateCommonFilterExprWithParent performs unified semantic validation for filter expressions with an optional parent scope.
func ValidateCommonFilterExprWithParent(expr proc.Expr, scope ClauseScope, schemas map[string]*storage.TableSchema, parentScope *TableScope) error {
	if expr == nil {
		return nil
	}
	if err := CheckDisallowedExprs(expr, scope); err != nil {
		return err
	}
	if err := ValidateNoNestedAggregates(expr); err != nil {
		return err
	}
	if err := ValidateNoNestedWindowFunctions(expr); err != nil {
		return err
	}
	arithOff := false
	if parentScope != nil {
		arithOff = parentScope.arithAbortOff
	}
	if err := ValidateConstantDomainBoundsWithArithAbort(expr, arithOff); err != nil {
		return err
	}
	return ValidateSubqueryExprsWithParent(expr, schemas, parentScope)
}

// ColumnArity represents the column count metadata for wildcard subquery projections.
type ColumnArity struct {
	KnownCount int
	IsOpen     bool
}

func countSubqueryWildcardColumns(subQuery *proc.GeneralSelectStmt, schemas map[string]*storage.TableSchema) ColumnArity {
	if subQuery == nil {
		return ColumnArity{KnownCount: 0, IsOpen: false}
	}
	total := 0
	anyOpen := false
	// 1. From relation
	if subQuery.From.Subquery != nil {
		sch, isOpen := deriveSubquerySchema(subQuery.From.Alias, subQuery.From.Subquery, schemas)
		if isOpen {
			anyOpen = true
		}
		if sch != nil {
			total += len(sch.Columns)
		} else {
			total += len(subQuery.From.Subquery.Projections)
		}
	} else if subQuery.From.Name != "" {
		if sch := findSchemaFromMap(schemas, subQuery.From.Name); sch != nil {
			total += len(sch.Columns)
		} else {
			anyOpen = true
		}
	}
	// 2. Joined relations
	for _, j := range flattenASTJoins(subQuery.Joins) {
		if j.Table.Subquery != nil {
			sch, isOpen := deriveSubquerySchema(j.Table.Alias, j.Table.Subquery, schemas)
			if isOpen {
				anyOpen = true
			}
			if sch != nil {
				total += len(sch.Columns)
			} else {
				total += len(j.Table.Subquery.Projections)
			}
		} else if j.Table.Name != "" {
			if sch := findSchemaFromMap(schemas, j.Table.Name); sch != nil {
				total += len(sch.Columns)
			} else {
				anyOpen = true
			}
		}
	}
	return ColumnArity{KnownCount: total, IsOpen: anyOpen}
}

func findSubqueryTableSchema(subQuery *proc.GeneralSelectStmt, prefix string, schemas map[string]*storage.TableSchema) (*storage.TableSchema, bool) {
	if subQuery == nil {
		return nil, false
	}
	cleanPrefix := strings.ToLower(sqlutil.CleanIdentifier(prefix))
	if cleanPrefix == "" {
		return nil, false
	}
	fromAlias := strings.ToLower(sqlutil.CleanIdentifier(subQuery.From.Alias))
	fromName := strings.ToLower(sqlutil.CleanIdentifier(subQuery.From.Name))
	if fromAlias == cleanPrefix || fromName == cleanPrefix {
		if subQuery.From.Subquery != nil {
			return deriveSubquerySchema(subQuery.From.Alias, subQuery.From.Subquery, schemas)
		}
		sch := findSchemaFromMap(schemas, subQuery.From.Name)
		if sch == nil {
			return nil, true
		}
		return sch, false
	}
	for _, j := range flattenASTJoins(subQuery.Joins) {
		jAlias := strings.ToLower(sqlutil.CleanIdentifier(j.Table.Alias))
		jName := strings.ToLower(sqlutil.CleanIdentifier(j.Table.Name))
		if jAlias == cleanPrefix || jName == cleanPrefix {
			if j.Table.Subquery != nil {
				return deriveSubquerySchema(j.Table.Alias, j.Table.Subquery, schemas)
			}
			sch := findSchemaFromMap(schemas, j.Table.Name)
			if sch == nil {
				return nil, true
			}
			return sch, false
		}
	}
	return nil, false
}

// ValidateSubqueryExprs performs unified subquery semantic validation across SELECT and DML statements:
// 1. Column arity check: scalar, IN, and ANY/ALL subqueries must return exactly one column (SQLSTATE 42601).
// 2. Nil-safe query validation: safely handles expressions where subquery AST is nil.
// 3. Recursive query AST validation: if schemas is provided, validates subquery table scopes and predicates.
func ValidateSubqueryExprs(expr proc.Expr, schemas map[string]*storage.TableSchema) error {
	return ValidateSubqueryExprsWithParent(expr, schemas, nil)
}

// ValidateSubqueryExprsWithParent performs unified subquery semantic validation with an optional parent scope for correlation.
func ValidateSubqueryExprsWithParent(expr proc.Expr, schemas map[string]*storage.TableSchema, parentScope *TableScope) error {
	if expr == nil {
		return nil
	}
	return WalkAST(expr, func(n proc.Expr) error {
		var subQuery *proc.GeneralSelectStmt
		checkArity := false
		expectedArity := 1

		switch sub := n.(type) {
		case *proc.InExpr:
			if sub.Query != nil {
				subQuery = sub.Query
				checkArity = true
				if tup, ok := sub.Expr.(*proc.TupleExpr); ok && len(tup.Elements) > 1 {
					expectedArity = len(tup.Elements)
				}
			}
		case *proc.ScalarSubqueryExpr:
			if sub.Query != nil {
				subQuery = sub.Query
				checkArity = true
			}
		case *proc.QuantifiedComparisonExpr:
			if sub.Query != nil {
				subQuery = sub.Query
				checkArity = true
			}
		case *proc.ExistsExpr:
			if sub.Query != nil {
				subQuery = sub.Query
				checkArity = false
			}
		}

		if subQuery != nil {
			if checkArity {
				arity := len(subQuery.Projections)
				if arity == 1 {
					if colRef, isCol := subQuery.Projections[0].Expr.(*proc.ColumnRefExpr); isCol {
						clean := strings.TrimSpace(colRef.Name)
						if clean == "*" {
							arityInfo := countSubqueryWildcardColumns(subQuery, schemas)
							if arityInfo.KnownCount > 0 {
								arity = arityInfo.KnownCount
							}
						} else if strings.HasSuffix(clean, ".*") {
							tblPrefix := strings.TrimSuffix(clean, ".*")
							tblSch, isTblOpen := findSubqueryTableSchema(subQuery, tblPrefix, schemas)
							_ = isTblOpen
							if tblSch != nil && len(tblSch.Columns) > 0 {
								arity = len(tblSch.Columns)
							}
						}
					}
				}
				if arity != expectedArity {
					if expectedArity == 1 {
						return fmt.Errorf("subquery must return only one column, returned %d (SQLSTATE 42601)", arity)
					}
					return fmt.Errorf("subquery must return %d columns, returned %d (SQLSTATE 42601)", expectedArity, arity)
				}
			}

			if schemas != nil {
				if err := ValidateQueryASTWithParent(subQuery, schemas, parentScope); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ValidateSubqueryColumnCount verifies that scalar subqueries and IN subqueries return exactly one column.
func ValidateSubqueryColumnCount(expr proc.Expr) error {
	return ValidateSubqueryExprs(expr, nil)
}

// ValidateNoNestedWindowFunctions verifies that window function calls do not contain nested window functions (SQLSTATE 42P20).
func ValidateNoNestedWindowFunctions(expr proc.Expr) error {
	if expr == nil {
		return nil
	}
	return WalkAST(expr, func(node proc.Expr) error {
		fn, ok := node.(*proc.FunctionCallExpr)
		if !ok || !fn.HasOver {
			return nil
		}
		if sqlutil.ContainsKeyword(fn.OverClause, "OVER", true) {
			return fmt.Errorf("window function calls cannot be nested (SQLSTATE 42P20)")
		}
		for _, arg := range fn.Args {
			if err := WalkAST(arg, func(inner proc.Expr) error {
				if innerFn, isFn := inner.(*proc.FunctionCallExpr); isFn && innerFn.HasOver {
					return fmt.Errorf("window function calls cannot be nested (SQLSTATE 42P20)")
				}
				return nil
			}); err != nil {
				return err
			}
		}
		if fn.Filter != nil {
			if err := WalkAST(fn.Filter, func(inner proc.Expr) error {
				if innerFn, isFn := inner.(*proc.FunctionCallExpr); isFn && innerFn.HasOver {
					return fmt.Errorf("window function calls cannot be nested (SQLSTATE 42P20)")
				}
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// isNegativeLiteral checks if an expression is a negative integer literal (e.g. -1, -5).
func isNegativeLiteral(expr proc.Expr) bool {
	if expr == nil {
		return false
	}
	if lit, ok := expr.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && lit.Val.IVal < 0 {
		return true
	}
	if un, ok := expr.(*proc.UnaryExpr); ok && un.Op == proc.TokenMinus {
		if lit, ok := un.Expr.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && lit.Val.IVal > 0 {
			return true
		}
	}
	return false
}

// ValidateDistinctOrderBy verifies that for SELECT DISTINCT, every ORDER BY expression appears in the projection select list (SQLSTATE 42P10).
func ValidateDistinctOrderBy(projections []proc.Projection, orderBy []proc.OrderByItem) error {
	if len(orderBy) == 0 {
		return nil
	}
	var projExprs []proc.Expr
	var projAliases []string
	hasWildcard := false

	for _, p := range projections {
		if p.Expr != nil {
			projExprs = append(projExprs, p.Expr)
			if colRef, ok := p.Expr.(*proc.ColumnRefExpr); ok {
				clean := strings.TrimSpace(colRef.Name)
				if clean == "*" || strings.HasSuffix(clean, ".*") {
					hasWildcard = true
				}
			}
		}
		if p.Alias != "" {
			projAliases = append(projAliases, strings.ToLower(sqlutil.CleanIdentifier(p.Alias)))
		}
	}

	if hasWildcard {
		return nil
	}

	for _, ob := range orderBy {
		if ob.Expr == nil || proc.IsConstantExpr(ob.Expr) {
			continue
		}
		// Check integer ordinal (e.g. ORDER BY 1, 2)
		if lit, ok := ob.Expr.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && !lit.Val.IsNull {
			ord := int(lit.Val.IVal)
			if ord >= 1 && ord <= len(projections) {
				continue
			}
		}
		// Check alias match
		if colRef, ok := ob.Expr.(*proc.ColumnRefExpr); ok {
			cleanName := strings.ToLower(sqlutil.CleanIdentifier(colRef.Name))
			isAlias := false
			for _, alias := range projAliases {
				if alias == cleanName {
					isAlias = true
					break
				}
			}
			if isAlias {
				continue
			}
		}
		// Check projection expression match
		if exprMatchesGroupBy(ob.Expr, projExprs) {
			continue
		}
		return fmt.Errorf("for SELECT DISTINCT, ORDER BY expressions must appear in select list (SQLSTATE 42P10)")
	}
	return nil
}

// ValidateDistinctOnOrderBy verifies the PostgreSQL invariant that initial ORDER BY expressions
// match SELECT DISTINCT ON expressions (SQLSTATE 42P10).
func ValidateDistinctOnOrderBy(distinctOn []proc.Expr, projections []proc.Projection, orderBy []proc.OrderByItem) error {
	if len(distinctOn) == 0 || len(orderBy) == 0 {
		return nil
	}

	aliasExprs := make(map[string]proc.Expr, len(projections))
	for _, p := range projections {
		if p.Alias != "" && p.Expr != nil {
			aliasExprs[strings.ToLower(sqlutil.CleanIdentifier(p.Alias))] = p.Expr
		}
	}

	limit := min(len(distinctOn), len(orderBy))
	for i := 0; i < limit; i++ {
		obExpr := orderBy[i].Expr
		if obExpr == nil {
			continue
		}
		// Resolve ordinal ORDER BY integer (e.g. ORDER BY 1, 2)
		if lit, ok := obExpr.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && !lit.Val.IsNull {
			ord := int(lit.Val.IVal)
			if ord >= 1 && ord <= len(projections) && projections[ord-1].Expr != nil {
				obExpr = projections[ord-1].Expr
			} else {
				continue
			}
		} else if proc.IsConstantExpr(obExpr) {
			continue
		}
		if colRef, ok := obExpr.(*proc.ColumnRefExpr); ok {
			cleanName := strings.ToLower(sqlutil.CleanIdentifier(colRef.Name))
			if aliased, exists := aliasExprs[cleanName]; exists {
				obExpr = aliased
			}
		}
		if !exprMatchesGroupBy(obExpr, distinctOn) {
			return fmt.Errorf("SELECT DISTINCT ON expressions must match initial ORDER BY expressions (SQLSTATE 42P10)")
		}
	}
	return nil
}

// ValidateConstantDomainBounds checks constant argument bounds for functions such as NTILE and PERCENTILE_CONT,
// division or modulo by literal zero in unconditional constant expressions, and semantic type invariants on expressions like CASE.
func ValidateConstantDomainBounds(expr proc.Expr) error {
	return validateConstantBounds(expr, false, false)
}

// ValidateConstantDomainBoundsWithArithAbort checks constant argument bounds with explicit ARITHABORT option awareness.
func ValidateConstantDomainBoundsWithArithAbort(expr proc.Expr, arithAbortOff bool) error {
	return validateConstantBounds(expr, false, arithAbortOff)
}

func validateConstantBounds(expr proc.Expr, inConditional bool, arithAbortOff bool) error {
	if expr == nil {
		return nil
	}

	// 1. Division or modulo by literal zero in unconditional constant expressions (SQLSTATE 22012).
	// Conditional expressions (CASE branches, COALESCE/IIF/NULLIF fallbacks, OR/AND right operands)
	// and expressions referencing table columns defer evaluation to runtime so short-circuiting
	// and row filtering (WHERE false) never produce false positive planning errors.
	if !inConditional && !arithAbortOff {
		if bin, ok := expr.(*proc.BinaryExpr); ok {
			if bin.Op == proc.TokenSlash || bin.Op == proc.TokenPercent {
				if isLiteralZero(bin.Right) {
					return storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero (SQLSTATE 22012)")
				}
			}
		}
	}

	// 2. LIKE ... ESCAPE single-character constraint (SQLSTATE 22019 / 2200C)
	if likeNode, ok := expr.(*proc.LikeExpr); ok && likeNode.Escape != nil {
		if lit, ok := likeNode.Escape.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeVarChar {
			s := lit.Val.SVal
			rc := utf8.RuneCountInString(s)
			if rc == 0 {
				return fmt.Errorf("invalid escape string: escape character must be a single character (SQLSTATE 2200C)")
			}
			if rc > 1 {
				return fmt.Errorf("invalid escape string: escape character must be a single character (SQLSTATE 22019)")
			}
		}
	}

	// 3. Static validation: CASE branches must have compatible result types
	if caseNode, ok := expr.(*proc.CaseExpr); ok {
		var branchTypes []storage.DataType
		for _, w := range caseNode.Whens {
			if w.Result != nil {
				if lit, isLit := w.Result.(*proc.LiteralExpr); isLit && !lit.Val.IsNull {
					branchTypes = append(branchTypes, lit.Val.Type)
				}
			}
		}
		if caseNode.Else != nil {
			if lit, isLit := caseNode.Else.(*proc.LiteralExpr); isLit && !lit.Val.IsNull {
				branchTypes = append(branchTypes, lit.Val.Type)
			}
		}
		for i := 0; i < len(branchTypes); i++ {
			for j := i + 1; j < len(branchTypes); j++ {
				t1, t2 := branchTypes[i], branchTypes[j]
				if t1 != t2 && !areCompatibleCaseTypes(t1, t2) {
					return fmt.Errorf("incompatible types in CASE branches: cannot match %s and %s", t1.String(), t2.String())
				}
			}
		}
		if err := validateConstantBounds(caseNode.Operand, inConditional, arithAbortOff); err != nil {
			return err
		}
		for _, w := range caseNode.Whens {
			if err := validateConstantBounds(w.Condition, inConditional, arithAbortOff); err != nil {
				return err
			}
			if err := validateConstantBounds(w.Result, true, arithAbortOff); err != nil {
				return err
			}
		}
		if err := validateConstantBounds(caseNode.Else, true, arithAbortOff); err != nil {
			return err
		}
		return nil
	}

	// 4. Function call domain checks
	if fn, ok := expr.(*proc.FunctionCallExpr); ok {
		upperName := strings.ToUpper(fn.Name)
		if upperName == "NTILE" && len(fn.Args) > 0 {
			if lit, ok := fn.Args[0].(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && !lit.Val.IsNull {
				if lit.Val.IVal <= 0 {
					return fmt.Errorf("ERROR 22003: Msg 7812, Level 16, State 1: The argument of NTILE must be greater than zero.")
				}
			}
			if un, ok := fn.Args[0].(*proc.UnaryExpr); ok && un.Op == proc.TokenMinus {
				return fmt.Errorf("ERROR 22003: Msg 7812, Level 16, State 1: The argument of NTILE must be greater than zero.")
			}
		}
		if (upperName == "PERCENTILE_CONT" || upperName == "PERCENTILE_DISC") && len(fn.Args) > 0 {
			if lit, ok := fn.Args[0].(*proc.LiteralExpr); ok && !lit.Val.IsNull {
				val := 0.0
				if lit.Val.Type == storage.TypeFloat {
					val = lit.Val.FVal
				} else if lit.Val.Type == storage.TypeDecimal {
					val = lit.Val.DVal.Float64()
					if val == 0.0 && lit.Val.FVal != 0.0 {
						val = lit.Val.FVal
					}
					if val == 0.0 && lit.Val.SVal != "" {
						if f, err := strconv.ParseFloat(lit.Val.SVal, 64); err == nil {
							val = f
						}
					}
				} else if lit.Val.Type == storage.TypeInt {
					val = float64(lit.Val.IVal)
				}
				if val < 0.0 || val > 1.0 {
					return fmt.Errorf("ERROR 22003: Msg 8704, Level 16, State 1: Percentile value %v must be between 0.0 and 1.0.", val)
				}
			}
			if un, ok := fn.Args[0].(*proc.UnaryExpr); ok && un.Op == proc.TokenMinus {
				return fmt.Errorf("ERROR 22003: Msg 8704, Level 16, State 1: Percentile value must be between 0.0 and 1.0.")
			}
		}
		if upperName == "COALESCE" || upperName == "ISNULL" || upperName == "IFNULL" || upperName == "NVL" {
			for i, arg := range fn.Args {
				if err := validateConstantBounds(arg, inConditional || i > 0, arithAbortOff); err != nil {
					return err
				}
			}
			return nil
		}
		if upperName == "IIF" && len(fn.Args) == 3 {
			if err := validateConstantBounds(fn.Args[0], inConditional, arithAbortOff); err != nil {
				return err
			}
			if err := validateConstantBounds(fn.Args[1], true, arithAbortOff); err != nil {
				return err
			}
			if err := validateConstantBounds(fn.Args[2], true, arithAbortOff); err != nil {
				return err
			}
			return nil
		}
		if upperName == "NULLIF" && len(fn.Args) == 2 {
			if err := validateConstantBounds(fn.Args[0], inConditional, arithAbortOff); err != nil {
				return err
			}
			if err := validateConstantBounds(fn.Args[1], true, arithAbortOff); err != nil {
				return err
			}
			return nil
		}
		for _, arg := range fn.Args {
			if err := validateConstantBounds(arg, inConditional, arithAbortOff); err != nil {
				return err
			}
		}
		return nil
	}

	// 5. Binary expressions (AND / OR)
	if bin, ok := expr.(*proc.BinaryExpr); ok {
		if bin.Op == proc.TokenAnd || bin.Op == proc.TokenOr {
			if err := validateConstantBounds(bin.Left, inConditional, arithAbortOff); err != nil {
				return err
			}
			return validateConstantBounds(bin.Right, true, arithAbortOff)
		}
		if err := validateConstantBounds(bin.Left, inConditional, arithAbortOff); err != nil {
			return err
		}
		return validateConstantBounds(bin.Right, inConditional, arithAbortOff)
	}

	// 6. Other recursive expressions
	if wg, ok := expr.(*proc.WithinGroupExpr); ok {
		if wg.Function != nil {
			if err := validateConstantBounds(wg.Function, inConditional, arithAbortOff); err != nil {
				return err
			}
		}
		if wg.OrderBy != nil {
			if err := validateConstantBounds(wg.OrderBy, inConditional, arithAbortOff); err != nil {
				return err
			}
		}
		return nil
	}
	if u, ok := expr.(*proc.UnaryExpr); ok {
		return validateConstantBounds(u.Expr, inConditional, arithAbortOff)
	}
	if c, ok := expr.(*proc.CastExpr); ok {
		return validateConstantBounds(c.Expr, inConditional, arithAbortOff)
	}
	if isN, ok := expr.(*proc.IsNullExpr); ok {
		return validateConstantBounds(isN.Expr, inConditional, arithAbortOff)
	}
	if inE, ok := expr.(*proc.InExpr); ok {
		if err := validateConstantBounds(inE.Expr, inConditional, arithAbortOff); err != nil {
			return err
		}
		for _, itm := range inE.List {
			if err := validateConstantBounds(itm, inConditional, arithAbortOff); err != nil {
				return err
			}
		}
		return nil
	}
	if b, ok := expr.(*proc.BetweenExpr); ok {
		if err := validateConstantBounds(b.Expr, inConditional, arithAbortOff); err != nil {
			return err
		}
		if err := validateConstantBounds(b.Low, inConditional, arithAbortOff); err != nil {
			return err
		}
		return validateConstantBounds(b.High, inConditional, arithAbortOff)
	}
	if colE, ok := expr.(*proc.CollateExpr); ok {
		return validateConstantBounds(colE.Expr, inConditional, arithAbortOff)
	}
	if idE, ok := expr.(*proc.IsDistinctExpr); ok {
		if err := validateConstantBounds(idE.Left, inConditional, arithAbortOff); err != nil {
			return err
		}
		return validateConstantBounds(idE.Right, inConditional, arithAbortOff)
	}
	if lE, ok := expr.(*proc.LikeExpr); ok {
		if err := validateConstantBounds(lE.Expr, inConditional, arithAbortOff); err != nil {
			return err
		}
		if err := validateConstantBounds(lE.Pattern, inConditional, arithAbortOff); err != nil {
			return err
		}
		if lE.Escape != nil {
			return validateConstantBounds(lE.Escape, inConditional, arithAbortOff)
		}
		return nil
	}
	if tE, ok := expr.(*proc.TupleExpr); ok {
		for _, elem := range tE.Elements {
			if err := validateConstantBounds(elem, inConditional, arithAbortOff); err != nil {
				return err
			}
		}
		return nil
	}
	if qE, ok := expr.(*proc.QuantifiedComparisonExpr); ok {
		if err := validateConstantBounds(qE.Expr, inConditional, arithAbortOff); err != nil {
			return err
		}
		for _, itm := range qE.List {
			if err := validateConstantBounds(itm, inConditional, arithAbortOff); err != nil {
				return err
			}
		}
		return nil
	}
	return nil
}

func areCompatibleCaseTypes(t1, t2 storage.DataType) bool {
	if t1 == t2 {
		return true
	}
	if isNumericType(t1) && isNumericType(t2) {
		return true
	}
	// In T-SQL / SQL standards, binary/hex literals (e.g. 0x200, 0x01) are integers / bitmasks and seamlessly coerce with integer numeric types.
	if (t1 == storage.TypeBinary && isNumericType(t2)) || (t2 == storage.TypeBinary && isNumericType(t1)) {
		return true
	}
	if (t1 == storage.TypeDateTime || t1 == storage.TypeDate) && (t2 == storage.TypeDateTime || t2 == storage.TypeDate) {
		return true
	}
	return false
}

func isLiteralZero(expr proc.Expr) bool {
	if expr == nil {
		return false
	}
	if u, ok := expr.(*proc.UnaryExpr); ok && (u.Op == proc.TokenMinus || u.Op == proc.TokenPlus) {
		return isLiteralZero(u.Expr)
	}
	if lit, ok := expr.(*proc.LiteralExpr); ok && !lit.Val.IsNull {
		switch lit.Val.Type {
		case storage.TypeInt:
			return lit.Val.IVal == 0
		case storage.TypeFloat, storage.TypeReal:
			return lit.Val.FVal == 0.0
		case storage.TypeDecimal:
			return lit.Val.DVal.IsZero()
		}
	}
	return false
}

// ValidateDMLContract enforces schema integrity contracts on DML write operations.
func ValidateDMLContract(schema *storage.TableSchema, cols []string, vals [][]proc.Expr, returning []proc.Projection) error {
	if schema == nil {
		return nil
	}

	// 1. Column count match
	if len(cols) > 0 {
		for idx, row := range vals {
			if len(row) != len(cols) {
				return storage.ClassErrorf(storage.ErrSemanticError, "column count mismatch: expected %d values, got %d in tuple at index %d", len(cols), len(row), idx)
			}
		}
	}

	// 2. Validate column references in VALUES
	for _, row := range vals {
		for _, valExpr := range row {
			if err := ValidateExprColsAgainstSchema(valExpr, schema); err != nil {
				return err
			}
		}
	}

	// 3. Validate column references in RETURNING
	for _, ret := range returning {
		if ret.Expr != nil {
			if err := ValidateExprColsAgainstSchema(ret.Expr, schema); err != nil {
				return err
			}
		}
	}

	return nil
}

// ValidateExprColsAgainstSchema checks that column references in expr exist in the given schema.
func ValidateExprColsAgainstSchema(expr proc.Expr, schema *storage.TableSchema) error {
	if expr == nil || schema == nil {
		return nil
	}
	return WalkAST(expr, func(node proc.Expr) error {
		col, ok := node.(*proc.ColumnRefExpr)
		if !ok {
			return nil
		}
		name := col.Name
		if name == "*" {
			return nil
		}
		bare := name
		if dot := strings.Index(bare, "."); dot != -1 {
			bare = bare[dot+1:]
		}
		bare = strings.Trim(bare, "\"`[]")
		for _, c := range schema.Columns {
			if strings.EqualFold(c.Name, bare) {
				return nil
			}
		}
		return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", name)
	})
}

// ValidateProjectionUnderHaving recursively verifies that any column reference
// in a projection without GROUP BY is strictly enclosed within an aggregate function.
func ValidateProjectionUnderHaving(expr proc.Expr, inAggregate bool) error {
	return validateProjectionUnderHaving(expr, inAggregate, false, nil, nil)
}

// ValidateProjectionUnderHavingWithProjections recursively verifies that any column reference
// in a projection without GROUP BY is strictly enclosed within an aggregate function or matches a projection alias.
func ValidateProjectionUnderHavingWithProjections(expr proc.Expr, inAggregate bool, projections []proc.Projection) error {
	return validateProjectionUnderHaving(expr, inAggregate, false, projections, nil)
}

// ValidateProjectionUnderHavingWithProjectionsAndScope recursively verifies column references in HAVING with Table Column Primacy.
func ValidateProjectionUnderHavingWithProjectionsAndScope(expr proc.Expr, inAggregate bool, projections []proc.Projection, scope *TableScope) error {
	return validateProjectionUnderHaving(expr, inAggregate, false, projections, scope)
}

func validateProjectionUnderHaving(expr proc.Expr, inAggregate bool, inWindow bool, projections []proc.Projection, scope *TableScope) error {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *proc.ColumnRefExpr:
		if !inAggregate {
			isTableColumn := isScopeTableColumn(scope, e.Name)
			// Under Table Column Primacy: if it matches a real table column, it cannot resolve to a projection alias
			if !isTableColumn && projections != nil {
				cleanName := sqlutil.CleanIdentifier(e.Name)
				for idx, p := range projections {
					if p.Alias != "" && strings.EqualFold(sqlutil.CleanIdentifier(p.Alias), cleanName) {
						remaining := make([]proc.Projection, 0, len(projections)-1)
						remaining = append(remaining, projections[:idx]...)
						remaining = append(remaining, projections[idx+1:]...)
						if p.Expr != nil && validateProjectionUnderHaving(p.Expr, inAggregate, inWindow, remaining, scope) == nil {
							return nil
						}
						return fmt.Errorf("column %q must appear in the GROUP BY clause or be used in an aggregate function (SQLSTATE 42803)", e.Name)
					}
				}
			}
			return fmt.Errorf("column %q must appear in the GROUP BY clause or be used in an aggregate function (SQLSTATE 42803)", e.Name)
		}
		return nil
	case *proc.FunctionCallExpr:
		if inAggregate && e.HasOver {
			return fmt.Errorf("aggregate function calls cannot contain window function calls (SQLSTATE 42P20)")
		}
		if inAggregate && proc.IsAggregateFunctionName(e.Name) && !e.HasOver {
			return fmt.Errorf("aggregate function calls cannot be nested (SQLSTATE 42803)")
		}
		if e.HasOver {
			return fmt.Errorf("window functions are not allowed in HAVING (SQLSTATE 42803)")
		}
		isAgg := inAggregate
		if proc.IsAggregateFunctionName(e.Name) && !e.HasOver {
			isAgg = true
		}
		for _, arg := range e.Args {
			if err := validateProjectionUnderHaving(arg, isAgg, inWindow, projections, scope); err != nil {
				return err
			}
		}
		if e.Filter != nil {
			if err := validateProjectionUnderHaving(e.Filter, isAgg, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.BinaryExpr:
		if err := validateProjectionUnderHaving(e.Left, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		return validateProjectionUnderHaving(e.Right, inAggregate, inWindow, projections, scope)
	case *proc.UnaryExpr:
		return validateProjectionUnderHaving(e.Expr, inAggregate, inWindow, projections, scope)
	case *proc.CastExpr:
		return validateProjectionUnderHaving(e.Expr, inAggregate, inWindow, projections, scope)
	case *proc.IsNullExpr:
		return validateProjectionUnderHaving(e.Expr, inAggregate, inWindow, projections, scope)
	case *proc.IsDistinctExpr:
		if err := validateProjectionUnderHaving(e.Left, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		return validateProjectionUnderHaving(e.Right, inAggregate, inWindow, projections, scope)
	case *proc.CaseExpr:
		if err := validateProjectionUnderHaving(e.Operand, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		if err := validateProjectionUnderHaving(e.Else, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		for _, b := range e.Whens {
			if err := validateProjectionUnderHaving(b.Condition, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
			if err := validateProjectionUnderHaving(b.Result, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.InExpr:
		if err := validateProjectionUnderHaving(e.Expr, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		for _, itm := range e.List {
			if err := validateProjectionUnderHaving(itm, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.BetweenExpr:
		if err := validateProjectionUnderHaving(e.Expr, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		if err := validateProjectionUnderHaving(e.Low, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		return validateProjectionUnderHaving(e.High, inAggregate, inWindow, projections, scope)
	case *proc.LikeExpr:
		if err := validateProjectionUnderHaving(e.Expr, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		if err := validateProjectionUnderHaving(e.Pattern, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		if e.Escape != nil {
			return validateProjectionUnderHaving(e.Escape, inAggregate, inWindow, projections, scope)
		}
		return nil
	case *proc.CollateExpr:
		return validateProjectionUnderHaving(e.Expr, inAggregate, inWindow, projections, scope)
	case *proc.TupleExpr:
		for _, elem := range e.Elements {
			if err := validateProjectionUnderHaving(elem, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.WithinGroupExpr:
		isAgg := inAggregate
		if e.Function != nil {
			isAgg = isAgg || proc.IsAggregateFunctionName(e.Function.Name)
			if err := validateProjectionUnderHaving(e.Function, isAgg, inWindow, projections, scope); err != nil {
				return err
			}
		}
		if e.OrderBy != nil {
			if err := validateProjectionUnderHaving(e.OrderBy, isAgg, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.QuantifiedComparisonExpr:
		if err := validateProjectionUnderHaving(e.Expr, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		for _, itm := range e.List {
			if err := validateProjectionUnderHaving(itm, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.ScalarSubqueryExpr, *proc.ExistsExpr:
		return nil
	}
	return nil
}

// collectSubqueriesFromExpr scans an expression and collects all immediate child subquery ASTs.
func collectSubqueriesFromExpr(expr proc.Expr) []*proc.GeneralSelectStmt {
	if expr == nil {
		return nil
	}
	var subqueries []*proc.GeneralSelectStmt
	_ = WalkAST(expr, func(node proc.Expr) error {
		switch n := node.(type) {
		case *proc.ScalarSubqueryExpr:
			if n.Query != nil {
				subqueries = append(subqueries, n.Query)
			}
		case *proc.ExistsExpr:
			if n.Query != nil {
				subqueries = append(subqueries, n.Query)
			}
		case *proc.InExpr:
			if n.Query != nil {
				subqueries = append(subqueries, n.Query)
			}
		case *proc.QuantifiedComparisonExpr:
			if n.Query != nil {
				subqueries = append(subqueries, n.Query)
			}
		}
		return nil
	})
	return subqueries
}

type subqueryValidationItem struct {
	stmt       *proc.GeneralSelectStmt
	allowOuter bool
}

// collectSubqueriesFromQuery scans all clauses of a GeneralSelectStmt to discover nested subquery ASTs
// along with whether each subquery is permitted to reference outer FROM scopes.
func collectSubqueriesFromQuery(stmt *proc.GeneralSelectStmt) []subqueryValidationItem {
	if stmt == nil {
		return nil
	}
	var subqueries []subqueryValidationItem
	appendExprSubs := func(list []*proc.GeneralSelectStmt) {
		for _, s := range list {
			subqueries = append(subqueries, subqueryValidationItem{stmt: s, allowOuter: true})
		}
	}

	if stmt.From.Subquery != nil {
		subqueries = append(subqueries, subqueryValidationItem{stmt: stmt.From.Subquery, allowOuter: false})
	}
	for _, j := range flattenASTJoins(stmt.Joins) {
		if j.Table.Subquery != nil {
			subqueries = append(subqueries, subqueryValidationItem{
				stmt:       j.Table.Subquery,
				allowOuter: isApplyOrLateralJoin(j.Type),
			})
		}
		if j.On != nil {
			appendExprSubs(collectSubqueriesFromExpr(j.On))
		}
	}
	for _, p := range stmt.Projections {
		if p.Expr != nil {
			appendExprSubs(collectSubqueriesFromExpr(p.Expr))
		}
	}
	if stmt.Where != nil {
		appendExprSubs(collectSubqueriesFromExpr(stmt.Where))
	}
	if stmt.Having != nil {
		appendExprSubs(collectSubqueriesFromExpr(stmt.Having))
	}
	for _, g := range stmt.GroupBy {
		appendExprSubs(collectSubqueriesFromExpr(g))
	}
	for _, ob := range stmt.OrderBy {
		if ob.Expr != nil {
			appendExprSubs(collectSubqueriesFromExpr(ob.Expr))
		}
	}
	return subqueries
}

// exprMatchesGroupBy checks if targetExpr matches any expression in groupByExprs (by String() or identifier match).
func exprMatchesGroupBy(targetExpr proc.Expr, groupByExprs []proc.Expr) bool {
	if targetExpr == nil {
		return false
	}
	if colExpr, ok := targetExpr.(*proc.CollateExpr); ok {
		targetExpr = colExpr.Expr
	}
	targetStr := strings.ToLower(strings.TrimSpace(targetExpr.String()))
	for _, g := range groupByExprs {
		if g == nil {
			continue
		}
		if colExpr, ok := g.(*proc.CollateExpr); ok {
			g = colExpr.Expr
		}
		if strings.EqualFold(strings.TrimSpace(g.String()), targetStr) {
			return true
		}
		if tCol, ok := targetExpr.(*proc.ColumnRefExpr); ok {
			if gCol, ok := g.(*proc.ColumnRefExpr); ok {
				tParts := sqlutil.SplitTopLevel(tCol.Name, '.')
				gParts := sqlutil.SplitTopLevel(gCol.Name, '.')
				tLeaf := strings.ToLower(sqlutil.CleanIdentifier(tParts[len(tParts)-1]))
				gLeaf := strings.ToLower(sqlutil.CleanIdentifier(gParts[len(gParts)-1]))
				if tLeaf == gLeaf {
					if len(tParts) == 1 || len(gParts) == 1 || strings.EqualFold(tCol.Name, gCol.Name) {
						return true
					}
				}
			}
		}
	}
	return false
}

// ValidateProjectionUnderGroupBy verifies that every column in the projection expression is either
// contained within the GROUP BY list, enclosed within an aggregate function, or a constant.
func ValidateProjectionUnderGroupBy(expr proc.Expr, groupByExprs []proc.Expr, inAggregate bool) error {
	return validateProjectionUnderGroupBy(expr, groupByExprs, inAggregate, false, nil, nil)
}

// ValidateProjectionUnderGroupByWithProjections verifies that every column in the projection expression is either
// contained within the GROUP BY list, enclosed within an aggregate function, a projection alias, or a constant.
func ValidateProjectionUnderGroupByWithProjections(expr proc.Expr, groupByExprs []proc.Expr, inAggregate bool, projections []proc.Projection) error {
	return validateProjectionUnderGroupBy(expr, groupByExprs, inAggregate, false, projections, nil)
}

// ValidateProjectionUnderGroupByWithProjectionsAndScope verifies column references in GROUP BY/HAVING with Table Column Primacy.
func ValidateProjectionUnderGroupByWithProjectionsAndScope(expr proc.Expr, groupByExprs []proc.Expr, inAggregate bool, projections []proc.Projection, scope *TableScope) error {
	return validateProjectionUnderGroupBy(expr, groupByExprs, inAggregate, false, projections, scope)
}

func validateProjectionUnderGroupBy(expr proc.Expr, groupByExprs []proc.Expr, inAggregate bool, inWindow bool, projections []proc.Projection, scope *TableScope) error {
	if expr == nil {
		return nil
	}
	if !inAggregate && exprMatchesGroupBy(expr, groupByExprs) {
		return nil
	}
	switch e := expr.(type) {
	case *proc.ColumnRefExpr:
		if !inAggregate && !exprMatchesGroupBy(e, groupByExprs) {
			isTableColumn := isScopeTableColumn(scope, e.Name)
			// Under Table Column Primacy: if it matches a real table column, it cannot resolve to a projection alias
			if !isTableColumn && projections != nil {
				cleanName := sqlutil.CleanIdentifier(e.Name)
				for idx, p := range projections {
					if p.Alias != "" && strings.EqualFold(sqlutil.CleanIdentifier(p.Alias), cleanName) {
						remaining := make([]proc.Projection, 0, len(projections)-1)
						remaining = append(remaining, projections[:idx]...)
						remaining = append(remaining, projections[idx+1:]...)
						if p.Expr != nil && validateProjectionUnderGroupBy(p.Expr, groupByExprs, inAggregate, inWindow, remaining, scope) == nil {
							return nil
						}
						return fmt.Errorf("column %q must appear in the GROUP BY clause or be used in an aggregate function (SQLSTATE 42803)", e.Name)
					}
				}
			}
			return fmt.Errorf("column %q must appear in the GROUP BY clause or be used in an aggregate function (SQLSTATE 42803)", e.Name)
		}
		return nil
	case *proc.FunctionCallExpr:
		if e.HasOver {
			if inAggregate {
				return fmt.Errorf("aggregate function calls cannot contain window function calls (SQLSTATE 42P20)")
			}
			if inWindow {
				return fmt.Errorf("window function calls cannot be nested (SQLSTATE 42P20)")
			}
			// In a window function, its arguments are evaluated in the grouped context.
			// Therefore, columns inside window function arguments must be in GROUP BY or aggregated.
			for _, arg := range e.Args {
				if err := validateProjectionUnderGroupBy(arg, groupByExprs, inAggregate, true, projections, scope); err != nil {
					return err
				}
			}
			if e.Filter != nil {
				if err := validateProjectionUnderGroupBy(e.Filter, groupByExprs, inAggregate, true, projections, scope); err != nil {
					return err
				}
			}
			return nil
		}

		isAgg := inAggregate
		if proc.IsAggregateFunctionName(e.Name) {
			if inAggregate {
				return fmt.Errorf("aggregate function calls cannot be nested (SQLSTATE 42803)")
			}
			isAgg = true
		}
		for _, arg := range e.Args {
			if err := validateProjectionUnderGroupBy(arg, groupByExprs, isAgg, inWindow, projections, scope); err != nil {
				return err
			}
		}
		if e.Filter != nil {
			if err := validateProjectionUnderGroupBy(e.Filter, groupByExprs, isAgg, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.BinaryExpr:
		if err := validateProjectionUnderGroupBy(e.Left, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		return validateProjectionUnderGroupBy(e.Right, groupByExprs, inAggregate, inWindow, projections, scope)
	case *proc.UnaryExpr:
		return validateProjectionUnderGroupBy(e.Expr, groupByExprs, inAggregate, inWindow, projections, scope)
	case *proc.CastExpr:
		return validateProjectionUnderGroupBy(e.Expr, groupByExprs, inAggregate, inWindow, projections, scope)
	case *proc.IsNullExpr:
		return validateProjectionUnderGroupBy(e.Expr, groupByExprs, inAggregate, inWindow, projections, scope)
	case *proc.IsDistinctExpr:
		if err := validateProjectionUnderGroupBy(e.Left, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		return validateProjectionUnderGroupBy(e.Right, groupByExprs, inAggregate, inWindow, projections, scope)
	case *proc.CaseExpr:
		if err := validateProjectionUnderGroupBy(e.Operand, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		if err := validateProjectionUnderGroupBy(e.Else, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		for _, b := range e.Whens {
			if err := validateProjectionUnderGroupBy(b.Condition, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
			if err := validateProjectionUnderGroupBy(b.Result, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.InExpr:
		if err := validateProjectionUnderGroupBy(e.Expr, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		for _, itm := range e.List {
			if err := validateProjectionUnderGroupBy(itm, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.BetweenExpr:
		if err := validateProjectionUnderGroupBy(e.Expr, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		if err := validateProjectionUnderGroupBy(e.Low, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		return validateProjectionUnderGroupBy(e.High, groupByExprs, inAggregate, inWindow, projections, scope)
	case *proc.LikeExpr:
		if err := validateProjectionUnderGroupBy(e.Expr, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		if err := validateProjectionUnderGroupBy(e.Pattern, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		if e.Escape != nil {
			return validateProjectionUnderGroupBy(e.Escape, groupByExprs, inAggregate, inWindow, projections, scope)
		}
		return nil
	case *proc.CollateExpr:
		return validateProjectionUnderGroupBy(e.Expr, groupByExprs, inAggregate, inWindow, projections, scope)
	case *proc.TupleExpr:
		for _, elem := range e.Elements {
			if err := validateProjectionUnderGroupBy(elem, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.WithinGroupExpr:
		isAgg := inAggregate
		if e.Function != nil {
			isAgg = isAgg || proc.IsAggregateFunctionName(e.Function.Name)
			if err := validateProjectionUnderGroupBy(e.Function, groupByExprs, isAgg, inWindow, projections, scope); err != nil {
				return err
			}
		}
		if e.OrderBy != nil {
			if err := validateProjectionUnderGroupBy(e.OrderBy, groupByExprs, isAgg, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.QuantifiedComparisonExpr:
		if err := validateProjectionUnderGroupBy(e.Expr, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
			return err
		}
		for _, itm := range e.List {
			if err := validateProjectionUnderGroupBy(itm, groupByExprs, inAggregate, inWindow, projections, scope); err != nil {
				return err
			}
		}
		return nil
	case *proc.ScalarSubqueryExpr, *proc.ExistsExpr:
		return nil
	}
	return nil
}

// -----------------------------------------------------------------------------
// DML Statement Validation Contracts (Phase 8: DML Contract Consolidation)
// -----------------------------------------------------------------------------

// ValidateDMLStmt validates semantic invariants and contracts on DML statements (INSERT, UPDATE, DELETE, MERGE).
func ValidateDMLStmt(stmt proc.Statement, schemas map[string]*storage.TableSchema) error {
	if stmt == nil {
		return nil
	}
	switch s := stmt.(type) {
	case *proc.GeneralInsertStmt:
		return validateGeneralInsertStmt(s, schemas)
	case *proc.InsertStmt:
		return validateLegacyInsertStmt(s, schemas)
	case *proc.UpdateWhereStmt:
		return validateUpdateWhereStmt(s, schemas)
	case *proc.UpdateStmt:
		return validateLegacyUpdateStmt(s, schemas)
	case *proc.DeleteWhereStmt:
		return validateDeleteWhereStmt(s, schemas)
	case *proc.DeleteStmt:
		return validateLegacyDeleteStmt(s, schemas)
	case *proc.MergeStmt:
		return validateMergeStmt(s, schemas)
	default:
		return nil
	}
}

func validateDMLTargetTable(rawTable string, schemas map[string]*storage.TableSchema) (*storage.TableSchema, string, error) {
	clean := proc.CleanSchemaPrefix(rawTable)
	lower := strings.ToLower(clean)
	if strings.HasPrefix(lower, "sys.") || strings.HasPrefix(lower, "information_schema.") || strings.HasPrefix(lower, "pg_catalog.") {
		return nil, clean, fmt.Errorf("cannot modify system catalog view %q (read-only)", rawTable)
	}
	if schemas == nil {
		return nil, clean, nil
	}
	schema, ok := schemas[clean]
	if !ok {
		schema, ok = schemas[lower]
	}
	if !ok {
		for k, v := range schemas {
			if strings.EqualFold(k, clean) || (v != nil && strings.EqualFold(v.Name, clean)) {
				schema = v
				ok = true
				break
			}
		}
	}
	if !ok {
		return nil, clean, storage.ClassErrorf(storage.ErrObjectNotFound, "table %q does not exist", rawTable)
	}
	return schema, clean, nil
}

func validateGeneralInsertStmt(s *proc.GeneralInsertStmt, schemas map[string]*storage.TableSchema) error {
	return validateInsertCommon(s.Table, s.Columns, s.Tuples, s.Select, schemas)
}

func validateLegacyInsertStmt(s *proc.InsertStmt, schemas map[string]*storage.TableSchema) error {
	var tuples [][]proc.Expr
	if len(s.Values) > 0 {
		tuples = [][]proc.Expr{s.Values}
	}
	return validateInsertCommon(s.Table, s.Columns, tuples, nil, schemas)
}

func validateInsertCommon(table string, columns []string, tuples [][]proc.Expr, selectStmt *proc.GeneralSelectStmt, schemas map[string]*storage.TableSchema) error {
	schema, _, err := validateDMLTargetTable(table, schemas)
	if err != nil {
		return err
	}

	targetCols := columns
	if len(targetCols) == 0 && schema != nil {
		targetCols = make([]string, 0, len(schema.Columns))
		for _, col := range schema.Columns {
			if col.Hidden || col.HasComputedExpr() || col.IsRowVersion || col.Identity {
				continue
			}
			targetCols = append(targetCols, col.Name)
		}
	}

	if len(columns) > 0 {
		colSet := make(map[string]bool)
		for _, col := range columns {
			norm := strings.ToLower(proc.CleanSchemaPrefix(col))
			if colSet[norm] {
				return fmt.Errorf("column %q specified more than once in INSERT", col)
			}
			colSet[norm] = true
		}

		if schema != nil {
			for _, col := range columns {
				norm := strings.ToLower(proc.CleanSchemaPrefix(col))
				schemaCol, _, ok := schema.FindColumn(norm)
				if !ok {
					return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", col, schema.Name)
				}
				if schemaCol.HasComputedExpr() {
					return fmt.Errorf("cannot insert into computed column %q", col)
				}
			}

			// Validate NOT NULL constraints on missing columns
			for _, col := range schema.Columns {
				if !col.Nullable && col.Default == "" && !col.Identity && !col.HasComputedExpr() && !col.IsRowVersion && !col.Hidden {
					if !colSet[strings.ToLower(col.Name)] {
						return storage.ClassErrorf(storage.ErrNotNullViolation, "column %q violates not-null constraint: no default value provided", col.Name)
					}
				}
			}
		}
	}

	for _, tuple := range tuples {
		if len(tuple) != len(targetCols) {
			return storage.ClassErrorf(storage.ErrSemanticError, "column count mismatch: expected %d columns, got %d expressions", len(targetCols), len(tuple))
		}
		for _, expr := range tuple {
			if err := validateDMLValueExpr(expr, schemas); err != nil {
				return err
			}
		}
	}

	if selectStmt != nil {
		if err := ValidateQueryAST(selectStmt, schemas); err != nil {
			return err
		}
		hasWildcard := false
		for _, p := range selectStmt.Projections {
			if p.Expr != nil {
				if colRef, ok := p.Expr.(*proc.ColumnRefExpr); ok {
					clean := strings.TrimSpace(colRef.Name)
					if clean == "*" || strings.HasSuffix(clean, ".*") {
						hasWildcard = true
						break
					}
				}
			}
		}
		if !hasWildcard && len(selectStmt.Projections) != len(targetCols) {
			return storage.ClassErrorf(storage.ErrSemanticError, "column count mismatch: target has %d columns, but query returns %d columns", len(targetCols), len(selectStmt.Projections))
		}
	}

	return nil
}

func validateUpdateWhereStmt(s *proc.UpdateWhereStmt, schemas map[string]*storage.TableSchema) error {
	schema, _, err := validateDMLTargetTable(s.Table, schemas)
	if err != nil {
		return err
	}

	if err := validateUpdateAssignments(s.Assignments, schema, schemas); err != nil {
		return err
	}

	if s.Where != nil {
		if err := validateDMLWhereExpr(s.Where, schema, schemas); err != nil {
			return err
		}
	}

	return nil
}

func validateLegacyUpdateStmt(s *proc.UpdateStmt, schemas map[string]*storage.TableSchema) error {
	schema, _, err := validateDMLTargetTable(s.Table, schemas)
	if err != nil {
		return err
	}

	if err := validateUpdateAssignments(s.Assignments, schema, schemas); err != nil {
		return err
	}

	if s.WhereCol != "" && schema != nil {
		colPart, err := resolveDMLQualifiedCol(s.WhereCol, schema)
		if err != nil {
			return err
		}
		norm := strings.ToLower(proc.CleanSchemaPrefix(colPart))
		if _, _, ok := schema.FindColumn(norm); !ok {
			return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", s.WhereCol, schema.Name)
		}
	}

	if s.WhereVal != nil {
		if err := validateDMLWhereExpr(s.WhereVal, schema, schemas); err != nil {
			return err
		}
	}

	return nil
}

func validateUpdateAssignments(assignments []proc.UpdateAssignment, schema *storage.TableSchema, schemas map[string]*storage.TableSchema) error {
	colSet := make(map[string]bool)
	for _, a := range assignments {
		colPart := a.Column
		if schema != nil {
			var err error
			colPart, err = resolveDMLQualifiedCol(a.Column, schema)
			if err != nil {
				return err
			}
		} else if parts := sqlutil.SplitTopLevel(a.Column, '.'); len(parts) > 1 {
			colPart = parts[len(parts)-1]
		}
		norm := strings.ToLower(proc.CleanSchemaPrefix(colPart))
		if colSet[norm] {
			return fmt.Errorf("column %q specified more than once in UPDATE SET", a.Column)
		}
		colSet[norm] = true

		if schema != nil {
			schemaCol, _, ok := schema.FindColumn(norm)
			if !ok {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", a.Column, schema.Name)
			}
			if schemaCol.ComputedExpr != "" {
				return fmt.Errorf("cannot update computed column %q", a.Column)
			}
			if schemaCol.IsRowVersion {
				return fmt.Errorf("cannot update timestamp/rowversion column %q", a.Column)
			}
		}

		if err := CheckDisallowedExprs(a.Value, ScopeUpdateSet); err != nil {
			return err
		}
		if err := ValidateConstantDomainBounds(a.Value); err != nil {
			return err
		}
		if err := validateDMLScopeExpr(a.Value, schema, schemas); err != nil {
			return err
		}
	}
	return nil
}

func validateDeleteWhereStmt(s *proc.DeleteWhereStmt, schemas map[string]*storage.TableSchema) error {
	schema, _, err := validateDMLTargetTable(s.Table, schemas)
	if err != nil {
		return err
	}

	if s.Where != nil {
		if err := validateDMLWhereExpr(s.Where, schema, schemas); err != nil {
			return err
		}
	}

	return nil
}

func validateLegacyDeleteStmt(s *proc.DeleteStmt, schemas map[string]*storage.TableSchema) error {
	schema, _, err := validateDMLTargetTable(s.Table, schemas)
	if err != nil {
		return err
	}

	if s.WhereCol != "" && schema != nil {
		colPart, err := resolveDMLQualifiedCol(s.WhereCol, schema)
		if err != nil {
			return err
		}
		norm := strings.ToLower(proc.CleanSchemaPrefix(colPart))
		if _, _, ok := schema.FindColumn(norm); !ok {
			return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", s.WhereCol, schema.Name)
		}
	}

	if s.WhereVal != nil {
		if err := validateDMLWhereExpr(s.WhereVal, schema, schemas); err != nil {
			return err
		}
	}

	return nil
}

func isOpenRowsetBuiltin(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return lower == "openjson" || lower == "openrowset" || lower == "openquery"
}

func validateMergeStmt(s *proc.MergeStmt, schemas map[string]*storage.TableSchema) error {
	if s == nil || len(schemas) == 0 || strings.TrimSpace(s.SQL) == "" {
		return nil
	}
	lex := proc.NewLexer(s.SQL)
	tok := lex.NextToken()
	if !strings.EqualFold(tok.Literal, "MERGE") {
		return nil
	}
	tok = lex.NextToken()
	if strings.EqualFold(tok.Literal, "INTO") {
		tok = lex.NextToken()
	}
	if tok.Type == proc.TokenEOF || tok.Literal == "" {
		return nil
	}
	parts := []string{sqlutil.CleanIdentifier(tok.Literal)}
	for {
		dotTok := lex.NextToken()
		if dotTok.Literal != "." {
			break
		}
		nextTok := lex.NextToken()
		if nextTok.Type == proc.TokenEOF || nextTok.Literal == "" {
			break
		}
		parts = append(parts, sqlutil.CleanIdentifier(nextTok.Literal))
	}
	target := strings.Join(parts, ".")
	if findSchemaFromMap(schemas, target) == nil {
		return fmt.Errorf("table not found: %s", target)
	}
	return nil
}

func validateDMLWhereExpr(whereExpr proc.Expr, schema *storage.TableSchema, schemas map[string]*storage.TableSchema) error {
	if whereExpr == nil {
		return nil
	}
	var parentScope *TableScope
	if schema != nil {
		parentScope = NewTableScope()
		_ = parentScope.Register(schema.Name, "", schema)
		if schema.DisplayName != "" && !strings.EqualFold(schema.DisplayName, schema.Name) {
			parentScope.schemas[strings.ToLower(sqlutil.CleanIdentifier(schema.DisplayName))] = schema
		}
	}
	if err := ValidateCommonFilterExprWithParent(whereExpr, ScopeWhere, schemas, parentScope); err != nil {
		return err
	}
	return validateDMLScopeExpr(whereExpr, schema, schemas)
}

func hasTopLevelWindowExpr(expr proc.Expr) bool {
	if expr == nil {
		return false
	}
	found := false
	_ = WalkAST(expr, func(node proc.Expr) error {
		if fn, ok := node.(*proc.FunctionCallExpr); ok && (fn.HasOver || sqlutil.ContainsKeyword(fn.OverClause, "OVER", true)) {
			found = true
		}
		return nil
	})
	return found
}

func validateDMLValueExpr(expr proc.Expr, schemas map[string]*storage.TableSchema) error {
	if err := CheckDisallowedExprs(expr, ScopeValues); err != nil {
		return err
	}
	if err := ValidateConstantDomainBounds(expr); err != nil {
		return err
	}
	if err := ValidateSubqueryExprs(expr, schemas); err != nil {
		return err
	}
	return WalkAST(expr, func(node proc.Expr) error {
		col, ok := node.(*proc.ColumnRefExpr)
		if !ok {
			return nil
		}
		name := col.Name
		if strings.HasPrefix(name, "@") || proc.IsBuiltinFunction(name) || proc.IsDatePart(name) ||
			strings.EqualFold(name, "NULL") || strings.EqualFold(name, "DEFAULT") ||
			strings.EqualFold(name, "TRUE") || strings.EqualFold(name, "FALSE") {
			return nil
		}
		return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in VALUES expression", name)
	})
}

func validateDMLScopeExpr(expr proc.Expr, schema *storage.TableSchema, schemas map[string]*storage.TableSchema) error {
	if expr == nil {
		return nil
	}
	var parentScope *TableScope
	if schema != nil {
		parentScope = NewTableScope()
		_ = parentScope.Register(schema.Name, "", schema)
		if schema.DisplayName != "" && !strings.EqualFold(schema.DisplayName, schema.Name) {
			parentScope.schemas[strings.ToLower(sqlutil.CleanIdentifier(schema.DisplayName))] = schema
		}
	}
	if err := ValidateSubqueryExprsWithParent(expr, schemas, parentScope); err != nil {
		return err
	}
	return WalkAST(expr, func(node proc.Expr) error {
		switch n := node.(type) {
		case *proc.ColumnRefExpr:
			name := n.Name
			if strings.HasPrefix(name, "@") || proc.IsBuiltinFunction(name) ||
				strings.EqualFold(name, "NULL") || strings.EqualFold(name, "DEFAULT") ||
				strings.EqualFold(name, "TRUE") || strings.EqualFold(name, "FALSE") ||
				name == "*" {
				return nil
			}
			if schema != nil {
				rawColPart, err := resolveDMLQualifiedCol(name, schema)
				if err != nil {
					return err
				}
				if parts := sqlutil.SplitTopLevel(name, '.'); len(parts) > 1 {
					colPart := sqlutil.CleanIdentifier(rawColPart)
					if _, _, ok := schema.FindColumn(colPart); !ok {
						return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", colPart, schema.Name)
					}
					return nil
				}
				colName := proc.CleanSchemaPrefix(name)
				if _, _, ok := schema.FindColumn(colName); !ok {
					return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", name, schema.Name)
				}
			}
		}
		return nil
	})
}

func isScalarFromBuiltin(name string) bool {
	clean := strings.TrimPrefix(strings.ToLower(proc.CleanSchemaPrefix(name)), "pg_catalog.")
	switch clean {
	case "current_schema", "current_schemas", "current_database", "to_regclass", "pg_get_viewdef":
		return true
	default:
		return false
	}
}

func isScopeTableColumn(scope *TableScope, rawName string) bool {
	if scope == nil || !scope.HasSchemas() {
		return false
	}
	parts := sqlutil.SplitTopLevel(strings.TrimSpace(rawName), '.')
	if len(parts) == 1 {
		res, _ := scope.ResolveUnqualifiedColumn(parts[0], false)
		return res == ResolveDefinite
	}
	if len(parts) == 2 {
		res, _ := scope.ResolveQualifiedColumn(parts[0], parts[1])
		return res == ResolveDefinite
	}
	return false
}

func resolveDMLQualifiedCol(raw string, schema *storage.TableSchema) (string, error) {
	parts := sqlutil.SplitTopLevel(raw, '.')
	if len(parts) <= 1 {
		return raw, nil
	}
	tblPart := strings.ToLower(sqlutil.CleanIdentifier(parts[len(parts)-2]))
	cleanSchemaName := strings.ToLower(sqlutil.CleanIdentifier(schema.Name))
	bareSchemaName := strings.ToLower(proc.CleanSchemaPrefix(schema.Name))
	dispSchemaName := strings.ToLower(sqlutil.CleanIdentifier(schema.DisplayName))
	if tblPart != cleanSchemaName && tblPart != bareSchemaName && (dispSchemaName == "" || tblPart != dispSchemaName) {
		return "", storage.ClassErrorf(storage.ErrObjectNotFound, "table or alias %q does not exist in query scope", tblPart)
	}
	return parts[len(parts)-1], nil
}
