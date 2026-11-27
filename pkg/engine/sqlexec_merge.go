package engine

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// DefaultMergeMaxTargetRows defines the safety upper limit of target rows loaded into memory
// for non-indexed full-scan MERGE queries to prevent OOM crashes ([RULE:BoundedBuffers]).
const DefaultMergeMaxTargetRows = 50000

// ErrMergeTargetTableTooLarge is returned when a full-scan MERGE target table exceeds the in-memory row limit.
var ErrMergeTargetTableTooLarge = errors.New("MERGE target table scan exceeded in-memory row limit")

type mergeClauseType int

const (
	mergeMatchedUpdate mergeClauseType = iota
	mergeMatchedDelete
	mergeNotMatchedInsert
	mergeNotMatchedSourceDelete
	mergeNotMatchedSourceUpdate
)

type mergeSetPair struct {
	column string
	expr   string
}

type mergeClause struct {
	clauseType mergeClauseType
	andCond    string
	setPairs   []mergeSetPair
	insertCols []string
	insertVals []string
}

type parsedMerge struct {
	targetTable string
	targetAlias string
	sourceRaw   string
	sourceAlias string
	sourceCols  []string
	onCondition string
	clauses     []mergeClause
}

func (s *Coordinator) execMerge(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")

	parsed, err := parseMergeQuery(cleaned)
	if err != nil {
		return nil, fmt.Errorf("failed to parse MERGE statement: %w", err)
	}

	// [SEC-005] RBAC checks on target and source tables
	hasInsert := false
	hasUpdate := false
	hasDelete := false
	for _, cl := range parsed.clauses {
		switch cl.clauseType {
		case mergeNotMatchedInsert:
			hasInsert = true
		case mergeMatchedUpdate, mergeNotMatchedSourceUpdate:
			hasUpdate = true
		case mergeMatchedDelete, mergeNotMatchedSourceDelete:
			hasDelete = true
		}
	}
	if hasInsert {
		if err := s.checkTableAccess(cs, parsed.targetTable, auth.PrivInsert); err != nil {
			return nil, err
		}
	}
	if hasUpdate {
		if err := s.checkTableAccess(cs, parsed.targetTable, auth.PrivUpdate); err != nil {
			return nil, err
		}
	}
	if hasDelete {
		if err := s.checkTableAccess(cs, parsed.targetTable, auth.PrivDelete); err != nil {
			return nil, err
		}
	}
	// Target table is always read for matching
	if err := s.checkTableAccess(cs, parsed.targetTable, auth.PrivSelect); err != nil {
		return nil, err
	}
	// If source is a table relation (not a subquery), check SELECT access
	if !strings.HasPrefix(strings.TrimSpace(parsed.sourceRaw), "(") {
		srcTable := cleanIdentifier(parsed.sourceRaw)
		if srcTable != "" {
			if err := s.checkTableAccess(cs, srcTable, auth.PrivSelect); err != nil {
				return nil, err
			}
		}
	}

	targetSchema, err := s.engine.GetTable(parsed.targetTable)
	if err != nil {
		return nil, fmt.Errorf("target table %q not found: %w", parsed.targetTable, err)
	}

	// Resolve source schema if source is a physical table, subquery, or named columns
	var sourceSchema *storage.TableSchema
	sourceIsOpen := false
	sourceTable := cleanIdentifier(parsed.sourceRaw)
	if sourceTable != "" && !strings.HasPrefix(sourceTable, "(") {
		if srcSch, sErr := s.engine.GetTable(sourceTable); sErr == nil && srcSch != nil {
			sourceSchema = srcSch
		}
	} else if len(parsed.sourceCols) > 0 {
		var srcCols []storage.Column
		for _, sc := range parsed.sourceCols {
			srcCols = append(srcCols, storage.Column{
				Name: sc,
				Type: storage.TypeUnknown,
			})
		}
		sourceSchema = &storage.TableSchema{
			Name:    parsed.sourceAlias,
			Columns: srcCols,
		}
	} else if strings.HasPrefix(strings.TrimSpace(parsed.sourceRaw), "(") {
		// Subquery derived source: (SELECT ...) AS alias
		if inner, ok := sqlutil.StripParentheses(strings.TrimSpace(parsed.sourceRaw)); ok {
			innerTrim := strings.TrimSpace(inner)
			parsedStmt, pErr := proc.ParseSQL(innerTrim)
			if pErr != nil {
				return nil, fmt.Errorf("invalid subquery in MERGE USING clause: %w", pErr)
			}
			selStmt, isSel := parsedStmt.(*proc.GeneralSelectStmt)
			if !isSel || selStmt == nil {
				return nil, fmt.Errorf("expected SELECT query in MERGE USING subquery, got %T", parsedStmt)
			}
			allCatalogSchemas := make(map[string]*storage.TableSchema)
			if s.engine != nil {
				if tables, tErr := s.engine.ListTables(); tErr == nil {
					for _, t := range tables {
						if t != nil {
							allCatalogSchemas[strings.ToLower(t.Name)] = t
							allCatalogSchemas[t.Name] = t
						}
					}
				}
			}
			if err := planner.ValidateQueryAST(selStmt, allCatalogSchemas); err != nil {
				return nil, fmt.Errorf("invalid MERGE USING subquery: %w", err)
			}
			srcSch, isOpen := planner.DeriveSubquerySchema(parsed.sourceAlias, selStmt, allCatalogSchemas)
			if srcSch == nil {
				return nil, fmt.Errorf("failed to derive schema for MERGE USING subquery %q", parsed.sourceAlias)
			}
			sourceSchema = srcSch
			sourceIsOpen = isOpen
		}
	}

	allCatalogSchemas := make(map[string]*storage.TableSchema)
	if s.engine != nil {
		if tables, tErr := s.engine.ListTables(); tErr == nil {
			for _, t := range tables {
				if t != nil {
					allCatalogSchemas[strings.ToLower(t.Name)] = t
					allCatalogSchemas[t.Name] = t
				}
			}
		}
	}

	// Construct comprehensive TableScope for target and source to validate expressions upfront
	mergeScope := planner.NewTableScope()
	if err := mergeScope.RegisterWithOpen(parsed.targetTable, parsed.targetAlias, targetSchema, false); err != nil {
		return nil, fmt.Errorf("failed to register target table in scope: %w", err)
	}
	srcName := sourceTable
	if srcName == "" || strings.HasPrefix(srcName, "(") {
		srcName = parsed.sourceAlias
	}
	if err := mergeScope.RegisterWithOpen(srcName, parsed.sourceAlias, sourceSchema, sourceIsOpen); err != nil {
		return nil, fmt.Errorf("failed to register source relation in scope: %w", err)
	}

	// Helper to validate raw SQL expressions against the combined mergeScope and semantic contracts
	validateMergeExprString := func(exprStr string, scope planner.ClauseScope) error {
		exprStr = strings.TrimSpace(exprStr)
		if exprStr == "" {
			return fmt.Errorf("syntax error: empty expression in MERGE clause")
		}
		p := proc.NewParser(proc.NewLexer(exprStr))
		astExpr := p.ParseExpr()
		if len(p.Errors()) > 0 {
			return fmt.Errorf("invalid SQL expression %q: %s", exprStr, strings.Join(p.Errors(), "; "))
		}
		if astExpr == nil {
			return fmt.Errorf("empty SQL expression: %q", exprStr)
		}
		if !p.CurTokenIs(proc.TokenEOF) && !p.CurTokenIs(proc.TokenSemicolon) {
			return fmt.Errorf("unexpected trailing token %q after expression %q", p.CurrentToken().Literal, exprStr)
		}
		if err := planner.CheckDisallowedExprs(astExpr, scope); err != nil {
			return err
		}
		if err := planner.ValidateNoNestedAggregates(astExpr); err != nil {
			return err
		}
		if err := planner.ValidateNoNestedWindowFunctions(astExpr); err != nil {
			return err
		}
		if err := planner.ValidateConstantDomainBounds(astExpr); err != nil {
			return err
		}
		if err := planner.ValidateSubqueryExprsWithParent(astExpr, allCatalogSchemas, mergeScope); err != nil {
			return err
		}
		return mergeScope.ValidateExpr(astExpr)
	}

	// 1. Upfront validate ON condition
	if err := validateMergeExprString(parsed.onCondition, planner.ScopeJoinOn); err != nil {
		return nil, fmt.Errorf("invalid expression in ON clause: %w", err)
	}

	// 2. Upfront semantic validation of all MERGE clauses (target and source expressions)
	// Prevents non-existent columns (e.g. s.ghost_col, invalid functions) from passing silently when 0 rows match.
	for _, clause := range parsed.clauses {
		if clause.andCond != "" {
			if err := validateMergeExprString(clause.andCond, planner.ScopeWhere); err != nil {
				return nil, fmt.Errorf("invalid expression in WHEN AND condition: %w", err)
			}
		}

		if clause.clauseType == mergeMatchedUpdate || clause.clauseType == mergeNotMatchedSourceUpdate {
			for _, pair := range clause.setPairs {
				colName := stripQualifier(pair.column)
				if _, _, found := targetSchema.FindColumn(colName); !found {
					return nil, fmt.Errorf("column %q not found in target table %q", colName, parsed.targetTable)
				}
				if err := validateMergeExprString(pair.expr, planner.ScopeUpdateSet); err != nil {
					return nil, fmt.Errorf("invalid expression in UPDATE SET %s: %w", pair.column, err)
				}
			}
		} else if clause.clauseType == mergeNotMatchedInsert {
			cols := clause.insertCols
			if len(cols) == 0 {
				identityCol := targetSchema.SyntheticPKColumn()
				for _, c := range targetSchema.Columns {
					if c.Identity {
						identityCol = &c
						break
					}
				}
				for _, c := range targetSchema.Columns {
					if identityCol != nil && c.Identity && len(clause.insertVals) < len(targetSchema.Columns) {
						continue
					}
					cols = append(cols, c.Name)
				}
			}
			if len(cols) != len(clause.insertVals) {
				return nil, fmt.Errorf("MERGE INSERT column count (%d) does not match value count (%d)", len(cols), len(clause.insertVals))
			}
			for _, colName := range cols {
				cleanedCol := stripQualifier(colName)
				if _, _, found := targetSchema.FindColumn(cleanedCol); !found {
					return nil, fmt.Errorf("column %q not found in target table %q", cleanedCol, parsed.targetTable)
				}
			}
			for _, valExpr := range clause.insertVals {
				if err := validateMergeExprString(valExpr, planner.ScopeValues); err != nil {
					return nil, fmt.Errorf("invalid expression in INSERT VALUES: %w", err)
				}
			}
		}
	}

	pkCol, err := targetSchema.PrimaryKeyColumn()
	if err != nil {
		if synCol := targetSchema.SyntheticPKColumn(); synCol != nil {
			pkCol = synCol
		} else {
			return nil, fmt.Errorf("target table %q has no primary key: %w", parsed.targetTable, err)
		}
	}

	var tx storage.Transaction
	var isEphemeral bool
	var hasStmtSP bool
	stmtCommitted := false
	if cs != nil && cs.Tx() != nil {
		tx = cs.Tx()
		isEphemeral = false
		hasStmtSP = s.beginStmtSavepoint(cs)
		defer func() {
			if !stmtCommitted {
				s.rollbackStmtSavepoint(cs, hasStmtSP)
			}
		}()
	} else {
		session, closeFn, err := s.acquireSessionForQuery(cs)
		if err != nil {
			return nil, err
		}
		defer closeFn()

		var txOpts storage.TxOptions
		if cs != nil {
			txOpts = cs.TxOptions()
		}
		t, err := session.BeginTx(txOpts)
		if err != nil {
			return nil, err
		}
		tx = t
		isEphemeral = true
	}
	defer func() {
		if isEphemeral && tx != nil {
			_ = tx.Rollback()
		}
	}()

	hasInsTriggers := s.executor != nil && s.executor.HasTriggers(parsed.targetTable, "INSERT")
	hasUpdTriggers := s.executor != nil && s.executor.HasTriggers(parsed.targetTable, "UPDATE")
	hasDelTriggers := s.executor != nil && s.executor.HasTriggers(parsed.targetTable, "DELETE")
	var trigInsRecs []storage.Record
	var trigUpdInserted []storage.Record
	var trigUpdDeleted []storage.Record
	var trigDelRecs []storage.Record

	// 1. Load source rows
	sourceRows, err := s.loadMergeSourceRows(parsed, tx, start, cs)
	if err != nil {
		return nil, fmt.Errorf("failed to load MERGE source: %w", err)
	}

	// Detect identity column on target table
	var identityCol *storage.Column
	for i := range targetSchema.Columns {
		if targetSchema.Columns[i].Identity {
			identityCol = &targetSchema.Columns[i]
			break
		}
	}

	var maxID int64 = 0
	if identityCol != nil {
		if lastID, ok := s.GetTableLastIdentity(targetSchema.Name); ok {
			maxID = lastID
		}
	}

	hasBySourceClause := false
	for _, cl := range parsed.clauses {
		if cl.clauseType == mergeNotMatchedSourceDelete || cl.clauseType == mergeNotMatchedSourceUpdate {
			hasBySourceClause = true
			break
		}
	}

	var sourcePKExpr string
	var hasPKDirectLookup bool
	if !targetSchema.IsCompositePK() {
		sourcePKExpr, hasPKDirectLookup = extractMergePKEquality(parsed.onCondition, parsed.targetTable, parsed.targetAlias, pkCol.Name)
	}

	matchedTargetKeys := make(map[string]bool)
	newlyInsertedKeys := make(map[string]bool)
	var rowsAffected int64

	// Path A: Fast Direct Primary Key Lookup (Zero Target Full-Scan Heap Allocation)
	if !hasBySourceClause && hasPKDirectLookup {
		for _, sRow := range sourceRows {
			evalMap := buildMergeEvalMap(nil, sRow, parsed.targetTable, parsed.targetAlias, parsed.sourceRaw, parsed.sourceAlias)
			pkVal := evalMergeExpr(sourcePKExpr, evalMap, pkCol.Type)

			var tRec storage.Record
			var matchedEvalMap map[string]any
			isMatched := false

			if !pkVal.IsNull {
				rec, err := tx.Get(parsed.targetTable, pkVal)
				if err == nil && rec != nil && len(rec) > 0 {
					chkEvalMap := buildMergeEvalMap(rec, sRow, parsed.targetTable, parsed.targetAlias, parsed.sourceRaw, parsed.sourceAlias)
					if evaluateWhereConditionMap(chkEvalMap, parsed.onCondition) {
						tRec = rec
						matchedEvalMap = chkEvalMap
						isMatched = true
					}
				}
			}

			if isMatched {
				pkKey := pkVal.String()
				if matchedTargetKeys[pkKey] {
					return nil, fmt.Errorf("Msg 8672, Level 16, State 1: The MERGE statement attempted to UPDATE or DELETE the same row more than once. This happens when a target row matches more than one source row. A MERGE statement cannot UPDATE/DELETE the same row of the target table multiple times. Refine the ON clause to ensure a target row matches at most one source row, or use the GROUP BY clause to group the source rows.")
				}
				matchedTargetKeys[pkKey] = true

				for _, clause := range parsed.clauses {
					if clause.clauseType != mergeMatchedUpdate && clause.clauseType != mergeMatchedDelete {
						continue
					}
					if clause.andCond != "" && !evaluateWhereConditionMap(matchedEvalMap, clause.andCond) {
						continue
					}

					if clause.clauseType == mergeMatchedDelete {
						if err := tx.Delete(parsed.targetTable, pkVal); err != nil {
							return nil, fmt.Errorf("MERGE DELETE failed: %w", err)
						}
						if hasDelTriggers {
							trigDelRecs = append(trigDelRecs, tRec.Clone())
						}
						rowsAffected++
						break
					} else if clause.clauseType == mergeMatchedUpdate {
						updatedRec := cloneRecord(tRec)
						for _, pair := range clause.setPairs {
							colName := stripQualifier(pair.column)
							col, _, found := targetSchema.FindColumn(colName)
							if !found {
								return nil, fmt.Errorf("column %q not found in target table %q", colName, parsed.targetTable)
							}
							val := evalMergeExpr(pair.expr, matchedEvalMap, col.Type)
							updatedRec[col.Name] = val
						}
						if err := tx.Update(parsed.targetTable, pkVal, updatedRec); err != nil {
							return nil, fmt.Errorf("MERGE UPDATE failed: %w", err)
						}
						if hasUpdTriggers {
							trigUpdInserted = append(trigUpdInserted, updatedRec.Clone())
							trigUpdDeleted = append(trigUpdDeleted, tRec.Clone())
						}
						rowsAffected++
						break
					}
				}
			} else {
				for _, clause := range parsed.clauses {
					if clause.clauseType != mergeNotMatchedInsert {
						continue
					}
					if clause.andCond != "" && !evaluateWhereConditionMap(evalMap, clause.andCond) {
						continue
					}

					cols := clause.insertCols
					if len(cols) == 0 {
						for _, c := range targetSchema.Columns {
							if identityCol != nil && c.Identity && len(clause.insertVals) < len(targetSchema.Columns) {
								continue
							}
							cols = append(cols, c.Name)
						}
					}

					if len(cols) != len(clause.insertVals) {
						return nil, fmt.Errorf("MERGE INSERT column count (%d) does not match value count (%d)", len(cols), len(clause.insertVals))
					}

					newRec := make(storage.Record)
					for i, colName := range cols {
						cleanedCol := stripQualifier(colName)
						col, _, found := targetSchema.FindColumn(cleanedCol)
						if !found {
							return nil, fmt.Errorf("column %q not found in target table %q", cleanedCol, parsed.targetTable)
						}
						val := evalMergeExpr(clause.insertVals[i], evalMap, col.Type)
						newRec[col.Name] = val
					}

					for _, col := range targetSchema.Columns {
						if _, hasCol := newRec[col.Name]; !hasCol && col.Default != "" {
							newRec[col.Name] = parseLiteralValue(col.Default, col.Type)
						}
					}

					if identityCol != nil {
						if _, hasIdent := newRec[identityCol.Name]; !hasIdent {
							curID := s.AllocTableIdentity(targetSchema.Name, 1, func() int64 {
								var scanMax int64 = 0
								if cur, err := tx.Scan(parsed.targetTable); err == nil {
									for cur.Next() {
										if r, err := cur.Record(); err == nil {
											if v, ok := r[identityCol.Name]; ok && v.Type == storage.TypeInt && !v.IsNull && v.IVal > scanMax {
												scanMax = v.IVal
											}
										}
									}
									cur.Close()
								}
								return scanMax
							})
							newRec[identityCol.Name] = storage.IntValue(curID)
							if cs != nil {
								cs.Mu.Lock()
								cs.Vars["identity"] = curID
								cs.Vars["scope_identity"] = curID
								cs.Mu.Unlock()
							}
						} else {
							if v, ok := newRec[identityCol.Name]; ok && v.Type == storage.TypeInt && !v.IsNull {
								if cs != nil {
									cs.Mu.Lock()
									cs.Vars["identity"] = v.IVal
									cs.Vars["scope_identity"] = v.IVal
									cs.Mu.Unlock()
								}
								s.SetTableLastIdentity(targetSchema.Name, v.IVal)
							}
						}
					}

					if err := tx.Insert(parsed.targetTable, newRec); err != nil {
						return nil, fmt.Errorf("MERGE INSERT failed: %w", err)
					}
					if hasInsTriggers {
						trigInsRecs = append(trigInsRecs, newRec.Clone())
					}
					if insPKVal, ok := newRec[pkCol.Name]; ok {
						newlyInsertedKeys[insPKVal.String()] = true
					}
					rowsAffected++
					break
				}
			}
		}

		if hasInsTriggers && len(trigInsRecs) > 0 {
			if err := s.fireVolcanoTriggers(tx, cs, parsed.targetTable, "INSERT", trigInsRecs, nil); err != nil {
				return nil, fmt.Errorf("MERGE trigger error (INSERT): %w", err)
			}
		}
		if hasUpdTriggers && len(trigUpdInserted) > 0 {
			if err := s.fireVolcanoTriggers(tx, cs, parsed.targetTable, "UPDATE", trigUpdInserted, trigUpdDeleted); err != nil {
				return nil, fmt.Errorf("MERGE trigger error (UPDATE): %w", err)
			}
		}
		if hasDelTriggers && len(trigDelRecs) > 0 {
			if err := s.fireVolcanoTriggers(tx, cs, parsed.targetTable, "DELETE", nil, trigDelRecs); err != nil {
				return nil, fmt.Errorf("MERGE trigger error (DELETE): %w", err)
			}
		}

		if isEphemeral {
			if err := tx.Commit(); err != nil {
				return nil, fmt.Errorf("commit error: %w", err)
			}
			tx = nil
		} else {
			stmtCommitted = true
			s.releaseStmtSavepoint(cs, hasStmtSP)
		}

		if cs != nil {
			cs.Mu.Lock()
			cs.Vars["@@rowcount"] = int(rowsAffected)
			cs.Mu.Unlock()
		}

		return &QueryResult{
			Success:      true,
			Command:      "MERGE",
			RowsAffected: rowsAffected,
			Messages:     []string{fmt.Sprintf("(%d rows affected)", rowsAffected)},
			DurationUS:   time.Since(start).Microseconds(),
		}, nil
	}

	// Path B: Fallback Full-Scan Target Table with Memory Guardrail ([RULE:BoundedBuffers])
	targetCursor, err := tx.Scan(parsed.targetTable)
	if err != nil {
		return nil, fmt.Errorf("failed to scan target table %q: %w", parsed.targetTable, err)
	}
	defer targetCursor.Close()

	var targetRows []storage.Record
	for targetCursor.Next() {
		if len(targetRows) >= DefaultMergeMaxTargetRows {
			return nil, fmt.Errorf("%w: target table %q scan exceeded %d rows limit without indexed primary key direct match", ErrMergeTargetTableTooLarge, parsed.targetTable, DefaultMergeMaxTargetRows)
		}
		rec, err := targetCursor.Record()
		if err != nil {
			return nil, err
		}
		targetRows = append(targetRows, cloneRecord(rec))
	}
	initialTargetCount := len(targetRows)

	if identityCol != nil && maxID == 0 {
		for _, tr := range targetRows {
			if v, ok := tr[identityCol.Name]; ok && v.Type == storage.TypeInt && !v.IsNull {
				if v.IVal > maxID {
					maxID = v.IVal
				}
			}
		}
		s.SetTableLastIdentity(targetSchema.Name, maxID)
	}

	// 3. Process each Source row (Fallback)
	for _, sRow := range sourceRows {
		matchedTargetIdx := -1
		var matchedEvalMap map[string]any

		for idx, tRec := range targetRows {
			evalMap := buildMergeEvalMap(tRec, sRow, parsed.targetTable, parsed.targetAlias, parsed.sourceRaw, parsed.sourceAlias)
			if evaluateWhereConditionMap(evalMap, parsed.onCondition) {
				matchedTargetIdx = idx
				matchedEvalMap = evalMap
				break
			}
		}

		if matchedTargetIdx >= 0 {
			// WHEN MATCHED
			tRec := targetRows[matchedTargetIdx]
			pkVal, ok := targetSchema.ResolveRecordPK(tRec)
			if !ok {
				pkVal = tRec[pkCol.Name]
			}
			pkKey := pkVal.String()
			if matchedTargetKeys[pkKey] {
				return nil, fmt.Errorf("Msg 8672, Level 16, State 1: The MERGE statement attempted to UPDATE or DELETE the same row more than once. This happens when a target row matches more than one source row. A MERGE statement cannot UPDATE/DELETE the same row of the target table multiple times. Refine the ON clause to ensure a target row matches at most one source row, or use the GROUP BY clause to group the source rows.")
			}
			matchedTargetKeys[pkKey] = true

			for _, clause := range parsed.clauses {
				if clause.clauseType != mergeMatchedUpdate && clause.clauseType != mergeMatchedDelete {
					continue
				}
				if clause.andCond != "" && !evaluateWhereConditionMap(matchedEvalMap, clause.andCond) {
					continue
				}

				if clause.clauseType == mergeMatchedDelete {
					if err := tx.Delete(parsed.targetTable, pkVal); err != nil {
						return nil, fmt.Errorf("MERGE DELETE failed: %w", err)
					}
					if hasDelTriggers {
						trigDelRecs = append(trigDelRecs, tRec.Clone())
					}
					rowsAffected++
					break
				} else if clause.clauseType == mergeMatchedUpdate {
					updatedRec := cloneRecord(tRec)
					for _, pair := range clause.setPairs {
						colName := stripQualifier(pair.column)
						col, _, found := targetSchema.FindColumn(colName)
						if !found {
							return nil, fmt.Errorf("column %q not found in target table %q", colName, parsed.targetTable)
						}
						val := evalMergeExpr(pair.expr, matchedEvalMap, col.Type)
						updatedRec[col.Name] = val
					}
					if err := tx.Update(parsed.targetTable, pkVal, updatedRec); err != nil {
						return nil, fmt.Errorf("MERGE UPDATE failed: %w", err)
					}
					if hasUpdTriggers {
						trigUpdInserted = append(trigUpdInserted, updatedRec.Clone())
						trigUpdDeleted = append(trigUpdDeleted, tRec.Clone())
					}
					targetRows[matchedTargetIdx] = updatedRec
					rowsAffected++
					break
				}
			}
		} else {
			// WHEN NOT MATCHED [BY TARGET]
			evalMap := buildMergeEvalMap(nil, sRow, parsed.targetTable, parsed.targetAlias, parsed.sourceRaw, parsed.sourceAlias)

			for _, clause := range parsed.clauses {
				if clause.clauseType != mergeNotMatchedInsert {
					continue
				}
				if clause.andCond != "" && !evaluateWhereConditionMap(evalMap, clause.andCond) {
					continue
				}

				cols := clause.insertCols
				if len(cols) == 0 {
					for _, c := range targetSchema.Columns {
						if identityCol != nil && c.Identity && len(clause.insertVals) < len(targetSchema.Columns) {
							continue
						}
						cols = append(cols, c.Name)
					}
				}

				if len(cols) != len(clause.insertVals) {
					return nil, fmt.Errorf("MERGE INSERT column count (%d) does not match value count (%d)", len(cols), len(clause.insertVals))
				}

				newRec := make(storage.Record)
				for i, colName := range cols {
					cleanedCol := stripQualifier(colName)
					col, _, found := targetSchema.FindColumn(cleanedCol)
					if !found {
						return nil, fmt.Errorf("column %q not found in target table %q", cleanedCol, parsed.targetTable)
					}
					val := evalMergeExpr(clause.insertVals[i], evalMap, col.Type)
					newRec[col.Name] = val
				}

				// Apply column defaults for missing columns
				for _, col := range targetSchema.Columns {
					if _, hasCol := newRec[col.Name]; !hasCol && col.Default != "" {
						newRec[col.Name] = parseLiteralValue(col.Default, col.Type)
					}
				}

				// Generate IDENTITY value if column was omitted
				if identityCol != nil {
					if _, hasIdent := newRec[identityCol.Name]; !hasIdent {
						curID := s.AllocTableIdentity(targetSchema.Name, 1, func() int64 {
							var scanMax int64 = 0
							if cur, err := tx.Scan(parsed.targetTable); err == nil {
								for cur.Next() {
									if r, err := cur.Record(); err == nil {
										if v, ok := r[identityCol.Name]; ok && v.Type == storage.TypeInt && !v.IsNull && v.IVal > scanMax {
											scanMax = v.IVal
										}
									}
								}
								cur.Close()
							}
							return scanMax
						})
						newRec[identityCol.Name] = storage.IntValue(curID)
						if cs != nil {
							cs.Mu.Lock()
							cs.Vars["identity"] = curID
							cs.Vars["scope_identity"] = curID
							cs.Mu.Unlock()
						}
					} else {
						if v, ok := newRec[identityCol.Name]; ok && v.Type == storage.TypeInt && !v.IsNull {
							if cs != nil {
								cs.Mu.Lock()
								cs.Vars["identity"] = v.IVal
								cs.Vars["scope_identity"] = v.IVal
								cs.Mu.Unlock()
							}
							s.SetTableLastIdentity(targetSchema.Name, v.IVal)
						}
					}
				}

				if err := tx.Insert(parsed.targetTable, newRec); err != nil {
					return nil, fmt.Errorf("MERGE INSERT failed: %w", err)
				}
				if hasInsTriggers {
					trigInsRecs = append(trigInsRecs, newRec.Clone())
				}
				if pkVal, ok := targetSchema.ResolveRecordPK(newRec); ok {
					newlyInsertedKeys[pkVal.String()] = true
				} else if pkVal, ok := newRec[pkCol.Name]; ok {
					newlyInsertedKeys[pkVal.String()] = true
				}
				targetRows = append(targetRows, newRec)
				rowsAffected++
				break
			}
		}
	}

	// 4. Process WHEN NOT MATCHED BY SOURCE (only over rows that existed prior to MERGE execution)
	for _, clause := range parsed.clauses {
		if clause.clauseType != mergeNotMatchedSourceDelete && clause.clauseType != mergeNotMatchedSourceUpdate {
			continue
		}
		for idx := 0; idx < initialTargetCount; idx++ {
			tRec := targetRows[idx]
			pkVal, ok := targetSchema.ResolveRecordPK(tRec)
			if !ok {
				pkVal = tRec[pkCol.Name]
			}
			pkKey := pkVal.String()
			if matchedTargetKeys[pkKey] || newlyInsertedKeys[pkKey] {
				continue
			}

			evalMap := buildMergeEvalMap(tRec, nil, parsed.targetTable, parsed.targetAlias, parsed.sourceRaw, parsed.sourceAlias)
			if clause.andCond != "" && !evaluateWhereConditionMap(evalMap, clause.andCond) {
				continue
			}

			if clause.clauseType == mergeNotMatchedSourceDelete {
				if err := tx.Delete(parsed.targetTable, pkVal); err != nil {
					return nil, fmt.Errorf("MERGE DELETE (BY SOURCE) failed: %w", err)
				}
				if hasDelTriggers {
					trigDelRecs = append(trigDelRecs, tRec.Clone())
				}
				rowsAffected++
			} else if clause.clauseType == mergeNotMatchedSourceUpdate {
				updatedRec := cloneRecord(tRec)
				for _, pair := range clause.setPairs {
					colName := stripQualifier(pair.column)
					col, _, found := targetSchema.FindColumn(colName)
					if !found {
						return nil, fmt.Errorf("column %q not found in target table %q", colName, parsed.targetTable)
					}
					val := evalMergeExpr(pair.expr, evalMap, col.Type)
					updatedRec[col.Name] = val
				}
				if err := tx.Update(parsed.targetTable, pkVal, updatedRec); err != nil {
					return nil, fmt.Errorf("MERGE UPDATE (BY SOURCE) failed: %w", err)
				}
				if hasUpdTriggers {
					trigUpdInserted = append(trigUpdInserted, updatedRec.Clone())
					trigUpdDeleted = append(trigUpdDeleted, tRec.Clone())
				}
				targetRows[idx] = updatedRec
				rowsAffected++
			}
		}
	}

	if hasInsTriggers && len(trigInsRecs) > 0 {
		if err := s.fireVolcanoTriggers(tx, cs, parsed.targetTable, "INSERT", trigInsRecs, nil); err != nil {
			return nil, fmt.Errorf("MERGE trigger error (INSERT): %w", err)
		}
	}
	if hasUpdTriggers && len(trigUpdInserted) > 0 {
		if err := s.fireVolcanoTriggers(tx, cs, parsed.targetTable, "UPDATE", trigUpdInserted, trigUpdDeleted); err != nil {
			return nil, fmt.Errorf("MERGE trigger error (UPDATE): %w", err)
		}
	}
	if hasDelTriggers && len(trigDelRecs) > 0 {
		if err := s.fireVolcanoTriggers(tx, cs, parsed.targetTable, "DELETE", nil, trigDelRecs); err != nil {
			return nil, fmt.Errorf("MERGE trigger error (DELETE): %w", err)
		}
	}

	if isEphemeral {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit error: %w", err)
		}
		tx = nil
	} else {
		stmtCommitted = true
		s.releaseStmtSavepoint(cs, hasStmtSP)
	}

	if cs != nil {
		cs.Mu.Lock()
		cs.Vars["@@rowcount"] = int(rowsAffected)
		cs.Mu.Unlock()
	}

	return &QueryResult{
		Success:      true,
		Command:      "MERGE",
		RowsAffected: rowsAffected,
		Messages:     []string{fmt.Sprintf("(%d rows affected)", rowsAffected)},
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) loadMergeSourceRows(parsed *parsedMerge, tx storage.Transaction, start time.Time, cs *ClientSession) ([]map[string]any, error) {
	raw := strings.TrimSpace(parsed.sourceRaw)

	// Case 1: (VALUES (...), (...))
	if inner, ok := sqlutil.StripParentheses(raw); ok {
		if strings.HasPrefix(strings.ToUpper(inner), "VALUES") {
			res, err := evaluateValuesToQueryResult(inner, parsed.sourceCols, start)
			if err != nil {
				return nil, err
			}
			return res.Rows, nil
		}
	}

	// Case 2: (SELECT ...)
	if strings.HasPrefix(raw, "(") && strings.HasSuffix(raw, ")") {
		subquery := strings.TrimSpace(raw[1 : len(raw)-1])
		res, err := s.executeNestedSessionSQL(cs, subquery)
		if err != nil {
			return nil, err
		}
		return res.Rows, nil
	}

	// Case 3: Table source
	sourceTable := cleanIdentifier(raw)
	cur, err := tx.Scan(sourceTable)
	if err != nil {
		return nil, fmt.Errorf("source table %q not found: %w", sourceTable, err)
	}
	defer cur.Close()

	var rows []map[string]any
	for cur.Next() {
		rec, err := cur.Record()
		if err != nil {
			return nil, err
		}
		r := make(map[string]any, len(rec))
		for k, v := range rec {
			r[k] = formatStorageValue(v)
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func buildMergeEvalMap(tRec storage.Record, sRow map[string]any, targetTable, targetAlias, sourceRaw, sourceAlias string) map[string]any {
	evalMap := make(map[string]any)

	if tRec != nil {
		for col, val := range tRec {
			v := formatStorageValue(val)
			evalMap[col] = v
			evalMap[strings.ToLower(col)] = v
			if targetAlias != "" {
				evalMap[targetAlias+"."+col] = v
				evalMap[strings.ToLower(targetAlias)+"."+strings.ToLower(col)] = v
			}
			if targetTable != "" {
				evalMap[targetTable+"."+col] = v
				evalMap[strings.ToLower(targetTable)+"."+strings.ToLower(col)] = v
			}
		}
	}

	if sRow != nil {
		for col, v := range sRow {
			evalMap[col] = v
			evalMap[strings.ToLower(col)] = v
			if sourceAlias != "" {
				evalMap[sourceAlias+"."+col] = v
				evalMap[strings.ToLower(sourceAlias)+"."+strings.ToLower(col)] = v
			}
			cleanSrc := cleanIdentifier(sourceRaw)
			if cleanSrc != "" && !strings.HasPrefix(cleanSrc, "(") {
				evalMap[cleanSrc+"."+col] = v
				evalMap[strings.ToLower(cleanSrc)+"."+strings.ToLower(col)] = v
			}
		}
	}

	return evalMap
}

func evalMergeExpr(expr string, evalMap map[string]any, targetType storage.DataType) storage.Value {
	expr = strings.TrimSpace(expr)

	// 1. Check direct variable or column identifier
	cleaned := cleanIdentifier(expr)
	if val, ok := evalMap[cleaned]; ok {
		if val == nil {
			return storage.NullValue(targetType)
		}
		return parseValueToType(fmt.Sprintf("%v", val), targetType)
	}
	if val, ok := evalMap[strings.ToLower(cleaned)]; ok {
		if val == nil {
			return storage.NullValue(targetType)
		}
		return parseValueToType(fmt.Sprintf("%v", val), targetType)
	}

	// 2. Evaluator via Pratt parser
	p := proc.NewParser(proc.NewLexer(expr))
	astExpr := p.ParseExpr()
	if astExpr != nil && len(p.Errors()) == 0 {
		resVal, err := proc.EvalRowExpr(astExpr, evalMap, nil)
		if err == nil {
			if resVal == nil {
				return storage.NullValue(targetType)
			}
			return parseValueToType(fmt.Sprintf("%v", resVal), targetType)
		}
	}

	// 3. Fallback literal parsing
	return parseLiteralValue(expr, targetType)
}

func cloneRecord(r storage.Record) storage.Record {
	if r == nil {
		return nil
	}
	cp := make(storage.Record, len(r))
	for k, v := range r {
		cp[k] = v
	}
	return cp
}

func parseMergeQuery(query string) (*parsedMerge, error) {
	upper := strings.ToUpper(query)

	// Strip MERGE [INTO]
	var rest string
	if strings.HasPrefix(upper, "MERGE INTO ") {
		rest = query[len("MERGE INTO "):]
	} else if strings.HasPrefix(upper, "MERGE ") {
		rest = query[len("MERGE "):]
	} else {
		return nil, fmt.Errorf("expected MERGE statement")
	}

	// Find top-level USING
	usingIdx := sqlutil.FindTopLevelKeyword(rest, "USING")
	if usingIdx < 0 {
		return nil, fmt.Errorf("missing USING clause in MERGE")
	}

	targetPart := strings.TrimSpace(rest[:usingIdx])
	afterUsing := strings.TrimSpace(rest[usingIdx+len("USING"):])

	// Parse target table and optional alias
	targetTable, targetAlias := parseTableAlias(targetPart)

	// Find top-level ON
	onIdx := sqlutil.FindTopLevelKeyword(afterUsing, "ON")
	if onIdx < 0 {
		return nil, fmt.Errorf("missing ON clause in MERGE")
	}

	sourcePart := strings.TrimSpace(afterUsing[:onIdx])
	afterOn := strings.TrimSpace(afterUsing[onIdx+len("ON"):])

	// Parse source table/subquery and optional alias/columns
	sourceRaw, sourceAlias, sourceCols := parseSourcePart(sourcePart)

	// Find top-level WHEN
	whenIdx := sqlutil.FindTopLevelKeyword(afterOn, "WHEN")
	if whenIdx < 0 {
		return nil, fmt.Errorf("missing WHEN clauses in MERGE")
	}

	onCondition := strings.TrimSpace(afterOn[:whenIdx])
	if onCondition == "" {
		return nil, fmt.Errorf("syntax error: empty or invalid expression in ON clause")
	}
	if err := ValidateWhereClause(onCondition); err != nil {
		return nil, fmt.Errorf("syntax error in ON clause: %w", err)
	}
	whenPart := strings.TrimSpace(afterOn[whenIdx:])

	// Parse WHEN clauses
	clauses, err := parseWhenClauses(whenPart)
	if err != nil {
		return nil, err
	}
	for _, cl := range clauses {
		if cl.andCond != "" {
			if err := ValidateWhereClause(cl.andCond); err != nil {
				return nil, fmt.Errorf("syntax error in WHEN AND condition: %w", err)
			}
		}
	}

	return &parsedMerge{
		targetTable: targetTable,
		targetAlias: targetAlias,
		sourceRaw:   sourceRaw,
		sourceAlias: sourceAlias,
		sourceCols:  sourceCols,
		onCondition: onCondition,
		clauses:     clauses,
	}, nil
}

func parseTableAlias(s string) (table, alias string) {
	s = strings.TrimSpace(s)
	// Strip hints like WITH (HOLDLOCK) or WITH(HOLDLOCK)
	if idx := sqlutil.FindTopLevelKeyword(s, "WITH"); idx != -1 {
		beforeWith := strings.TrimSpace(s[:idx])
		afterWith := strings.TrimSpace(s[idx+len("WITH"):])
		if openP := strings.Index(afterWith, "("); openP != -1 {
			if endParen := sqlutil.FindMatchingParen(afterWith, openP); endParen != -1 {
				rem := strings.TrimSpace(afterWith[endParen+1:])
				if rem != "" {
					s = beforeWith + " " + rem
				} else {
					s = beforeWith
				}
			}
		}
	}
	parts := strings.Fields(s)
	if len(parts) == 0 {
		return "", ""
	}
	table = cleanIdentifier(parts[0])
	if len(parts) == 2 {
		alias = cleanIdentifier(parts[1])
	} else if len(parts) >= 3 && strings.EqualFold(parts[1], "AS") {
		alias = cleanIdentifier(parts[2])
	}
	return table, alias
}

func parseSourcePart(s string) (sourceRaw, sourceAlias string, sourceCols []string) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "(") {
		// Parenthesized subquery or VALUES
		endIdx := sqlutil.FindMatchingParen(s, 0)
		if endIdx != -1 {
			sourceRaw = s[:endIdx+1]
			rem := strings.TrimSpace(s[endIdx+1:])
			// Check optional alias and col list
			if strings.HasPrefix(strings.ToUpper(rem), "AS") && (len(rem) == 2 || rem[2] == ' ' || rem[2] == '\t') {
				rem = strings.TrimSpace(rem[2:])
			}
			if parenIdx := strings.Index(rem, "("); parenIdx != -1 {
				sourceAlias = cleanIdentifier(strings.TrimSpace(rem[:parenIdx]))
				afterParen := rem[parenIdx:]
				if pEnd := sqlutil.FindMatchingParen(afterParen, 0); pEnd != -1 {
					colsStr := afterParen[1:pEnd]
					for _, c := range sqlutil.SplitTopLevel(colsStr, ',') {
						sourceCols = append(sourceCols, cleanIdentifier(c))
					}
				}
			} else {
				fields := strings.Fields(rem)
				if len(fields) > 0 {
					sourceAlias = cleanIdentifier(fields[0])
				}
			}
			return sourceRaw, sourceAlias, sourceCols
		}
	}

	table, alias := parseTableAlias(s)
	return table, alias, nil
}

func parseWhenClauses(s string) ([]mergeClause, error) {
	// Split by top-level "WHEN "
	indices := sqlutil.FindAllTopLevelKeyword(s, "WHEN")
	if len(indices) == 0 {
		return nil, fmt.Errorf("no WHEN clauses found")
	}

	var clauses []mergeClause
	for i := 0; i < len(indices); i++ {
		start := indices[i]
		end := len(s)
		if i+1 < len(indices) {
			end = indices[i+1]
		}
		chunk := strings.TrimSpace(s[start:end])
		cl, err := parseSingleWhenClause(chunk)
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, cl)
	}

	return clauses, nil
}

func parseSingleWhenClause(s string) (mergeClause, error) {
	var cl mergeClause
	upper := strings.ToUpper(s)
	if !strings.HasPrefix(upper, "WHEN ") {
		return cl, fmt.Errorf("expected WHEN clause, got: %s", s)
	}

	rem := strings.TrimSpace(s[len("WHEN "):])

	thenIdx := sqlutil.FindTopLevelKeyword(rem, "THEN")
	if thenIdx < 0 {
		return cl, fmt.Errorf("missing THEN in WHEN clause: %s", s)
	}

	conditionPart := strings.TrimSpace(rem[:thenIdx])
	actionPart := strings.TrimSpace(rem[thenIdx+len("THEN"):])
	upperCond := strings.ToUpper(conditionPart)
	upperAction := strings.ToUpper(actionPart)

	// Parse condition: MATCHED vs NOT MATCHED [BY TARGET | BY SOURCE]
	if strings.HasPrefix(upperCond, "NOT MATCHED BY SOURCE") {
		cl.clauseType = mergeNotMatchedSourceDelete
		andPart := strings.TrimSpace(conditionPart[len("NOT MATCHED BY SOURCE"):])
		if strings.HasPrefix(strings.ToUpper(andPart), "AND ") {
			cl.andCond = strings.TrimSpace(andPart[4:])
		}
	} else if strings.HasPrefix(upperCond, "NOT MATCHED") {
		cl.clauseType = mergeNotMatchedInsert
		restCond := strings.TrimSpace(conditionPart[len("NOT MATCHED"):])
		if strings.HasPrefix(strings.ToUpper(restCond), "BY TARGET") {
			restCond = strings.TrimSpace(restCond[len("BY TARGET"):])
		}
		if strings.HasPrefix(strings.ToUpper(restCond), "AND ") {
			cl.andCond = strings.TrimSpace(restCond[4:])
		}
	} else if strings.HasPrefix(upperCond, "MATCHED") {
		cl.clauseType = mergeMatchedUpdate
		restCond := strings.TrimSpace(conditionPart[len("MATCHED"):])
		if strings.HasPrefix(strings.ToUpper(restCond), "AND ") {
			cl.andCond = strings.TrimSpace(restCond[4:])
		}
	} else {
		return cl, fmt.Errorf("unrecognized WHEN condition: %s", conditionPart)
	}

	// Parse action
	if strings.HasPrefix(upperAction, "DELETE") {
		if cl.clauseType == mergeNotMatchedSourceDelete {
			// already set
		} else {
			cl.clauseType = mergeMatchedDelete
		}
	} else if strings.HasPrefix(upperAction, "UPDATE") {
		setIdx := sqlutil.FindTopLevelKeyword(actionPart, "SET")
		if setIdx < 0 {
			return cl, fmt.Errorf("missing SET in UPDATE action: %s", actionPart)
		}
		if cl.clauseType == mergeNotMatchedSourceDelete {
			cl.clauseType = mergeNotMatchedSourceUpdate
		} else {
			cl.clauseType = mergeMatchedUpdate
		}
		setStr := strings.TrimSpace(actionPart[setIdx+len("SET"):])
		pairs := parseSetPairs(setStr)
		cl.setPairs = pairs
	} else if strings.HasPrefix(upperAction, "INSERT") {
		cl.clauseType = mergeNotMatchedInsert
		valIdx := sqlutil.FindTopLevelKeyword(actionPart, "VALUES")
		if valIdx == -1 {
			return cl, fmt.Errorf("invalid INSERT clause in MERGE: %s", actionPart)
		}
		insPart := strings.TrimSpace(actionPart[len("INSERT"):valIdx])
		if inner, ok := sqlutil.StripParentheses(insPart); ok {
			for _, c := range strings.Split(inner, ",") {
				cl.insertCols = append(cl.insertCols, cleanIdentifier(c))
			}
		}
		afterValues := strings.TrimSpace(actionPart[valIdx+len("VALUES"):])
		if inner, ok := sqlutil.StripParentheses(afterValues); ok {
			vals := splitValues(inner)
			for _, v := range vals {
				cl.insertVals = append(cl.insertVals, strings.TrimSpace(v))
			}
		} else {
			return cl, fmt.Errorf("invalid INSERT clause in MERGE: %s", actionPart)
		}
	} else {
		return cl, fmt.Errorf("unsupported MERGE action: %s", actionPart)
	}

	return cl, nil
}

func parseSetPairs(s string) []mergeSetPair {
	pairs := sqlutil.SplitSetClauses(s)
	res := make([]mergeSetPair, 0, len(pairs))
	for _, p := range pairs {
		res = append(res, mergeSetPair{
			column: p.Column,
			expr:    p.Value,
		})
	}
	return res
}

func stripQualifier(col string) string {
	col = cleanIdentifier(col)
	if idx := strings.LastIndex(col, "."); idx >= 0 {
		return col[idx+1:]
	}
	return col
}

func extractMergePKEquality(onCondition, targetTable, targetAlias, pkColName string) (sourceExpr string, ok bool) {
	if onCondition == "" || pkColName == "" {
		return "", false
	}
	p := proc.NewParser(proc.NewLexer(onCondition))
	expr := p.ParseExpr()
	if expr == nil || len(p.Errors()) > 0 {
		return "", false
	}
	return inspectPKEquality(expr, targetTable, targetAlias, pkColName)
}

func inspectPKEquality(expr proc.Expr, targetTable, targetAlias, pkColName string) (string, bool) {
	bin, ok := expr.(*proc.BinaryExpr)
	if !ok {
		return "", false
	}
	if bin.Op == proc.TokenEq {
		leftStr := strings.TrimSpace(bin.Left.String())
		rightStr := strings.TrimSpace(bin.Right.String())

		if isTargetPKRef(leftStr, targetTable, targetAlias, pkColName) {
			return rightStr, true
		}
		if isTargetPKRef(rightStr, targetTable, targetAlias, pkColName) {
			return leftStr, true
		}
	}
	if bin.Op == proc.TokenAnd {
		if src, found := inspectPKEquality(bin.Left, targetTable, targetAlias, pkColName); found {
			return src, true
		}
		if src, found := inspectPKEquality(bin.Right, targetTable, targetAlias, pkColName); found {
			return src, true
		}
	}
	return "", false
}

func isTargetPKRef(exprStr, targetTable, targetAlias, pkColName string) bool {
	clean := cleanIdentifier(exprStr)
	if strings.EqualFold(clean, pkColName) {
		return true
	}
	parts := strings.Split(clean, ".")
	if len(parts) == 2 {
		tbl := parts[0]
		col := parts[1]
		if strings.EqualFold(col, pkColName) {
			if strings.EqualFold(tbl, targetTable) || (targetAlias != "" && strings.EqualFold(tbl, targetAlias)) {
				return true
			}
		}
	}
	return false
}
