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
	NormalizedSQL  string
	QueryInfo      *planner.QueryInfo
	Plan           *planner.PlanNode
	TableNames     []string
	SchemaVersion  uint64
	HasSessionVars bool
}

var precomputedParamKeys [64]struct {
	p      string
	at     string
	dollar string
}

func init() {
	for i := 0; i < len(precomputedParamKeys); i++ {
		n := i + 1
		p := fmt.Sprintf("p%d", n)
		precomputedParamKeys[i] = struct {
			p      string
			at     string
			dollar string
		}{
			p:      p,
			at:     "@" + p,
			dollar: fmt.Sprintf("$%d", n),
		}
	}
}

func positionalParamNames(idx int) (pName, atName, dollarName string) {
	if idx >= 0 && idx < len(precomputedParamKeys) {
		k := precomputedParamKeys[idx]
		return k.p, k.at, k.dollar
	}
	p := fmt.Sprintf("p%d", idx+1)
	return p, "@" + p, fmt.Sprintf("$%d", idx+1)
}

func hasNonParamSessionVars(sql string) bool {
	inSingle := false
	inDouble := false
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if c == '\'' {
			inSingle = true
			continue
		}
		if c == '"' {
			inDouble = true
			continue
		}
		if c != '@' {
			continue
		}
		if i+1 >= len(sql) {
			continue
		}
		if sql[i+1] == '@' {
			return true
		}
		// Allow @p1, @p2, ... positional markers without triggering full EvalContextMap copy
		if (sql[i+1] == 'p' || sql[i+1] == 'P') && i+2 < len(sql) && sql[i+2] >= '0' && sql[i+2] <= '9' {
			j := i + 2
			for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}
			if j >= len(sql) || !((sql[j] >= 'a' && sql[j] <= 'z') || (sql[j] >= 'A' && sql[j] <= 'Z') || sql[j] == '_') {
				i = j - 1
				continue
			}
		}
		return true
	}
	return false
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
	if parseErr != nil {
		return nil, parseErr
	}
	if qInfo == nil {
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
		return nil, err
	}

	if qInfo.WhereClause != "" {
		if err := ValidateWhereClause(qInfo.WhereClause); err != nil {
			return nil, err
		}
	}
	if qInfo.HavingClause != "" {
		if err := ValidateWhereClause(qInfo.HavingClause); err != nil {
			return nil, err
		}
	}
	if qInfo.OrderByClause != "" {
		if err := ValidateOrderByClause(qInfo.OrderByClause); err != nil {
			return nil, err
		}
	}
	if len(qInfo.GroupByCols) > 0 {
		if err := ValidateGroupByClause(strings.Join(qInfo.GroupByCols, ", ")); err != nil {
			return nil, err
		}
	}

	leftSchema, err := s.getTable(nil, tableName)
	if err != nil {
		return nil, err
	}
	if leftSchema == nil {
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
		if err != nil {
			return nil, err
		}
		if rSchema == nil {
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
		return nil, err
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
		NormalizedSQL:  normalized,
		QueryInfo:      qInfo,
		Plan:           plan,
		TableNames:     tableNames,
		SchemaVersion:  s.SchemaVersion(),
		HasSessionVars: hasNonParamSessionVars(normalized),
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

	canFast := false
	hasCustomVars := false
	isPG := false
	if cs.TxMgr == nil || cs.TxMgr.TryLock() {
		cs.Mu.Lock()
		if err := cs.beginActiveQueryLocked(); err != nil {
			cs.Mu.Unlock()
			if cs.TxMgr != nil {
				cs.TxMgr.Unlock()
			}
			return nil, err
		}
		_, hasQT := cs.Vars["query_timeout"]
		_, hasST := cs.Vars["statement_timeout"]
		hasCustomVars = len(cs.Vars) > 0
		isPG = cs.Dialect == DialectPostgres
		canFast = cs.Tx() == nil && !cs.IsTxFailed() && !hasQT && !hasST && cs.activeQueries == 1 && len(cs.TempTableMap) == 0
		cs.Mu.Unlock()
		if cs.TxMgr != nil {
			cs.TxMgr.Unlock()
		}
	} else {
		cs.Mu.Lock()
		if err := cs.beginActiveQueryLocked(); err != nil {
			cs.Mu.Unlock()
			return nil, err
		}
		hasCustomVars = len(cs.Vars) > 0
		isPG = cs.Dialect == DialectPostgres
		cs.Mu.Unlock()
	}
	defer cs.endActiveQuery()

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
		defer func() { _ = tx.Rollback() }()
	}

	opts := execution.DefaultExecutorOptions()
	arena := storage.GetArena()
	defer storage.PutArena(arena)
	opts.Arena = arena
	if wm := resolveSessionWorkMem(cs, s.DefaultWorkMem()); wm > 0 {
		opts.WorkMem = wm
	}

	numParams := max(len(paramVals), len(paramStrs))
	var vars map[string]any
	if prep.HasSessionVars || hasCustomVars {
		vars = cs.EvalContextMap()
	}
	if vars == nil {
		capHint := numParams*2 + 1
		if len(paramNames) > 0 {
			capHint = numParams*4 + 4
		}
		vars = make(map[string]any, capHint)
		if isPG {
			vars["__postgres_compat__"] = true
		}
	}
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

		pName, atName, _ := positionalParamNames(i)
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
	res, err := s.runVolcanoPlan(ctx, prep.Plan, tx, cs, prep.QueryInfo, opts, start)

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
