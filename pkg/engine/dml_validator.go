package engine

import (
	"fmt"
	"strings"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// ValidateDMLTableTarget verifies that tableName is valid and not a read-only virtual system catalog view.
func (s *Coordinator) ValidateDMLTableTarget(tableName string) error {
	tableName = cleanIdentifier(tableName)
	if tableName == "" {
		return fmt.Errorf("table name cannot be empty")
	}
	if s.isVirtualCatalogTable(tableName) {
		return fmt.Errorf("cannot modify system catalog view %q (read-only)", tableName)
	}
	return nil
}

// ValidateDMLStatementAST validates a DML query against the canonical planner.ValidateDMLStmt contracts.
func (s *Coordinator) ValidateDMLStatementAST(query string, cs *ClientSession) error {
	// Multi-table JOIN DML: UPDATE ... FROM ... validates target, SET LHS, top-level agg/window,
	// and driving SELECT scope; DELETE ... JOIN ... is validated by its join executor.
	if sqlutil.FindTopLevelKeyword(query, "FROM") != -1 {
		upper := strings.ToUpper(strings.TrimSpace(query))
		if sqlutil.HasPrefixKeyword(upper, "UPDATE") {
			return s.validateUpdateFromAST(query, cs)
		}
		if sqlutil.HasPrefixKeyword(upper, "DELETE") && sqlutil.FindTopLevelKeyword(query, "JOIN") != -1 {
			return s.validateDeleteJoinAST(query, cs)
		}
	}

	parsed, err := proc.ParseSQL(query)
	if err != nil {
		return s.validateDialectDMLFallback(query, err, cs)
	}
	var schemas map[string]*storage.TableSchema
	if _, rawTable, ok := dmlHead(query); ok && rawTable != "" {
		tblName := cleanIdentifier(rawTable)
		resolvedName, synErr := s.resolveSynonymTarget(cs, rawTable)
		if synErr != nil {
			return synErr
		}
		lookupName := cleanIdentifier(s.resolveStorageTableName(cs, resolvedName))
		var targetSchema *storage.TableSchema
		if tbl, tblErr := s.getTable(cs, lookupName); tblErr == nil && tbl != nil {
			targetSchema = tbl
		} else if baseSchema, _, _, viewOk := s.resolveUpdatableView(cs, lookupName); viewOk && baseSchema != nil {
			targetSchema = baseSchema
		}
		if targetSchema != nil {
			if !sqlutil.ContainsKeyword(query, "SELECT", true) && !sqlutil.ContainsKeyword(query, "EXISTS", true) && !sqlutil.ContainsKeyword(query, "MERGE", true) {
				schemas = map[string]*storage.TableSchema{
					targetSchema.Name:                  targetSchema,
					strings.ToLower(targetSchema.Name): targetSchema,
					tblName:                            targetSchema,
					strings.ToLower(tblName):           targetSchema,
				}
			} else {
				schemas = s.buildValidationSchemas(cs)
				schemas[tblName] = targetSchema
				schemas[strings.ToLower(tblName)] = targetSchema
				schemas[lookupName] = targetSchema
				schemas[strings.ToLower(lookupName)] = targetSchema
			}
		}
	}
	if schemas == nil {
		schemas = s.buildValidationSchemas(cs)
	}
	return planner.ValidateDMLStmt(parsed, schemas)
}

func (s *Coordinator) buildValidationSchemas(cs *ClientSession) map[string]*storage.TableSchema {
	schemas := make(map[string]*storage.TableSchema)
	curDB := s.activeLogicalDB(cs)
	registerSchema := func(t *storage.TableSchema) {
		if t == nil {
			return
		}
		schemas[strings.ToLower(t.Name)] = t
		schemas[t.Name] = t
		if t.DisplayName != "" && strings.EqualFold(t.Database, curDB) {
			schemas[strings.ToLower(t.DisplayName)] = t
			schemas[t.DisplayName] = t
		}
		if t.Database != "" && t.DisplayName != "" {
			sch := t.Schema
			if sch == "" {
				sch = "dbo"
			}
			fq := strings.ToLower(t.Database + "." + sch + "." + t.DisplayName)
			schemas[fq] = t
		}
	}
	if s.engine != nil {
		if tables, err := s.engine.ListTables(); err == nil {
			for _, t := range tables {
				registerSchema(t)
			}
		}
	}
	if cs != nil {
		if shadow := cs.GetShadowCatalog(); shadow != nil {
			for _, t := range shadow.ListCreatedTables() {
				registerSchema(t)
			}
		}
	}
	// Include updatable views from catalog
	if s.catalog != nil {
		for _, v := range s.catalog.ListViews() {
			if v != nil {
				if baseSchema, _, _, ok := s.resolveUpdatableView(cs, v.Name); ok && baseSchema != nil {
					schemas[strings.ToLower(v.Name)] = baseSchema
					schemas[v.Name] = baseSchema
				}
			}
		}
	}
	// Overlay any session-specific / shadow / ephemeral table schemas
	if cs != nil {
		for name := range schemas {
			if tbl, err := s.getTable(cs, name); err == nil && tbl != nil {
				schemas[name] = tbl
				schemas[strings.ToLower(name)] = tbl
			}
		}
		cs.Mu.Lock()
		for eName, eTab := range cs.EphemeralTables {
			if eTab != nil && eTab.Schema != nil {
				schemas[eName] = eTab.Schema
				schemas[strings.ToLower(eName)] = eTab.Schema
			}
		}
		cs.Mu.Unlock()
	}
	if s.catalog != nil {
		for _, syn := range s.catalog.ListSynonyms() {
			if target, synErr := s.resolveSynonymTarget(cs, syn.Name); synErr == nil && target != syn.Name {
				stor := cleanIdentifier(s.resolveStorageTableName(cs, target))
				if sch := schemas[strings.ToLower(stor)]; sch != nil {
					schemas[strings.ToLower(syn.Name)] = sch
					schemas[syn.Name] = sch
				}
			}
		}
	}
	return schemas
}

// validateUpdateFromAST validates UPDATE ... SET ... FROM ... statements by combining:
// 1. Target table & SET LHS column existence checks (fail-closed even on 0 matched rows)
// 2. Top-level aggregate & window function rejection on SET RHS and WHERE (subqueries allowed)
// 3. Canonical SELECT AST scope validation on the lowered driving query
func (s *Coordinator) validateUpdateFromAST(query string, cs *ClientSession) error {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	dml, err := ParseDMLCommand(cleaned)
	if err != nil {
		return err
	}
	if dml == nil || dml.From == "" {
		return nil
	}
	if err := s.ValidateDMLTableTarget(dml.Table); err != nil {
		return err
	}
	if dml.HasWhere && dml.Where == "" {
		return fmt.Errorf("syntax error: empty or invalid expression in WHERE clause")
	}

	targetTable, targetRef, fromClause := resolveTargetTableAndRef(dml.Table, dml.TableAlias, dml.From, s.engine)
	schema, err := s.resolveDMLTargetSchema(cs, dml.Table, targetTable)
	if err != nil {
		return err
	}

	assignments := splitAssignments(dml.Set)
	if len(assignments) == 0 {
		return fmt.Errorf("empty SET clause in UPDATE")
	}

	var selectExprs []string
	if pkCols := schema.PrimaryKeyColumns(); len(pkCols) > 0 {
		for i, col := range pkCols {
			selectExprs = append(selectExprs, fmt.Sprintf("%s.%s AS __lionsql_pk_%d__", targetRef, col.Name, i))
		}
	}

	for i, a := range assignments {
		eqIdx := sqlutil.FindTopLevelChar(a, '=')
		if eqIdx == -1 {
			return fmt.Errorf("invalid assignment in SET: %q", a)
		}
		targetCol := cleanIdentifier(a[:eqIdx])
		if dotIdx := strings.Index(targetCol, "."); dotIdx != -1 {
			targetCol = cleanIdentifier(targetCol[dotIdx+1:])
		}
		if _, _, ok := schema.FindColumn(targetCol); !ok {
			return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", targetCol, schema.Name)
		}

		exprVal := strings.TrimSpace(a[eqIdx+1:])
		if exprVal == "" {
			return fmt.Errorf("invalid empty expression in SET assignment for column %q", targetCol)
		}
		rhsParser := proc.NewParser(proc.NewLexer(exprVal))
		if rhsParser == nil {
			return fmt.Errorf("failed to initialize SET expression parser for column %q", targetCol)
		}
		rhsExpr := rhsParser.ParseExpr()
		if len(rhsParser.Errors()) > 0 {
			return fmt.Errorf("SET expression syntax error for column %q: %s", targetCol, rhsParser.Errors()[0])
		}
		if rhsExpr == nil {
			return fmt.Errorf("invalid SET expression for column %q", targetCol)
		}
		if err := planner.CheckDisallowedExprs(rhsExpr, planner.ScopeUpdateSet); err != nil {
			return err
		}
		selectExprs = append(selectExprs, fmt.Sprintf("(%s) AS __upd_%d__", exprVal, i))
	}

	if dml.Where != "" {
		whereParser := proc.NewParser(proc.NewLexer(dml.Where))
		if whereParser == nil {
			return fmt.Errorf("failed to initialize WHERE parser")
		}
		whereExpr := whereParser.ParseExpr()
		if len(whereParser.Errors()) > 0 {
			return fmt.Errorf("WHERE syntax error: %s", whereParser.Errors()[0])
		}
		if whereExpr == nil {
			return fmt.Errorf("invalid WHERE expression")
		}
		if err := planner.CheckDisallowedExprs(whereExpr, planner.ScopeWhere); err != nil {
			return err
		}
	}

	if dml.Output != "" {
		if err := ValidateOutputClause(dml.Output, schema); err != nil {
			return err
		}
	}

	drivingQuery := fmt.Sprintf("SELECT %s FROM %s", strings.Join(selectExprs, ", "), fromClause)
	if dml.Where != "" {
		drivingQuery += " WHERE " + dml.Where
	}
	parsedSel, selErr := proc.ParseSQL(drivingQuery)
	if selErr != nil {
		return fmt.Errorf("UPDATE FROM driving query parse error: %w", selErr)
	}
	if selStmt, ok := parsedSel.(*proc.GeneralSelectStmt); ok {
		schemas := s.buildValidationSchemas(cs)
		if err := planner.ValidateQueryAST(selStmt, schemas); err != nil {
			return err
		}
	}
	return nil
}

func (s *Coordinator) resolveDMLTargetSchema(cs *ClientSession, rawTable, targetTable string) (*storage.TableSchema, error) {
	schema, tblErr := s.getTable(cs, targetTable)
	if tblErr == nil && schema != nil {
		return schema, nil
	}
	if baseSch, _, _, ok := s.resolveUpdatableView(cs, rawTable); ok && baseSch != nil {
		return baseSch, nil
	}
	if tblErr != nil {
		return nil, fmt.Errorf("table %q not found: %w", targetTable, tblErr)
	}
	return nil, fmt.Errorf("table %q not found", targetTable)
}

func (s *Coordinator) validateDeleteJoinAST(query string, cs *ClientSession) error {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	dml, err := ParseDMLCommand(cleaned)
	if err != nil {
		return err
	}
	if dml == nil || dml.From == "" {
		return nil
	}
	if err := s.ValidateDMLTableTarget(dml.Table); err != nil {
		return err
	}
	if dml.HasWhere && dml.Where == "" {
		return fmt.Errorf("syntax error: empty or invalid expression in WHERE clause")
	}

	targetTable, targetRef, fromClause := resolveTargetTableAndRef(dml.Table, dml.TableAlias, dml.From, s.engine)
	schema, err := s.resolveDMLTargetSchema(cs, dml.Table, targetTable)
	if err != nil {
		return err
	}

	if dml.Where != "" {
		whereParser := proc.NewParser(proc.NewLexer(dml.Where))
		if whereParser == nil {
			return fmt.Errorf("failed to initialize WHERE parser")
		}
		whereExpr := whereParser.ParseExpr()
		if len(whereParser.Errors()) > 0 {
			return fmt.Errorf("WHERE syntax error: %s", whereParser.Errors()[0])
		}
		if whereExpr != nil {
			if err := planner.CheckDisallowedExprs(whereExpr, planner.ScopeWhere); err != nil {
				return err
			}
		}
	}

	if dml.Output != "" {
		if err := ValidateOutputClause(dml.Output, schema); err != nil {
			return err
		}
	}

	var selectExprs []string
	if pkCols := schema.PrimaryKeyColumns(); len(pkCols) > 0 {
		for i, col := range pkCols {
			selectExprs = append(selectExprs, fmt.Sprintf("%s.%s AS __lionsql_pk_%d__", targetRef, col.Name, i))
		}
	} else {
		selectExprs = append(selectExprs, "1")
	}

	drivingQuery := fmt.Sprintf("SELECT %s FROM %s", strings.Join(selectExprs, ", "), fromClause)
	if dml.Where != "" {
		drivingQuery += " WHERE " + dml.Where
	}
	parsedSel, selErr := proc.ParseSQL(drivingQuery)
	if selErr != nil {
		return fmt.Errorf("DELETE JOIN driving query parse error: %w", selErr)
	}
	if selStmt, ok := parsedSel.(*proc.GeneralSelectStmt); ok {
		schemas := s.buildValidationSchemas(cs)
		if err := planner.ValidateQueryAST(selStmt, schemas); err != nil {
			return err
		}
	}
	return nil
}

// ValidateOutputClause verifies that column references in RETURNING / OUTPUT exist on schema.
func ValidateOutputClause(rawOutput string, schema *storage.TableSchema) error {
	if rawOutput == "" || schema == nil {
		return nil
	}
	info := parseOutputClauseInfo(rawOutput)
	for _, p := range info.Projs {
		if p.column == "*" {
			continue
		}
		if _, _, ok := schema.FindColumn(p.column); !ok {
			if pExpr := proc.NewParser(proc.NewLexer(p.column)); pExpr != nil {
				if parsed := pExpr.ParseExpr(); parsed != nil && len(pExpr.Errors()) == 0 {
					if _, isBareCol := parsed.(*proc.ColumnRefExpr); !isBareCol {
						refs := planner.ExtractColumnRefs(p.column)
						for _, ref := range refs {
							if ref.Column == "*" {
								continue
							}
							if _, _, found := schema.FindColumn(ref.Column); !found {
								return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", ref.Column)
							}
						}
						continue
					}
				}
			}
			return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", p.column)
		}
	}
	return nil
}

// ValidateInsertValueExpr validates that a value expression in an INSERT VALUES tuple is a valid scalar expression
// and does not reference non-existent columns (ghost columns).
func ValidateInsertValueExpr(valStr string) error {
	valStr = strings.TrimSpace(valStr)
	if valStr == "" || strings.EqualFold(valStr, "NULL") || strings.EqualFold(valStr, "DEFAULT") {
		return nil
	}
	if strings.HasPrefix(valStr, "@") {
		return nil
	}
	p := proc.NewParser(proc.NewLexer(valStr))
	expr := p.ParseExpr()
	if expr == nil {
		return nil
	}
	if err := planner.CheckDisallowedExprs(expr, planner.ScopeValues); err != nil {
		return err
	}
	return planner.WalkAST(expr, func(node proc.Expr) error {
		col, ok := node.(*proc.ColumnRefExpr)
		if !ok {
			return nil
		}
		name := col.Name
		if strings.HasPrefix(name, "@") || proc.IsBuiltinFunction(name) ||
			strings.EqualFold(name, "NULL") || strings.EqualFold(name, "DEFAULT") ||
			strings.EqualFold(name, "TRUE") || strings.EqualFold(name, "FALSE") ||
			sqlutil.IsSubqueryHashSetToken(name) {
			return nil
		}
		return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", name)
	})
}

// ValidateInsertArity validates that the number of values in each tuple of an INSERT statement
// matches the target column count.
func ValidateInsertArity(schema *storage.TableSchema, rawCols string, rawValues string, identityInsertAllowed bool) error {
	if schema == nil || rawValues == "" {
		return nil
	}
	trimmedVals := strings.TrimSpace(rawValues)
	if strings.EqualFold(trimmedVals, "DEFAULT VALUES") || sqlutil.HasAnyPrefixKeyword(trimmedVals, "EXEC", "EXECUTE") {
		return nil
	}
	if conflictIdx := sqlutil.FindTopLevelKeyword(trimmedVals, "ON CONFLICT"); conflictIdx != -1 {
		trimmedVals = strings.TrimSpace(trimmedVals[:conflictIdx])
	}
	if dupIdx := sqlutil.FindTopLevelKeyword(trimmedVals, "ON DUPLICATE"); dupIdx != -1 {
		trimmedVals = strings.TrimSpace(trimmedVals[:dupIdx])
	}
	tupleStrings := sqlutil.ExtractTopLevelTuples(trimmedVals)
	if len(tupleStrings) == 0 {
		return fmt.Errorf("no values supplied in INSERT statement")
	}

	var identityCol *storage.Column
	for i := range schema.Columns {
		if schema.Columns[i].Identity {
			identityCol = &schema.Columns[i]
			break
		}
	}

	var targetCols []string
	if rawCols != "" {
		for _, c := range sqlutil.SplitTopLevel(rawCols, ',') {
			targetCols = append(targetCols, cleanIdentifier(c))
		}
	} else {
		if identityCol != nil && !identityInsertAllowed {
			for _, c := range schema.Columns {
				if !c.Identity && !c.Hidden && !c.HasComputedExpr() && !c.IsRowVersion {
					targetCols = append(targetCols, c.Name)
				}
			}
		} else {
			for _, c := range schema.Columns {
				if !c.Hidden && !c.HasComputedExpr() && !c.IsRowVersion {
					targetCols = append(targetCols, c.Name)
				}
			}
		}
	}

	for _, tupleStr := range tupleStrings {
		vals := splitValues(tupleStr)
		if len(vals) != len(targetCols) {
			if len(targetCols) > 0 && len(vals) > len(targetCols) && rawCols == "" {
				return storage.ClassErrorf(storage.ErrSemanticError, "INSERT has more expressions than target columns")
			}
			return storage.ClassErrorf(storage.ErrSemanticError, "column count mismatch: expected %d values, got %d in tuple (%s)", len(targetCols), len(vals), tupleStr)
		}
	}
	return nil
}

// resolveUpdatableView checks if name corresponds to an updatable single-table view in the catalog,
// returning the base table schema, base table name, view filter condition, and true if found.
func (s *Coordinator) resolveUpdatableView(cs *ClientSession, name string) (*storage.TableSchema, string, string, bool) {
	if s.catalog == nil {
		return nil, "", "", false
	}
	cleanName := cleanIdentifier(name)
	v, err := s.catalog.GetView(cleanName)
	if err != nil || v == nil {
		return nil, "", "", false
	}
	fromIdx := sqlutil.FindTopLevelKeyword(v.Query, "FROM")
	if fromIdx == -1 {
		return nil, "", "", false
	}
	rest := strings.TrimSpace(v.Query[fromIdx+4:])
	whereIdx := sqlutil.FindTopLevelKeyword(rest, "WHERE")
	tblPart := rest
	viewWhere := ""
	if whereIdx != -1 {
		tblPart = strings.TrimSpace(rest[:whereIdx])
		viewWhere = strings.TrimSpace(rest[whereIdx+5:])
	}
	if strings.ContainsAny(tblPart, ",()") || sqlutil.FindTopLevelKeyword(tblPart, "JOIN") != -1 {
		return nil, "", "", false
	}
	fields := strings.Fields(tblPart)
	if len(fields) == 0 {
		return nil, "", "", false
	}
	baseTbl := cleanIdentifier(fields[0])
	baseSchema, bErr := s.getTable(cs, baseTbl)
	if bErr != nil || baseSchema == nil {
		return nil, "", "", false
	}
	return baseSchema, baseTbl, viewWhere, true
}


// validateDialectDMLFallback handles legitimate vendor DML dialects not yet covered by proc.ParseSQL
// (UPSERT, ON CONFLICT, DEFAULT VALUES, DELETE ... USING, aliased UPDATE, parenthesized/CTE INSERT SELECT,
// and INSERT tuple arity mismatches checked by ValidateInsertArity) while failing closed on real syntax errors.
func (s *Coordinator) validateDialectDMLFallback(query string, parseErr error, cs *ClientSession) error {
	trimmed := strings.TrimRight(strings.TrimSpace(query), ";")
	dml, dmlErr := ParseDMLCommand(trimmed)
	if dmlErr != nil || dml == nil || dml.Table == "" {
		return fmt.Errorf("DML parse error: %w", parseErr)
	}

	upper := strings.ToUpper(trimmed)
	errMsg := parseErr.Error()
	isSupportedDialect := sqlutil.HasPrefixKeyword(upper, "UPSERT") ||
		sqlutil.FindTopLevelKeyword(trimmed, "CONFLICT") != -1 ||
		(dml.Output != "" && sqlutil.FindTopLevelKeyword(trimmed, "RETURNING") != -1) ||
		(sqlutil.HasPrefixKeyword(upper, "INSERT") && (sqlutil.FindTopLevelKeyword(trimmed, "DEFAULT") != -1 ||
			sqlutil.FindTopLevelKeyword(trimmed, "WITH") != -1 ||
			sqlutil.ContainsKeyword(trimmed, "NEXT", true) ||
			strings.Contains(errMsg, "got (") ||
			strings.Contains(errMsg, "expressions than target columns") ||
			strings.Contains(errMsg, "target columns than expressions") ||
			strings.Contains(errMsg, "expected value expression in INSERT tuple") ||
			strings.Contains(errMsg, "expected column name in INSERT"))) ||
		(sqlutil.HasPrefixKeyword(upper, "UPDATE") && (dml.TableAlias != "" || strings.Contains(errMsg, "expected SET in UPDATE") || strings.Contains(errMsg, "expected column name in UPDATE SET"))) ||
		(sqlutil.HasPrefixKeyword(upper, "DELETE") && sqlutil.FindTopLevelKeyword(trimmed, "USING") != -1) ||
		strings.Contains(errMsg, `unexpected trailing token "WITH"`) ||
		strings.Contains(errMsg, `unexpected trailing token "SELECT"`) ||
		strings.Contains(errMsg, `unexpected trailing token "("`)

	if !isSupportedDialect {
		return fmt.Errorf("DML parse error: %w", parseErr)
	}
	if strings.Contains(errMsg, "expected value expression in INSERT tuple") &&
		dml.Values != "" &&
		!sqlutil.ContainsKeyword(trimmed, "NEXT", true) &&
		!strings.Contains(dml.Values, "::") {
		for _, tup := range splitValues(dml.Values) {
			tup = strings.TrimSpace(tup)
			if strings.HasPrefix(tup, "(") && strings.HasSuffix(tup, ")") {
				tup = tup[1 : len(tup)-1]
			}
			for _, v := range splitValues(tup) {
				v = strings.TrimSpace(v)
				if strings.EqualFold(v, "0x") {
					continue
				}
				vp := proc.NewParser(proc.NewLexer(v))
				expr := vp.ParseExpr()
				vp.NextToken()
				if expr == nil || len(vp.Errors()) > 0 || vp.CurrentToken().Type != proc.TokenEOF {
					return fmt.Errorf("DML parse error: %w", parseErr)
				}
			}
		}
	}

	if err := s.ValidateDMLTableTarget(dml.Table); err != nil {
		return err
	}
	if dml.HasWhere && dml.Where == "" {
		return fmt.Errorf("syntax error: empty or invalid expression in WHERE clause")
	}
	if dml.Where != "" {
		whereParser := proc.NewParser(proc.NewLexer(dml.Where))
		if whereParser == nil {
			return fmt.Errorf("failed to initialize WHERE parser")
		}
		whereExpr := whereParser.ParseExpr()
		if len(whereParser.Errors()) > 0 {
			return fmt.Errorf("WHERE syntax error: %s", whereParser.Errors()[0])
		}
		if whereExpr != nil {
			if err := planner.CheckDisallowedExprs(whereExpr, planner.ScopeWhere); err != nil {
				return err
			}
		}
	}
	if dml.Output != "" {
		if schema, err := s.resolveDMLTargetSchema(cs, dml.Table, cleanIdentifier(s.resolveStorageTableName(cs, dml.Table))); err == nil && schema != nil {
			if err := ValidateOutputClause(dml.Output, schema); err != nil {
				return err
			}
		}
	}
	return nil
}
