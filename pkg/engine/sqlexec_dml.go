package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func scanMaxIdentity(tx storage.Transaction, tableName, colName string) (int64, bool) {
	var maxID int64
	hasRows := false
	cur, err := tx.Scan(tableName)
	if err != nil {
		log.Printf("[WARN] identity scan open failed on %s: %v", tableName, err)
		return 0, false
	}
	defer func() { _ = cur.Close() }()
	for cur.Next() {
		r, recErr := cur.Record()
		if recErr != nil {
			log.Printf("[WARN] identity scan record error on %s: %v", tableName, recErr)
			continue
		}
		if v, ok := r.Get(colName); ok && v.Type == storage.TypeInt && !v.IsNull {
			if !hasRows || v.IVal > maxID {
				maxID = v.IVal
			}
			hasRows = true
		}
	}
	if scanErr := cur.Err(); scanErr != nil {
		log.Printf("[WARN] identity scan cursor error on %s: %v", tableName, scanErr)
	}
	return maxID, hasRows
}

func (s *Coordinator) fireVolcanoTriggers(tx storage.Transaction, cs *ClientSession, tableName, event string, insertedRecs, deletedRecs []storage.Record) error {
	if s.executor == nil || !s.executor.HasTriggers(tableName, event) {
		return nil
	}
	var sess storage.Session
	if cs != nil {
		sess = cs.Session
	}
	return s.executor.FireRecordTriggers(context.Background(), tx, sess, tableName, event, insertedRecs, deletedRecs)
}

const stmtAtomicSavepoint = "__lionsql_stmt_atomic_sp"

func (s *Coordinator) beginStmtSavepoint(cs *ClientSession) bool {
	if cs == nil || cs.Tx() == nil {
		return false
	}
	return cs.Tx().Savepoint(stmtAtomicSavepoint) == nil
}

func (s *Coordinator) rollbackStmtSavepoint(cs *ClientSession, active bool) {
	if !active || cs == nil || cs.Tx() == nil {
		return
	}
	_ = cs.Tx().RollbackTo(stmtAtomicSavepoint)
	_ = cs.Tx().ReleaseSavepoint(stmtAtomicSavepoint)
}

func (s *Coordinator) releaseStmtSavepoint(cs *ClientSession, active bool) {
	if !active || cs == nil || cs.Tx() == nil {
		return
	}
	_ = cs.Tx().ReleaseSavepoint(stmtAtomicSavepoint)
}

func isRuntimeDMLError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, storage.ErrKeyExists) ||
		errors.Is(err, storage.ErrUniqueViolation) ||
		errors.Is(err, storage.ErrForeignKeyViolation) ||
		errors.Is(err, storage.ErrNotNullViolation) ||
		errors.Is(err, storage.ErrCheckViolation) ||
		errors.Is(err, storage.ErrSerializationFailure) ||
		errors.Is(err, storage.ErrReadOnlyTransaction) ||
		errors.Is(err, storage.ErrReadOnlyReplica) ||
		errors.Is(err, storage.ErrRowTooLarge) ||
		errors.Is(err, storage.ErrInlineRowTooLarge) ||
		errors.Is(err, storage.ErrTableFull) ||
		errors.Is(err, storage.ErrInvalidJSON) ||
		errors.Is(err, storage.ErrInvalidDataType) ||
		errors.Is(err, storage.ErrInvalidDecimal) ||
		errors.Is(err, storage.ErrDivisionByZero) ||
		errors.Is(err, storage.ErrTxClosed) ||
		errors.Is(err, storage.ErrEngineTainted) ||
		errors.Is(err, storage.ErrIndexKeyTooLarge) ||
		errors.Is(err, storage.ErrTriggerError) ||
		errors.Is(err, storage.ErrQueryCanceled) ||
		errors.Is(err, storage.ErrSemanticError) ||
		(errors.Is(err, storage.ErrObjectNotFound) && !errors.Is(err, storage.ErrTableNotFound)) ||
		errors.Is(err, storage.ErrDateTimeOutOfRange) ||
		storage.IsWriteConflict(err)
}

type onConflictAction int

const (
	conflictActionNone onConflictAction = iota
	conflictActionDoNothing
	conflictActionDoUpdate
)

type onConflictAssignment struct {
	column string
	expr   string
}

type onConflictClause struct {
	action      onConflictAction
	targetCols  []string
	assignments []onConflictAssignment
	whereCond   string
}


func parseOnConflict(s string) (*onConflictClause, error) {
	s = strings.TrimSpace(s)
	rest, ok := sqlutil.TrimPrefixKeyword(s, "ON CONFLICT")
	if !ok {
		return nil, nil
	}

	var targetCols []string

	if strings.HasPrefix(rest, "(") {
		closeIdx := sqlutil.FindMatchingParen(rest, 0)
		if closeIdx == -1 {
			return nil, fmt.Errorf("malformed ON CONFLICT target columns: missing closing parenthesis")
		}
		innerCols := rest[1:closeIdx]
		for _, c := range sqlutil.SplitTopLevel(innerCols, ',') {
			cleaned := cleanIdentifier(c)
			if cleaned != "" {
				targetCols = append(targetCols, cleaned)
			}
		}
		rest = strings.TrimSpace(rest[closeIdx+1:])
	} else if afterConstraint, hasConstraint := sqlutil.TrimPrefixKeyword(rest, "ON CONSTRAINT"); hasConstraint {
		rest = afterConstraint
		spIdx := strings.IndexAny(rest, " \t\r\n")
		if spIdx != -1 {
			rest = strings.TrimSpace(rest[spIdx:])
		} else {
			rest = ""
		}
	}

	afterDo, hasDo := sqlutil.TrimPrefixKeyword(rest, "DO")
	if !hasDo {
		return nil, fmt.Errorf("expected DO after ON CONFLICT, got %q", rest)
	}

	if _, isNothing := sqlutil.TrimPrefixKeyword(afterDo, "NOTHING"); isNothing {
		return &onConflictClause{
			action:     conflictActionDoNothing,
			targetCols: targetCols,
		}, nil
	}

	afterUpdate, ok := sqlutil.TrimPrefixKeyword(afterDo, "UPDATE")
	if !ok {
		return nil, fmt.Errorf("expected NOTHING or UPDATE after DO, got %q", afterDo)
	}

	setBody, ok := sqlutil.TrimPrefixKeyword(afterUpdate, "SET")
	if !ok {
		return nil, fmt.Errorf("expected SET after DO UPDATE, got %q", afterUpdate)
	}
	whereCond := ""

	whereIdx := sqlutil.FindTopLevelKeyword(setBody, "WHERE")
	if whereIdx != -1 {
		whereCond = strings.TrimSpace(setBody[whereIdx+5:])
		setBody = strings.TrimSpace(setBody[:whereIdx])
		if whereCond == "" {
			return nil, fmt.Errorf("syntax error: empty or invalid expression in WHERE clause of ON CONFLICT DO UPDATE")
		}
		if err := ValidateWhereClause(whereCond); err != nil {
			return nil, err
		}
	}

	assignmentParts := splitAssignments(setBody)
	var assignments []onConflictAssignment
	for _, part := range assignmentParts {
		eqIdx := sqlutil.FindTopLevelChar(part, '=')
		if eqIdx == -1 {
			return nil, fmt.Errorf("invalid assignment in DO UPDATE SET: %q", part)
		}
		col := cleanIdentifier(part[:eqIdx])
		expr := strings.TrimSpace(part[eqIdx+1:])
		assignments = append(assignments, onConflictAssignment{
			column: col,
			expr:   expr,
		})
	}

	return &onConflictClause{
		action:      conflictActionDoUpdate,
		targetCols:  targetCols,
		assignments: assignments,
		whereCond:   whereCond,
	}, nil
}

func splitAssignments(s string) []string {
	var parts []string
	var cur strings.Builder
	inString := false
	var quoteChar byte
	depth := 0

	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			cur.WriteByte(c)
			if c == quoteChar {
				if i+1 < len(s) && s[i+1] == quoteChar {
					i++
					cur.WriteByte(s[i])
					continue
				}
				inString = false
			}
			continue
		}
		if c == '\'' || c == '"' {
			inString = true
			quoteChar = c
			cur.WriteByte(c)
			continue
		}
		if c == '(' {
			depth++
			cur.WriteByte(c)
			continue
		}
		if c == ')' {
			if depth > 0 {
				depth--
			}
			cur.WriteByte(c)
			continue
		}
		if c == ',' && depth == 0 {
			if str := strings.TrimSpace(cur.String()); str != "" {
				parts = append(parts, str)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if str := strings.TrimSpace(cur.String()); str != "" {
		parts = append(parts, str)
	}
	return parts
}

func (s *Coordinator) routeOutputRowDirect(tx storage.Transaction, outInfo outputClauseInfo, oldRec, newRec storage.Record, schema *storage.TableSchema, cs *ClientSession, outputRows *[]map[string]any, outputVals *[][]any) error {
	if len(outInfo.Projs) == 0 {
		return nil
	}
	if outInfo.IntoTable != "" {
		targetTable := outInfo.IntoTable
		if cs != nil && cs.TableVars != nil {
			if phys, ok := cs.TableVars[strings.ToLower(targetTable)]; ok {
				targetTable = phys
			} else if phys, ok := cs.TableVars["@"+strings.ToLower(targetTable)]; ok {
				targetTable = phys
			}
		}
		targetSchema, err := s.engine.GetTable(targetTable)
		if err != nil || targetSchema == nil {
			return fmt.Errorf("target table %q in OUTPUT INTO not found: %w", outInfo.IntoTable, err)
		}

		posVals, _ := evaluateOutputRecordPositional(outInfo.Projs, oldRec, newRec, schema)
		targetRec := make(storage.Record)
		if len(outInfo.IntoCols) > 0 {
			for i, colName := range outInfo.IntoCols {
				if i < len(posVals) {
					targetRec[colName] = posVals[i]
				}
			}
		} else {
			var targetCols []storage.Column
			for _, c := range targetSchema.Columns {
				if !c.Hidden {
					targetCols = append(targetCols, c)
				}
			}
			for i, col := range targetCols {
				if i < len(posVals) {
					targetRec[col.Name] = posVals[i]
				}
			}
		}

		for _, col := range targetSchema.Columns {
			if val, exists := targetRec.Get(col.Name); exists {
				if !val.IsNull && val.Type != col.Type {
					targetRec[col.Name] = proc.ParseLiteralDefault(val.String(), col.Type)
				}
			} else {
				if col.Default != "" {
					targetRec[col.Name] = proc.ParseLiteralDefault(col.Default, col.Type)
				} else if col.Identity {
					seed := col.GetIdentitySeed()
					step := col.GetIdentityIncrement()
					nextID := s.AllocTableIdentityWithStep(targetTable, 1, seed, step, func() (int64, bool) {
						return scanMaxIdentity(tx, targetTable, col.Name)
					})
					targetRec[col.Name] = storage.IntValue(nextID)
					if cs != nil {
						cs.SetIdentity(nextID, nextID)
					}
					s.SetTableLastIdentity(targetTable, nextID)
					s.RecordLastIdentity(nextID, nextID)
				}
			}
		}
		return tx.Insert(targetTable, targetRec)
	}

	appendOutputRow(outInfo.Projs, oldRec, newRec, schema, outputRows, outputVals)
	return nil
}

func (s *Coordinator) execInsert(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")

	// Canonical DML Gatekeeper AST Validation (Phase 8: DML Contract Consolidation)
	if err := s.ValidateDMLStatementAST(cleaned, cs); err != nil {
		return nil, err
	}

	// RBAC Permission Check
	dml, parseErr := ParseDMLCommand(cleaned)
	if dml != nil {
		if resolved, synErr := s.resolveSynonymTarget(cs, dml.Table); synErr != nil {
			return nil, synErr
		} else {
			dml.Table = resolved
		}
		dml.Table = s.resolveStorageTableName(cs, dml.Table)
		if err := s.ValidateDMLTableTarget(dml.Table); err != nil {
			return nil, err
		}
		if err := s.checkTableAccess(cs, cleanIdentifier(dml.Table), auth.PrivInsert); err != nil {
			return nil, err
		}
		if tblSch, err := s.getTable(cs, cleanIdentifier(dml.Table)); err == nil && tblSch != nil {
			identityInsertAllowed := false
			if cs != nil {
				cs.Mu.Lock()
				if cur, ok := cs.Vars["identity_insert_table"].(string); ok {
					if strings.EqualFold(cur, cleanIdentifier(dml.Table)) {
						identityInsertAllowed = true
					}
				}
				if cs.IsPostgres() {
					identityInsertAllowed = true
				}
				cs.Mu.Unlock()
			}

			if dml.Columns != "" {
				colNames := sqlutil.SplitTopLevel(dml.Columns, ',')
				targetColsSet := make(map[string]bool)
				for _, c := range colNames {
					cName := cleanIdentifier(c)
					if _, _, ok := tblSch.FindColumn(cName); !ok {
						return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q of relation %q does not exist", cName, tblSch.Name)
					}
					targetColsSet[strings.ToLower(cName)] = true
				}
				for _, col := range tblSch.Columns {
					if !col.Nullable && col.Default == "" && !col.Identity && !col.IsRowVersion && !col.Hidden && !col.HasComputedExpr() {
						if !targetColsSet[strings.ToLower(col.Name)] {
							return nil, storage.ClassErrorf(storage.ErrNotNullViolation, "null value in column %q violates not-null constraint", col.Name)
						}
					}
				}
			}

			if dml.Output != "" {
				if err := ValidateOutputClause(dml.Output, tblSch); err != nil {
					return nil, err
				}
			}
			if dml.Values != "" && !sqlutil.HasAnyPrefixKeyword(dml.Values, "EXEC", "EXECUTE") {
				if err := ValidateInsertArity(tblSch, dml.Columns, dml.Values, identityInsertAllowed); err != nil {
					return nil, err
				}
				rawVals := dml.Values
				if conflictIdx := sqlutil.FindTopLevelKeyword(rawVals, "ON CONFLICT"); conflictIdx != -1 {
					rawVals = strings.TrimSpace(rawVals[:conflictIdx])
				}
				if dupIdx := sqlutil.FindTopLevelKeyword(rawVals, "ON DUPLICATE"); dupIdx != -1 {
					rawVals = strings.TrimSpace(rawVals[:dupIdx])
				}
				tupleStrings := sqlutil.ExtractTopLevelTuples(rawVals)
				for _, tupleStr := range tupleStrings {
					for _, v := range splitValues(tupleStr) {
						if err := ValidateInsertValueExpr(v); err != nil {
							return nil, err
						}
					}
				}
			}
		}
	}

	isUpsert := dml != nil && dml.Upsert

	// Branch: INSERT INTO ... SELECT
	if dml != nil && dml.Select != "" {
		return s.execInsertSelect(dml.Table, dml.Columns, dml.Output, dml.Select, start, cs)
	}

	// Primary Fast-Path: Unified VDBE Virtual Machine execution (bypass if OUTPUT/RETURNING clause, ON CONFLICT/UPSERT, or DEFAULT VALUES present)
	hasOutput := (dml != nil && dml.Output != "") || sqlutil.ContainsKeyword(cleaned, "OUTPUT", false) || sqlutil.ContainsKeyword(cleaned, "RETURNING", false)
	hasConflict := sqlutil.ContainsKeyword(cleaned, "ON CONFLICT", false) || isUpsert
	isDefaultValues := dml != nil && strings.EqualFold(strings.TrimSpace(dml.Values), "DEFAULT VALUES")
	hasSubquery := sqlutil.ContainsKeyword(cleaned, "SELECT", true) || sqlutil.ContainsKeyword(cleaned, "EXISTS", true)
	if s.activeLogicalDB(cs) == "" && !hasOutput && !hasConflict && !isDefaultValues && !hasSubquery && !s.hasBeforePGTrigger(cleanIdentifier(dml.Table), "INSERT") {
		if res, err := s.execVBDEDML("INSERT", cleaned, start, cs); err == nil {
			return res, nil
		} else if isRuntimeDMLError(err) || errors.Is(err, storage.ErrIdentityInsert) || (dml != nil && sqlutil.HasAnyPrefixKeyword(dml.Values, "EXEC", "EXECUTE")) {
			return nil, err
		}
	}

	if parseErr != nil || dml == nil {
		return nil, fmt.Errorf("invalid INSERT INTO syntax")
	}

	tableName := cleanIdentifier(dml.Table)
	rawCols := dml.Columns
	rawOutput := dml.Output
	rawValues := dml.Values

	var onConflict *onConflictClause
	valuesPart := rawValues
	if conflictIdx := sqlutil.FindTopLevelKeyword(rawValues, "ON CONFLICT"); conflictIdx != -1 {
		conflictStr := strings.TrimSpace(rawValues[conflictIdx:])
		valuesPart = strings.TrimSpace(rawValues[:conflictIdx])
		clause, err := parseOnConflict(conflictStr)
		if err != nil {
			return nil, err
		}
		onConflict = clause
	} else if isUpsert {
		onConflict = &onConflictClause{
			action: conflictActionDoUpdate,
		}
	}

	schema, err := s.engine.GetTable(tableName)
	if err != nil {
		return nil, fmt.Errorf("table %q not found: %w", tableName, err)
	}

	var identityCol *storage.Column
	for i := range schema.Columns {
		if schema.Columns[i].Identity {
			identityCol = &schema.Columns[i]
			break
		}
	}

	identityInsertAllowed := false
	if cs != nil {
		cs.Mu.Lock()
		if cur, ok := cs.Vars["identity_insert_table"].(string); ok {
			if strings.EqualFold(cur, tableName) {
				identityInsertAllowed = true
			}
		}
		if cs.IsPostgres() {
			identityInsertAllowed = true
		}
		cs.Mu.Unlock()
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

	hasIdentityInTarget := false
	identityColIdx := -1
	if identityCol != nil {
		for idx, c := range targetCols {
			if strings.EqualFold(c, identityCol.Name) {
				hasIdentityInTarget = true
				identityColIdx = idx
				break
			}
		}
	}

	var tupleStrings []string
	if strings.EqualFold(strings.TrimSpace(valuesPart), "DEFAULT VALUES") {
		tupleStrings = []string{""}
		targetCols = nil
		hasIdentityInTarget = false
	} else {
		tupleStrings = sqlutil.ExtractTopLevelTuples(valuesPart)
		if len(tupleStrings) == 0 {
			return nil, fmt.Errorf("no values supplied in INSERT statement")
		}
	}

	if hasIdentityInTarget && identityColIdx >= 0 {
		hasExplicitIdentityValue := false
		for _, tupleStr := range tupleStrings {
			vals := splitValues(tupleStr)
			if identityColIdx < len(vals) {
				vStr := strings.TrimSpace(vals[identityColIdx])
				if vStr != "" && !strings.EqualFold(vStr, "DEFAULT") {
					hasExplicitIdentityValue = true
					break
				}
			}
		}
		if hasExplicitIdentityValue {
			if !identityInsertAllowed {
				return nil, storage.ClassErrorf(storage.ErrIdentityInsert, "Cannot insert explicit value for identity column in table %q when IDENTITY_INSERT is set to OFF", tableName)
			}
		} else {
			// All tuples specified DEFAULT for identity column: let engine auto-generate identity
			hasIdentityInTarget = false
		}
	}

	var tx storage.Transaction
	var isEphemeral bool
	var hasStmtSP bool
	stmtCommitted := false
	if cs != nil && cs.Tx() != nil {
		tx = wrapSessionTx(cs, cs.Tx())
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

		t, err := session.BeginTx(cs.TxOptions())
		if err != nil {
			return nil, err
		}
		tx = wrapSessionTx(cs, t)
		isEphemeral = true
		defer func() { _ = tx.Rollback() }()
	}

	var nextAllocID int64 = 0
	if identityCol != nil && !hasIdentityInTarget && len(tupleStrings) > 0 {
		count := int64(len(tupleStrings))
		seed := identityCol.GetIdentitySeed()
		step := identityCol.GetIdentityIncrement()
		nextAllocID = s.AllocTableIdentityWithStep(schema.Name, count, seed, step, func() (int64, bool) {
			return scanMaxIdentity(tx, tableName, identityCol.Name)
		})
	}

	var outInfo outputClauseInfo
	if rawOutput != "" {
		outInfo = parseOutputClauseInfo(rawOutput)
	}
	outputProjs := outInfo.Projs
	var outputRows []map[string]any
	var outputVals [][]any
	var outputCols []string
	if len(outputProjs) > 0 && outInfo.IntoTable == "" {
		_, outputCols = evaluateOutputRow(outputProjs, nil, nil, schema)
	}

	hasInsTriggers := s.executor != nil && s.executor.HasTriggers(tableName, "INSERT")
	hasUpdTriggers := s.executor != nil && s.executor.HasTriggers(tableName, "UPDATE")
	var trigInsertedRecs []storage.Record
	var trigUpdInserted []storage.Record
	var trigUpdDeleted []storage.Record

	canBatchInsert := onConflict == nil && !hasInsTriggers && len(outputProjs) == 0 && len(tupleStrings) > 1
	var batchRecords []storage.Record
	if canBatchInsert {
		batchRecords = make([]storage.Record, 0, len(tupleStrings))
	}

	insertedCount := int64(0)
	evalVal := func(sVal string, targetType storage.DataType) (storage.Value, error) {
		return s.evalDMLValueExpr(sVal, targetType, cs)
	}
	for _, tupleStr := range tupleStrings {
		var vals []string
		if len(targetCols) > 0 {
			vals = splitValues(tupleStr)
			if len(vals) != len(targetCols) {
				if isEphemeral {
					_ = tx.Rollback()
				}
				return nil, storage.ClassErrorf(storage.ErrSemanticError, "column count mismatch: expected %d values, got %d in tuple (%s)", len(targetCols), len(vals), tupleStr)
			}
		}

		rec := make(storage.Record)
		for i, colName := range targetCols {
			colSchema, _, found := schema.FindColumn(colName)
			valStr := strings.TrimSpace(vals[i])

			if !found {
				if strings.EqualFold(valStr, "DEFAULT") {
					rec[colName] = storage.NullValue(storage.TypeVarChar)
				} else {
					v, err := evalVal(valStr, storage.TypeVarChar)
					if err != nil {
						if isEphemeral {
							_ = tx.Rollback()
						}
						return nil, err
					}
					rec[colName] = v
				}
			} else {
				canonicalName := colSchema.Name
				if strings.EqualFold(valStr, "DEFAULT") {
					if colSchema.Default != "" {
						v, err := evalVal(colSchema.Default, colSchema.Type)
						if err != nil {
							if isEphemeral {
								_ = tx.Rollback()
							}
							return nil, err
						}
						rec[canonicalName] = v
					} else {
						rec[canonicalName] = storage.NullValue(colSchema.Type)
					}
				} else {
					v, err := evalVal(valStr, colSchema.Type)
					if err != nil {
						if isEphemeral {
							_ = tx.Rollback()
						}
						return nil, err
					}
					rec[canonicalName] = v
				}
			}
		}

		// Apply column default values for columns not provided in targetCols
		for _, col := range schema.Columns {
			if _, exists := rec[col.Name]; !exists {
				if col.Default != "" {
					if v, err := evalVal(col.Default, col.Type); err == nil && !v.IsNull {
						rec[col.Name] = v
					} else {
						rec[col.Name] = parseLiteralValue(col.Default, col.Type)
					}
				} else if !col.Nullable && !col.Identity && !col.Hidden && !col.IsRowVersion && !col.HasComputedExpr() {
					if isEphemeral {
						_ = tx.Rollback()
					}
					return nil, fmt.Errorf("null value in column %q of relation %q violates not-null constraint (%w)", col.Name, tableName, storage.ErrNotNullViolation)
				}
			}
		}

		if identityCol != nil {
			if !hasIdentityInTarget {
				curID := nextAllocID
				step := identityCol.GetIdentityIncrement()
				nextAllocID += step
				rec[identityCol.Name] = storage.IntValue(curID)
				if cs != nil {
					cs.SetIdentity(curID, curID)
				}
				s.SetTableLastIdentity(schema.Name, curID)
				s.RecordLastIdentity(curID, curID)
				seqName := fmt.Sprintf("%s_%s_seq", strings.ToLower(schema.Name), strings.ToLower(identityCol.Name))
				if s.catalog != nil {
					if seq, err := s.catalog.GetSequence(seqName); err == nil && seq != nil {
						_, _ = seq.SetVal(curID, true)
						if cs != nil {
							cs.SetLastSequenceVal(seqName, curID)
						}
					}
				}
			} else {
				if v, ok := rec[identityCol.Name]; ok && v.Type == storage.TypeInt && !v.IsNull {
					if cs != nil {
						cs.SetIdentity(v.IVal, v.IVal)
					}
					s.SetTableLastIdentity(schema.Name, v.IVal)
					s.RecordLastIdentity(v.IVal, v.IVal)
					seqName := fmt.Sprintf("%s_%s_seq", strings.ToLower(schema.Name), strings.ToLower(identityCol.Name))
					if s.catalog != nil {
						if seq, err := s.catalog.GetSequence(seqName); err == nil && seq != nil {
							_, _ = seq.SetVal(v.IVal, true)
							if cs != nil {
								cs.SetLastSequenceVal(seqName, v.IVal)
							}
						}
					}
				}
			}
		}

		if canBatchInsert {
			s.applyBeforePGTriggers(tableName, "INSERT", schema, rec, nil)
		if err := proc.ValidateRecordChecks(schema, rec); err != nil {
				if isEphemeral {
					_ = tx.Rollback()
				}
				return nil, fmt.Errorf("check constraint violation on %q: %w", tableName, err)
			}
			batchRecords = append(batchRecords, rec)
			continue
		}

		if onConflict != nil {
			var conflictCols []string
			if len(onConflict.targetCols) > 0 {
				for _, tc := range onConflict.targetCols {
					if colDef, _, found := schema.FindColumn(tc); found && colDef != nil {
						conflictCols = append(conflictCols, colDef.Name)
					} else {
						conflictCols = append(conflictCols, tc)
					}
				}
			} else if schema.IsCompositePK() {
				for _, c := range schema.Columns {
					if c.PrimaryKey {
						conflictCols = append(conflictCols, c.Name)
					}
				}
			} else if pkCol, err := schema.PrimaryKeyColumn(); err == nil && pkCol != nil {
				conflictCols = []string{pkCol.Name}
			}

			var existingRec storage.Record
			var existingPk storage.Value
			pkCol, _ := schema.PrimaryKeyColumn()

			if schema.IsCompositePK() {
				if pkVal, ok := schema.ResolveRecordPK(rec); ok {
					if ex, err := tx.Get(tableName, pkVal); err == nil && ex != nil {
						existingRec = ex
						existingPk = pkVal
					}
				}
			} else if len(conflictCols) == 1 && pkCol != nil && strings.EqualFold(conflictCols[0], pkCol.Name) {
				if targetVal, ok := rec.Get(pkCol.Name); ok {
					if ex, err := tx.Get(tableName, targetVal); err == nil && ex != nil {
						existingRec = ex
						existingPk = targetVal
					}
				}
			}

			if existingRec == nil && len(conflictCols) > 0 {
				var matchingIdx *storage.IndexSchema
				for _, idx := range schema.Indexes {
					if len(idx.Columns) == len(conflictCols) {
						allMatch := true
						for ci, colName := range conflictCols {
							if !strings.EqualFold(idx.Columns[ci], colName) {
								allMatch = false
								break
							}
						}
						if allMatch {
							matchingIdx = &idx
							break
						}
					}
				}

				if matchingIdx != nil && len(conflictCols) == 1 {
					colName := conflictCols[0]
					if targetVal, ok := rec.Get(colName); ok {
						if cur, err := tx.IndexScan(tableName, matchingIdx.Name, &targetVal, &targetVal); err == nil {
							for cur.Next() {
								if r, err := cur.Record(); err == nil {
									existingRec = r
									if pkVal, ok := schema.ResolveRecordPK(r); ok {
										existingPk = pkVal
									} else if pkCol != nil {
										existingPk, _ = r.Get(pkCol.Name)
									}
									break
								}
							}
							curErr := cur.Err()
							_ = cur.Close()
							if curErr != nil {
								if isEphemeral {
									_ = tx.Rollback()
								}
								return nil, curErr
							}
						}
					}
				}

				if existingRec == nil {
					if cur, err := tx.Scan(tableName); err == nil {
						for cur.Next() {
							r, err := cur.Record()
							if err != nil {
								continue
							}
							matched := true
							for _, cc := range conflictCols {
								rv, ok1 := r.Get(cc)
								iv, ok2 := rec.Get(cc)
								if !ok1 || !ok2 || rv.Compare(iv) != 0 {
									matched = false
									break
								}
							}
							if matched {
								existingRec = r
								if pkVal, ok := schema.ResolveRecordPK(r); ok {
									existingPk = pkVal
								} else if pkCol != nil {
									existingPk, _ = r.Get(pkCol.Name)
								}
								break
							}
						}
						curErr := cur.Err()
						_ = cur.Close()
						if curErr != nil {
							if isEphemeral {
								_ = tx.Rollback()
							}
							return nil, curErr
						}
					}
				}
			}

			if existingRec != nil {
				if onConflict.action == conflictActionDoNothing {
					continue
				} else if onConflict.action == conflictActionDoUpdate {
					evalMap := make(map[string]any)
					for k, v := range existingRec {
						val := formatStorageValue(v)
						evalMap[k] = val
						evalMap[strings.ToLower(k)] = val
						evalMap[tableName+"."+k] = val
						evalMap[strings.ToLower(tableName)+"."+strings.ToLower(k)] = val
					}
					for k, v := range rec {
						val := formatStorageValue(v)
						evalMap["EXCLUDED."+k] = val
						evalMap["excluded."+strings.ToLower(k)] = val
						evalMap["EXCLUDED."+strings.ToLower(k)] = val
						evalMap["excluded."+k] = val
					}

					if onConflict.whereCond != "" {
						if !evaluateWhereConditionMap(evalMap, onConflict.whereCond) {
							continue
						}
					}

					updatedRec := existingRec.Clone()
					assignments := onConflict.assignments
					if len(assignments) == 0 {
						// CockroachDB / LionSQL UPSERT default: update all non-PK columns
						for _, c := range schema.Columns {
							if c.PrimaryKey {
								continue
							}
							if newVal, ok := rec.Get(c.Name); ok {
								updatedRec.Set(c.Name, newVal)
							}
						}
					} else {
						for _, assign := range assignments {
							colSchema, _, found := schema.FindColumn(assign.column)
							if !found {
								if isEphemeral {
									_ = tx.Rollback()
								}
								return nil, fmt.Errorf("column %q not found in table %q", assign.column, tableName)
							}
							val := evalMergeExpr(assign.expr, evalMap, colSchema.Type)
							updatedRec[colSchema.Name] = val
						}
					}

					if err := proc.ValidateRecordChecks(schema, updatedRec); err != nil {
						if isEphemeral {
							_ = tx.Rollback()
						}
						return nil, fmt.Errorf("check constraint violation on %q: %w", tableName, err)
					}
					if err := tx.Update(tableName, existingPk, updatedRec); err != nil {
						if isEphemeral {
							_ = tx.Rollback()
						}
						return nil, fmt.Errorf("update row error in ON CONFLICT: %w", err)
					}
					if hasUpdTriggers {
						trigUpdInserted = append(trigUpdInserted, updatedRec.Clone())
						trigUpdDeleted = append(trigUpdDeleted, existingRec.Clone())
					}
					if err := s.routeOutputRowDirect(tx, outInfo, existingRec, updatedRec, schema, cs, &outputRows, &outputVals); err != nil {
						if isEphemeral {
							_ = tx.Rollback()
						}
						return nil, err
					}
					insertedCount++
					continue
				}
			}
		}

		s.applyBeforePGTriggers(tableName, "INSERT", schema, rec, nil)
		if err := proc.ValidateRecordChecks(schema, rec); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, fmt.Errorf("check constraint violation on %q: %w", tableName, err)
		}
		if err := tx.Insert(tableName, rec); err != nil {
			if onConflict != nil && onConflict.action == conflictActionDoNothing {
				errLower := strings.ToLower(err.Error())
				if errors.Is(err, storage.ErrKeyExists) || strings.Contains(errLower, "already exists") || strings.Contains(errLower, "unique") {
					continue
				}
			}
			if isEphemeral {
				_ = tx.Rollback()
			}
			if errors.Is(err, storage.ErrKeyExists) || errors.Is(err, storage.ErrUniqueViolation) {
				return nil, fmt.Errorf("duplicate key value violates unique constraint on %q: %w", tableName, err)
			}
			return nil, fmt.Errorf("insert row error: %w", err)
		}
		if hasInsTriggers {
			trigInsertedRecs = append(trigInsertedRecs, rec.Clone())
		}

		if err := s.routeOutputRowDirect(tx, outInfo, nil, rec, schema, cs, &outputRows, &outputVals); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
		insertedCount++
	}

	if canBatchInsert && len(batchRecords) > 0 {
		if err := tx.BatchInsert(tableName, batchRecords); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			if errors.Is(err, storage.ErrKeyExists) || errors.Is(err, storage.ErrUniqueViolation) {
				return nil, fmt.Errorf("duplicate key value violates unique constraint on %q: %w", tableName, err)
			}
			return nil, fmt.Errorf("insert row error: %w", err)
		}
		insertedCount = int64(len(batchRecords))
	}

	if hasInsTriggers && len(trigInsertedRecs) > 0 {
		if err := s.fireVolcanoTriggers(tx, cs, tableName, "INSERT", trigInsertedRecs, nil); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
	}
	if hasUpdTriggers && len(trigUpdInserted) > 0 {
		if err := s.fireVolcanoTriggers(tx, cs, tableName, "UPDATE", trigUpdInserted, trigUpdDeleted); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
	}

	if isEphemeral {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("transaction commit error: %w", err)
		}
	} else {
		stmtCommitted = true
		s.releaseStmtSavepoint(cs, hasStmtSP)
	}

	cmdName := "INSERT"
	if isUpsert {
		cmdName = "UPSERT"
	}

	return &QueryResult{
		Success:      true,
		Command:      cmdName,
		Columns:      outputCols,
		Rows:         outputRows,
		Values:       outputVals,
		RowsAffected: insertedCount,
		DurationUS:   time.Since(start).Microseconds(),
		Messages:     []string{fmt.Sprintf("%d rows affected into %q", insertedCount, tableName)},
	}, nil
}

func (s *Coordinator) execInsertSelect(rawTable, rawCols, rawOutput, rawSelect string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	resolvedTable, synErr := s.resolveSynonymTarget(cs, rawTable)
	if synErr != nil {
		return nil, synErr
	}
	tableName := cleanIdentifier(s.resolveStorageTableName(cs, resolvedTable))
	selectPart := strings.TrimSpace(rawSelect)
	if strings.HasPrefix(selectPart, "(") && strings.HasSuffix(selectPart, ")") {
		selectPart = strings.TrimSpace(selectPart[1 : len(selectPart)-1])
	}

	var onConflict *onConflictClause
	if conflictIdx := sqlutil.FindTopLevelKeyword(selectPart, "ON CONFLICT"); conflictIdx != -1 {
		conflictStr := strings.TrimSpace(selectPart[conflictIdx:])
		selectPart = strings.TrimSpace(selectPart[:conflictIdx])
		clause, err := parseOnConflict(conflictStr)
		if err != nil {
			return nil, err
		}
		onConflict = clause
	}

	schema, err := s.engine.GetTable(tableName)
	if err != nil {
		return nil, fmt.Errorf("table %q not found: %w", tableName, err)
	}

	var identityCol *storage.Column
	for i := range schema.Columns {
		if schema.Columns[i].Identity {
			identityCol = &schema.Columns[i]
			break
		}
	}

	identityInsertAllowed := false
	if cs != nil {
		cs.Mu.Lock()
		if cur, ok := cs.Vars["identity_insert_table"].(string); ok {
			if strings.EqualFold(cur, tableName) {
				identityInsertAllowed = true
			}
		}
		if cs.IsPostgres() {
			identityInsertAllowed = true
		}
		cs.Mu.Unlock()
	}

	var targetCols []string
	if rawCols != "" {
		for _, c := range sqlutil.SplitTopLevel(rawCols, ',') {
			cleanedCol := cleanIdentifier(c)
			if colSchema, _, found := schema.FindColumn(cleanedCol); found {
				targetCols = append(targetCols, colSchema.Name)
			} else {
				return nil, fmt.Errorf("invalid column name %q in table %q", cleanedCol, tableName)
			}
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

	hasIdentityInTarget := false
	if identityCol != nil {
		for _, c := range targetCols {
			if strings.EqualFold(c, identityCol.Name) {
				hasIdentityInTarget = true
				break
			}
		}
		if hasIdentityInTarget && !identityInsertAllowed {
			return nil, storage.ClassErrorf(storage.ErrIdentityInsert, "Cannot insert explicit value for identity column in table %q when IDENTITY_INSERT is set to OFF", tableName)
		}
	}

	// 1. Execute the SELECT query
	restoreSkip := cs.withoutSkipRowMaps()
	selRes, err := s.execSelect(selectPart, start, cs)
	restoreSkip()
	if err != nil {
		return nil, err
	}
	if !selRes.Success {
		return selRes, nil
	}

	// 2. Validate projected column count matches target column count
	if len(selRes.Columns) != len(targetCols) {
		return nil, storage.ClassErrorf(storage.ErrSemanticError, "column count mismatch: target table %q expects %d columns, but SELECT produced %d columns", tableName, len(targetCols), len(selRes.Columns))
	}

	// 3. Begin Transaction if not already in session transaction
	var tx storage.Transaction
	var isEphemeral bool
	var hasStmtSP bool
	stmtCommitted := false
	if cs != nil && cs.Tx() != nil {
		tx = wrapSessionTx(cs, cs.Tx())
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

		t, err := session.BeginTx(cs.TxOptions())
		if err != nil {
			return nil, err
		}
		tx = wrapSessionTx(cs, t)
		isEphemeral = true
		defer func() { _ = tx.Rollback() }()
	}

	var nextAllocID int64 = 0
	if identityCol != nil && !hasIdentityInTarget && len(selRes.Rows) > 0 {
		count := int64(len(selRes.Rows))
		seed := identityCol.GetIdentitySeed()
		step := identityCol.GetIdentityIncrement()
		nextAllocID = s.AllocTableIdentityWithStep(schema.Name, count, seed, step, func() (int64, bool) {
			return scanMaxIdentity(tx, tableName, identityCol.Name)
		})
	}

	var outInfo outputClauseInfo
	rawOutput = strings.TrimSpace(rawOutput)
	if rawOutput != "" {
		outInfo = parseOutputClauseInfo(rawOutput)
	}
	outputProjs := outInfo.Projs
	var outputRows []map[string]any
	var outputVals [][]any
	var outputCols []string
	if len(outputProjs) > 0 && outInfo.IntoTable == "" {
		_, outputCols = evaluateOutputRow(outputProjs, nil, nil, schema)
	}

	hasInsTriggers := s.executor != nil && s.executor.HasTriggers(tableName, "INSERT")
	hasUpdTriggers := s.executor != nil && s.executor.HasTriggers(tableName, "UPDATE")
	var trigInsertedRecs []storage.Record
	var trigUpdInserted []storage.Record
	var trigUpdDeleted []storage.Record

	canBatchInsert := onConflict == nil && !hasInsTriggers && len(outputProjs) == 0 && len(selRes.Rows) > 1
	var batchRecords []storage.Record
	if canBatchInsert {
		batchRecords = make([]storage.Record, 0, len(selRes.Rows))
	}

	insertedCount := int64(0)
	evalVal := func(sVal string, targetType storage.DataType) (storage.Value, error) {
		return s.evalDMLValueExpr(sVal, targetType, cs)
	}
	for rowIdx, row := range selRes.Rows {
		rec := make(storage.Record, len(schema.Columns))
		for i, colName := range targetCols {
			colSchema, _, _ := schema.FindColumn(colName)
			var val any
			if rowIdx < len(selRes.Values) && i < len(selRes.Values[rowIdx]) {
				val = selRes.Values[rowIdx][i]
			} else {
				srcCol := selRes.Columns[i]
				val = row[srcCol]
			}
			rec[colName] = ConvertValue(val, colSchema.Type)
		}

		// Apply column default values for columns not provided in targetCols
		for _, col := range schema.Columns {
			if _, exists := rec[col.Name]; !exists {
				if col.Default != "" {
					if v, err := evalVal(col.Default, col.Type); err == nil && !v.IsNull {
						rec[col.Name] = v
					} else {
						rec[col.Name] = parseLiteralValue(col.Default, col.Type)
					}
				} else if !col.Nullable && !col.Identity && !col.Hidden && !col.IsRowVersion && !col.HasComputedExpr() {
					if isEphemeral {
						_ = tx.Rollback()
					}
					return nil, fmt.Errorf("null value in column %q of relation %q violates not-null constraint (%w)", col.Name, tableName, storage.ErrNotNullViolation)
				}
			}
		}

		if identityCol != nil {
			if !hasIdentityInTarget {
				curID := nextAllocID
				step := identityCol.GetIdentityIncrement()
				nextAllocID += step
				rec[identityCol.Name] = storage.IntValue(curID)
				if cs != nil {
					cs.SetIdentity(curID, curID)
				}
				s.SetTableLastIdentity(schema.Name, curID)
				s.RecordLastIdentity(curID, curID)
				seqName := fmt.Sprintf("%s_%s_seq", strings.ToLower(schema.Name), strings.ToLower(identityCol.Name))
				if s.catalog != nil {
					if seq, err := s.catalog.GetSequence(seqName); err == nil && seq != nil {
						_, _ = seq.SetVal(curID, true)
						if cs != nil {
							cs.SetLastSequenceVal(seqName, curID)
						}
					}
				}
			} else {
				if v, ok := rec[identityCol.Name]; ok && v.Type == storage.TypeInt && !v.IsNull {
					if cs != nil {
						cs.SetIdentity(v.IVal, v.IVal)
					}
					s.SetTableLastIdentity(schema.Name, v.IVal)
					s.RecordLastIdentity(v.IVal, v.IVal)
					seqName := fmt.Sprintf("%s_%s_seq", strings.ToLower(schema.Name), strings.ToLower(identityCol.Name))
					if s.catalog != nil {
						if seq, err := s.catalog.GetSequence(seqName); err == nil && seq != nil {
							_, _ = seq.SetVal(v.IVal, true)
							if cs != nil {
								cs.SetLastSequenceVal(seqName, v.IVal)
							}
						}
					}
				}
			}
		}

		if canBatchInsert {
			s.applyBeforePGTriggers(tableName, "INSERT", schema, rec, nil)
		if err := proc.ValidateRecordChecks(schema, rec); err != nil {
				if isEphemeral {
					_ = tx.Rollback()
				}
				return nil, fmt.Errorf("check constraint violation on %q: %w", tableName, err)
			}
			batchRecords = append(batchRecords, rec)
			continue
		}

		if onConflict != nil {
			var conflictCols []string
			if len(onConflict.targetCols) > 0 {
				for _, tc := range onConflict.targetCols {
					if colDef, _, found := schema.FindColumn(tc); found && colDef != nil {
						conflictCols = append(conflictCols, colDef.Name)
					} else {
						conflictCols = append(conflictCols, tc)
					}
				}
			} else if schema.IsCompositePK() {
				for _, c := range schema.Columns {
					if c.PrimaryKey {
						conflictCols = append(conflictCols, c.Name)
					}
				}
			} else if pkCol, err := schema.PrimaryKeyColumn(); err == nil && pkCol != nil {
				conflictCols = []string{pkCol.Name}
			}

			var existingRec storage.Record
			var existingPk storage.Value
			pkCol, _ := schema.PrimaryKeyColumn()

			if schema.IsCompositePK() {
				if pkVal, ok := schema.ResolveRecordPK(rec); ok {
					if ex, err := tx.Get(tableName, pkVal); err == nil && ex != nil {
						existingRec = ex
						existingPk = pkVal
					}
				}
			} else if len(conflictCols) == 1 && pkCol != nil && strings.EqualFold(conflictCols[0], pkCol.Name) {
				if targetVal, ok := rec.Get(pkCol.Name); ok {
					if ex, err := tx.Get(tableName, targetVal); err == nil && ex != nil {
						existingRec = ex
						existingPk = targetVal
					}
				}
			}

			if existingRec == nil && len(conflictCols) > 0 {
				var matchingIdx *storage.IndexSchema
				for _, idx := range schema.Indexes {
					if len(idx.Columns) == len(conflictCols) {
						allMatch := true
						for ci, colName := range conflictCols {
							if !strings.EqualFold(idx.Columns[ci], colName) {
								allMatch = false
								break
							}
						}
						if allMatch {
							matchingIdx = &idx
							break
						}
					}
				}

				if matchingIdx != nil && len(conflictCols) == 1 {
					colName := conflictCols[0]
					if targetVal, ok := rec.Get(colName); ok {
						if cur, err := tx.IndexScan(tableName, matchingIdx.Name, &targetVal, &targetVal); err == nil {
							for cur.Next() {
								if r, err := cur.Record(); err == nil {
									existingRec = r
									if pkVal, ok := schema.ResolveRecordPK(r); ok {
										existingPk = pkVal
									} else if pkCol != nil {
										existingPk, _ = r.Get(pkCol.Name)
									}
									break
								}
							}
							curErr := cur.Err()
							_ = cur.Close()
							if curErr != nil {
								if isEphemeral {
									_ = tx.Rollback()
								}
								return nil, curErr
							}
						}
					}
				}

				if existingRec == nil {
					if cur, err := tx.Scan(tableName); err == nil {
						for cur.Next() {
							r, err := cur.Record()
							if err != nil {
								continue
							}
							matched := true
							for _, cc := range conflictCols {
								rv, ok1 := r.Get(cc)
								iv, ok2 := rec.Get(cc)
								if !ok1 || !ok2 || rv.Compare(iv) != 0 {
									matched = false
									break
								}
							}
							if matched {
								existingRec = r
								if pkVal, ok := schema.ResolveRecordPK(r); ok {
									existingPk = pkVal
								} else if pkCol != nil {
									existingPk, _ = r.Get(pkCol.Name)
								}
								break
							}
						}
						curErr := cur.Err()
						_ = cur.Close()
						if curErr != nil {
							if isEphemeral {
								_ = tx.Rollback()
							}
							return nil, curErr
						}
					}
				}
			}

			if existingRec != nil {
				if onConflict.action == conflictActionDoNothing {
					continue
				} else if onConflict.action == conflictActionDoUpdate {
					evalMap := make(map[string]any)
					for k, v := range existingRec {
						val := formatStorageValue(v)
						evalMap[k] = val
						evalMap[strings.ToLower(k)] = val
						evalMap[tableName+"."+k] = val
						evalMap[strings.ToLower(tableName)+"."+strings.ToLower(k)] = val
					}
					for k, v := range rec {
						val := formatStorageValue(v)
						evalMap["EXCLUDED."+k] = val
						evalMap["excluded."+strings.ToLower(k)] = val
						evalMap["EXCLUDED."+strings.ToLower(k)] = val
						evalMap["excluded."+k] = val
					}

					if onConflict.whereCond != "" {
						if !evaluateWhereConditionMap(evalMap, onConflict.whereCond) {
							continue
						}
					}

					updatedRec := existingRec.Clone()
					assignments := onConflict.assignments
					if len(assignments) == 0 {
						for _, c := range schema.Columns {
							if c.PrimaryKey {
								continue
							}
							if newVal, ok := rec.Get(c.Name); ok {
								updatedRec.Set(c.Name, newVal)
							}
						}
					} else {
						for _, assign := range assignments {
							colSchema, _, found := schema.FindColumn(assign.column)
							if !found {
								if isEphemeral {
									_ = tx.Rollback()
								}
								return nil, fmt.Errorf("column %q not found in table %q", assign.column, tableName)
							}
							val := evalMergeExpr(assign.expr, evalMap, colSchema.Type)
							updatedRec[colSchema.Name] = val
						}
					}

					if err := proc.ValidateRecordChecks(schema, updatedRec); err != nil {
						if isEphemeral {
							_ = tx.Rollback()
						}
						return nil, fmt.Errorf("check constraint violation on %q: %w", tableName, err)
					}
					if err := tx.Update(tableName, existingPk, updatedRec); err != nil {
						if isEphemeral {
							_ = tx.Rollback()
						}
						return nil, fmt.Errorf("update row error in ON CONFLICT: %w", err)
					}
					if hasUpdTriggers {
						trigUpdInserted = append(trigUpdInserted, updatedRec.Clone())
						trigUpdDeleted = append(trigUpdDeleted, existingRec.Clone())
					}
					if err := s.routeOutputRowDirect(tx, outInfo, existingRec, updatedRec, schema, cs, &outputRows, &outputVals); err != nil {
						if isEphemeral {
							_ = tx.Rollback()
						}
						return nil, err
					}
					insertedCount++
					continue
				}
			}
		}

		s.applyBeforePGTriggers(tableName, "INSERT", schema, rec, nil)
		if err := proc.ValidateRecordChecks(schema, rec); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, fmt.Errorf("check constraint violation on %q: %w", tableName, err)
		}
		if err := tx.Insert(tableName, rec); err != nil {
			if onConflict != nil && onConflict.action == conflictActionDoNothing {
				errLower := strings.ToLower(err.Error())
				if errors.Is(err, storage.ErrKeyExists) || strings.Contains(errLower, "already exists") || strings.Contains(errLower, "unique") {
					continue
				}
			}
			if isEphemeral {
				_ = tx.Rollback()
			}
			if errors.Is(err, storage.ErrKeyExists) || errors.Is(err, storage.ErrUniqueViolation) {
				return nil, fmt.Errorf("duplicate key value violates unique constraint on %q: %w", tableName, err)
			}
			return nil, fmt.Errorf("insert row error on %q: %w", tableName, err)
		}
		if hasInsTriggers {
			trigInsertedRecs = append(trigInsertedRecs, rec.Clone())
		}

		if err := s.routeOutputRowDirect(tx, outInfo, nil, rec, schema, cs, &outputRows, &outputVals); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
		insertedCount++
	}

	if canBatchInsert && len(batchRecords) > 0 {
		if err := tx.BatchInsert(tableName, batchRecords); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			if errors.Is(err, storage.ErrKeyExists) || errors.Is(err, storage.ErrUniqueViolation) {
				return nil, fmt.Errorf("duplicate key value violates unique constraint on %q: %w", tableName, err)
			}
			return nil, fmt.Errorf("insert row error: %w", err)
		}
		insertedCount = int64(len(batchRecords))
	}

	if hasInsTriggers && len(trigInsertedRecs) > 0 {
		if err := s.fireVolcanoTriggers(tx, cs, tableName, "INSERT", trigInsertedRecs, nil); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
	}
	if hasUpdTriggers && len(trigUpdInserted) > 0 {
		if err := s.fireVolcanoTriggers(tx, cs, tableName, "UPDATE", trigUpdInserted, trigUpdDeleted); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
	}

	if isEphemeral {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("transaction commit error: %w", err)
		}
	} else {
		stmtCommitted = true
		s.releaseStmtSavepoint(cs, hasStmtSP)
	}

	if identityCol != nil && cs != nil && nextAllocID > 0 {
		cs.SetIdentity(nextAllocID-1, 0)
	}

	return &QueryResult{
		Success:      true,
		Command:      "INSERT",
		Columns:      outputCols,
		Rows:         outputRows,
		Values:       outputVals,
		RowsAffected: insertedCount,
		DurationUS:   time.Since(start).Microseconds(),
		Messages:     []string{fmt.Sprintf("%d rows affected into %q", insertedCount, tableName)},
	}, nil
}

// singleRecordCursor wraps a single storage.Record (or zero records) as a storage.Cursor
// for primary-key point lookups in DML statements.
type singleRecordCursor struct {
	rec  storage.Record
	done bool
}

func (c *singleRecordCursor) Next() bool {
	if c.done || c.rec == nil {
		return false
	}
	c.done = true
	return true
}

func (c *singleRecordCursor) Record() (storage.Record, error) {
	return c.rec, nil
}

func (c *singleRecordCursor) Row() (storage.Row, error) {
	return storage.Row{}, nil
}

func (c *singleRecordCursor) Close() error {
	return nil
}

func (c *singleRecordCursor) Err() error {
	return nil
}

// openDMLScanCursor selects the fastest deterministic access path (single-column PK seek,
// secondary/unique index scan, or full table scan fallback) for UPDATE and DELETE.
// Callers still evaluate the full WHERE predicate on yielded rows to enforce residual filters.
func (s *Coordinator) openDMLScanCursor(tx storage.Transaction, schema *storage.TableSchema, tableName, whereClause string) (storage.Cursor, error) {
	if schema != nil && whereClause != "" {
		if pkVal, ok := planner.FindPKLookupValue(schema, whereClause); ok {
			rec, err := tx.Get(tableName, pkVal)
			if err == nil && rec != nil && schema.TTLColumn != "" {
				if isRecordExpired(rec, schema.TTLColumn, time.Now().UTC()) {
					err = storage.ErrKeyNotFound
					rec = nil
				}
			}
			if err == nil && rec != nil {
				return &singleRecordCursor{rec: rec}, nil
			}
			if errors.Is(err, storage.ErrKeyNotFound) || (err == nil && rec == nil) {
				return &singleRecordCursor{done: true}, nil
			}
			return nil, err
		}
		if idx, lowVal, highVal, ok := s.findIndexAndBounds(schema, whereClause); ok && idx != nil {
			cur, err := tx.IndexScan(tableName, idx.Name, lowVal, highVal)
			if err != nil {
				return nil, err
			}
			return wrapTTLCursorForSchema(schema, cur), nil
		}
	}
	cur, err := tx.Scan(tableName)
	if err != nil {
		return nil, err
	}
	return wrapTTLCursorForSchema(schema, cur), nil
}

func (s *Coordinator) execUpdate(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")

	// Canonical DML Gatekeeper AST Validation (Phase 8: DML Contract Consolidation)
	if err := s.ValidateDMLStatementAST(cleaned, cs); err != nil {
		return nil, err
	}

	// RBAC Permission Check
	if kind, table, ok := dmlHead(cleaned); ok && kind == dmlUpdate {
		if err := s.checkTableAccess(cs, cleanIdentifier(table), auth.PrivUpdate); err != nil {
			return nil, err
		}
	}

	dml, parseErr := ParseDMLCommand(cleaned)
	if parseErr != nil {
		return nil, parseErr
	}
	if dml.Table != "" {
		resolvedTarget, synErr := s.resolveSynonymTarget(cs, dml.Table)
		if synErr != nil {
			return nil, synErr
		}
		_, _, origDisp, _ := s.resolveLogicalTable(cs, dml.Table)
		_, _, dispName, storName := s.resolveLogicalTable(cs, resolvedTarget)
		if storName != dml.Table {
			if dml.TableAlias == "" {
				if resolvedTarget != dml.Table && origDisp != "" {
					dml.TableAlias = origDisp
				} else if dispName != "" {
					dml.TableAlias = dispName
				}
			}
			dml.Table = storName
		}
	}
	if err := s.ValidateDMLTableTarget(dml.Table); err != nil {
		return nil, err
	}

	var updateSchemas []*storage.TableSchema
	if tblSch, err := s.getTable(cs, cleanIdentifier(dml.Table)); err == nil && tblSch != nil {
		updateSchemas = append(updateSchemas, tblSch)
	} else if baseSch, _, _, ok := s.resolveUpdatableView(cs, dml.Table); ok && baseSch != nil {
		updateSchemas = append(updateSchemas, baseSch)
	}
	var targetSchema *storage.TableSchema
	if len(updateSchemas) > 0 {
		targetSchema = updateSchemas[0]
	}
	var updateScope *planner.TableScope
	if dml.From == "" {
		updateScope = planner.NewTableScope()
		if targetSchema != nil {
			if err := updateScope.Register(dml.Table, dml.TableAlias, targetSchema); err != nil {
				return nil, err
			}
		}
	}

	if err := ValidateSetClauseWithScope(dml.Set, targetSchema, updateScope); err != nil {
		return nil, err
	}

	if dml.HasWhere && dml.Where == "" {
		return nil, fmt.Errorf("syntax error: empty or invalid expression in WHERE clause")
	}

	if dml.From != "" {
		if err := ValidateWhereClause(dml.Where); err != nil {
			return nil, err
		}
		return s.execUpdateFromJoin(dml, start, cs)
	}

	if dml.Output != "" && len(updateSchemas) > 0 {
		if err := ValidateOutputClause(dml.Output, updateSchemas[0]); err != nil {
			return nil, err
		}
	}
	if updateScope != nil {
		if err := ValidateWhereClauseWithScope(dml.Where, updateScope); err != nil {
			return nil, err
		}
	} else if err := ValidateWhereClauseWithSchemas(dml.Where, updateSchemas...); err != nil {
		return nil, err
	}

	// Primary Fast-Path: Unified VDBE Virtual Machine execution (bypass if OUTPUT, RETURNING, or subquery present)
	hasOutput := sqlutil.ContainsKeyword(cleaned, "OUTPUT", false) || sqlutil.ContainsKeyword(cleaned, "RETURNING", false)
	hasSubquery := sqlutil.ContainsKeyword(cleaned, "SELECT", true) || sqlutil.ContainsKeyword(cleaned, "EXISTS", true)
	if s.activeLogicalDB(cs) == "" && !hasOutput && !hasSubquery && !s.hasBeforePGTrigger(cleanIdentifier(dml.Table), "UPDATE") {
		if res, err := s.execVBDEDML("UPDATE", cleaned, start, cs); err == nil {
			return res, nil
		} else if isRuntimeDMLError(err) {
			return nil, err
		}
	}

	tableName := cleanIdentifier(dml.Table)
	setClause := dml.Set
	rawOutput := dml.Output
	whereClause := dml.Where

	schema, err := s.getTable(cs, tableName)
	if err != nil {
		if baseSchema, baseTbl, viewWhere, ok := s.resolveUpdatableView(cs, tableName); ok {
			tableName = baseTbl
			schema = baseSchema
			err = nil
			if viewWhere != "" {
				if whereClause != "" {
					whereClause = "(" + viewWhere + ") AND (" + whereClause + ")"
				} else {
					whereClause = viewWhere
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("table %q not found: %w", tableName, err)
		}
	}

	if schema != nil {
		setPairs := sqlutil.SplitSetClauses(setClause)
		for _, pair := range setPairs {
			cleanCol := cleanIdentifier(pair.Column)
			if _, ident, ok := proc.ParseQualifiedIdent(pair.Column); ok {
				cleanCol = ident
			}
			if _, _, ok := schema.FindColumn(cleanCol); !ok {
				return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", pair.Column)
			}
		}
	}

	isExplicitTx := (cs != nil && cs.Tx() != nil)

	var tx storage.Transaction
	var isEphemeral bool
	var closeFn func()
	if isExplicitTx {
		tx = wrapSessionTx(cs, cs.Tx())
		isEphemeral = false
	} else {
		session, fn, err := s.acquireSessionForQuery(cs)
		if err != nil {
			return nil, err
		}
		closeFn = fn

		t, err := session.BeginTx(cs.TxOptions())
		if err != nil {
			closeFn()
			return nil, err
		}
		tx = wrapSessionTx(cs, t)
		isEphemeral = true
	}

	cursor, err := s.openDMLScanCursor(tx, schema, tableName, whereClause)
	if err != nil {
		if isEphemeral {
			_ = tx.Rollback()
			if closeFn != nil {
				closeFn()
			}
		}
		return nil, err
	}

	setPairs := sqlutil.SplitSetClauses(setClause)
	for _, pair := range setPairs {
		if _, _, found := schema.FindColumn(pair.Column); !found {
			_ = cursor.Close()
			if isEphemeral && tx != nil {
				_ = tx.Rollback()
				if closeFn != nil {
					closeFn()
				}
			}
			return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", pair.Column, tableName)
		}
	}

	type updateEntry struct {
		pk   storage.Value
		rec  storage.Record
		orig storage.Record
	}
	toUpdate := make([]updateEntry, 0)

	var subExec proc.SubqueryExecutor
	if hasSubquery {
		subExec = func(rawSubSQL string) ([]map[string]any, []string, error) {
			res, err := s.executeNestedSessionSQL(cs, rawSubSQL)
			if err != nil {
				return nil, nil, err
			}
			return res.Rows, res.Columns, nil
		}
	}

	var scanErr error
	for cursor.Next() {
		rec, err := cursor.Record()
		if err != nil {
			scanErr = fmt.Errorf("failed to read record during UPDATE scan: %w", err)
			break
		}

		// Parameterize subquery if needed for correlated subqueries
		var rowSubExec proc.SubqueryExecutor
		if subExec != nil {
			var evalMap map[string]any
			rowSubExec = func(rawSubSQL string) ([]map[string]any, []string, error) {
				if evalMap == nil {
					evalMap = make(map[string]any, len(rec)*3)
					for k, v := range rec {
						sv := formatStorageValue(v)
						evalMap[k] = sv
						evalMap[tableName+"."+k] = sv
						if dml.TableAlias != "" {
							evalMap[dml.TableAlias+"."+k] = sv
						}
					}
				}
				paramSQL := sqlutil.ParameterizeSubquery(rawSubSQL, evalMap)
				unqualified := make(map[string]any, len(rec))
				for k, v := range rec {
					if !strings.Contains(k, ".") {
						unqualified[k] = formatStorageValue(v)
					}
				}
				if fromIdx := sqlutil.FindTopLevelKeyword(rawSubSQL, "FROM"); fromIdx != -1 {
					rest := strings.TrimSpace(rawSubSQL[fromIdx+4:])
					fields := strings.Fields(rest)
					if len(fields) > 0 {
						innerTbl := cleanIdentifier(fields[0])
						if innerSch, schErr := s.getTable(cs, innerTbl); schErr == nil && innerSch != nil {
							for _, col := range innerSch.Columns {
								for k := range unqualified {
									if strings.EqualFold(k, col.Name) {
										delete(unqualified, k)
									}
								}
							}
						}
					}
				}
				if len(unqualified) > 0 {
					paramSQL = sqlutil.ParameterizeSubquery(paramSQL, unqualified)
				}
				return subExec(paramSQL)
			}
		}

		if whereClause != "" {
			matches, err := evaluateWhereConditionWithSubqueryErr(rec, whereClause, rowSubExec)
			if err != nil {
				scanErr = err
				break
			}
			if !matches {
				continue
			}
		}

		pkVal, hasPK := schema.ResolveRecordPK(rec)
		if !hasPK {
			scanErr = fmt.Errorf("table %q has no primary key to identify row for update", tableName)
			break
		}

		origSnapshot := rec.Clone()
		recUpdates := make(storage.Record, len(setPairs))
		var evalErr error
		for _, pair := range setPairs {
			colName := pair.Column
			exprStr := pair.Value
			colSchema, _, found := schema.FindColumn(colName)
			targetType := storage.TypeVarChar
			targetCol := colName
			if found {
				targetCol = colSchema.Name
				targetType = colSchema.Type
			}
			val, err := EvalUpdateExprWithSubquery(exprStr, origSnapshot, targetType, rowSubExec)
			if err != nil {
				evalErr = err
				break
			}
			recUpdates.Set(targetCol, val)
		}
		if evalErr != nil {
			scanErr = evalErr
			break
		}

		if hasPK {
			toUpdate = append(toUpdate, updateEntry{pk: pkVal, rec: recUpdates, orig: origSnapshot})
		}
	}
	if scanErr == nil {
		scanErr = cursor.Err()
	}
	_ = cursor.Close()

	if scanErr != nil {
		if isEphemeral && tx != nil {
			_ = tx.Rollback()
			if closeFn != nil {
				closeFn()
			}
		}
		return nil, scanErr
	}

	var outInfo outputClauseInfo
	if rawOutput != "" {
		outInfo = parseOutputClauseInfo(rawOutput)
	}
	outputProjs := outInfo.Projs
	var outputRows []map[string]any
	var outputVals [][]any
	var outputCols []string
	if len(outputProjs) > 0 && outInfo.IntoTable == "" {
		_, outputCols = evaluateOutputRow(outputProjs, nil, nil, schema)
	}

	updatedCount := int64(0)
	var updateErr error
	hasUpdTriggers := s.executor != nil && s.executor.HasTriggers(tableName, "UPDATE")
	var trigInserted []storage.Record
	var trigDeleted []storage.Record
	var hasStmtSP bool
	if isExplicitTx {
		hasStmtSP = s.beginStmtSavepoint(cs)
	}
	for _, item := range toUpdate {
		s.applyBeforePGTriggers(tableName, "UPDATE", schema, item.rec, item.orig)
		if schema != nil && schema.HasCheckConstraints() {
			merged := item.orig.Clone()
			for k, v := range item.rec {
				merged[k] = v
			}
			if err := proc.ValidateRecordChecks(schema, merged); err != nil {
				updateErr = fmt.Errorf("check constraint violation on %q: %w", tableName, err)
				break
			}
		}
		if err := tx.Update(tableName, item.pk, item.rec); err != nil {
			if isEphemeral && storage.IsWriteConflict(err) {
				updateErr = err
				break
			}
			if errors.Is(err, storage.ErrKeyExists) || errors.Is(err, storage.ErrUniqueViolation) {
				updateErr = fmt.Errorf("duplicate key value violates unique constraint on %q: %w", tableName, err)
				break
			}
			updateErr = fmt.Errorf("update row error: %w", err)
			break
		}
		if hasUpdTriggers {
			newRec := item.orig.Clone()
			for k, v := range item.rec {
				newRec[k] = v
			}
			trigInserted = append(trigInserted, newRec)
			trigDeleted = append(trigDeleted, item.orig.Clone())
		}

		if len(outputProjs) > 0 {
			newRec := make(storage.Record, len(item.orig))
			for k, v := range item.orig {
				newRec[k] = v
			}
			for k, v := range item.rec {
				newRec[k] = v
			}
			if err := s.routeOutputRowDirect(tx, outInfo, item.orig, newRec, schema, cs, &outputRows, &outputVals); err != nil {
				updateErr = err
				break
			}
		}
		updatedCount++
	}

	if updateErr == nil && hasUpdTriggers && len(trigInserted) > 0 {
		if err := s.fireVolcanoTriggers(tx, cs, tableName, "UPDATE", trigInserted, trigDeleted); err != nil {
			updateErr = err
		}
	}

	if updateErr != nil {
		if isExplicitTx {
			s.rollbackStmtSavepoint(cs, hasStmtSP)
		}
		if isEphemeral {
			_ = tx.Rollback()
			if closeFn != nil {
				closeFn()
			}
		}
		return nil, updateErr
	}
	if isExplicitTx {
		s.releaseStmtSavepoint(cs, hasStmtSP)
	}

	if isEphemeral {
		if err := tx.Commit(); err != nil {
			_ = tx.Rollback()
			if closeFn != nil {
				closeFn()
			}
			return nil, fmt.Errorf("commit error: %w", err)
		}
		_ = tx.Rollback()
		tx = nil
		if closeFn != nil {
			closeFn()
		}
	}

	return &QueryResult{
		Success:      true,
		Command:      "UPDATE",
		Columns:      outputCols,
		Rows:         outputRows,
		Values:       outputVals,
		RowsAffected: updatedCount,
		DurationUS:   time.Since(start).Microseconds(),
		Messages:     []string{fmt.Sprintf("%d rows updated in %q", updatedCount, tableName)},
	}, nil
}

func (s *Coordinator) execDelete(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")

	// Canonical DML Gatekeeper AST Validation (Phase 8: DML Contract Consolidation)
	if err := s.ValidateDMLStatementAST(cleaned, cs); err != nil {
		return nil, err
	}

	// RBAC Permission Check
	if kind, table, ok := dmlHead(cleaned); ok && kind == dmlDelete {
		if err := s.checkTableAccess(cs, cleanIdentifier(table), auth.PrivDelete); err != nil {
			return nil, err
		}
	}

	dml, parseErr := ParseDMLCommand(cleaned)
	if parseErr != nil {
		return nil, parseErr
	}
	if dml.Table != "" {
		resolvedTarget, synErr := s.resolveSynonymTarget(cs, dml.Table)
		if synErr != nil {
			return nil, synErr
		}
		_, _, origDisp, _ := s.resolveLogicalTable(cs, dml.Table)
		_, _, dispName, storName := s.resolveLogicalTable(cs, resolvedTarget)
		if storName != dml.Table {
			if dml.TableAlias == "" {
				if resolvedTarget != dml.Table && origDisp != "" {
					dml.TableAlias = origDisp
				} else if dispName != "" {
					dml.TableAlias = dispName
				}
			}
			dml.Table = storName
		}
	}
	if err := s.ValidateDMLTableTarget(dml.Table); err != nil {
		return nil, err
	}

	if dml.HasWhere && dml.Where == "" {
		return nil, fmt.Errorf("syntax error: empty or invalid expression in WHERE clause")
	}

	if dml.From != "" {
		if err := ValidateWhereClause(dml.Where); err != nil {
			return nil, err
		}
		return s.execDeleteFromJoin(dml, start, cs)
	}

	var updateSchemas []*storage.TableSchema
	if tblSch, err := s.getTable(cs, cleanIdentifier(dml.Table)); err == nil && tblSch != nil {
		updateSchemas = append(updateSchemas, tblSch)
	} else if baseSch, _, _, ok := s.resolveUpdatableView(cs, dml.Table); ok && baseSch != nil {
		updateSchemas = append(updateSchemas, baseSch)
	}
	if dml.Output != "" && len(updateSchemas) > 0 {
		if err := ValidateOutputClause(dml.Output, updateSchemas[0]); err != nil {
			return nil, err
		}
	}
	var deleteScope *planner.TableScope
	if dml.From == "" {
		deleteScope = planner.NewTableScope()
		if len(updateSchemas) > 0 && updateSchemas[0] != nil {
			if err := deleteScope.Register(dml.Table, dml.TableAlias, updateSchemas[0]); err != nil {
				return nil, err
			}
		}
	}
	if deleteScope != nil {
		if err := ValidateWhereClauseWithScope(dml.Where, deleteScope); err != nil {
			return nil, err
		}
	} else if err := ValidateWhereClauseWithSchemas(dml.Where, updateSchemas...); err != nil {
		return nil, err
	}

	// Primary Fast-Path: Unified VDBE Virtual Machine execution (bypass if OUTPUT, RETURNING, or subquery present)
	hasOutput := sqlutil.ContainsKeyword(cleaned, "OUTPUT", false) || sqlutil.ContainsKeyword(cleaned, "RETURNING", false)
	hasSubquery := sqlutil.ContainsKeyword(cleaned, "SELECT", true) || sqlutil.ContainsKeyword(cleaned, "EXISTS", true)
	if s.activeLogicalDB(cs) == "" && !hasOutput && !hasSubquery && !s.hasBeforePGTrigger(cleanIdentifier(dml.Table), "DELETE") {
		if res, err := s.execVBDEDML("DELETE", cleaned, start, cs); err == nil {
			return res, nil
		} else if isRuntimeDMLError(err) {
			return nil, err
		}
	}

	tableName := cleanIdentifier(dml.Table)
	rawOutput := dml.Output
	whereClause := dml.Where

	schema, err := s.getTable(cs, tableName)
	if err != nil {
		if baseSchema, baseTbl, viewWhere, ok := s.resolveUpdatableView(cs, tableName); ok {
			tableName = baseTbl
			schema = baseSchema
			err = nil
			if viewWhere != "" {
				if whereClause != "" {
					whereClause = "(" + viewWhere + ") AND (" + whereClause + ")"
				} else {
					whereClause = viewWhere
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("table %q not found: %w", tableName, err)
		}
	}

	var tx storage.Transaction
	var isEphemeral bool
	var hasStmtSP bool
	stmtCommitted := false
	if cs != nil && cs.Tx() != nil {
		tx = wrapSessionTx(cs, cs.Tx())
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

		t, err := session.BeginTx(cs.TxOptions())
		if err != nil {
			return nil, err
		}
		tx = wrapSessionTx(cs, t)
		isEphemeral = true
		defer func() { _ = tx.Rollback() }()
	}

	cursor, err := s.openDMLScanCursor(tx, schema, tableName, whereClause)
	if err != nil {
		if isEphemeral {
			_ = tx.Rollback()
		}
		return nil, err
	}
	defer func() { _ = cursor.Close() }()

	type deleteEntry struct {
		pk   storage.Value
		orig storage.Record
	}
	toDelete := make([]deleteEntry, 0)

	var subExec proc.SubqueryExecutor
	if hasSubquery {
		subExec = func(rawSubSQL string) ([]map[string]any, []string, error) {
			res, err := s.executeNestedSessionSQL(cs, rawSubSQL)
			if err != nil {
				return nil, nil, err
			}
			return res.Rows, res.Columns, nil
		}
	}

	for cursor.Next() {
		rec, err := cursor.Record()
		if err != nil {
			if isEphemeral && tx != nil {
				_ = tx.Rollback()
			}
			return nil, fmt.Errorf("failed to read record during DELETE scan: %w", err)
		}

		var rowSubExec proc.SubqueryExecutor
		if subExec != nil {
			var evalMap map[string]any
			rowSubExec = func(rawSubSQL string) ([]map[string]any, []string, error) {
				if evalMap == nil {
					evalMap = make(map[string]any, len(rec)*3)
					for k, v := range rec {
						sv := formatStorageValue(v)
						evalMap[k] = sv
						evalMap[tableName+"."+k] = sv
						if dml.TableAlias != "" {
							evalMap[dml.TableAlias+"."+k] = sv
						}
					}
				}
				paramSQL := sqlutil.ParameterizeSubquery(rawSubSQL, evalMap)
				unqualified := make(map[string]any, len(rec))
				for k, v := range rec {
					if !strings.Contains(k, ".") {
						unqualified[k] = formatStorageValue(v)
					}
				}
				if fromIdx := sqlutil.FindTopLevelKeyword(rawSubSQL, "FROM"); fromIdx != -1 {
					rest := strings.TrimSpace(rawSubSQL[fromIdx+4:])
					fields := strings.Fields(rest)
					if len(fields) > 0 {
						innerTbl := cleanIdentifier(fields[0])
						if innerSch, schErr := s.getTable(cs, innerTbl); schErr == nil && innerSch != nil {
							for _, col := range innerSch.Columns {
								for k := range unqualified {
									if strings.EqualFold(k, col.Name) {
										delete(unqualified, k)
									}
								}
							}
						}
					}
				}
				if len(unqualified) > 0 {
					paramSQL = sqlutil.ParameterizeSubquery(paramSQL, unqualified)
				}
				return subExec(paramSQL)
			}
		}

		if whereClause != "" {
			matches, err := evaluateWhereConditionWithSubqueryErr(rec, whereClause, rowSubExec)
			if err != nil {
				if isEphemeral {
					_ = tx.Rollback()
				}
				return nil, err
			}
			if !matches {
				continue
			}
		}

		pkVal, hasPK := schema.ResolveRecordPK(rec)
		if !hasPK {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, fmt.Errorf("table %q has no primary key to identify row for delete", tableName)
		}

		if hasPK {
			toDelete = append(toDelete, deleteEntry{pk: pkVal, orig: rec.Clone()})
		}
	}
	if err := cursor.Err(); err != nil {
		if isEphemeral && tx != nil {
			_ = tx.Rollback()
		}
		return nil, err
	}

	var outInfo outputClauseInfo
	if rawOutput != "" {
		outInfo = parseOutputClauseInfo(rawOutput)
	}
	outputProjs := outInfo.Projs
	var outputRows []map[string]any
	var outputVals [][]any
	var outputCols []string
	if len(outputProjs) > 0 && outInfo.IntoTable == "" {
		_, outputCols = evaluateOutputRow(outputProjs, nil, nil, schema)
	}

	hasDelTriggers := s.executor != nil && s.executor.HasTriggers(tableName, "DELETE")
	var trigDeleted []storage.Record

	deletedCount := int64(0)
	for _, item := range toDelete {
		if err := tx.Delete(tableName, item.pk); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, fmt.Errorf("delete error: %w", err)
		}
		if hasDelTriggers {
			trigDeleted = append(trigDeleted, item.orig.Clone())
		}

		if err := s.routeOutputRowDirect(tx, outInfo, item.orig, nil, schema, cs, &outputRows, &outputVals); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
		deletedCount++
	}

	if hasDelTriggers && len(trigDeleted) > 0 {
		if err := s.fireVolcanoTriggers(tx, cs, tableName, "DELETE", nil, trigDeleted); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
	}

	if isEphemeral {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit error: %w", err)
		}
	} else {
		stmtCommitted = true
		s.releaseStmtSavepoint(cs, hasStmtSP)
	}

	return &QueryResult{
		Success:      true,
		Command:      "DELETE",
		Columns:      outputCols,
		Rows:         outputRows,
		Values:       outputVals,
		RowsAffected: deletedCount,
		DurationUS:   time.Since(start).Microseconds(),
		Messages:     []string{fmt.Sprintf("%d rows deleted from %q", deletedCount, tableName)},
	}, nil
}

func resolveTargetTableAndRef(dmlTable, dmlTableAlias, dmlFrom string, eng storage.Engine) (targetTable, targetRef, fromClause string) {
	cleanTable := cleanIdentifier(dmlTable)
	if _, err := eng.GetTable(cleanTable); err == nil {
		targetTable = cleanTable
		if dmlTableAlias != "" {
			targetRef = cleanIdentifier(dmlTableAlias)
		} else {
			targetRef = cleanTable
		}
	} else {
		tokens := strings.Fields(dmlFrom)
		for i, tok := range tokens {
			cleanTok := cleanIdentifier(tok)
			if strings.EqualFold(cleanTok, cleanTable) && i > 0 {
				prevTok := cleanIdentifier(tokens[i-1])
				if _, err := eng.GetTable(prevTok); err == nil {
					targetTable = prevTok
					targetRef = cleanTable
					break
				}
			}
		}
		if targetTable == "" {
			targetTable = cleanTable
			if dmlTableAlias != "" {
				targetRef = cleanIdentifier(dmlTableAlias)
			} else {
				targetRef = cleanTable
			}
		}
	}

	fromItems := sqlutil.SplitTopLevel(dmlFrom, ',')
	foundInFrom := false
	for _, item := range fromItems {
		item = strings.TrimSpace(item)
		if strings.HasPrefix(item, "(") {
			continue
		}
		tokens := strings.Fields(item)
		if len(tokens) > 0 {
			firstTok := cleanIdentifier(tokens[0])
			aliasTok := ""
			if len(tokens) > 1 {
				cand := cleanIdentifier(tokens[1])
				if strings.EqualFold(cand, "AS") && len(tokens) > 2 {
					aliasTok = cleanIdentifier(tokens[2])
				} else if !strings.EqualFold(cand, "JOIN") && !strings.EqualFold(cand, "INNER") && !strings.EqualFold(cand, "LEFT") && !strings.EqualFold(cand, "RIGHT") && !strings.EqualFold(cand, "CROSS") && !strings.EqualFold(cand, "ON") {
					aliasTok = cand
				}
			}
			if aliasTok != "" {
				if strings.EqualFold(aliasTok, targetRef) {
					foundInFrom = true
					break
				}
			} else if strings.EqualFold(firstTok, targetRef) {
				foundInFrom = true
				break
			}
		}
	}

	fromClause = dmlFrom
	if !foundInFrom {
		if targetRef != targetTable {
			fromClause = fmt.Sprintf("%s AS %s, %s", targetTable, targetRef, dmlFrom)
		} else {
			fromClause = fmt.Sprintf("%s, %s", targetTable, dmlFrom)
		}
	}
	return targetTable, targetRef, fromClause
}

func (s *Coordinator) execDeleteFromJoin(dml *DMLStatement, start time.Time, cs *ClientSession) (*QueryResult, error) {
	targetTable, targetRef, fromClause := resolveTargetTableAndRef(dml.Table, dml.TableAlias, dml.From, s.engine)
	schema, err := s.engine.GetTable(targetTable)
	if err != nil {
		return nil, fmt.Errorf("table %q not found: %w", targetTable, err)
	}
	pkCols := schema.PrimaryKeyColumns()
	if len(pkCols) == 0 {
		return nil, fmt.Errorf("table %q has no primary key: %w", targetTable, err)
	}

	var pkExprs []string
	for i, col := range pkCols {
		pkExprs = append(pkExprs, fmt.Sprintf("%s.%s AS __lionsql_pk_%d__", targetRef, col.Name, i))
	}

	drivingQuery := fmt.Sprintf("SELECT %s FROM %s", strings.Join(pkExprs, ", "), fromClause)
	if dml.Where != "" {
		drivingQuery += " WHERE " + dml.Where
	}

	restoreSkip := cs.withoutSkipRowMaps()
	selectRes, err := s.execSelect(drivingQuery, start, cs)
	restoreSkip()
	if err != nil {
		return nil, fmt.Errorf("executing driving query for DELETE FROM: %w", err)
	}

	var tx storage.Transaction
	var isEphemeral bool
	var hasStmtSP bool
	stmtCommitted := false
	if cs != nil && cs.Tx() != nil {
		tx = wrapSessionTx(cs, cs.Tx())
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
		tx, err = session.BeginTx(storage.TxOptions{})
		if err != nil {
			return nil, err
		}
		isEphemeral = true
	}

	var outInfo outputClauseInfo
	var outputCols []string
	var outputRows []map[string]any
	var outputVals [][]any
	if dml.Output != "" {
		outInfo = parseOutputClauseInfo(dml.Output)
		_, outputCols = evaluateOutputRow(outInfo.Projs, nil, nil, schema)
	}

	deletedCount := int64(0)
	for _, row := range selectRes.Rows {
		var pkParts []string
		var singleVal storage.Value
		valid := true
		for i, col := range pkCols {
			pkRaw, ok := row[fmt.Sprintf("__lionsql_pk_%d__", i)]
			if !ok || pkRaw == nil {
				valid = false
				break
			}
			v := storage.ValueFromAny(pkRaw, col.Type)
			singleVal = v
			pkParts = append(pkParts, v.String())
		}
		if !valid {
			continue
		}
		var pkVal storage.Value
		if len(pkCols) > 1 {
			pkVal = storage.StringValue(strings.Join(pkParts, "\x1f"))
		} else {
			pkVal = singleVal
		}
		var oldRec storage.Record
		if dml.Output != "" {
			oldRec, _ = tx.Get(targetTable, pkVal)
		}
		if err := tx.Delete(targetTable, pkVal); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
		if dml.Output != "" {
			if err := s.routeOutputRowDirect(tx, outInfo, oldRec, nil, schema, cs, &outputRows, &outputVals); err != nil {
				if isEphemeral {
					_ = tx.Rollback()
				}
				return nil, err
			}
		}
		deletedCount++
	}

	if isEphemeral {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	} else {
		stmtCommitted = true
		s.releaseStmtSavepoint(cs, hasStmtSP)
	}

	res := &QueryResult{
		Success:      true,
		Command:      "DELETE",
		RowsAffected: deletedCount,
		DurationUS:   time.Since(start).Microseconds(),
		Messages:     []string{fmt.Sprintf("%d rows deleted from %q", deletedCount, targetTable)},
	}
	if dml.Output != "" && outInfo.IntoTable == "" {
		res.Columns = outputCols
		res.Rows = outputRows
		res.Values = outputVals
	}
	return res, nil
}

func (s *Coordinator) execUpdateFromJoin(dml *DMLStatement, start time.Time, cs *ClientSession) (*QueryResult, error) {
	targetTable, targetRef, fromClause := resolveTargetTableAndRef(dml.Table, dml.TableAlias, dml.From, s.engine)
	schema, err := s.engine.GetTable(targetTable)
	if err != nil {
		return nil, fmt.Errorf("table %q not found: %w", targetTable, err)
	}
	pkCols := schema.PrimaryKeyColumns()
	if len(pkCols) == 0 {
		return nil, fmt.Errorf("table %q has no primary key: %w", targetTable, err)
	}

	assignments := splitAssignments(dml.Set)
	if len(assignments) == 0 {
		return nil, fmt.Errorf("empty SET clause in UPDATE")
	}

	type colUpd struct {
		colName  string
		aliasCol string
	}
	var updCols []colUpd
	var selectExprs []string
	for i, col := range pkCols {
		selectExprs = append(selectExprs, fmt.Sprintf("%s.%s AS __lionsql_pk_%d__", targetRef, col.Name, i))
	}

	for i, a := range assignments {
		eqIdx := sqlutil.FindTopLevelChar(a, '=')
		if eqIdx == -1 {
			return nil, fmt.Errorf("invalid assignment in SET: %q", a)
		}
		targetCol := cleanIdentifier(a[:eqIdx])
		if idx := strings.Index(targetCol, "."); idx != -1 {
			targetCol = cleanIdentifier(targetCol[idx+1:])
		}
		exprVal := strings.TrimSpace(a[eqIdx+1:])
		alias := fmt.Sprintf("__upd_%d__", i)
		selectExprs = append(selectExprs, fmt.Sprintf("(%s) AS %s", exprVal, alias))
		updCols = append(updCols, colUpd{colName: targetCol, aliasCol: alias})
	}

	drivingQuery := fmt.Sprintf("SELECT %s FROM %s", strings.Join(selectExprs, ", "), fromClause)
	if dml.Where != "" {
		drivingQuery += " WHERE " + dml.Where
	}

	restoreSkip := cs.withoutSkipRowMaps()
	selectRes, err := s.execSelect(drivingQuery, start, cs)
	restoreSkip()
	if err != nil {
		return nil, fmt.Errorf("executing driving query for UPDATE FROM: %w", err)
	}

	var tx storage.Transaction
	var isEphemeral bool
	var hasStmtSP bool
	stmtCommitted := false
	if cs != nil && cs.Tx() != nil {
		tx = wrapSessionTx(cs, cs.Tx())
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
		tx, err = session.BeginTx(storage.TxOptions{})
		if err != nil {
			return nil, err
		}
		isEphemeral = true
	}

	var outInfo outputClauseInfo
	var outputCols []string
	var outputRows []map[string]any
	if dml.Output != "" {
		outInfo = parseOutputClauseInfo(dml.Output)
		if len(outInfo.Projs) > 0 {
			_, outputCols = evaluateOutputRow(outInfo.Projs, nil, nil, schema)
		}
	}

	updatedCount := int64(0)
	for _, row := range selectRes.Rows {
		var pkParts []string
		var singleVal storage.Value
		valid := true
		for i, col := range pkCols {
			pkRaw, ok := row[fmt.Sprintf("__lionsql_pk_%d__", i)]
			if !ok || pkRaw == nil {
				valid = false
				break
			}
			v := storage.ValueFromAny(pkRaw, col.Type)
			singleVal = v
			pkParts = append(pkParts, v.String())
		}
		if !valid {
			continue
		}
		var pkVal storage.Value
		if len(pkCols) > 1 {
			pkVal = storage.StringValue(strings.Join(pkParts, "\x1f"))
		} else {
			pkVal = singleVal
		}
		rec, err := tx.Get(targetTable, pkVal)
		if err != nil {
			continue
		}
		var origSnapshot storage.Record
		if len(outInfo.Projs) > 0 {
			origSnapshot = rec.Clone()
		}
		for _, u := range updCols {
			newVal := row[u.aliasCol]
			colDef, _, found := schema.FindColumn(u.colName)
			if found {
				rec[u.colName] = storage.ValueFromAny(newVal, colDef.Type)
			} else {
				rec[u.colName] = storage.ValueFromAny(newVal, storage.TypeVarChar)
			}
		}
		if err := tx.Update(targetTable, pkVal, rec); err != nil {
			if isEphemeral {
				_ = tx.Rollback()
			}
			return nil, err
		}
		if len(outInfo.Projs) > 0 {
			outRow, _ := evaluateOutputRow(outInfo.Projs, origSnapshot, rec, schema)
			outputRows = append(outputRows, outRow)
		}
		updatedCount++
	}

	if isEphemeral {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	} else {
		stmtCommitted = true
		s.releaseStmtSavepoint(cs, hasStmtSP)
	}

	return &QueryResult{
		Success:      true,
		Command:      "UPDATE",
		Columns:      outputCols,
		Rows:         outputRows,
		RowsAffected: updatedCount,
		DurationUS:   time.Since(start).Microseconds(),
		Messages:     []string{fmt.Sprintf("%d rows updated in %q", updatedCount, targetTable)},
	}, nil
}

// evalDMLValueExpr evaluates scalar expressions in INSERT/UPDATE values (NEXT VALUE FOR, @@TRANCOUNT, nextval, literals).
func (s *Coordinator) evalDMLValueExpr(sVal string, targetType storage.DataType, cs *ClientSession) (storage.Value, error) {
	if strings.EqualFold(sVal, "@@TRANCOUNT") {
		if cs != nil {
			tc := int64(cs.TranCount())
			return storage.IntValue(tc), nil
		}
		return storage.IntValue(0), nil
	}
	if sqlutil.HasPrefixKeyword(sVal, "NEXT VALUE FOR") {
		val, _ := s.evalScalarExprCore(sVal, cs)
		if err, isErr := val.(error); isErr {
			return storage.Value{}, err
		}
		if n, ok := val.(int64); ok {
			return storage.IntValue(n), nil
		}
	}
	// Scalar subquery in INSERT ... VALUES (..., (SELECT ...), ...)
	trimmedVal := strings.TrimSpace(sVal)
	if strings.HasPrefix(trimmedVal, "(") && strings.HasSuffix(trimmedVal, ")") {
		inner := strings.TrimSpace(sqlutil.UnwrapOuterParens(trimmedVal))
		if sqlutil.HasPrefixKeyword(inner, "SELECT") {
			subRes, subErr := s.execSelect(inner, time.Now(), cs)
			if subErr != nil {
				return storage.Value{}, subErr
			}
			if subRes == nil || subRes.RowCount() == 0 || len(subRes.Columns) == 0 {
				return storage.NullValue(targetType), nil
			}
			if subRes.RowCount() > 1 {
				return storage.Value{}, fmt.Errorf("Msg 512, Level 16, State 4: Subquery returned more than 1 value. This is not permitted when the subquery follows =, !=, <, <= , >, >= or when the subquery is used as an expression.")
			}
			raw := subRes.Rows[0][subRes.Columns[0]]
			if raw == nil {
				return storage.NullValue(targetType), nil
			}
			return storage.ValueFromAny(raw, targetType), nil
		}
	}
	if val, _ := s.evalScalarExpr(sVal, cs); val != nil {
		switch v := val.(type) {
		case error:
			return storage.Value{}, v
		case storage.Value:
			return v, nil
		case string:
			return storage.ValueFromAny(v, targetType), nil
		case int64:
			return storage.IntValue(v), nil
		case int:
			return storage.IntValue(int64(v)), nil
		case bool:
			return storage.BoolValue(v), nil
		case float64:
			return storage.FloatValue(v), nil
		case time.Time:
			switch targetType {
			case storage.TypeDate:
				return storage.DateValue(v), nil
			case storage.TypeTime:
				return storage.TimeValue(v), nil
			default:
				return storage.DateTimeValue(v), nil
			}
		}
	}
	if targetType == storage.TypeDate {
		return storage.DateValueFromAnyStrict(storage.StringValue(sVal))
	}
	return parseLiteralValue(sVal, targetType), nil
}
