package engine

import (
	"context"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/execution"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// PreparedSelectPlan caches the parsed QueryInfo and optimized PlanNode for a parameterized
// SELECT query so repeated Execute calls bypass lexing, parsing, scope validation, and planning.
type PreparedSelectPlan struct {
	NormalizedSQL string
	QueryInfo     *planner.QueryInfo
	Plan          *planner.PlanNode
	TableNames    []string
	SchemaVersion uint64
}

// PrepareSelectPlan analyzes and plans a read-only SELECT query once for reuse across
// PGWire ('P'/'E') and TDS (sp_prepare/sp_prepexec/sp_execute) prepared statement executions.
// Returns (nil, nil) if the query requires dynamic SQL fallback (e.g. derived tables, TVFs, subqueries).
func (s *Coordinator) PrepareSelectPlan(rawQuery string) (*PreparedSelectPlan, error) {
	return s.PrepareSelectPlanForDialect(rawQuery, DialectDefault)
}

// PrepareSelectPlanForDialect analyzes and plans a read-only SELECT query for a specific dialect.
func (s *Coordinator) PrepareSelectPlanForDialect(rawQuery string, dialect Dialect) (*PreparedSelectPlan, error) {
	if s == nil {
		return nil, nil
	}
	cleaned := StripLeadingComments(rawQuery)
	trimmed := strings.TrimRight(strings.TrimSpace(cleaned), ";")
	if trimmed == "" || !sqlutil.HasPrefixKeyword(trimmed, "SELECT") {
		return nil, nil
	}
	if strings.ContainsRune(trimmed, ';') || strings.ContainsRune(trimmed, '#') {
		return nil, nil
	}
	if sqlutil.FindTopLevelKeyword(trimmed, "FROM") == -1 ||
		sqlutil.FindTopLevelKeyword(trimmed, "INTO") != -1 ||
		sqlutil.FindTopLevelKeyword(trimmed, "UNION") != -1 ||
		sqlutil.FindTopLevelKeyword(trimmed, "INTERSECT") != -1 ||
		sqlutil.FindTopLevelKeyword(trimmed, "EXCEPT") != -1 {
		return nil, nil
	}

	qc, toks := proc.TokenizeWithCharacteristics(trimmed)
	proc.PutTokenBuffer(toks)
	if qc.HasApply && hasApply(trimmed) {
		return nil, nil
	}
	if qc.HasParens && (hasDerivedTables(trimmed) || isStringSplitSelect(trimmed) || isOpenJsonSelect(trimmed) || isJsonbArrayElementsSelect(trimmed)) {
		return nil, nil
	}

	normalized := sqlutil.TranslatePgParamsToAtParams(trimmed)
	p := s.newPlannerForSession(nil)
	if dialect == DialectPostgres {
		p.Dialect = int(DialectPostgres)
	}
	qInfo, parseErr := p.ParseSelect(normalized)
	if parseErr != nil || qInfo == nil {
		return nil, nil
	}
	if dialect == DialectPostgres {
		qInfo.IsPostgres = true
	}
	if strings.Contains(qInfo.TableName, "(") {
		return nil, nil
	}

	tableName := cleanIdentifier(qInfo.TableName)
	if tableName == "" || s.isVirtualCatalogTable(tableName) || isScalarFromFunction(tableName) {
		return nil, nil
	}
	if qInfo.Distinct && (qInfo.LimitCount >= 0 || qInfo.OffsetCount > 0 || qInfo.IsTopPercent) {
		return nil, nil
	}
	if sqlutil.ContainsKeyword(qInfo.WhereClause, "EXISTS", true) || sqlutil.ContainsKeyword(qInfo.WhereClause, "SELECT", true) {
		return nil, nil
	}
	for _, proj := range qInfo.Projections {
		if sqlutil.ContainsKeyword(proj, "SELECT", true) {
			return nil, nil
		}
	}

	if err := p.DecorrelateSubqueries(qInfo, func(tbl string) bool {
		_, err := s.getTable(nil, cleanIdentifier(tbl))
		return err == nil
	}); err != nil {
		return nil, nil
	}

	if qInfo.WhereClause != "" {
		if err := ValidateWhereClause(qInfo.WhereClause); err != nil {
			return nil, nil
		}
	}
	if qInfo.HavingClause != "" {
		if err := ValidateWhereClause(qInfo.HavingClause); err != nil {
			return nil, nil
		}
	}
	if qInfo.OrderByClause != "" {
		if err := ValidateOrderByClause(qInfo.OrderByClause); err != nil {
			return nil, nil
		}
	}
	if len(qInfo.GroupByCols) > 0 {
		if err := ValidateGroupByClause(strings.Join(qInfo.GroupByCols, ", ")); err != nil {
			return nil, nil
		}
	}

	leftSchema, err := s.getTable(nil, tableName)
	if err != nil || leftSchema == nil {
		return nil, nil
	}

	tableNames := []string{tableName}
	rightSchemas := make(map[string]*storage.TableSchema)
	var joins []*planner.JoinInfo
	if len(qInfo.Joins) > 0 {
		joins = qInfo.Joins
	} else if qInfo.Join != nil {
		joins = []*planner.JoinInfo{qInfo.Join}
	}

	for _, j := range joins {
		rightTable := cleanIdentifier(j.Table)
		rSchema, err := s.getTable(nil, rightTable)
		if err != nil || rSchema == nil {
			return nil, nil
		}
		tableNames = append(tableNames, j.Table)
		rightSchemas[j.Table] = rSchema
		rightSchemas[rightTable] = rSchema
		if j.Alias != "" {
			rightSchemas[j.Alias] = rSchema
			rightSchemas[cleanIdentifier(j.Alias)] = rSchema
		}
	}

	var allVolcanoSchemas []*storage.TableSchema
	allVolcanoSchemas = append(allVolcanoSchemas, leftSchema)
	var allJoinSchemas []*storage.TableSchema
	allJoinSchemas = append(allJoinSchemas, leftSchema)
	for _, j := range joins {
		if rSchema := rightSchemas[j.Table]; rSchema != nil {
			allJoinSchemas = append(allJoinSchemas, rSchema)
			if !strings.EqualFold(j.Type, "SEMI") && !strings.EqualFold(j.Type, "ANTI") && !strings.EqualFold(j.Type, "ANTI_NULL_AWARE") {
				allVolcanoSchemas = append(allVolcanoSchemas, rSchema)
			}
		}
	}

	if err := ValidateSelectScope(qInfo, allVolcanoSchemas, allJoinSchemas); err != nil {
		return nil, nil
	}

	var leftStats *planner.TableStats
	rightStats := make(map[string]*planner.TableStats)
	if s.catalog != nil {
		leftStats, _ = s.catalog.GetTableStats(tableName)
		for _, j := range joins {
			rTable := cleanIdentifier(j.Table)
			if st, ok := s.catalog.GetTableStats(rTable); ok && st != nil {
				rightStats[j.Table] = st
				rightStats[rTable] = st
				if j.Alias != "" {
					rightStats[j.Alias] = st
					rightStats[cleanIdentifier(j.Alias)] = st
				}
			}
		}
	}

	plan := p.BuildMultiJoinPlanWithStats(qInfo, leftSchema, leftStats, rightSchemas, rightStats)
	if plan == nil {
		return nil, nil
	}

	return &PreparedSelectPlan{
		NormalizedSQL: normalized,
		QueryInfo:     qInfo,
		Plan:          plan,
		TableNames:    tableNames,
		SchemaVersion: s.SchemaVersion(),
	}, nil
}

// ExecutePreparedSelectPlan executes a pre-planned SELECT using bound parameter values without
// re-lexing, re-parsing, or re-planning the query.
func (s *Coordinator) ExecutePreparedSelectPlan(sessID string, prep *PreparedSelectPlan, paramNames []string, paramVals []storage.Value, paramStrs []string) (retRes *QueryResult, retErr error) {
	if s == nil || prep == nil || prep.Plan == nil || prep.QueryInfo == nil {
		return nil, fmt.Errorf("invalid prepared select plan")
	}

	start := time.Now()
	if sessID == "" {
		sessID = "default"
	}
	cs, err := s.GetOrCreateSession(sessID)
	if err != nil {
		return nil, err
	}

	cs.Mu.Lock()
	_, hasQT := cs.Vars["query_timeout"]
	_, hasST := cs.Vars["statement_timeout"]
	canFast := cs.Tx() == nil && !cs.IsTxFailed() && !hasQT && !hasST && cs.activeQueries == 0 && len(cs.TempTableMap) == 0
	cs.Mu.Unlock()

	if !canFast {
		if s.Pool() != nil {
			if err := s.Pool().AcquireWorker(context.Background()); err != nil {
				return nil, err
			}
			defer s.Pool().ReleaseWorker()
		}
		if cs.TxMgr != nil {
			cs.TxMgr.Lock()
			defer cs.TxMgr.Unlock()
		}
	}

	defer func() {
		if r := recover(); r != nil {
			stack := string(debug.Stack())
			log.Printf("[PANIC-RECOVERY] session %s recovered from prepared-select panic: %v\n%s", cs.ID, r, stack)
			cs.Mu.Lock()
			cs.setLastErrorLocked(int64(50000))
			cs.Mu.Unlock()
			err := fmt.Errorf("internal engine panic during query execution: %v", r)
			retErr = err
			retRes = &QueryResult{Success: false, Error: err.Error()}
		}
	}()

	for _, tbl := range prep.TableNames {
		if err := s.checkTableAccess(cs, tbl, auth.PrivSelect); err != nil {
			return nil, err
		}
	}

	var tx storage.Transaction
	if cs.Tx() != nil {
		tx = wrapSessionTx(cs, cs.Tx())
	} else {
		session, closeFn, err := s.acquireSessionForQuery(cs)
		if err != nil {
			return nil, err
		}
		defer closeFn()

		t, err := session.BeginTx(storage.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, err
		}
		tx = wrapSessionTx(cs, t)
		defer tx.Rollback()
	}

	opts := execution.DefaultExecutorOptions()
	arena := storage.GetArena()
	defer storage.PutArena(arena)
	opts.Arena = arena
	if wm := s.DefaultWorkMem(); wm > 0 {
		opts.WorkMem = wm
	}

	vars := cs.EvalContextMap()
	if vars == nil {
		vars = make(map[string]any, max(len(paramVals), len(paramStrs))*4+4)
	}
	numParams := max(len(paramVals), len(paramStrs))
	for i := 0; i < numParams; i++ {
		var val any
		if i < len(paramVals) && paramVals[i].Type != storage.TypeUnknown {
			if !paramVals[i].IsNull {
				val = paramVals[i]
			}
		} else if i < len(paramStrs) {
			if !strings.EqualFold(paramStrs[i], "NULL") {
				val = paramStrs[i]
			}
		}

		pName := fmt.Sprintf("p%d", i+1)
		atName := "@" + pName
		vars[pName] = val
		vars[atName] = val

		if i < len(paramNames) && paramNames[i] != "" {
			clean := strings.TrimPrefix(paramNames[i], "@")
			vars[clean] = val
			vars["@"+clean] = val
			lower := strings.ToLower(clean)
			vars[lower] = val
			vars["@"+lower] = val
		}
	}
	opts.SessionVars = vars

	ctx := cs.GetQueryContext()
	opts.SubqueryExecutor = s.buildSubqueryExecutor(ctx, cs)
	plan := prep.Plan.Clone()
	res, err := s.runVolcanoPlan(ctx, plan, tx, cs, prep.QueryInfo, opts, start)

	cs.Mu.Lock()
	if err != nil {
		cs.setLastErrorLocked(int64(50000))
	} else {
		cs.setLastErrorLocked(int64(0))
	}
	cs.Mu.Unlock()

	if m := s.Metrics(); m != nil {
		isErr := (err != nil) || (res != nil && !res.Success)
		m.RecordQuery("SELECT", time.Since(start), isErr, false)
	}
	return res, err
}
