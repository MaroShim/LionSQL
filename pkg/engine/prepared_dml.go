package engine

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// preparedSetAssignment holds a pre-parsed SET col = expr assignment for PreparedDMLPlan.
type preparedSetAssignment struct {
	ColName    string
	TargetType storage.DataType
	Expr       proc.Expr
}

// PreparedDMLPlan caches the validated, pre-parsed ASTs and PK lookup metadata for a
// parameterized single-table UPDATE statement so repeated Execute calls bypass string
// parameter substitution, re-lexing, re-parsing, and schema scope construction.
type PreparedDMLPlan struct {
	RawSQL         string
	TableName      string
	TableAlias     string
	Schema         *storage.TableSchema
	SchemaVersion  uint64
	SetAssignments []preparedSetAssignment
	WhereClause    string
	WhereExpr      proc.Expr
	PKParamIdx     int
	HasStaticPK    bool
	StaticPKVal    storage.Value
	PKColType      storage.DataType
	OutInfo        outputClauseInfo
	OutputCols     []string
}

func parsePositionalParamMarker(valStr string) (int, bool) {
	if strings.HasPrefix(valStr, "$") {
		if idx, err := strconv.Atoi(valStr[1:]); err == nil && idx >= 1 {
			return idx - 1, true
		}
	} else if len(valStr) >= 3 && (valStr[0] == '@') && (valStr[1] == 'p' || valStr[1] == 'P') {
		if idx, err := strconv.Atoi(valStr[2:]); err == nil && idx >= 1 {
			return idx - 1, true
		}
	}
	return -1, false
}

// PrepareDMLPlan analyzes and pre-parses a single-table UPDATE statement for repeated
// execution across PGWire ('P'/'E') prepared statements. Returns (nil, nil) if the query
// requires dynamic fallback (triggers, subqueries, FROM/JOIN, multi-statement, or views).
func (s *Coordinator) PrepareDMLPlan(rawQuery string) (*PreparedDMLPlan, error) {
	if s == nil {
		return nil, nil
	}
	cleaned := StripLeadingComments(rawQuery)
	trimmed := strings.TrimRight(strings.TrimSpace(cleaned), ";")
	if trimmed == "" || !sqlutil.HasPrefixKeyword(trimmed, "UPDATE") {
		return nil, nil
	}
	if strings.ContainsRune(trimmed, ';') || strings.ContainsRune(trimmed, '#') {
		return nil, nil
	}
	if sqlutil.ContainsKeyword(trimmed, "SELECT", true) ||
		sqlutil.ContainsKeyword(trimmed, "EXISTS", true) ||
		sqlutil.ContainsKeyword(trimmed, "FROM", true) ||
		sqlutil.ContainsKeyword(trimmed, "JOIN", true) ||
		sqlutil.ContainsKeyword(trimmed, "WITH", true) ||
		sqlutil.ContainsKeyword(trimmed, "TOP", true) {
		sqlutil.RecordCompatTrace(sqlutil.TraceDMLSlowFallback, "postgres", trimmed)
		return nil, nil
	}

	dml, parseErr := ParseDMLCommand(trimmed)
	if parseErr != nil {
		return nil, parseErr
	}
	if dml.Table == "" || dml.From != "" || (dml.HasWhere && dml.Where == "") {
		return nil, nil
	}

	tableName := cleanIdentifier(dml.Table)
	schema, err := s.getTable(nil, tableName)
	if err != nil {
		return nil, err
	}
	if schema == nil {
		return nil, nil
	}
	if s.executor != nil && s.executor.HasTriggers(tableName, "UPDATE") {
		return nil, nil
	}

	if err := s.ValidateDMLStatementAST(trimmed, nil); err != nil {
		return nil, err
	}
	if err := s.ValidateDMLTableTarget(dml.Table); err != nil {
		return nil, err
	}

	scope := planner.NewTableScope()
	if err := scope.Register(dml.Table, dml.TableAlias, schema); err != nil {
		return nil, err
	}
	if err := ValidateSetClauseWithScope(dml.Set, schema, scope); err != nil {
		return nil, err
	}
	if err := ValidateWhereClauseWithScope(dml.Where, scope); err != nil {
		return nil, err
	}
	if dml.Output != "" {
		if err := ValidateOutputClause(dml.Output, schema); err != nil {
			return nil, err
		}
	}

	setPairs := sqlutil.SplitSetClauses(dml.Set)
	if len(setPairs) == 0 {
		return nil, nil
	}
	assignments := make([]preparedSetAssignment, 0, len(setPairs))
	for _, pair := range setPairs {
		colSchema, _, found := schema.FindColumn(pair.Column)
		if !found || colSchema == nil {
			return nil, nil
		}
		p := proc.NewParser(proc.NewLexer(pair.Value))
		expr := p.ParseExpr()
		if expr == nil || len(p.Errors()) > 0 {
			return nil, nil
		}
		assignments = append(assignments, preparedSetAssignment{
			ColName:    colSchema.Name,
			TargetType: colSchema.Type,
			Expr:       expr,
		})
	}

	var whereExpr proc.Expr
	if dml.Where != "" {
		p := proc.NewParser(proc.NewLexer(dml.Where))
		whereExpr = p.ParseExpr()
		if whereExpr == nil || len(p.Errors()) > 0 {
			return nil, nil
		}
	}

	var outInfo outputClauseInfo
	var outputCols []string
	if dml.Output != "" {
		outInfo = parseOutputClauseInfo(dml.Output)
		if outInfo.IntoTable != "" {
			return nil, nil
		}
		if len(outInfo.Projs) > 0 {
			_, outputCols = evaluateOutputRow(outInfo.Projs, nil, nil, schema)
		}
	}

	pkParamIdx := -1
	hasStaticPK := false
	var staticPKVal storage.Value
	var pkColType storage.DataType
	if dml.Where != "" && !schema.IsCompositePK() && !sqlutil.HasTopLevelOr(dml.Where) {
		if pkCol, pkErr := schema.PrimaryKeyColumn(); pkErr == nil && pkCol != nil {
			pkColType = pkCol.Type
			eqColVals, _ := planner.ParseWhereConditions(dml.Where)
			if valStr, ok := eqColVals[strings.ToLower(pkCol.Name)]; ok && !strings.EqualFold(valStr, "NULL") {
				if idx, isPos := parsePositionalParamMarker(valStr); isPos {
					pkParamIdx = idx
				} else if !strings.HasPrefix(valStr, "@") {
					staticPKVal = planner.ParseValueToType(valStr, pkCol.Type)
					hasStaticPK = true
				}
			}
		}
	}

	return &PreparedDMLPlan{
		RawSQL:         trimmed,
		TableName:      schema.Name,
		TableAlias:     dml.TableAlias,
		Schema:         schema,
		SchemaVersion:  s.SchemaVersion(),
		SetAssignments: assignments,
		WhereClause:    dml.Where,
		WhereExpr:      whereExpr,
		PKParamIdx:     pkParamIdx,
		HasStaticPK:    hasStaticPK,
		StaticPKVal:    staticPKVal,
		PKColType:      pkColType,
		OutInfo:        outInfo,
		OutputCols:     outputCols,
	}, nil
}

func resolveDMLParamStorageValue(paramVals []storage.Value, paramStrs []string, idx int, targetType storage.DataType) storage.Value {
	if idx >= 0 && idx < len(paramVals) {
		v := paramVals[idx]
		if v.IsNull {
			return storage.NullValue(targetType)
		}
		if v.Type == targetType {
			return v
		}
		switch targetType {
		case storage.TypeVarChar:
			if v.Type == storage.TypeVarChar {
				return storage.StringValue(v.SVal)
			}
		case storage.TypeInt:
			if v.Type == storage.TypeInt {
				return v
			}
		}
		return ConvertValue(v.Interface(), targetType)
	}
	if idx >= 0 && idx < len(paramStrs) {
		return planner.ParseValueToType(paramStrs[idx], targetType)
	}
	return storage.NullValue(targetType)
}

func extractPreparedDMLKey(plan *PreparedDMLPlan, paramVals []storage.Value, paramStrs []string) ([]byte, bool) {
	if plan == nil {
		return nil, false
	}
	if plan.PKParamIdx >= 0 && (plan.PKParamIdx < len(paramVals) || plan.PKParamIdx < len(paramStrs)) {
		pkVal := resolveDMLParamStorageValue(paramVals, paramStrs, plan.PKParamIdx, plan.PKColType)
		if !pkVal.IsNull {
			return []byte(pkVal.String()), true
		}
	} else if plan.HasStaticPK && !plan.StaticPKVal.IsNull {
		return []byte(plan.StaticPKVal.String()), true
	}
	return nil, false
}

// ExecutePreparedDMLPlan executes a pre-validated, pre-parsed PreparedDMLPlan with bound
// parameters, bypassing SQL string substitution, re-parsing, and schema scope allocation.
// Top-level autocommit executions use RowLockQueue + spin/yield conflict retry; explicit
// transactions fail fast without auto-retrying.
func (s *Coordinator) ExecutePreparedDMLPlan(sessID string, plan *PreparedDMLPlan, paramVals []storage.Value, paramStrs []string) (*QueryResult, error) {
	if s == nil || plan == nil || plan.Schema == nil {
		return nil, fmt.Errorf("invalid prepared DML plan")
	}
	if s.SchemaVersion() != plan.SchemaVersion {
		return nil, fmt.Errorf("prepared DML plan stale")
	}

	if sessID == "" {
		sessID = "default"
	}
	cs, err := s.GetOrCreateSession(sessID)
	if err != nil {
		return nil, err
	}
	cs.Mu.Lock()
	if err := cs.beginActiveQueryLocked(); err != nil {
		cs.Mu.Unlock()
		return nil, err
	}
	cs.Mu.Unlock()
	defer cs.endActiveQuery()
	if cs.TxMgr != nil {
		cs.TxMgr.Lock()
		defer cs.TxMgr.Unlock()
	}
	if s.IsReadOnly() {
		return nil, fmt.Errorf("cannot execute UPDATE in read-only replica mode")
	}
	if cs != nil && cs.TxMgr != nil && cs.TxMgr.IsReadOnly() {
		return nil, storage.ErrReadOnlyTransaction
	}
	if err := s.checkTableAccess(cs, plan.TableName, auth.PrivUpdate); err != nil {
		return nil, err
	}

	// Explicit transaction: execute once without auto-retry.
	if cs != nil && cs.Tx() != nil {
		return s.execPreparedDMLPlanOnce(cs, plan, paramVals, paramStrs)
	}

	// Top-level autocommit transaction: bounded conflict retry with RowLockQueue hotspot serialization.
	maxRetries := 0
	if budget := int(s.maxConflictSpinRetries.Load()); budget > 0 {
		maxRetries = budget
	}

	var lockPKBytes []byte
	hasLockKey := false
	if maxRetries > 0 && s.rowLockQueue != nil {
		lockPKBytes, hasLockKey = extractPreparedDMLKey(plan, paramVals, paramStrs)
	}

	var heldLock storage.RowLockToken
	defer func() {
		if s.rowLockQueue != nil {
			s.rowLockQueue.Release(heldLock)
		}
	}()

	effectiveMaxRetries := maxRetries
	var commitsAtStart int64
	if m := s.Metrics(); m != nil {
		commitsAtStart = m.TransactionsCommit()
	}

	qCtx := cs.GetQueryContext()
	var res *QueryResult
	for attempt := 0; attempt <= effectiveMaxRetries; attempt++ {
		if attempt == 0 && hasLockKey {
			tok, lockErr := s.rowLockQueue.AcquireProactive(qCtx, plan.TableName, lockPKBytes, storage.DefaultRowLockTimeout)
			if lockErr != nil {
				return nil, lockErr
			}
			heldLock = tok
		}
		if attempt > 0 {
			if s.Metrics() != nil {
				s.Metrics().RecordConflictRetry()
			}
			if waitErr := storage.WaitConflictRetryBackoff(qCtx, heldLock, attempt); waitErr != nil {
				return nil, waitErr
			}
		}

		res, err = s.execPreparedDMLPlanOnce(cs, plan, paramVals, paramStrs)
		if err == nil {
			if attempt > 0 && s.Metrics() != nil {
				s.Metrics().RecordConflictRetryRecovered()
			}
			return res, nil
		}
		if !storage.IsWriteConflict(err) {
			return nil, err
		}
		if attempt == 0 && !heldLock.Acquired() && hasLockKey {
			tok, lockErr := s.rowLockQueue.Acquire(qCtx, plan.TableName, lockPKBytes, storage.DefaultRowLockTimeout)
			if lockErr != nil {
				return nil, lockErr
			}
			heldLock = tok
		}
		if s.rowLockQueue.ShouldExtendRetry(heldLock, s.Metrics() != nil && s.Metrics().TransactionsCommit() > commitsAtStart) && effectiveMaxRetries == maxRetries {
			effectiveMaxRetries = maxRetries + 48
		}
		if attempt == effectiveMaxRetries && maxRetries > 0 && s.Metrics() != nil {
			s.Metrics().RecordConflictRetryExhausted()
		}
	}
	return nil, err
}

func (s *Coordinator) execPreparedDMLPlanOnce(cs *ClientSession, plan *PreparedDMLPlan, paramVals []storage.Value, paramStrs []string) (*QueryResult, error) {

	var tx storage.Transaction
	var closeFn func()
	isEphemeral := false
	isExplicitTx := false
	if cs != nil && cs.Tx() != nil {
		tx = wrapSessionTx(cs, cs.Tx())
		isExplicitTx = true
	} else {
		session, cfn, err := s.acquireSessionForQuery(cs)
		if err != nil {
			return nil, err
		}
		closeFn = cfn
		t, err := session.BeginTx(cs.TxOptions())
		if err != nil {
			if closeFn != nil {
				closeFn()
			}
			return nil, err
		}
		tx = wrapSessionTx(cs, t)
		isEphemeral = true
	}

	rollbackEphemeral := func() {
		if isEphemeral && tx != nil {
			_ = tx.Rollback()
			if closeFn != nil {
				closeFn()
			}
		}
	}

	var cursor storage.Cursor
	if plan.PKParamIdx >= 0 && (plan.PKParamIdx < len(paramVals) || plan.PKParamIdx < len(paramStrs)) {
		pkVal := resolveDMLParamStorageValue(paramVals, paramStrs, plan.PKParamIdx, plan.PKColType)
		rec, getErr := tx.Get(plan.TableName, pkVal)
		if getErr == nil && rec != nil && s.engine != nil {
			if sch, gErr := s.engine.GetTable(plan.TableName); gErr == nil && sch != nil && sch.TTLColumn != "" {
				if isRecordExpired(rec, sch.TTLColumn, time.Now().UTC()) {
					getErr = storage.ErrKeyNotFound
					rec = nil
				}
			}
		}
		if getErr == nil && rec != nil {
			cursor = &singleRecordCursor{rec: rec}
		} else if errors.Is(getErr, storage.ErrKeyNotFound) || (getErr == nil && rec == nil) {
			cursor = &singleRecordCursor{done: true}
		} else {
			rollbackEphemeral()
			return nil, getErr
		}
	} else if plan.HasStaticPK {
		rec, getErr := tx.Get(plan.TableName, plan.StaticPKVal)
		if getErr == nil && rec != nil && s.engine != nil {
			if sch, gErr := s.engine.GetTable(plan.TableName); gErr == nil && sch != nil && sch.TTLColumn != "" {
				if isRecordExpired(rec, sch.TTLColumn, time.Now().UTC()) {
					getErr = storage.ErrKeyNotFound
					rec = nil
				}
			}
		}
		if getErr == nil && rec != nil {
			cursor = &singleRecordCursor{rec: rec}
		} else if errors.Is(getErr, storage.ErrKeyNotFound) || (getErr == nil && rec == nil) {
			cursor = &singleRecordCursor{done: true}
		} else {
			rollbackEphemeral()
			return nil, getErr
		}
	} else {
		var scanErr error
		cursor, scanErr = (&sessionTxWrapper{Transaction: tx, cs: cs}).Scan(plan.TableName)
		if scanErr != nil {
			rollbackEphemeral()
			return nil, scanErr
		}
	}

	type updateEntry struct {
		pk   storage.Value
		rec  storage.Record
		orig storage.Record
	}
	var toUpdate []updateEntry
	var scanErr error
	nParams := len(paramVals)
	if len(paramStrs) > nParams {
		nParams = len(paramStrs)
	}

	for cursor.Next() {
		rec, recErr := cursor.Record()
		if recErr != nil {
			scanErr = fmt.Errorf("failed to read record during UPDATE scan: %w", recErr)
			break
		}

		rMap := make(map[string]any, len(rec)+nParams)
		for k, v := range rec {
			rMap[k] = formatStorageValue(v)
		}
		for i := 0; i < nParams; i++ {
			var pVal any
			if i < len(paramVals) {
				if paramVals[i].IsNull {
					pVal = nil
				} else {
					pVal = paramVals[i]
				}
			} else if i < len(paramStrs) {
				pVal = paramStrs[i]
			}
			rMap["$"+strconv.Itoa(i+1)] = pVal
			rMap["@p"+strconv.Itoa(i+1)] = pVal
		}

		if plan.WhereExpr != nil {
			matches, wErr := proc.EvalBoolExprWithErr(plan.WhereExpr, rMap, nil)
			if wErr != nil {
				scanErr = wErr
				break
			}
			if !matches {
				continue
			}
		}

		pkVal, hasPK := plan.Schema.ResolveRecordPK(rec)
		if !hasPK {
			scanErr = fmt.Errorf("table %q has no primary key to identify row for update", plan.TableName)
			break
		}

		origSnapshot := rec.Clone()
		recUpdates := make(storage.Record, len(plan.SetAssignments))
		var evalErr error
		for _, a := range plan.SetAssignments {
			resVal, eErr := proc.EvalUpdateRowExpr(a.Expr, rMap, nil)
			if eErr != nil {
				evalErr = eErr
				break
			}
			if resVal == nil {
				recUpdates.Set(a.ColName, storage.NullValue(a.TargetType))
			} else {
				recUpdates.Set(a.ColName, ConvertValue(resVal, a.TargetType))
			}
		}
		if evalErr != nil {
			scanErr = evalErr
			break
		}

		toUpdate = append(toUpdate, updateEntry{pk: pkVal, rec: recUpdates, orig: origSnapshot})
	}
	if scanErr == nil {
		scanErr = cursor.Err()
	}
	_ = cursor.Close()

	if scanErr != nil {
		rollbackEphemeral()
		return nil, scanErr
	}

	var outputRows []map[string]any
	var outputVals [][]any
	updatedCount := int64(0)
	var updateErr error
	hasStmtSP := false
	if isExplicitTx {
		hasStmtSP = s.beginStmtSavepoint(cs)
	}

	for _, item := range toUpdate {
		s.applyBeforePGTriggers(plan.TableName, "UPDATE", plan.Schema, item.rec, item.orig)
		if plan.Schema.HasCheckConstraints() {
			merged := item.orig.Clone()
			for k, v := range item.rec {
				merged[k] = v
			}
			if err := proc.ValidateRecordChecks(plan.Schema, merged); err != nil {
				updateErr = fmt.Errorf("check constraint violation on %q: %w", plan.TableName, err)
				break
			}
		}
		if err := tx.Update(plan.TableName, item.pk, item.rec); err != nil {
			if isEphemeral && storage.IsWriteConflict(err) {
				updateErr = err
				break
			}
			if errors.Is(err, storage.ErrKeyExists) || errors.Is(err, storage.ErrUniqueViolation) {
				updateErr = fmt.Errorf("duplicate key value violates unique constraint on %q: %w", plan.TableName, err)
				break
			}
			updateErr = fmt.Errorf("update row error: %w", err)
			break
		}
		if len(plan.OutInfo.Projs) > 0 {
			newRec := make(storage.Record, len(item.orig))
			for k, v := range item.orig {
				newRec[k] = v
			}
			for k, v := range item.rec {
				newRec[k] = v
			}
			if err := s.routeOutputRowDirect(tx, plan.OutInfo, item.orig, newRec, plan.Schema, cs, &outputRows, &outputVals); err != nil {
				updateErr = err
				break
			}
		}
		updatedCount++
	}

	if updateErr != nil {
		if isExplicitTx {
			s.rollbackStmtSavepoint(cs, hasStmtSP)
		}
		rollbackEphemeral()
		return nil, updateErr
	}
	if isExplicitTx {
		s.releaseStmtSavepoint(cs, hasStmtSP)
	}
	if isEphemeral {
		if err := tx.Commit(); err != nil {
			if closeFn != nil {
				closeFn()
			}
			return nil, fmt.Errorf("commit error: %w", err)
		}
		if closeFn != nil {
			closeFn()
		}
	}

	res := &QueryResult{
		Success:      true,
		Command:      fmt.Sprintf("UPDATE %d", updatedCount),
		RowsAffected: updatedCount,
	}
	if len(plan.OutInfo.Projs) > 0 {
		res.Columns = plan.OutputCols
		res.Rows = outputRows
		res.Values = outputVals
	}
	return res, nil
}
