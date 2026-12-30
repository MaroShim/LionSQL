package engine

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/catalog/virtual"
	"lionsql/pkg/execution"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func (s *Coordinator) execVolcanoSelect(qInfo *planner.QueryInfo, start time.Time, cs *ClientSession) (*QueryResult, error) {
	p := s.newPlannerForSession(cs)
	if err := p.DecorrelateSubqueries(qInfo, func(tbl string) bool {
		_, err := s.getTable(cs, cleanIdentifier(tbl))
		return err == nil
	}); err != nil {
		return nil, err
	}
	if err := s.rewriteQueryInfoTableNames(cs, qInfo); err != nil {
		return nil, err
	}

	outerNames := []string{cleanIdentifier(qInfo.TableName)}
	if qInfo.TableAlias != "" {
		outerNames = append(outerNames, cleanIdentifier(qInfo.TableAlias))
	}
	var collectJoinNames func(j *planner.JoinInfo)
	collectJoinNames = func(j *planner.JoinInfo) {
		if j == nil {
			return
		}
		if j.Table != "" {
			outerNames = append(outerNames, cleanIdentifier(j.Table))
		}
		if j.Alias != "" {
			outerNames = append(outerNames, cleanIdentifier(j.Alias))
		}
		for _, nj := range j.Nested {
			collectJoinNames(nj)
		}
	}
	for _, j := range qInfo.Joins {
		collectJoinNames(j)
	}
	if qInfo.Join != nil {
		if qInfo.Join.Table != "" {
			outerNames = append(outerNames, cleanIdentifier(qInfo.Join.Table))
		}
		if qInfo.Join.Alias != "" {
			outerNames = append(outerNames, cleanIdentifier(qInfo.Join.Alias))
		}
	}
	if qInfo.WhereClause != "" {
		if err := ValidateWhereClause(qInfo.WhereClause); err != nil {
			return nil, err
		}
		resolved, err := s.resolveSubqueriesWithSession(qInfo.WhereClause, cs, outerNames...)
		if err != nil {
			return nil, err
		}
		qInfo.WhereClause = resolved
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

	for i, proj := range qInfo.Projections {
		if sqlutil.ContainsKeyword(proj, "SELECT", true) && sqlutil.FindTopLevelChar(proj, '(') != -1 {
			resolved, err := s.resolveSubqueriesWithSession(proj, cs, outerNames...)
			if err != nil {
				return nil, err
			}
			if resolved != proj {
				qInfo.Projections[i] = resolved
			}
		}
	}

	leftTable := cleanIdentifier(qInfo.TableName)
	leftSchema, err := s.getTable(cs, leftTable)
	if err != nil {
		return nil, fmt.Errorf("table %q not found: %w", leftTable, err)
	}

	rightSchemas := make(map[string]*storage.TableSchema)
	var joins []*planner.JoinInfo
	if len(qInfo.Joins) > 0 {
		joins = qInfo.Joins
	} else if qInfo.Join != nil {
		joins = []*planner.JoinInfo{qInfo.Join}
	}

	var collectJoinRightSchemas func(j *planner.JoinInfo) error
	collectJoinRightSchemas = func(j *planner.JoinInfo) error {
		if j == nil {
			return nil
		}
		rightTable := cleanIdentifier(j.Table)
		rSchema, err := s.getTable(cs, rightTable)
		if err != nil {
			return fmt.Errorf("table %q not found: %w", rightTable, err)
		}
		rightSchemas[j.Table] = rSchema
		rightSchemas[rightTable] = rSchema
		if j.Alias != "" {
			rightSchemas[j.Alias] = rSchema
			rightSchemas[cleanIdentifier(j.Alias)] = rSchema
		}
		for _, nj := range j.Nested {
			if err := collectJoinRightSchemas(nj); err != nil {
				return err
			}
		}
		return nil
	}
	for _, j := range joins {
		if err := collectJoinRightSchemas(j); err != nil {
			return nil, err
		}
	}

	var allVolcanoSchemas []*storage.TableSchema
	if leftSchema != nil {
		allVolcanoSchemas = append(allVolcanoSchemas, leftSchema)
	}
	var allJoinSchemas []*storage.TableSchema
	if leftSchema != nil {
		allJoinSchemas = append(allJoinSchemas, leftSchema)
	}
	var appendJoinSchemas func(j *planner.JoinInfo)
	appendJoinSchemas = func(j *planner.JoinInfo) {
		if j == nil {
			return
		}
		if rSchema := rightSchemas[j.Table]; rSchema != nil {
			allJoinSchemas = append(allJoinSchemas, rSchema)
		}
		if !strings.EqualFold(j.Type, "SEMI") && !strings.EqualFold(j.Type, "ANTI") && !strings.EqualFold(j.Type, "ANTI_NULL_AWARE") {
			if rSchema := rightSchemas[j.Table]; rSchema != nil {
				allVolcanoSchemas = append(allVolcanoSchemas, rSchema)
			}
		}
		for _, nj := range j.Nested {
			appendJoinSchemas(nj)
		}
	}
	for _, j := range joins {
		appendJoinSchemas(j)
	}
	if cs != nil && cs.IsPostgres() {
		qInfo.IsPostgres = true
	}
	expandRowToJSONProjections(qInfo, allVolcanoSchemas)
	if err := ValidateSelectScope(qInfo, allVolcanoSchemas, allJoinSchemas); err != nil {
		return nil, err
	}

	var tx storage.Transaction
	if cs != nil && cs.Tx() != nil {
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

	var leftStats *planner.TableStats
	rightStats := make(map[string]*planner.TableStats)
	if s.catalog != nil {
		leftStats, _ = s.catalog.GetTableStats(leftTable)
		var collectJoinStats func(j *planner.JoinInfo)
		collectJoinStats = func(j *planner.JoinInfo) {
			if j == nil {
				return
			}
			rTable := cleanIdentifier(j.Table)
			if st, ok := s.catalog.GetTableStats(rTable); ok && st != nil {
				rightStats[j.Table] = st
				rightStats[rTable] = st
				if j.Alias != "" {
					rightStats[j.Alias] = st
					rightStats[cleanIdentifier(j.Alias)] = st
				}
			}
			for _, nj := range j.Nested {
				collectJoinStats(nj)
			}
		}
		for _, j := range joins {
			collectJoinStats(j)
		}
	}
	planQInfo := qInfo
	if qInfo.Distinct && !qInfo.IsTopPercent && (qInfo.LimitCount >= 0 || qInfo.OffsetCount > 0) {
		qCopy := *qInfo
		qCopy.LimitCount = -1
		qCopy.OffsetCount = 0
		planQInfo = &qCopy
	}
	plan := p.BuildMultiJoinPlanWithStats(planQInfo, leftSchema, leftStats, rightSchemas, rightStats)

	opts := execution.DefaultExecutorOptions()
	arena := storage.GetArena()
	defer storage.PutArena(arena)
	opts.Arena = arena

	if wm := resolveSessionWorkMem(cs, s.DefaultWorkMem()); wm > 0 {
		opts.WorkMem = wm
	}
	if cs != nil {
		opts.SessionVars = cs.EvalContextMap()
	}

	ctx := cs.GetQueryContext()

	opts.SubqueryExecutor = s.buildSubqueryExecutor(ctx, cs)
	return s.runVolcanoPlan(ctx, plan, tx, cs, qInfo, opts, start)
}

func (s *Coordinator) buildSubqueryExecutor(ctx context.Context, cs *ClientSession) func(sql string) ([]map[string]any, []string, error) {
	type subqueryMemoEntry struct {
		rows []map[string]any
		cols []string
		err  error
	}

	const maxSubqueryMemoEntries = 4096
	var memoMu sync.RWMutex
	subMemo := make(map[string]subqueryMemoEntry, 64)

	return func(sql string) ([]map[string]any, []string, error) {
		sessID := "default"
		if cs != nil {
			sessID = cs.ID
		}
		rawExec := func(q string) ([]map[string]any, []string, error) {
			res, err := s.ExecuteSessionSQLContext(context.WithValue(ctx, reentrantQueryKey{}, true), sessID, q)
			if err != nil {
				return nil, nil, err
			}
			rows := res.Rows
			if len(rows) == 0 && len(res.Values) > 0 {
				rows = make([]map[string]any, len(res.Values))
				for ri, rv := range res.Values {
					m := make(map[string]any, len(res.Columns))
					for ci, col := range res.Columns {
						if ci < len(rv) {
							m[col] = rv[ci]
						}
					}
					rows[ri] = m
				}
			}
			return rows, res.Columns, nil
		}

		if sqlutil.IsVolatileSubquery(sql) {
			return rawExec(sql)
		}

		memoMu.RLock()
		if entry, ok := subMemo[sql]; ok {
			memoMu.RUnlock()
			return entry.rows, entry.cols, entry.err
		}
		memoMu.RUnlock()

		rows, cols, err := rawExec(sql)
		if err == nil {
			memoMu.Lock()
			if len(subMemo) < maxSubqueryMemoEntries {
				subMemo[sql] = subqueryMemoEntry{rows: rows, cols: cols, err: err}
			}
			memoMu.Unlock()
		}
		return rows, cols, err
	}
}

func (s *Coordinator) runVolcanoPlan(ctx context.Context, plan *planner.PlanNode, tx storage.Transaction, cs *ClientSession, qInfo *planner.QueryInfo, opts execution.ExecutorOptions, start time.Time) (*QueryResult, error) {
	exec, err := execution.BuildExecutorWithOptions(plan, tx, s.getTableGetter(cs), opts)
	if err != nil {
		return nil, fmt.Errorf("failed to build volcano executor: %w", err)
	}

	if err := exec.Open(ctx); err != nil {
		_ = exec.Close()
		if errors.Is(err, context.Canceled) || (ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled)) {
			return nil, storage.ClassErrorf(storage.ErrQueryCanceled, "canceling statement due to user request")
		}
		return nil, fmt.Errorf("volcano execution open error: %w", err)
	}
	defer func() { _ = exec.Close() }()

	skipRowMaps := cs != nil && cs.SkipRowMaps && !qInfo.Distinct
	var rows []map[string]any
	var values [][]any
	chunk := execution.GetChunk()
	defer execution.PutChunk(chunk)
	for {
		err := execution.PullChunk(ctx, exec, chunk, execution.DefaultChunkSize)
		if err != nil && err != io.EOF {
			if errors.Is(err, context.Canceled) || (ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled)) {
				return nil, storage.ClassErrorf(storage.ErrQueryCanceled, "canceling statement due to user request")
			}
			return nil, err
		}
		if chunk.Len() == 0 && err == io.EOF {
			break
		}
		for _, tuple := range chunk.Tuples {
			tuple.Materialize()
			vals := make([]any, len(tuple.Values))
			copy(vals, tuple.Values)
			for vi, v := range vals {
				if dec, ok := v.(storage.Decimal); ok {
					vals[vi] = dec.String()
				}
			}
			values = append(values, vals)
			if !skipRowMaps {
				rows = append(rows, tuple.ToMap())
			}
		}
		if err == io.EOF {
			break
		}
	}

	if qInfo.Distinct {
		rows, values = deduplicateRowsAndValues(rows, values)
		if !qInfo.IsTopPercent && (qInfo.LimitCount >= 0 || qInfo.OffsetCount > 0) {
			off := int(qInfo.OffsetCount)
			if off < 0 {
				off = 0
			}
			if off >= len(rows) {
				rows = nil
			} else if off > 0 {
				rows = rows[off:]
			}
			if off >= len(values) {
				values = nil
			} else if off > 0 {
				values = values[off:]
			}
			if qInfo.LimitCount >= 0 {
				lim := int(qInfo.LimitCount)
				if len(rows) > lim {
					rows = rows[:lim]
				}
				if len(values) > lim {
					values = values[:lim]
				}
			}
		}
	}

	cols := exec.Schema()
	rows, values = execution.ApplyTopLimit(rows, values, cols, qInfo.LimitCount, qInfo.IsTopPercent, qInfo.IsTopWithTies, qInfo.OrderByClause)
	rowCount := max(len(rows), len(values))
	if len(cols) == 0 && len(rows) > 0 {
		for k := range rows[0] {
			cols = append(cols, k)
		}
		sort.Strings(cols)
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      cols,
		ColumnTypes:  s.resolvePlanColumnTypes(plan, qInfo, cols, cs),
		Rows:         rows,
		Values:       values,
		RowsAffected: int64(rowCount),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) resolvePlanColumnTypes(plan *planner.PlanNode, qInfo *planner.QueryInfo, cols []string, cs *ClientSession) []storage.DataType {
	if len(cols) == 0 || plan == nil {
		return nil
	}
	getter := s.getTableGetter(cs)
	if getter == nil {
		return nil
	}

	var schemas []*storage.TableSchema
	schemaByRef := make(map[string]*storage.TableSchema)
	var walk func(n *planner.PlanNode)
	walk = func(n *planner.PlanNode) {
		if n == nil {
			return
		}
		if n.Relation != "" {
			if sch, err := getter(n.Relation); err == nil && sch != nil {
				schemas = append(schemas, sch)
				schemaByRef[strings.ToLower(n.Relation)] = sch
				schemaByRef[strings.ToLower(sqlutil.CleanIdentifier(n.Relation))] = sch
				if n.Alias != "" {
					schemaByRef[strings.ToLower(sqlutil.CleanIdentifier(n.Alias))] = sch
				}
			}
		}
		for _, ch := range n.Children {
			walk(ch)
		}
	}
	walk(plan)
	var projs []string
	if qInfo != nil {
		projs = qInfo.Projections
	}
	return resolveColumnTypesFromSchemas(schemas, schemaByRef, projs, cols)
}

func (s *Coordinator) resolveVDBESelectColumnTypes(cleaned string, cols []string, cs *ClientSession) []storage.DataType {
	if len(cols) == 0 {
		return nil
	}
	qInfo, err := planner.NewPlanner().ParseSelect(cleaned)
	if err != nil || qInfo == nil || qInfo.TableName == "" {
		return nil
	}
	tbl := cleanIdentifier(qInfo.TableName)
	sch, err := s.getTable(cs, tbl)
	if err != nil || sch == nil {
		return nil
	}
	schemaByRef := map[string]*storage.TableSchema{
		strings.ToLower(qInfo.TableName): sch,
		strings.ToLower(tbl):             sch,
	}
	if qInfo.TableAlias != "" {
		schemaByRef[strings.ToLower(cleanIdentifier(qInfo.TableAlias))] = sch
	}
	return resolveColumnTypesFromSchemas([]*storage.TableSchema{sch}, schemaByRef, qInfo.Projections, cols)
}

func resolveColumnTypesFromSchemas(schemas []*storage.TableSchema, schemaByRef map[string]*storage.TableSchema, projections []string, cols []string) []storage.DataType {
	if len(schemas) == 0 || len(cols) == 0 {
		return nil
	}
	out := make([]storage.DataType, len(cols))
	resolvedAny := false
	for i, col := range cols {
		ref := col
		if len(projections) == len(cols) {
			projTrim := strings.TrimSpace(projections[i])
			if expr, alias, hasAs := sqlutil.SplitAsAlias(projTrim); hasAs && strings.EqualFold(sqlutil.CleanIdentifier(alias), sqlutil.CleanIdentifier(col)) {
				ref = strings.TrimSpace(expr)
			} else if projTrim != "*" && !strings.HasSuffix(projTrim, ".*") {
				ref = projTrim
			}
		}

		if tblRef, colName, ok := proc.ParseQualifiedIdent(ref); ok {
			if sch, found := schemaByRef[strings.ToLower(sqlutil.CleanIdentifier(tblRef))]; found {
				if colDef, _, ok := sch.FindColumn(sqlutil.CleanIdentifier(colName)); ok {
					out[i] = colDef.Type
					resolvedAny = true
					continue
				}
			}
		}

		cleanCol := sqlutil.CleanIdentifier(ref)
		if cleanCol == "" {
			continue
		}
		var matchedType storage.DataType
		ambiguous := false
		for _, sch := range schemas {
			if colDef, _, ok := sch.FindColumn(cleanCol); ok {
				if matchedType == storage.TypeUnknown {
					matchedType = colDef.Type
				} else if matchedType != colDef.Type {
					ambiguous = true
					break
				}
			}
		}
		if !ambiguous && matchedType != storage.TypeUnknown {
			out[i] = matchedType
			resolvedAny = true
		}
	}
	if !resolvedAny {
		return nil
	}
	return out
}



func (s *Coordinator) evalScalarExpr(expr string, cs *ClientSession) (any, string) {
	trimmed := strings.TrimSpace(expr)

	// Check for PostgreSQL ::type cast operator at top-level using context-aware tokenizer (Invariant 12).
	// Skip when baseExpr contains top-level binary operators (e.g. "a + (b)::interval") so
	// proc.ParseExpr preserves the tighter :: precedence on the right-hand operand.
	var castType string
	if baseExpr, targetType, ok := sqlutil.FindLastTopLevelPgCast(trimmed); ok &&
		sqlutil.FindTopLevelChar(baseExpr, '+') == -1 &&
		sqlutil.FindTopLevelChar(baseExpr, '-') == -1 &&
		sqlutil.FindTopLevelChar(baseExpr, '*') == -1 &&
		sqlutil.FindTopLevelChar(baseExpr, '/') == -1 &&
		sqlutil.FindTopLevelChar(baseExpr, '%') == -1 &&
		sqlutil.FindTopLevelChar(baseExpr, '|') == -1 {
		trimmed = baseExpr
		castType = strings.ToLower(targetType)
	}

	val, defAlias := s.evalScalarExprCore(trimmed, cs)
	if castType != "" {
		val = applyPgCast(val, castType)
	}
	return val, defAlias
}

func applyPgCast(val any, targetType string) any {
	if val == nil {
		return nil
	}
	switch strings.ToLower(targetType) {
	case "integer", "int", "int4", "int8", "bigint", "smallint", "int2":
		str := fmt.Sprintf("%v", val)
		if n, err := strconv.ParseInt(str, 10, 64); err == nil {
			return n
		}
		if f, err := strconv.ParseFloat(str, 64); err == nil {
			return int64(f)
		}
	case "float", "float4", "float8", "numeric", "decimal", "real", "double precision":
		str := fmt.Sprintf("%v", val)
		if f, err := strconv.ParseFloat(str, 64); err == nil {
			return f
		}
	case "bool", "boolean":
		str := strings.ToLower(fmt.Sprintf("%v", val))
		return str == "true" || str == "t" || str == "1" || str == "yes" || str == "on"
	case "text", "varchar", "char", "bpchar":
		return fmt.Sprintf("%v", val)
	case "interval":
		if iv, ok := proc.ParseSQLInterval(fmt.Sprintf("%v", val)); ok {
			return iv
		}
	case "uuid", "uniqueidentifier", "guid":
		if norm, err := storage.ParseUUID(fmt.Sprintf("%v", val)); err == nil {
			return norm
		}
		return fmt.Sprintf("%v", val)
	}
	return val
}

func (s *Coordinator) resolveSequenceNameArg(raw string, cs *ClientSession) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if sqlutil.FindTopLevelChar(trimmed, '(') != -1 && strings.HasSuffix(trimmed, ")") {
		v, _ := s.evalScalarExprCore(trimmed, cs)
		if err, isErr := v.(error); isErr {
			return "", err
		}
		if v == nil {
			return "", fmt.Errorf("sequence name evaluated to NULL")
		}
		return sqlutil.NormalizeSequenceName(fmt.Sprint(v)), nil
	}
	return sqlutil.NormalizeSequenceName(trimmed), nil
}

func (s *Coordinator) resolveSerialSequence(cs *ClientSession, tblArg, colArg string) (string, bool) {
	if tblArg == "" || colArg == "" {
		return "", false
	}
	tblSch, err := s.getTable(cs, tblArg)
	if err != nil || tblSch == nil {
		return "", false
	}
	col, _, ok := tblSch.FindColumn(colArg)
	if !ok || col == nil {
		return "", false
	}
	if sqlutil.HasPrefixKeyword(col.Default, "nextval") {
		if startIdx := strings.Index(col.Default, "("); startIdx != -1 {
			if endIdx := strings.LastIndex(col.Default, ")"); endIdx > startIdx+1 {
				return sqlutil.NormalizeSequenceName(col.Default[startIdx+1 : endIdx]), true
			}
		}
	}
	seqName := fmt.Sprintf("%s_%s_seq", strings.ToLower(tblSch.Name), strings.ToLower(col.Name))
	if s.catalog != nil {
		if _, err := s.catalog.GetSequence(seqName); err == nil {
			return seqName, true
		}
		isSerialOrIdent := col.Identity ||
			strings.EqualFold(col.RawType, "SERIAL") ||
			strings.EqualFold(col.RawType, "BIGSERIAL") ||
			strings.EqualFold(col.RawType, "SMALLSERIAL")
		if isSerialOrIdent {
			seqDef := &catalog.SequenceDef{
				Name:      seqName,
				StartWith: 1,
				Increment: 1,
				MinValue:  1,
				MaxValue:  math.MaxInt64,
				Cycle:     false,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			}
			_ = s.catalog.RegisterSequence(seqDef)
			if seq, err := s.catalog.GetSequence(seqName); err == nil && seq != nil {
				if lastID, ok := s.GetTableLastIdentity(tblSch.Name); ok && lastID > 0 {
					_, _ = seq.SetVal(lastID, true)
				}
				return seqName, true
			}
		}
	}
	return "", false
}

func (s *Coordinator) evalScalarExprCore(expr string, cs *ClientSession) (any, string) {
	trimmed := strings.TrimSpace(expr)
	upper := strings.ToUpper(trimmed)

	// Builtin system / database functions
	currDB := "postgres"
	if cs != nil {
		cs.Mu.Lock()
		if cs.Database != "" {
			currDB = cs.Database
		} else if strings.HasPrefix(cs.ID, "tds-") {
			currDB = "master"
		}
		cs.Mu.Unlock()
	}

	// NEXT VALUE FOR <seq> (T-SQL Sequence Evaluation)
	if sqlutil.HasPrefixKeyword(trimmed, "NEXT VALUE FOR") {
		rem, _ := sqlutil.TrimPrefixKeyword(trimmed, "NEXT VALUE FOR")
		seqName := sqlutil.NormalizeSequenceName(rem)
		if s.catalog != nil {
			resolvedSeqName, seq, err := s.resolveSequence(cs, rem)
			if err != nil {
				return err, seqName
			}
			seqName = resolvedSeqName
			val, err := seq.Next()
			if err != nil {
				return err, seqName
			}
			if cs != nil {
				cs.SetLastSequenceVal(seqName, val)
				cs.SetIdentity(val, val)
			}
			s.RecordLastIdentity(val, val)
			return val, seqName
		}
		return fmt.Errorf("catalog not initialized"), seqName
	}

	// PostgreSQL to_regclass(text) -> regclass
	if (strings.HasPrefix(upper, "TO_REGCLASS(") || strings.HasPrefix(upper, "PG_CATALOG.TO_REGCLASS(")) && strings.HasSuffix(upper, ")") {
		openParen := strings.Index(trimmed, "(")
		inner := strings.TrimSpace(trimmed[openParen+1 : len(trimmed)-1])
		if inner == "" || strings.EqualFold(inner, "NULL") {
			return nil, "to_regclass"
		}
		schema, rel := sqlutil.NormalizeRelationName(inner)
		if rel == "" {
			return nil, "to_regclass"
		}

		// 1. Check user and session-local tables
		if sch, err := s.getTable(cs, rel); err == nil && sch != nil {
			if schema != "" && schema != "public" && schema != "dbo" {
				return nil, "to_regclass"
			}
			return rel, "to_regclass"
		}

		// 2. Check sequences
		if s.catalog != nil {
			if _, err := s.catalog.GetSequence(rel); err == nil {
				return rel, "to_regclass"
			}
		}

		// 3. Check virtual catalog views (pg_catalog.*, information_schema.*, sys.*)
		qualified := rel
		if schema != "" {
			qualified = schema + "." + rel
		}
		if virtual.IsVirtualTable(qualified) || virtual.IsVirtualTable(rel) {
			return qualified, "to_regclass"
		}

		// Not found: PostgreSQL to_regclass returns NULL without error
		return nil, "to_regclass"
	}

	// PostgreSQL pg_get_viewdef(view [, pretty]) -> text
	if (strings.HasPrefix(upper, "PG_GET_VIEWDEF(") || strings.HasPrefix(upper, "PG_CATALOG.PG_GET_VIEWDEF(")) && strings.HasSuffix(upper, ")") {
		openParen := strings.Index(trimmed, "(")
		inner := strings.TrimSpace(trimmed[openParen+1 : len(trimmed)-1])
		args := sqlutil.SplitTopLevel(inner, ',')
		if len(args) == 0 || strings.TrimSpace(args[0]) == "" || strings.EqualFold(strings.TrimSpace(args[0]), "NULL") {
			return nil, "pg_get_viewdef"
		}
		if def, ok := s.resolveViewDef(args[0]); ok {
			return def, "pg_get_viewdef"
		}
		return nil, "pg_get_viewdef"
	}

	// PostgreSQL pg_get_serial_sequence(table_name, column_name) -> text
	if (strings.HasPrefix(upper, "PG_GET_SERIAL_SEQUENCE(") || strings.HasPrefix(upper, "PG_CATALOG.PG_GET_SERIAL_SEQUENCE(")) && strings.HasSuffix(upper, ")") {
		openParen := strings.Index(trimmed, "(")
		inner := strings.TrimSpace(trimmed[openParen+1 : len(trimmed)-1])
		args := sqlutil.SplitTopLevel(inner, ',')
		if len(args) < 2 {
			return fmt.Errorf("pg_get_serial_sequence requires 2 arguments"), "pg_get_serial_sequence"
		}
		tblArg := cleanIdentifier(sqlutil.UnquoteSQLString(strings.TrimSpace(args[0])))
		colArg := cleanIdentifier(sqlutil.UnquoteSQLString(strings.TrimSpace(args[1])))
		if seqName, ok := s.resolveSerialSequence(cs, tblArg, colArg); ok {
			return seqName, "pg_get_serial_sequence"
		}
		return nil, "pg_get_serial_sequence"
	}

	// PostgreSQL Sequence Functions: NEXTVAL, CURRVAL, LASTVAL, SETVAL
	if strings.HasPrefix(upper, "NEXTVAL(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("NEXTVAL(") : len(trimmed)-1])
		cleanSeq, seqErr := s.resolveSequenceNameArg(inner, cs)
		if seqErr != nil {
			return seqErr, "nextval"
		}
		if s.catalog == nil {
			return fmt.Errorf("catalog not initialized"), "nextval"
		}
		cleanSeq, seq, err := s.resolveSequence(cs, cleanSeq)
		if err != nil {
			return storage.ClassErrorf(storage.ErrObjectNotFound, "ERROR 42P01: relation %q does not exist", cleanSeq), "nextval"
		}
		val, err := seq.Next()
		if err != nil {
			return err, "nextval"
		}
		if cs != nil {
			cs.SetLastSequenceVal(cleanSeq, val)
			cs.SetIdentity(val, val)
		}
		s.RecordLastIdentity(val, val)
		return val, "nextval"
	}

	if strings.HasPrefix(upper, "CURRVAL(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("CURRVAL(") : len(trimmed)-1])
		cleanSeq, seqErr := s.resolveSequenceNameArg(inner, cs)
		if seqErr != nil {
			return seqErr, "currval"
		}
		if s.catalog == nil {
			return fmt.Errorf("catalog not initialized"), "currval"
		}
		cleanSeq, _, err := s.resolveSequence(cs, cleanSeq)
		if err != nil {
			return storage.ClassErrorf(storage.ErrObjectNotFound, "ERROR 42P01: relation %q does not exist", cleanSeq), "currval"
		}
		if cs == nil {
			return fmt.Errorf("ERROR 55000: currval of sequence %q is not yet defined in this session", cleanSeq), "currval"
		}
		val, ok := cs.GetLastSequenceVal(cleanSeq)
		if !ok {
			return fmt.Errorf("ERROR 55000: currval of sequence %q is not yet defined in this session", cleanSeq), "currval"
		}
		return val, "currval"
	}

	if upper == "LASTVAL()" || upper == "LASTVAL" {
		if cs == nil {
			return fmt.Errorf("ERROR 55000: lastval is not yet defined in this session"), "lastval"
		}
		val, ok := cs.GetLastAnySequenceVal()
		if !ok {
			return fmt.Errorf("ERROR 55000: lastval is not yet defined in this session"), "lastval"
		}
		return val, "lastval"
	}

	if strings.HasPrefix(upper, "SETVAL(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("SETVAL(") : len(trimmed)-1])
		parts := sqlutil.SplitTopLevel(inner, ',')
		if len(parts) < 2 {
			return fmt.Errorf("setval requires at least 2 arguments"), "setval"
		}
		cleanSeq, seqErr := s.resolveSequenceNameArg(parts[0], cs)
		if seqErr != nil {
			return seqErr, "setval"
		}
		if s.catalog == nil {
			return fmt.Errorf("catalog not initialized"), "setval"
		}
		cleanSeq, seq, err := s.resolveSequence(cs, cleanSeq)
		if err != nil {
			return storage.ClassErrorf(storage.ErrObjectNotFound, "ERROR 42P01: relation %q does not exist", cleanSeq), "setval"
		}
		valStr := strings.TrimSpace(parts[1])
		if strings.EqualFold(valStr, "NULL") {
			return nil, "setval"
		}
		newVal, err := strconv.ParseInt(valStr, 10, 64)
		if err != nil {
			evalV, _ := s.evalScalarExprCore(valStr, cs)
			if evalErr, isErr := evalV.(error); isErr {
				return evalErr, "setval"
			}
			if evalV == nil {
				return nil, "setval"
			}
			switch v := evalV.(type) {
			case int64:
				newVal = v
			case int:
				newVal = int64(v)
			case int32:
				newVal = int64(v)
			case float64:
				newVal = int64(v)
			default:
				parsed, pErr := strconv.ParseInt(fmt.Sprint(evalV), 10, 64)
				if pErr != nil {
					return fmt.Errorf("invalid setval value: %w", err), "setval"
				}
				newVal = parsed
			}
		}
		isCalled := true
		if len(parts) >= 3 {
			rawCalled := strings.TrimSpace(parts[2])
			if strings.EqualFold(rawCalled, "false") || strings.EqualFold(rawCalled, "f") || rawCalled == "0" {
				isCalled = false
			}
		}
		retVal, err := seq.SetVal(newVal, isCalled)
		if err != nil {
			return fmt.Errorf("ERROR 22003: %w", err), "setval"
		}
		if cs != nil {
			cs.SetLastSequenceVal(cleanSeq, retVal)
			cs.SetIdentity(retVal, retVal)
		}
		s.RecordLastIdentity(retVal, retVal)
		return retVal, "setval"
	}

	// EXISTS(subquery)
	if sqlutil.HasPrefixKeyword(trimmed, "EXISTS") {
		after := strings.TrimSpace(trimmed[6:])
		if strings.HasPrefix(after, "(") && strings.HasSuffix(after, ")") {
			subSQL := strings.TrimSpace(after[1 : len(after)-1])
			if subSQL == "" || !sqlutil.HasPrefixKeyword(subSQL, "SELECT") {
				return fmt.Errorf("syntax error: expected SELECT inside EXISTS subquery"), "exists"
			}
			limitedSQL := ensureExistsLimit1(subSQL)
			res, err := s.executeNestedSessionSQL(cs, limitedSQL)
			if err != nil {
				res, err = s.executeNestedSessionSQL(cs, subSQL)
			}
			if err != nil {
				return fmt.Errorf("error evaluating subquery in EXISTS expression: %w", err), "exists"
			}
			if len(res.Rows) > 0 {
				return true, "exists"
			}
			return false, "exists"
		}
	}

	switch upper {
	case "CURRENT_DATABASE()", "CURRENT_DATABASE":
		return currDB, "current_database"
	case "CURRENT_CATALOG()", "CURRENT_CATALOG":
		return currDB, "current_catalog"
	case "CURRENT_SCHEMA()", "CURRENT_SCHEMA":
		if cs != nil && cs.IsPostgres() {
			return "public", "current_schema"
		}
		return "dbo", "current_schema"
	case "CURRENT_SCHEMAS(TRUE)", "CURRENT_SCHEMAS(FALSE)", "CURRENT_SCHEMAS":
		if cs != nil && cs.IsPostgres() {
			return "{public}", "current_schemas"
		}
		return "{dbo,public}", "current_schemas"
	case "CURRENT_USER", "USER", "SESSION_USER":
		if cs != nil && strings.HasPrefix(cs.ID, "tds-") {
			return "sa", "current_user"
		}
		return "postgres", "current_user"
	case "SYSTEM_USER", "SYSTEM_USER()":
		if cs != nil && strings.HasPrefix(cs.ID, "tds-") {
			return "sa", "system_user"
		}
		return "postgres", "system_user"
	case "ORIGINAL_LOGIN()", "ORIGINAL_LOGIN":
		if cs != nil && strings.HasPrefix(cs.ID, "tds-") {
			return "sa", "original_login"
		}
		return "postgres", "original_login"
	case "VERSION()", "PG_CATALOG.VERSION()":
		return "PostgreSQL 15.0 (LionSQL OLTP & Stored Procedure Server)", "version"
	case "DB_NAME()", "DB_NAME":
		return currDB, "db_name"
	case "DB_ID()", "DB_ID":
		return int64(1), "db_id"
	case "ORIGINAL_DB_NAME()", "ORIGINAL_DB_NAME":
		if cs != nil && strings.HasPrefix(cs.ID, "tds-") {
			return "master", "original_db_name"
		}
		return "postgres", "original_db_name"
	case "SCHEMA_NAME()", "SCHEMA_NAME":
		return "dbo", "schema_name"
	case "PG_BACKEND_PID()", "PG_BACKEND_PID":
		if cs != nil && cs.SPID > 0 {
			return int64(cs.SPID), "pg_backend_pid"
		}
		return int64(1), "pg_backend_pid"
	case "PG_IS_IN_RECOVERY()", "PG_IS_IN_RECOVERY":
		return false, "pg_is_in_recovery"
	case "PG_TRIGGER_DEPTH()", "PG_TRIGGER_DEPTH":
		return int64(0), "pg_trigger_depth"
	case "GETDATE()", "GETDATE":
		return time.Now(), "getdate"
	case "NOW()", "NOW", "CURRENT_TIMESTAMP":
		return time.Now(), "now"
	case "GETUTCDATE()", "GETUTCDATE":
		return time.Now().UTC(), "getutcdate"
	case "SYSDATETIME()", "SYSDATETIME":
		return time.Now(), "sysdatetime"
	case "SYSUTCDATETIME()", "SYSUTCDATETIME":
		return time.Now().UTC(), "sysutcdatetime"
	case "@@VERSION":
		return "Microsoft SQL Server 2019 (RTM) - 15.0.2000.5 (X64) - LionSQL Engine", "@@version"
	case "@@SPID":
		if cs != nil && cs.SPID > 0 {
			return int64(cs.SPID), "@@spid"
		}
		return int64(51), "@@spid"
	case "@@TRANCOUNT":
		if cs != nil {
			return int64(cs.TranCount()), "@@trancount"
		}
		return int64(0), "@@trancount"
	case "XACT_STATE()", "XACT_STATE":
		if cs != nil {
			hasTx := cs.InTransaction() || cs.TranCount() > 0 || cs.Tx() != nil
			failed := cs.IsTxFailed()
			if !hasTx {
				return int64(0), "xact_state"
			}
			if failed {
				return int64(-1), "xact_state"
			}
			return int64(1), "xact_state"
		}
		return int64(0), "xact_state"
	case "@@ROWCOUNT":
		if cs != nil {
			return cs.RowsAffected(), "@@rowcount"
		}
		return int64(0), "@@rowcount"
	case "@@SERVERNAME", "@@SERVICENAME":
		return "MSSQLSERVER", "@@servername"
	case "@@OPTIONS":
		return int64(5432), "@@options"
	case "@@DATEFIRST":
		return int64(7), "@@datefirst"
	case "@@NESTLEVEL":
		if cs != nil {
			if cs.TxMgr != nil {
				return int64(cs.TxMgr.NestLevel()), "@@nestlevel"
			}
			cs.Mu.Lock()
			val, ok := cs.Vars["nestlevel"]
			cs.Mu.Unlock()
			if ok && val != nil {
				return val, "@@nestlevel"
			}
		}
		return int64(0), "@@nestlevel"
	case "@@FETCH_STATUS":
		if cs != nil {
			return cs.FetchStatus(), "@@fetch_status"
		}
		return int64(-1), "@@fetch_status"
	case "@@DBTS":
		return proc.GetCurrentDBTS(), "@@dbts"
	case "@@ERROR", "ERROR_NUMBER()", "ERROR_NUMBER":
		if cs != nil {
			return cs.LastError(), "@@error"
		}
		return int64(0), "@@error"
	case "@@IDENTITY":
		if cs != nil {
			if id := cs.LastIdentity(); id > 0 {
				return id, "@@identity"
			}
		}
		if gid := s.lastGlobalIdentity.Load(); gid > 0 {
			return gid, "@@identity"
		}
		return nil, "@@identity"
	case "SCOPE_IDENTITY()", "SCOPE_IDENTITY":
		if cs != nil {
			if sid := cs.ScopeIdentity(); sid > 0 {
				return sid, "scope_identity"
			}
		}
		if gsid := s.lastGlobalScopeIdentity.Load(); gsid > 0 {
			return gsid, "scope_identity"
		}
		return nil, "scope_identity"
	}

	// Direct arity check for scalar calls in fast path
	if openP := sqlutil.FindTopLevelChar(trimmed, '('); openP > 0 && sqlutil.FindMatchingParen(trimmed, openP) == len(trimmed)-1 {
		fnName := strings.TrimSpace(trimmed[:openP])
		lexFn := proc.NewLexer(fnName)
		if t1, t2 := lexFn.NextToken(), lexFn.NextToken(); t1.Type != proc.TokenEOF && t1.Type != proc.TokenIllegal && t2.Type == proc.TokenEOF {
			argsStr := trimmed[openP+1 : len(trimmed)-1]
			var rawArgs []string
			if strings.TrimSpace(argsStr) != "" {
				rawArgs = sqlutil.SplitTopLevel(argsStr, ',')
			}
			if err := proc.ValidateBuiltinArity(fnName, len(rawArgs)); err != nil {
				return err, fnName
			}
		}
	}

	// System variable @@var
	if strings.HasPrefix(upper, "@@") {
		varName := strings.ToLower(trimmed[2:])
		if cs != nil {
			if v, exists := cs.GetVar(varName); exists {
				return v, trimmed
			}
		}
		return "", trimmed
	}

	// SERVERPROPERTY('prop')
	if strings.HasPrefix(upper, "SERVERPROPERTY(") && strings.HasSuffix(upper, ")") {
		arg := strings.TrimSpace(trimmed[len("SERVERPROPERTY(") : len(trimmed)-1])
		arg = strings.Trim(arg, "'\"")
		switch strings.ToUpper(arg) {
		case "PRODUCTVERSION":
			return "15.0.2000.5", "productversion"
		case "PRODUCTMAJORVERSION":
			return "15", "productmajorversion"
		case "PRODUCTLEVEL":
			return "RTM", "productlevel"
		case "EDITION":
			return "Developer Edition (64-bit)", "edition"
		case "ENGINEEDITION":
			return int64(3), "engineedition"
		case "DATABASEENGINETYPE":
			return int64(1), "databaseenginetype"
		case "EDITIONID":
			return int64(-2117995310), "editionid"
		case "INSTANCENAME":
			return "MSSQLSERVER", "instancename"
		case "MACHINENAME", "SERVERNAME":
			return "MSSQLSERVER", "servername"
		case "COLLATION":
			return "SQL_Latin1_General_CP1_CI_AS", "collation"
		case "COLLATIONID":
			return int64(8732), "collationid"
		case "ISCLUSTERED", "ISHADRENABLED", "ISINTEGRATEDSECURITYONLY":
			return int64(0), strings.ToLower(arg)
		default:
			return nil, strings.ToLower(arg)
		}
	}

	// CONNECTIONPROPERTY('prop')
	if strings.HasPrefix(upper, "CONNECTIONPROPERTY(") && strings.HasSuffix(upper, ")") {
		arg := strings.TrimSpace(trimmed[len("CONNECTIONPROPERTY(") : len(trimmed)-1])
		arg = strings.Trim(arg, "'\"")
		switch strings.ToLower(arg) {
		case "net_transport":
			return "TCP", "connectionprotocol"
		case "protocol_type":
			return "TSQL", "protocol_type"
		case "auth_scheme":
			return "SQL", "auth_scheme"
		case "local_net_address":
			return "127.0.0.1", "local_net_address"
		case "local_tcp_port":
			return int64(1433), "local_tcp_port"
		case "client_net_address":
			return "127.0.0.1", "client_net_address"
		default:
			return "", strings.ToLower(arg)
		}
	}

	// SESSIONPROPERTY('prop')
	if strings.HasPrefix(upper, "SESSIONPROPERTY(") && strings.HasSuffix(upper, ")") {
		arg := strings.TrimSpace(trimmed[len("SESSIONPROPERTY(") : len(trimmed)-1])
		arg = strings.Trim(arg, "'\"")
		switch strings.ToUpper(arg) {
		case "ANSI_NULLS", "ANSI_PADDING", "ANSI_WARNINGS", "ARITHABORT", "CONCAT_NULL_YIELDS_NULL", "QUOTED_IDENTIFIER":
			return int64(1), strings.ToLower(arg)
		case "NUMERIC_ROUNDABORT":
			return int64(0), strings.ToLower(arg)
		default:
			return nil, strings.ToLower(arg)
		}
	}

	// COLLATIONPROPERTY('collation', 'property')
	if strings.HasPrefix(upper, "COLLATIONPROPERTY(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("COLLATIONPROPERTY(") : len(trimmed)-1])
		parts := sqlutil.SplitTopLevel(inner, ',')
		if len(parts) >= 2 {
			prop := strings.ToUpper(strings.Trim(strings.TrimSpace(parts[1]), "'\""))
			switch prop {
			case "LCID":
				return int32(1033), "lcid"
			case "COMPARISONSTYLE":
				return int32(196609), "comparisonstyle"
			case "CODEPAGE":
				return int32(1252), "codepage"
			case "VERSION":
				return int32(0), "version"
			default:
				return int32(0), strings.ToLower(prop)
			}
		}
		return int32(1033), "collationproperty"
	}

	// @@MICROSOFTVERSION
	if upper == "@@MICROSOFTVERSION" {
		return int64(251660240), "microsoftversion"
	}

	// HAS_DBACCESS('dbname')
	if strings.HasPrefix(upper, "HAS_DBACCESS(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("HAS_DBACCESS(") : len(trimmed)-1])
		clean := strings.Trim(strings.TrimSpace(inner), "'\"[]")
		if clean == "" {
			return nil, "has_dbaccess"
		}
		return int32(1), "has_dbaccess"
	}

	// PERMISSIONS()
	if strings.HasPrefix(upper, "PERMISSIONS(") && strings.HasSuffix(upper, ")") {
		return int32(0x0FFFFFFF), "permissions"
	}

	// IS_SRVROLEMEMBER('role')
	if strings.HasPrefix(upper, "IS_SRVROLEMEMBER(") && strings.HasSuffix(upper, ")") {
		return int32(1), "is_srvrolemember"
	}

	// IS_MEMBER('role')
	if strings.HasPrefix(upper, "IS_MEMBER(") && strings.HasSuffix(upper, ")") {
		return int32(1), "is_member"
	}

	// HAS_PERMS_BY_NAME(securable, securable_class, permission)
	if strings.HasPrefix(upper, "HAS_PERMS_BY_NAME(") && strings.HasSuffix(upper, ")") {
		return int32(1), "has_perms_by_name"
	}

	// FILEPROPERTY, FILEGROUPPROPERTY, FULLTEXTSERVICEPROPERTY
	if (strings.HasPrefix(upper, "FILEPROPERTY(") || strings.HasPrefix(upper, "FILEGROUPPROPERTY(") || strings.HasPrefix(upper, "FULLTEXTSERVICEPROPERTY(")) && strings.HasSuffix(upper, ")") {
		return int32(1), strings.ToLower(trimmed[:strings.Index(trimmed, "(")])
	}

	// SCHEMA_NAME(id)
	if strings.HasPrefix(upper, "SCHEMA_NAME(") && strings.HasSuffix(upper, ")") {
		return "dbo", "schema_name"
	}

	// SCHEMA_ID(name)
	if strings.HasPrefix(upper, "SCHEMA_ID(") && strings.HasSuffix(upper, ")") {
		return int64(1), "schema_id"
	}

	// OBJECT_ID('name', ['type'])
	if strings.HasPrefix(upper, "OBJECT_ID(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("OBJECT_ID(") : len(trimmed)-1])
		arg := inner
		if commaIdx := strings.Index(inner, ","); commaIdx != -1 {
			arg = strings.TrimSpace(inner[:commaIdx])
		}
		clean := strings.TrimSpace(arg)
		clean = strings.TrimPrefix(clean, "N")
		clean = strings.TrimPrefix(clean, "n")
		clean = strings.Trim(clean, "'\"")
		if idx := strings.Index(clean, ".."); idx != -1 {
			clean = clean[idx+2:]
		}
		if _, bare, ok := proc.ParseQualifiedIdent(clean); ok {
			clean = bare
		} else {
			clean = strings.ReplaceAll(clean, "[", "")
			clean = strings.ReplaceAll(clean, "]", "")
		}
		tables := s.getSortedTables()
		for tIdx, t := range tables {
			if strings.EqualFold(t.Name, clean) {
				return int64(1000 + tIdx), "id"
			}
		}
		views := s.getSortedViews()
		for vIdx, v := range views {
			if strings.EqualFold(v.Name, clean) {
				return int64(2000 + vIdx), "id"
			}
		}
		procs := s.getSortedProcedures()
		for pIdx, p := range procs {
			if strings.EqualFold(p.Name, clean) {
				return int64(3000 + pIdx), "id"
			}
		}
		return nil, "id"
	}

	// OBJECT_DEFINITION(object_id)
	if strings.HasPrefix(upper, "OBJECT_DEFINITION(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("OBJECT_DEFINITION(") : len(trimmed)-1])
		val, _ := s.evalScalarExprCore(inner, cs)
		var objID int64 = -1
		switch v := val.(type) {
		case int:
			objID = int64(v)
		case int32:
			objID = int64(v)
		case int64:
			objID = v
		case string:
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				objID = n
			}
		}
		if objID >= 3000 {
			procs := s.getSortedProcedures()
			idx := int(objID - 3000)
			if idx >= 0 && idx < len(procs) {
				return procs[idx].Body, "object_definition"
			}
		} else if objID >= 2000 {
			views := s.getSortedViews()
			idx := int(objID - 2000)
			if idx >= 0 && idx < len(views) {
				return views[idx].Query, "object_definition"
			}
		}
		return nil, "object_definition"
	}

	// OBJECT_NAME(id)
	if strings.HasPrefix(upper, "OBJECT_NAME(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("OBJECT_NAME(") : len(trimmed)-1])
		clean := strings.Trim(inner, "'\"")
		if id, err := strconv.Atoi(clean); err == nil {
			if id >= 1000 && id < 2000 {
				tables := s.getSortedTables()
				idx := id - 1000
				if idx >= 0 && idx < len(tables) {
					return tables[idx].Name, "object_name"
				}
			} else if id >= 2000 && id < 3000 {
				views := s.getSortedViews()
				idx := id - 2000
				if idx >= 0 && idx < len(views) {
					return views[idx].Name, "object_name"
				}
			} else if id >= 3000 && id < 4000 {
				procs := s.getSortedProcedures()
				idx := id - 3000
				if idx >= 0 && idx < len(procs) {
					return procs[idx].Name, "object_name"
				}
			}
		}
		return nil, "object_name"
	}

	// QUOTENAME('name', [quoteChar])
	if strings.HasPrefix(upper, "QUOTENAME(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("QUOTENAME(") : len(trimmed)-1])
		parts := sqlutil.SplitTopLevel(inner, ',')
		clean := strings.Trim(strings.TrimSpace(parts[0]), "'\"")
		openChar, closeChar := "[", "]"
		if len(parts) >= 2 {
			q := strings.Trim(strings.TrimSpace(parts[1]), "'\"")
			switch q {
			case "'":
				openChar, closeChar = "'", "'"
			case "\"":
				openChar, closeChar = "\"", "\""
			case "(":
				openChar, closeChar = "(", ")"
			case "{":
				openChar, closeChar = "{", "}"
			case "<":
				openChar, closeChar = "<", ">"
			}
		}
		return openChar + clean + closeChar, "quotename"
	}

	// IDENT_CURRENT('tableName')
	if strings.HasPrefix(upper, "IDENT_CURRENT(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("IDENT_CURRENT(") : len(trimmed)-1])
		clean := strings.Trim(strings.TrimSpace(inner), "'\"[]")
		if lastID, ok := s.GetTableLastIdentity(clean); ok {
			return lastID, "ident_current"
		}
		tbl, err := s.engine.GetTable(clean)
		if err == nil && tbl != nil {
			if idCol, ok := tbl.IdentityColumn(); ok {
				return idCol.GetIdentitySeed(), "ident_current"
			}
			return int64(1), "ident_current"
		}
		return nil, "ident_current"
	}

	// IDENT_SEED('tableName')
	if strings.HasPrefix(upper, "IDENT_SEED(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("IDENT_SEED(") : len(trimmed)-1])
		clean := strings.Trim(strings.TrimSpace(inner), "'\"[]")
		tbl, err := s.engine.GetTable(clean)
		if err == nil && tbl != nil {
			if idCol, ok := tbl.IdentityColumn(); ok {
				return idCol.GetIdentitySeed(), "ident_seed"
			}
		}
		return nil, "ident_seed"
	}

	// IDENT_INCR('tableName')
	if strings.HasPrefix(upper, "IDENT_INCR(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("IDENT_INCR(") : len(trimmed)-1])
		clean := strings.Trim(strings.TrimSpace(inner), "'\"[]")
		tbl, err := s.engine.GetTable(clean)
		if err == nil && tbl != nil {
			if idCol, ok := tbl.IdentityColumn(); ok {
				return idCol.GetIdentityIncrement(), "ident_incr"
			}
		}
		return nil, "ident_incr"
	}

	// COLUMNPROPERTY(object_id, 'column_name', 'property')
	if parts, ok := extractSingleCallArgs(trimmed, upper, "COLUMNPROPERTY("); ok {
		if len(parts) >= 3 {
			objIDStr := strings.TrimSpace(parts[0])
			colName := strings.Trim(strings.TrimSpace(parts[1]), "'\"[]")
			propName := strings.Trim(strings.TrimSpace(parts[2]), "'\"")

			var id int
			if strings.HasPrefix(strings.ToUpper(objIDStr), "OBJECT_ID(") && strings.HasSuffix(objIDStr, ")") {
				tblName := strings.Trim(strings.TrimSpace(objIDStr[len("OBJECT_ID(") : len(objIDStr)-1]), "'\"[]")
				tables := s.getSortedTables()
				for tIdx, t := range tables {
					if strings.EqualFold(t.Name, tblName) {
						id = 1000 + tIdx
						break
					}
				}
			} else if parsedID, err := strconv.Atoi(objIDStr); err == nil {
				id = parsedID
			}

			if id >= 1000 && id < 2000 {
				tables := s.getSortedTables()
				idx := id - 1000
				if idx >= 0 && idx < len(tables) {
					t := tables[idx]
					for _, col := range t.Columns {
						if strings.EqualFold(col.Name, colName) {
							switch strings.ToUpper(propName) {
							case "ISIDENTITY":
								if col.Identity {
									return int64(1), "columnproperty"
								}
								return int64(0), "columnproperty"
							case "ALLOWSNULL":
								if col.Nullable {
									return int64(1), "columnproperty"
								}
								return int64(0), "columnproperty"
							case "PRECISION":
								return int64(col.Precision), "columnproperty"
							case "SCALE":
								return int64(col.Scale), "columnproperty"
							case "ISCOMPUTED":
								return int64(0), "columnproperty"
							default:
								return int64(0), "columnproperty"
							}
						}
					}
				}
			}
		}
		return nil, "columnproperty"
	}

	// ISNUMERIC(expr)
	if strings.HasPrefix(upper, "ISNUMERIC(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("ISNUMERIC(") : len(trimmed)-1])
		clean := strings.Trim(strings.TrimSpace(inner), "'\"")
		if _, err := strconv.ParseFloat(clean, 64); err == nil {
			return int64(1), "isnumeric"
		}
		return int64(0), "isnumeric"
	}

	// CHARINDEX(sub, target [, start])
	if parts, ok := extractSingleCallArgs(trimmed, upper, "CHARINDEX("); ok {
		if len(parts) >= 2 {
			sub := sqlutil.UnquoteSQLString(strings.TrimSpace(parts[0]))
			target := sqlutil.UnquoteSQLString(strings.TrimSpace(parts[1]))
			start := 1
			if len(parts) >= 3 {
				if s, err := strconv.Atoi(strings.TrimSpace(parts[2])); err == nil {
					start = s
				}
			}
			if start < 1 {
				start = 1
			}
			runes := []rune(target)
			if start > len(runes) {
				return int64(0), "charindex"
			}
			subSlice := string(runes[start-1:])
			upperSub := strings.ToUpper(subSlice)
			idx := strings.Index(upperSub, strings.ToUpper(sub))
			if idx == -1 {
				return int64(0), "charindex"
			}
			runeOffset := len([]rune(upperSub[:idx]))
			return int64(start + runeOffset), "charindex"
		}
		return int64(0), "charindex"
	}

	// PATINDEX(pattern, target)
	if parts, ok := extractSingleCallArgs(trimmed, upper, "PATINDEX("); ok {
		if len(parts) >= 2 {
			pattern := sqlutil.UnquoteSQLString(strings.TrimSpace(parts[0]))
			target := sqlutil.UnquoteSQLString(strings.TrimSpace(parts[1]))
			idx := proc.ComputePatindex(pattern, target)
			return idx, "patindex"
		}
		return int64(0), "patindex"
	}

	// STUFF(str, start, length, replace)
	if parts, ok := extractSingleCallArgs(trimmed, upper, "STUFF("); ok {
		if len(parts) >= 4 {
			str := sqlutil.UnquoteSQLString(strings.TrimSpace(parts[0]))
			start, err1 := strconv.Atoi(strings.TrimSpace(parts[1]))
			length, err2 := strconv.Atoi(strings.TrimSpace(parts[2]))
			replace := sqlutil.UnquoteSQLString(strings.TrimSpace(parts[3]))
			if err1 == nil && err2 == nil {
				runes := []rune(str)
				if start >= 1 && start <= len(runes)+1 && length >= 0 {
					deleteStart := start - 1
					deleteEnd := deleteStart + length
					if deleteEnd > len(runes) {
						deleteEnd = len(runes)
					}
					res := string(runes[:deleteStart]) + replace + string(runes[deleteEnd:])
					return res, "stuff"
				}
			}
		}
		return nil, "stuff"
	}

	// pg_cancel_backend(pid)
	if strings.HasPrefix(upper, "PG_CANCEL_BACKEND(") && strings.HasSuffix(upper, ")") {
		arg := strings.TrimSpace(trimmed[len("PG_CANCEL_BACKEND(") : len(trimmed)-1])
		if pid, err := strconv.Atoi(arg); err == nil {
			return s.CancelQueryBySPID(pid), "pg_cancel_backend"
		}
		return false, "pg_cancel_backend"
	}

	// pg_terminate_backend(pid)
	if strings.HasPrefix(upper, "PG_TERMINATE_BACKEND(") && strings.HasSuffix(upper, ")") {
		arg := strings.TrimSpace(trimmed[len("PG_TERMINATE_BACKEND(") : len(trimmed)-1])
		if pid, err := strconv.Atoi(arg); err == nil {
			canceled := s.CancelQueryBySPID(pid)
			var targetID string
			if target := s.FindSessionBySPID(pid); target != nil {
				targetID = target.ID
			}
			if targetID != "" {
				s.CloseSession(targetID)
			}
			return canceled || targetID != "", "pg_terminate_backend"
		}
		return false, "pg_terminate_backend"
	}

	// current_setting('setting_name' [, missing_ok])
	if strings.HasPrefix(upper, "CURRENT_SETTING(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("CURRENT_SETTING(") : len(trimmed)-1])
		parts := sqlutil.SplitTopLevel(inner, ',')
		if len(parts) >= 1 {
			param := strings.Trim(strings.TrimSpace(parts[0]), "'\"")
			paramLower := strings.ToLower(param)
			paramNorm := strings.ReplaceAll(paramLower, " ", "_")
			missingOk := false
			if len(parts) >= 2 {
				rawMissing := strings.Trim(strings.TrimSpace(parts[1]), "'\"")
				if strings.EqualFold(rawMissing, "true") || strings.EqualFold(rawMissing, "t") || rawMissing == "1" || strings.EqualFold(rawMissing, "on") {
					missingOk = true
				}
			}

			if cs != nil {
				cs.Mu.Lock()
				v, exists := cs.LocalVars[paramNorm]
				if !exists {
					v, exists = cs.LocalVars[paramLower]
				}
				if !exists {
					v, exists = cs.Vars[paramNorm]
					if !exists {
						v, exists = cs.Vars[paramLower]
					}
				}
				cs.Mu.Unlock()
				if exists && v != nil {
					return fmt.Sprintf("%v", v), "current_setting"
				}
			}

			switch paramNorm {
			case "server_version":
				return "15.0", "current_setting"
			case "server_version_num":
				return "150000", "current_setting"
			case "max_identifier_length":
				return "63", "current_setting"
			case "search_path":
				return "public", "current_setting"
			case "timezone", "time_zone":
				return "UTC", "current_setting"
			case "is_superuser":
				return "on", "current_setting"
			case "standard_conforming_strings":
				return "on", "current_setting"
			case "integer_datetimes":
				return "on", "current_setting"
			case "bytea_output":
				return "hex", "current_setting"
			case "extra_float_digits":
				return "1", "current_setting"
			case "transaction_isolation", "default_transaction_isolation":
				return "read committed", "current_setting"
			default:
				if missingOk {
					return nil, "current_setting"
				}
				return fmt.Errorf("ERROR 42704: unrecognized configuration parameter %q", param), "current_setting"
			}
		}
	}

	// set_config('setting_name', 'new_value', is_local)
	if strings.HasPrefix(upper, "SET_CONFIG(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(trimmed[len("SET_CONFIG(") : len(trimmed)-1])
		parts := sqlutil.SplitTopLevel(inner, ',')
		if len(parts) >= 2 {
			param := strings.Trim(strings.TrimSpace(parts[0]), "'\"")
			newVal := strings.Trim(strings.TrimSpace(parts[1]), "'\"")
			isLocal := false
			if len(parts) >= 3 {
				rawLocal := strings.Trim(strings.TrimSpace(parts[2]), "'\"")
				if strings.EqualFold(rawLocal, "true") || strings.EqualFold(rawLocal, "t") || rawLocal == "1" || strings.EqualFold(rawLocal, "on") {
					isLocal = true
				}
			}
			paramNorm := strings.ReplaceAll(strings.ToLower(param), " ", "_")
			if cs != nil {
				cs.Mu.Lock()
				if isLocal {
					if cs.LocalVars == nil {
						cs.LocalVars = make(map[string]any)
					}
					cs.LocalVars[paramNorm] = newVal
					cs.LocalVars[param] = newVal
				} else {
					cs.Vars[paramNorm] = newVal
					cs.Vars[param] = newVal
				}
				cs.Mu.Unlock()
			}
			return newVal, "set_config"
		}
	}

	// pg_is_other_temp_schema(oid)
	if strings.HasPrefix(upper, "PG_IS_OTHER_TEMP_SCHEMA(") {
		return false, "pg_is_other_temp_schema"
	}

	// PostgreSQL Advisory Lock functions (e.g. Grafana / Rails migration runners)
	if strings.HasPrefix(upper, "PG_TRY_ADVISORY_LOCK(") ||
		strings.HasPrefix(upper, "PG_TRY_ADVISORY_XACT_LOCK(") {
		return true, "pg_try_advisory_lock"
	}
	if strings.HasPrefix(upper, "PG_ADVISORY_UNLOCK(") ||
		strings.HasPrefix(upper, "PG_ADVISORY_UNLOCK_ALL(") {
		return true, "pg_advisory_unlock"
	}
	if strings.HasPrefix(upper, "PG_ADVISORY_LOCK(") ||
		strings.HasPrefix(upper, "PG_ADVISORY_XACT_LOCK(") {
		return true, "pg_advisory_lock"
	}

	// Session variable @var (single identifier only)
	lexVar := proc.NewLexer(trimmed)
	if vt1, vt2 := lexVar.NextToken(), lexVar.NextToken(); vt1.Type == proc.TokenVariable && vt2.Type == proc.TokenEOF {
		if cs != nil {
			cs.Mu.Lock()
			v, exists := cs.Vars[trimmed]
			if !exists {
				v = cs.Vars[strings.TrimPrefix(trimmed, "@")]
			}
			cs.Mu.Unlock()
			if v != nil {
				return v, trimmed
			}
		}
		return nil, trimmed
	}

	// XML/UDT variable method invocation: @x.value(...), @x.query(...) [ENG-020]
	if strings.HasPrefix(trimmed, "@") && strings.Contains(trimmed, ".") && strings.Contains(trimmed, "(") {
		dotIdx := strings.Index(trimmed, ".")
		varName := strings.TrimSpace(trimmed[:dotIdx])
		methodPart := strings.TrimSpace(trimmed[dotIdx+1:])
		parenIdx := strings.Index(methodPart, "(")
		methodName := methodPart
		if parenIdx != -1 {
			methodName = strings.TrimSpace(methodPart[:parenIdx])
		}
		// If variable exists in session, return explicit error for XML/UDT methods rather than silent XML dump
		if cs != nil {
			cs.Mu.Lock()
			_, exists := cs.Vars[varName]
			if !exists {
				_, exists = cs.Vars[strings.TrimPrefix(varName, "@")]
			}
			cs.Mu.Unlock()
			if exists {
				return fmt.Errorf("Msg 2812, Level 16, State 62: Could not find stored procedure/method %q on XML/UDT variable %s", methodName, varName), varName
			}
		}
		return fmt.Errorf("Msg 102, Level 15, State 1: Incorrect syntax near '.'"), trimmed
	}

	// String literal
	if isSingleQuotedLiteral(trimmed) {
		var unquoted string
		if (strings.HasPrefix(trimmed, "N'") || strings.HasPrefix(trimmed, "n'")) && strings.HasSuffix(trimmed, "'") && len(trimmed) >= 3 {
			unquoted = trimmed[2 : len(trimmed)-1]
			unquoted = strings.ReplaceAll(unquoted, "''", "'")
		} else {
			unquoted = trimmed[1 : len(trimmed)-1]
			if trimmed[0] == '\'' {
				unquoted = strings.ReplaceAll(unquoted, "''", "'")
			} else {
				unquoted = strings.ReplaceAll(unquoted, `""`, `"`)
			}
		}
		return unquoted, "?column?"
	}

	// Integer literal
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return n, trimmed
	}

	// Float literal
	if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
		return f, trimmed
	}

	// Boolean literal
	if strings.EqualFold(trimmed, "TRUE") {
		return true, "bool"
	}
	if strings.EqualFold(trimmed, "FALSE") {
		return false, "bool"
	}
	if strings.EqualFold(trimmed, "NULL") {
		return nil, "?column?"
	}

	// Try evaluating expression with proc Parser and EvalRowExpr
	l := proc.AcquireLexer(trimmed)
	defer proc.ReleaseLexer(l)
	p := proc.AcquireParser(l)
	defer proc.ReleaseParser(p)
	astExpr := p.ParseExpr()
	if astExpr != nil && len(p.Errors()) == 0 {
		for p.CurrentToken().Type == proc.TokenSemicolon {
			p.NextToken()
		}
		if p.CurrentToken().Type != proc.TokenEOF {
			return fmt.Errorf("syntax error: unexpected trailing token %q", p.CurrentToken().Literal), trimmed
		}
		var varRow map[string]any
		if cs != nil {
			varRow = cs.EvalContextMap()
		}
		if res, err := proc.EvalRowExpr(astExpr, varRow, nil); err == nil {
			if res != nil {
				return res, trimmed
			}
			if _, isCol := astExpr.(*proc.ColumnRefExpr); !isCol {
				return nil, trimmed
			}
		} else {
			if _, isCol := astExpr.(*proc.ColumnRefExpr); !isCol {
				return err, trimmed
			}
		}
	}

	return trimmed, trimmed
}

func (s *Coordinator) execScalarSelect(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	cleaned = sqlutil.NormalizePgCurrentSchemas(cleaned)
	if !sqlutil.HasPrefixKeyword(cleaned, "SELECT") {
		return nil, fmt.Errorf("invalid SELECT statement")
	}
	rawList := strings.TrimSpace(cleaned[6:])
	// Fail-closed firewall: table-less scalar SELECT cannot have GROUP BY or HAVING
	if groupIdx := sqlutil.FindTopLevelKeyword(rawList, "GROUP BY"); groupIdx != -1 {
		return nil, fmt.Errorf("syntax error: GROUP BY clause is not allowed in table-less SELECT")
	}
	if havingIdx := sqlutil.FindTopLevelKeyword(rawList, "HAVING"); havingIdx != -1 {
		return nil, fmt.Errorf("syntax error: HAVING clause is not allowed in table-less SELECT")
	}

	// Validate trailing clauses on scalar SELECT: ORDER BY, etc.
	if orderIdx := sqlutil.FindTopLevelKeyword(rawList, "ORDER BY"); orderIdx != -1 {
		orderPart := strings.TrimSpace(rawList[orderIdx+8:])
		if err := ValidateOrderByClause(orderPart); err != nil {
			return nil, err
		}
		// In table-less SELECT, column names cannot be referenced in ORDER BY
		items := sqlutil.SplitTopLevel(orderPart, ',')
		for _, item := range items {
			p := proc.NewParser(proc.NewLexer(item))
			if ast := p.ParseExpr(); ast != nil {
				if _, isCol := ast.(*proc.ColumnRefExpr); isCol {
					return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table-less SELECT", item)
				}
			}
		}
		rawList = strings.TrimSpace(rawList[:orderIdx])
	}

	var whereClause string
	hasWhere := false
	if whereIdx := sqlutil.FindTopLevelKeyword(rawList, "WHERE"); whereIdx != -1 {
		whereClause = strings.TrimSpace(rawList[whereIdx+5:])
		rawList = strings.TrimSpace(rawList[:whereIdx])
		hasWhere = true
	}
	if hasWhere && whereClause == "" {
		return nil, fmt.Errorf("syntax error: empty or invalid expression in WHERE clause")
	}
	if hasWhere {
		pWhere := proc.NewParser(proc.NewLexer(whereClause))
		whereAST := pWhere.ParseExpr()
		if whereAST != nil && len(pWhere.Errors()) == 0 {
			if err := planner.CheckDisallowedExprs(whereAST, planner.ScopeWhere); err != nil {
				return nil, err
			}
		}
	}
	if err := ValidateWhereClause(whereClause); err != nil {
		return nil, err
	}
	// In table-less SELECT, column references in WHERE without FROM are invalid
	if whereClause != "" {
		p := proc.NewParser(proc.NewLexer(whereClause))
		if expr := p.ParseExpr(); expr != nil {
			var checkNoCols func(e proc.Expr) error
			checkNoCols = func(e proc.Expr) error {
				if e == nil {
					return nil
				}
				switch node := e.(type) {
				case *proc.ColumnRefExpr:
					if !proc.IsBuiltinFunction(node.Name) && !strings.HasPrefix(node.Name, "@") {
						return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table-less SELECT", node.Name)
					}
				case *proc.BinaryExpr:
					if err := checkNoCols(node.Left); err != nil {
						return err
					}
					return checkNoCols(node.Right)
				case *proc.UnaryExpr:
					return checkNoCols(node.Expr)
				}
				return nil
			}
			if err := checkNoCols(expr); err != nil {
				return nil, err
			}
		}
	}
	// Fail-closed firewall: disallow unsupported clauses on table-less SELECT
	for _, kw := range []string{"LIMIT", "OFFSET", "SET", "VALUES", "JOIN", "ON", "USING", "HAVING", "RETURNING", "OUTPUT", "WINDOW"} {
		if kwIdx := sqlutil.FindTopLevelKeyword(rawList, kw); kwIdx != -1 {
			return nil, fmt.Errorf("syntax error: unexpected clause %q in table-less scalar SELECT", kw)
		}
	}
	for {
		if rem, ok := sqlutil.TrimPrefixKeyword(rawList, "ALL"); ok {
			rawList = rem
		} else if rem, ok := sqlutil.TrimPrefixKeyword(rawList, "DISTINCT"); ok {
			rawList = rem
		} else {
			break
		}
	}
	projItems := sqlutil.SplitTopLevel(rawList, ',')
	if len(projItems) == 0 {
		return nil, fmt.Errorf("no projections specified in SELECT")
	}

	// Check for set-returning generate_series in scalar projection (e.g. SELECT cast(generate_series(1, 10) as numeric))
	for _, item := range projItems {
		if idx := strings.Index(strings.ToLower(item), "generate_series"); idx != -1 {
			openP := strings.Index(item[idx:], "(")
			if openP != -1 {
				absOpen := idx + openP
				closeP := sqlutil.FindMatchingParen(item, absOpen)
				if closeP != -1 {
					seriesArgs := item[absOpen+1 : closeP]
					prefix := item[:idx]
					suffix := item[closeP+1:]
					rewrittenItem := prefix + "value" + suffix
					rewrittenSQL := fmt.Sprintf("SELECT %s FROM generate_series(%s)", rewrittenItem, seriesArgs)
					return s.execSelect(rewrittenSQL, start, cs)
				}
			}
		}
	}

	var columns []string
	var vals []any
	row := make(map[string]any, len(projItems))

	for i, item := range projItems {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		exprStr := item
		alias := ""

		if expr, aliasPart, hasAlias := sqlutil.SplitProjectionAlias(item); hasAlias {
			exprStr = strings.TrimSpace(expr)
			alias = cleanIdentifier(aliasPart)
		}

		if sqlutil.ContainsKeyword(exprStr, "SELECT", true) {
			if alias == "" && sqlutil.HasPrefixKeyword(exprStr, "EXISTS") {
				alias = "exists"
			}
			resolved, err := s.resolveSubqueriesWithSession(exprStr, cs)
			if err != nil {
				return nil, err
			}
			if resolved != exprStr {
				exprStr = resolved
			}
		}

		val, defAlias := s.evalScalarExpr(exprStr, cs)
		if err, isErr := val.(error); isErr {
			return nil, err
		}
		if val == exprStr {
			// If expression failed to evaluate as a recognized scalar, report error
			p := proc.NewParser(proc.NewLexer(exprStr))
			ast := p.ParseExpr()
			if len(p.Errors()) > 0 {
				return nil, fmt.Errorf("syntax error in projection: %s", strings.Join(p.Errors(), "; "))
			}
			if ast == nil {
				return nil, fmt.Errorf("syntax error: invalid projection expression: %s", exprStr)
			}
			for p.CurrentToken().Type == proc.TokenSemicolon {
				p.NextToken()
			}
			if p.CurrentToken().Type != proc.TokenEOF {
				return nil, fmt.Errorf("syntax error: unexpected trailing token %q in expression %q", p.CurrentToken().Literal, exprStr)
			}
			if ast != nil {
				if fn, ok := ast.(*proc.FunctionCallExpr); ok && !proc.IsBuiltinFunction(fn.Name) {
					return nil, fmt.Errorf("unknown scalar function or invalid expression: %s", exprStr)
				}
				var varRow map[string]any
				if cs != nil {
					varRow = cs.EvalContextMap()
				}
				if res, err := proc.EvalRowExpr(ast, varRow, nil); err != nil {
					return nil, err
				} else if res != nil {
					val = res
				} else if _, isCol := ast.(*proc.ColumnRefExpr); isCol {
					// In table-less SELECT, column references without a FROM table are invalid
					return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", exprStr)
				}
			}
		}
		if alias == "" {
			alias = defAlias
		}
		if alias == "" {
			alias = fmt.Sprintf("col_%d", i+1)
		}

		colKey := alias
		if _, exists := row[colKey]; exists {
			colKey = fmt.Sprintf("%s_%d", alias, i+1)
		}

		if sv, ok := val.(storage.Value); ok {
			val = formatStorageValue(sv)
		}

		columns = append(columns, alias)
		vals = append(vals, val)
		row[colKey] = val
	}

	if whereClause != "" {
		resolved, err := s.resolveSubqueriesWithSession(whereClause, cs)
		if err != nil {
			return nil, err
		}
		if resolved != whereClause {
			whereClause = resolved
		}
		p := proc.NewParser(proc.NewLexer(whereClause))
		expr := p.ParseExpr()
		if expr != nil && len(p.Errors()) == 0 {
			varRow := make(map[string]any, len(row)+16)
			if cs != nil {
				for k, v := range cs.EvalContextMap() {
					varRow[k] = v
				}
			}
			for k, v := range row {
				varRow[k] = v
			}
			val, err := proc.EvalRowExpr(expr, varRow, nil)
			if err != nil {
				return nil, err
			}
			matched := proc.IsTruthyValue(val)
			if !matched {
				return &QueryResult{
					Success:      true,
					Command:      "SELECT",
					Columns:      columns,
					Rows:         []map[string]any{},
					Values:       [][]any{},
					RowsAffected: 0,
					DurationUS:   time.Since(start).Microseconds(),
				}, nil
			}
		} else {
			if !evaluateWhereConditionMap(row, whereClause) {
				return &QueryResult{
					Success:      true,
					Command:      "SELECT",
					Columns:      columns,
					Rows:         []map[string]any{},
					Values:       [][]any{},
					RowsAffected: 0,
					DurationUS:   time.Since(start).Microseconds(),
				}, nil
			}
		}
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      columns,
		Rows:         []map[string]any{row},
		Values:       [][]any{vals},
		RowsAffected: 1,
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) execSelectInto(targetTable, projections, fromClause string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	// 1. Check if target table already exists
	if _, err := s.engine.GetTable(targetTable); err == nil {
		return nil, storage.ClassErrorf(storage.ErrObjectAlreadyExists, "table %q already exists", targetTable)
	}

	// 2. Execute underlying SELECT query to retrieve columns and rows
	selectSQL := fmt.Sprintf("SELECT %s FROM %s", projections, fromClause)
	selRes, err := s.execSelect(selectSQL, start, cs)
	if err != nil {
		return nil, err
	}
	if !selRes.Success {
		return selRes, nil
	}

	// 3. Inspect source table schema if available for exact data types
	var srcSchema *storage.TableSchema
	fromFields := strings.Fields(fromClause)
	if len(fromFields) > 0 {
		srcTableName := cleanIdentifier(fromFields[0])
		if sch, err := s.engine.GetTable(srcTableName); err == nil {
			srcSchema = sch
		}
	}

	// 4. Construct target table schema
	schema := &storage.TableSchema{
		Name:    targetTable,
		Columns: make([]storage.Column, 0, len(selRes.Columns)),
	}

	// Determine PK candidate
	pkColName := ""
	if srcSchema != nil {
		if srcPK, err := srcSchema.PrimaryKeyColumn(); err == nil && srcPK != nil {
			for _, col := range selRes.Columns {
				if strings.EqualFold(col, srcPK.Name) {
					pkColName = col
					break
				}
			}
		}
	}

	// Check if pkColName is unique among rows
	if pkColName != "" && len(selRes.Rows) > 0 {
		seen := make(map[string]bool)
		for _, row := range selRes.Rows {
			valKey := fmt.Sprintf("%v", row[pkColName])
			if seen[valKey] {
				pkColName = "" // duplicate found
				break
			}
			seen[valKey] = true
		}
	}

	needSyntheticPK := (pkColName == "")
	if needSyntheticPK {
		schema.Columns = append(schema.Columns, storage.NewSyntheticPKColumn(storage.SyntheticPKRowID))
	}

	for colIdx, colName := range selRes.Columns {
		colType := storage.TypeUnknown
		if colIdx < len(selRes.ColumnTypes) {
			colType = selRes.ColumnTypes[colIdx]
		}
		if colType == storage.TypeUnknown && srcSchema != nil {
			if c, _, found := srcSchema.FindColumn(colName); found {
				colType = c.Type
			}
		}
		if colType == storage.TypeUnknown {
			colType = inferFallbackColumnType(selRes.Rows, colName)
		}

		schema.Columns = append(schema.Columns, storage.Column{
			Name:       colName,
			Type:       colType,
			PrimaryKey: strings.EqualFold(colName, pkColName),
			Nullable:   true,
		})
	}

	// 5. Create table in engine
	if err := s.engine.CreateTable(schema); err != nil {
		return nil, fmt.Errorf("failed to create table %q: %w", targetTable, err)
	}

	// Register temp tables
	if strings.HasPrefix(targetTable, "##") {
		creatorID := "default"
		var instanceID uint64
		if cs != nil {
			if cs.ID != "" {
				creatorID = cs.ID
			}
			instanceID = cs.InstanceID
		}
		s.RegisterGlobalTemp(targetTable, creatorID, instanceID)
	} else if strings.HasPrefix(targetTable, "#") || strings.HasPrefix(strings.ToLower(targetTable), "__temp_") {
		if cs != nil {
			cs.RegisterTempTable(targetTable)
		}
	}

	// 6. Insert rows if any
	if len(selRes.Rows) > 0 {
		var tx storage.Transaction
		var isEphemeral bool
		if cs != nil && cs.Tx() != nil {
			tx = cs.Tx()
			isEphemeral = false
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
			tx = t
			isEphemeral = true
			defer func() { _ = tx.Rollback() }()
		}

		for idx, row := range selRes.Rows {
			rec := make(storage.Record, len(schema.Columns))
			if needSyntheticPK {
				rec["_row_id"] = storage.IntValue(int64(idx + 1))
			}
			for _, col := range schema.Columns {
				if col.Name == "_row_id" {
					continue
				}
				val := row[col.Name]
				rec[col.Name] = convertValue(val, col.Type)
			}
			if err := tx.Insert(targetTable, rec); err != nil {
				if isEphemeral {
					_ = tx.Rollback()
				}
				return nil, fmt.Errorf("failed inserting row into %q: %w", targetTable, err)
			}
		}

		if isEphemeral {
			if err := tx.Commit(); err != nil {
				return nil, fmt.Errorf("transaction commit error: %w", err)
			}
		}
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT INTO",
		RowsAffected: int64(len(selRes.Rows)),
		DurationUS:   time.Since(start).Microseconds(),
		Messages:     []string{fmt.Sprintf("(%d rows affected)", len(selRes.Rows))},
	}, nil
}

func (s *Coordinator) execVBDEDML(command, cleaned string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	var prog *proc.Program
	var err error
	if s.executor != nil && s.executor.Cache() != nil {
		prog, err = s.executor.Cache().GetOrCompile(cleaned)
	} else {
		prog, err = proc.CompileStatement(cleaned)
	}
	if err != nil {
		return nil, proc.DiagnoseParseFailure(cleaned, err)
	}

	isExplicitTx := (cs != nil && cs.Tx() != nil)

	var tx storage.Transaction
	var isEphemeral bool
	var closeFn func()
	if isExplicitTx {
		tx = wrapSessionTx(cs, cs.Tx())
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

	var params map[string]any
	if cs != nil {
		cs.Mu.Lock()
		if len(cs.Vars) > 0 {
			params = make(map[string]any, len(cs.Vars)+2)
			for k, v := range cs.Vars {
				params[k] = v
			}
		}
		if cs.IsPostgres() {
			if params == nil {
				params = make(map[string]any, 2)
			}
			params["identity_insert_all"] = true
		}
		tc := cs.TranCount()
		cs.Mu.Unlock()
		if params == nil {
			params = make(map[string]any, 1)
		}
		params["__trancount__"] = tc
	}

	ctx := cs.GetQueryContext()
	hasStmtSP := false
	if isExplicitTx {
		hasStmtSP = s.beginStmtSavepoint(cs)
	}
	execRes, err := s.executor.ExecuteInTxContext(ctx, prog, params, tx, nil)
	if err != nil {
		if isExplicitTx {
			s.rollbackStmtSavepoint(cs, hasStmtSP)
		}
		if isEphemeral && tx != nil {
			_ = tx.Rollback()
		}
		if closeFn != nil {
			closeFn()
		}
		if errors.Is(err, context.Canceled) || (ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled)) {
			return nil, storage.ClassErrorf(storage.ErrQueryCanceled, "canceling statement due to user request")
		}
		return nil, err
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
			return nil, fmt.Errorf("failed to commit transaction: %w", err)
		}
		_ = tx.Rollback()
		tx = nil
		if closeFn != nil {
			closeFn()
		}
	}

	targetID := execRes.ScopeIdentity
	if targetID <= 0 {
		targetID = execRes.LastIdentity
	}
	if targetID > 0 {
		if kind, table, ok := dmlHead(cleaned); ok && kind == dmlInsert {
			cleanTable := cleanIdentifier(table)
			s.SetTableLastIdentity(cleanTable, targetID)
			if s.catalog != nil {
				if tbl, err := s.engine.GetTable(cleanTable); err == nil && tbl != nil {
					for _, col := range tbl.Columns {
						if col.Identity || col.RawType == "SERIAL" || col.RawType == "BIGSERIAL" || col.RawType == "SMALLSERIAL" {
							seqName := fmt.Sprintf("%s_%s_seq", strings.ToLower(cleanTable), strings.ToLower(col.Name))
							if seq, err := s.catalog.GetSequence(seqName); err == nil && seq != nil {
								_, _ = seq.SetVal(targetID, true)
								if cs != nil {
									cs.SetLastSequenceVal(seqName, targetID)
								}
							}
						}
					}
				}
			}
		}
	}

	s.RecordLastIdentity(execRes.LastIdentity, execRes.ScopeIdentity)

	if cs != nil {
		if execRes.LastIdentity > 0 || execRes.ScopeIdentity > 0 {
			cs.SetIdentity(execRes.LastIdentity, execRes.ScopeIdentity)
		}
		cs.SetRowsAffected(execRes.RowsAffected)
	}

	msg := fmt.Sprintf("(%d rows affected)", execRes.RowsAffected)
	if len(execRes.Logs) > 0 {
		msg = strings.Join(execRes.Logs, "\n")
	}

	return &QueryResult{
		Success:      true,
		Command:      command,
		RowsAffected: execRes.RowsAffected,
		DurationUS:   time.Since(start).Microseconds(),
		Messages:     []string{msg},
	}, nil
}

func (s *Coordinator) execVDBESelect(cleaned string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	var prog *proc.Program
	var err error
	if s.executor != nil && s.executor.Cache() != nil {
		prog, err = s.executor.Cache().GetOrCompile(cleaned)
	} else {
		prog, err = proc.CompileQuery(cleaned)
	}
	if err != nil {
		return nil, proc.DiagnoseParseFailure(cleaned, err)
	}

	var tx storage.Transaction
	if cs != nil && cs.Tx() != nil {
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

	ctx := context.Background()
	var params map[string]any
	if cs != nil {
		tc := cs.TranCount()
		cs.Mu.Lock()
		if cs.QueryCtx != nil {
			ctx = cs.QueryCtx
		}
		params = make(map[string]any, len(cs.Vars)+10)
		for k, v := range cs.Vars {
			params[k] = v
		}
		if cs.Database != "" {
			params["current_database"] = cs.Database
			params["db_name"] = cs.Database
		}
		if cs.IsPostgres() {
			params["__postgres_compat__"] = true
		}
		params["identity"] = cs.sysRegs.LastIdentity
		params["scope_identity"] = cs.sysRegs.ScopeIdentity
		params["rowcount"] = cs.sysRegs.RowsAffected
		params["__trancount__"] = tc
		cs.Mu.Unlock()
	}

	execRes, err := s.executor.ExecuteInTxContext(ctx, prog, params, tx, nil)
	if err != nil {
		return nil, err
	}
	rc := int64(max(len(execRes.Rows), len(execRes.Values)))
	if cs != nil {
		cs.SetRowsAffected(rc)
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      execRes.Columns,
		ColumnTypes:  s.resolveVDBESelectColumnTypes(cleaned, execRes.Columns, cs),
		Rows:         execRes.Rows,
		Values:       execRes.Values,
		RowsAffected: rc,
		DurationUS:   time.Since(start).Microseconds(),
		Messages:     execRes.Logs,
	}, nil
}

func (s *Coordinator) execSetOpSelect(setQuery *planner.SetOpQuery, start time.Time, cs *ClientSession) (*QueryResult, error) {
	defer cs.withoutSkipRowMaps()()
	if len(setQuery.Segments) < 2 {
		return nil, fmt.Errorf("set operator requires at least 2 query branches")
	}

	type branchResult struct {
		iter execution.Iterator
		op   string
	}

	var outCols []string
	var reducedBranches []branchResult

	// Pass 1: Execute branches and reduce INTERSECT with higher precedence
	for i := 0; i < len(setQuery.Segments); i++ {
		seg := setQuery.Segments[i]
		res, err := s.execSelect(seg.Query, start, cs)
		if err != nil {
			return nil, fmt.Errorf("set operation branch %d (%s) failed: %w", i, seg.Op, err)
		}
		if i == 0 {
			outCols = res.Columns
		} else if len(res.Columns) != len(outCols) {
			return nil, fmt.Errorf("all queries combined using %s must have an equal number of expressions (%d != %d)",
				seg.Op, len(outCols), len(res.Columns))
		}

		var bIter execution.Iterator
		if len(res.Values) == len(res.Rows) && len(res.Values) > 0 {
			alignedRows := make([]map[string]any, len(res.Values))
			for rIdx, rowVals := range res.Values {
				m := make(map[string]any, len(outCols))
				for cIdx, colName := range outCols {
					if cIdx < len(rowVals) {
						m[colName] = rowVals[cIdx]
					}
				}
				alignedRows[rIdx] = m
			}
			bIter = execution.NewSliceIterator(alignedRows, outCols)
		} else {
			alignedRows := make([]map[string]any, len(res.Rows))
			for rIdx, r := range res.Rows {
				m := make(map[string]any, len(outCols))
				for cIdx, outCol := range outCols {
					inCol := res.Columns[cIdx]
					if v, ok := r[inCol]; ok {
						m[outCol] = v
					} else if v, ok := r[strings.ToLower(inCol)]; ok {
						m[outCol] = v
					}
				}
				alignedRows[rIdx] = m
			}
			bIter = execution.NewSliceIterator(alignedRows, outCols)
		}

		if seg.Op == "INTERSECT" && len(reducedBranches) > 0 {
			prev := reducedBranches[len(reducedBranches)-1]
			reducedBranches[len(reducedBranches)-1] = branchResult{
				iter: execution.NewSetOpIterator(prev.iter, bIter, execution.SetOpIntersect),
				op:   prev.op,
			}
		} else {
			reducedBranches = append(reducedBranches, branchResult{
				iter: bIter,
				op:   seg.Op,
			})
		}
	}

	if len(reducedBranches) == 0 {
		return nil, fmt.Errorf("empty set operation branches")
	}

	// Pass 2: Left-associative reduction for remaining operators (UNION, UNION ALL, EXCEPT, MINUS)
	var currIter execution.Iterator = reducedBranches[0].iter
	for i := 1; i < len(reducedBranches); i++ {
		setOpType, err := execution.ParseSetOpType(reducedBranches[i].op)
		if err != nil {
			return nil, err
		}
		currIter = execution.NewSetOpIterator(currIter, reducedBranches[i].iter, setOpType)
	}

	// 3. Trailing ORDER BY across entire set operation result
	if setQuery.OrderBy != "" {
		currIter = execution.NewSortIterator(currIter, setQuery.OrderBy)
	}

	// 4. Trailing LIMIT and OFFSET across entire set operation result
	if setQuery.Limit >= 0 || setQuery.Offset > 0 {
		currIter = execution.NewLimitIterator(currIter, setQuery.Limit, setQuery.Offset)
	}

	// 5. Open and materialize results
	ctx := cs.GetQueryContext()
	if err := currIter.Open(ctx); err != nil {
		_ = currIter.Close()
		if errors.Is(err, context.Canceled) || (ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled)) {
			return nil, storage.ClassErrorf(storage.ErrQueryCanceled, "canceling statement due to user request")
		}
		return nil, fmt.Errorf("set operation execution open error: %w", err)
	}
	defer func() { _ = currIter.Close() }()

	var finalRows []map[string]any
	for {
		tuple, err := currIter.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			if errors.Is(err, context.Canceled) || (ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled)) {
				return nil, storage.ClassErrorf(storage.ErrQueryCanceled, "canceling statement due to user request")
			}
			return nil, fmt.Errorf("set operation iterator error: %w", err)
		}
		finalRows = append(finalRows, tuple.ToMap())
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      outCols,
		Rows:         finalRows,
		RowsAffected: int64(len(finalRows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) execSetOpExplain(setQuery *planner.SetOpQuery, analyze bool, start time.Time) (*QueryResult, error) {
	p := s.newPlanner()
	plan, err := p.BuildSetOpPlan(setQuery, func(subSQL string) (*planner.PlanNode, error) {
		qInfo, err := p.ParseSelect(subSQL)
		if err != nil {
			return &planner.PlanNode{ //nolint:nilerr // EXPLAIN cost estimation falls back to default scan node
				Type:          planner.NodeTableScan,
				Relation:      cleanIdentifier(subSQL),
				TotalCost:     10.0,
				EstimatedRows: 10,
			}, nil
		}
		if err := s.rewriteQueryInfoTableNames(nil, qInfo); err != nil {
			return nil, err
		}
		tblName := cleanIdentifier(qInfo.TableName)
		schema, err := s.engine.GetTable(tblName)
		if err != nil {
			return &planner.PlanNode{ //nolint:nilerr // EXPLAIN cost estimation falls back to default scan node
				Type:          planner.NodeTableScan,
				Relation:      tblName,
				TotalCost:     10.0,
				EstimatedRows: 10,
			}, nil
		}
		var stats *planner.TableStats
		if s.catalog != nil {
			stats, _ = s.catalog.GetTableStats(tblName)
		}
		return p.BuildJoinPlanWithStats(qInfo, schema, stats, nil, nil), nil
	})
	if err != nil {
		return nil, fmt.Errorf("set operation explain plan error: %w", err)
	}

	lines := planner.FormatPlanText(plan, analyze)
	rows := make([]map[string]any, len(lines))
	for i, l := range lines {
		rows[i] = map[string]any{"QUERY PLAN": l}
	}

	return &QueryResult{
		Success:      true,
		Command:      "EXPLAIN",
		Columns:      []string{"QUERY PLAN"},
		Rows:         rows,
		RowsAffected: int64(len(rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func normalizeMSSQLPagination(sql string) string {
	return sqlutil.NormalizeMSSQLPagination(sql)
}

func (s *Coordinator) execSelect(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	cleaned = StripLeadingComments(cleaned)
	cleaned = sqlutil.UnwrapOuterParens(cleaned)

	if !sqlutil.HasPrefixKeyword(cleaned, "SELECT") && !sqlutil.HasPrefixKeyword(cleaned, "WITH") && !strings.HasPrefix(cleaned, "(") {
		return nil, fmt.Errorf("invalid SELECT statement: %s", cleaned)
	}

	// -1. T-SQL Variable Assignment: SELECT @var = expr [, ...] [FROM ...]
	if isAssign, res, err := s.tryExecSelectVarAssignment(cleaned, start, cs); isAssign {
		return res, err
	}

	// P-5 Fast-Path: Zero-overhead storage bypass for simple single-PK lookups
	if res, err, ok := s.tryPKLookupBypass(cleaned, start, cs); ok {
		return res, err
	}

	cleaned = normalizeMSSQLPagination(cleaned)
	cleaned = desugarBareTableIn(cleaned)
	cleaned = sqlutil.NormalizePgCurrentSchemas(cleaned)

	// Single-pass lexical trait extraction to skip irrelevant sqlutil scans below.
	qc := proc.ExtractQueryCharacteristics(cleaned)

	// -1. T-SQL FOR JSON clause: SELECT ... FOR JSON PATH / AUTO [,...]
	if qc.HasForClause && hasForJSON(cleaned) {
		return s.execForJSONSelect(cleaned, start, cs)
	}

	// -1. T-SQL FOR XML clause (Legacy XML is Spec-Out)
	if qc.HasForClause && hasForXML(cleaned) {
		return nil, proc.DiagnoseParseFailure(cleaned, fmt.Errorf("FOR XML clause is not supported"))
	}

	// -1. CTE execution: if query begins with WITH, execute via CTE engine.
	unwrapped := cleaned
	if qc.HasParens {
		unwrapped = sqlutil.UnwrapOuterParens(cleaned)
	}
	if sqlutil.HasPrefixKeyword(unwrapped, "WITH") {
		return s.execCTE(unwrapped, start, cs)
	}

	// -1. View expansion: if FROM clause references a known view, rewrite as a CTE.
	//     e.g. SELECT name FROM v_engineers WHERE salary > 85000
	//     becomes WITH v_engineers AS (SELECT id, name, salary FROM employees WHERE dept='Engineering')
	//             SELECT name FROM v_engineers WHERE salary > 85000
	if cteQuery, ok := s.rewriteViewsAsCTEForSession(cleaned, cs); ok {
		// [SEC-007] Verify caller permission on all referenced views before expanding
		if cs != nil && s.catalog != nil {
			for _, v := range s.catalog.ListViews() {
				if sqlutil.ContainsKeyword(cleaned, v.Name, false) {
					if err := s.checkTableAccess(cs, v.Name, auth.PrivSelect); err != nil {
						return nil, err
					}
				}
			}
		}
		return s.execCTE(cteQuery, start, cs)
	}

	// 0. Set Operations: UNION [ALL], INTERSECT, EXCEPT / MINUS
	if qc.HasSetOp {
		if setQuery, ok := planner.FindTopLevelSetOps(cleaned); ok && setQuery != nil && len(setQuery.Segments) >= 2 {
			return s.execSetOpSelect(setQuery, start, cs)
		}
	}

	// 0. SELECT ... INTO <target_table> FROM ... (must precede virtual catalog intercept so SELECT ... INTO #tmp FROM sys.* materializes #tmp)
	if qc.HasInto && sqlutil.HasPrefixKeyword(cleaned, "SELECT") {
		intoIdx := sqlutil.FindTopLevelKeyword(cleaned, "INTO")
		fromIdx := sqlutil.FindTopLevelKeyword(cleaned, "FROM")
		if intoIdx != -1 && fromIdx != -1 && intoIdx < fromIdx {
			projections := strings.TrimSpace(cleaned[6:intoIdx])
			targetTable := cleanIdentifier(strings.TrimSpace(cleaned[intoIdx+4 : fromIdx]))
			fromClause := strings.TrimSpace(cleaned[fromIdx+4:])
			if projections != "" && targetTable != "" && fromClause != "" {
				return s.execSelectInto(targetTable, projections, fromClause, start, cs)
			}
		}
	}

	// 0. Virtual catalog multi-table JOIN intercept (e.g. pg_class JOIN pg_namespace, sys.columns JOIN sys.types)
	if virtual.IsVirtualCatalogJoinQuery(cleaned) {
		return s.execVirtualCatalogJoinSelect(cleaned, start, cs)
	}

	// 0. PIVOT: SELECT ... FROM ... PIVOT (...) ...
	if qc.HasPivot && hasPivot(cleaned) {
		return s.execPivotSelect(cleaned, start, cs)
	}

	// 0. UNPIVOT: SELECT ... FROM ... UNPIVOT (...) ...
	if qc.HasUnpivot && hasUnpivot(cleaned) {
		return s.execUnpivotSelect(cleaned, start, cs)
	}

	// 0. Table-less scalar SELECT: e.g. SELECT 1, SELECT current_database(), SELECT @@VERSION
	if sqlutil.FindTopLevelKeyword(cleaned, "FROM") == -1 {
		upperClean := strings.ToUpper(cleaned)
		if len(upperClean) >= 6 && !strings.Contains(upperClean, "WHERE") && !strings.Contains(upperClean, "ORDER BY") && !strings.Contains(upperClean, "GROUP BY") && !strings.Contains(upperClean, "@@") && !strings.Contains(upperClean, "XACT_STATE") && !strings.Contains(upperClean, "SCOPE_IDENTITY") && !strings.Contains(upperClean, "IDENT_") && !strings.Contains(upperClean, "OBJECT_ID") && !strings.Contains(upperClean, "OBJECT_NAME") && !strings.Contains(upperClean, "DB_NAME") && !strings.Contains(upperClean, "CURRENT_DATABASE") && !strings.Contains(upperClean, "CURRENT_SETTING") && !strings.Contains(upperClean, "SET_CONFIG") && !strings.Contains(upperClean, "PG_CANCEL_BACKEND") && !strings.Contains(upperClean, "PG_TERMINATE_BACKEND") && !strings.Contains(upperClean[6:], "SELECT") && !strings.Contains(cleaned, "->") && !strings.Contains(upperClean, "NEXTVAL") && !strings.Contains(upperClean, "CURRVAL") && !strings.Contains(upperClean, "LASTVAL") && !strings.Contains(upperClean, "SETVAL") && !strings.Contains(upperClean, "TO_REGCLASS") {
			if res, err := s.execVDBESelect(cleaned, start, cs); err == nil && res != nil {
				return res, nil
			}
		}
		return s.execScalarSelect(cleaned, start, cs)
	}

	// 0.4. CROSS APPLY and OUTER APPLY joins
	if qc.HasApply && hasApply(cleaned) {
		return s.execApplySelect(cleaned, start, cs)
	}

	// 0.5. Derived Tables in FROM / JOIN: e.g. FROM (SELECT ...) AS t
	if qc.HasParens && hasDerivedTables(cleaned) {
		rewritten, tempTables, err := s.resolveDerivedTables(cleaned, start, cs)
		if err != nil {
			// Scope-047: roll back any derived temp tables materialized before the failure.
			for _, tbl := range tempTables {
				_ = s.engine.DropTable(tbl)
			}
			return nil, err
		}
		defer func() {
			for _, tbl := range tempTables {
				_ = s.engine.DropTable(tbl)
			}
		}()
		return s.execSelect(rewritten, start, cs)
	}

	// 0.6. T-SQL STRING_SPLIT table-valued function: SELECT ... FROM STRING_SPLIT(...)
	if qc.HasParens && isStringSplitSelect(cleaned) {
		return s.execStringSplitSelect(cleaned, start, cs)
	}

	// 0.65. T-SQL OPENJSON table-valued function: SELECT ... FROM OPENJSON(...)
	if qc.HasParens && isOpenJsonSelect(cleaned) {
		return s.execOpenJsonSelect(cleaned, start, cs)
	}

	// 0.66. PostgreSQL jsonb_array_elements table-valued function
	if qc.HasParens && isJsonbArrayElementsSelect(cleaned) {
		return s.execJsonbArrayElementsSelect(cleaned, start, cs)
	}

	// 0.67. PostgreSQL UNNEST(arr1, arr2, ...) table-valued function
	if qc.HasParens && isUnnestSelect(cleaned) {
		return s.execUnnestSelect(cleaned, start, cs)
	}

	p := s.newPlannerForSession(cs)
	qInfo, parseErr := p.ParseSelect(cleaned)
	if parseErr == nil && qInfo != nil {
		if err := s.rewriteQueryInfoTableNames(cs, qInfo); err != nil {
			return nil, err
		}
		if err := p.DecorrelateSubqueries(qInfo, func(tbl string) bool {
			_, err := s.getTable(cs, cleanIdentifier(tbl))
			return err == nil
		}); err != nil {
			return nil, err
		}
		if err := s.rewriteQueryInfoTableNames(cs, qInfo); err != nil {
			return nil, err
		}

		rawTable := qInfo.TableName
		tableName := cleanIdentifier(rawTable)

		// Check for Table-Valued Function (TVF) invocation: e.g. FROM GetTopAccounts(100) or FROM generate_series(1, 10)
		trimmedRaw := strings.TrimSpace(rawTable)
		if openP := strings.IndexByte(trimmedRaw, '('); openP != -1 && strings.HasSuffix(trimmedRaw, ")") {
			tvfName := cleanIdentifier(strings.TrimSpace(trimmedRaw[:openP]))
			argsRaw := trimmedRaw[openP+1 : len(trimmedRaw)-1]

			if strings.EqualFold(tvfName, "generate_series") {
				return s.execGenerateSeries(argsRaw, qInfo, start, cs)
			}
			if isScalarFromFunction(tvfName) {
				return s.execScalarFunctionFrom(tvfName, argsRaw, qInfo, start, cs)
			}
			fnMeta, err := s.catalog.GetFunction(tvfName)
			if err == nil && fnMeta != nil && fnMeta.IsTableValued {
				var argVals []string
				if strings.TrimSpace(argsRaw) != "" {
					for _, arg := range sqlutil.SplitTopLevel(argsRaw, ',') {
						argVals = append(argVals, strings.TrimSpace(arg))
					}
				}
				innerSQL := fnMeta.Body
				replacements := make(map[string]string, len(fnMeta.Params))
				for i, p := range fnMeta.Params {
					if i < len(argVals) {
						replacements[p.Name] = argVals[i]
					}
				}
				innerSQL = replaceTVFParams(innerSQL, replacements)
				return s.execSelect(innerSQL, start, cs)
			}
		}

		// Intercept Virtual System Catalog Views (sys.* and information_schema.*)
		if s.isVirtualCatalogTable(tableName) {
			return s.execVirtualCatalogSelect(tableName, strings.Join(qInfo.Projections, ", "), qInfo.WhereClause, qInfo.OrderByClause, int(qInfo.LimitCount), start, cs)
		}
		if isScalarFromFunction(tableName) {
			return s.execScalarFunctionFrom(tableName, "", qInfo, start, cs)
		}

		// RBAC Permission Check for primary table and joined relations
		if err := s.checkTableAccess(cs, tableName, auth.PrivSelect); err != nil {
			return nil, err
		}
		var checkJoinAccess func(j *planner.JoinInfo) error
		checkJoinAccess = func(j *planner.JoinInfo) error {
			if j == nil {
				return nil
			}
			if err := s.checkTableAccess(cs, j.Table, auth.PrivSelect); err != nil {
				return err
			}
			for _, nj := range j.Nested {
				if err := checkJoinAccess(nj); err != nil {
					return err
				}
			}
			return nil
		}
		for _, j := range qInfo.Joins {
			if err := checkJoinAccess(j); err != nil {
				return nil, err
			}
		}
		if qInfo.Join != nil {
			if err := s.checkTableAccess(cs, qInfo.Join.Table, auth.PrivSelect); err != nil {
				return nil, err
			}
		}

		var schemas []*storage.TableSchema
		var tblSch *storage.TableSchema
		if tableName != "" {
			sch, err := s.getTable(cs, tableName)
			if err != nil {
				return nil, fmt.Errorf("table %q not found: %w (query: %q)", tableName, err, cleaned)
			}
			tblSch = sch
			schemas = append(schemas, tblSch)
		}
		var collectJoinSchemas func(j *planner.JoinInfo) error
		collectJoinSchemas = func(j *planner.JoinInfo) error {
			if j == nil || strings.EqualFold(j.Type, "SEMI") || strings.EqualFold(j.Type, "ANTI") || strings.EqualFold(j.Type, "ANTI_NULL_AWARE") {
				return nil
			}
			jSch, err := s.getTable(cs, cleanIdentifier(j.Table))
			if err != nil {
				return fmt.Errorf("table %q not found: %w", j.Table, err)
			}
			schemas = append(schemas, jSch)
			for _, nj := range j.Nested {
				if err := collectJoinSchemas(nj); err != nil {
					return err
				}
			}
			return nil
		}
		for _, j := range qInfo.Joins {
			if err := collectJoinSchemas(j); err != nil {
				return nil, err
			}
		}
		if qInfo.Join != nil && !strings.EqualFold(qInfo.Join.Type, "SEMI") && !strings.EqualFold(qInfo.Join.Type, "ANTI") && !strings.EqualFold(qInfo.Join.Type, "ANTI_NULL_AWARE") {
			found := false
			for _, sch := range schemas {
				if sch != nil && strings.EqualFold(sch.Name, cleanIdentifier(qInfo.Join.Table)) {
					found = true
					break
				}
			}
			if !found {
				jSch, err := s.getTable(cs, cleanIdentifier(qInfo.Join.Table))
				if err != nil {
					return nil, fmt.Errorf("table %q not found: %w", qInfo.Join.Table, err)
				}
				schemas = append(schemas, jSch)
			}
		}

		scope := BuildTableScope(qInfo, schemas)
		var registerJoinInScope func(j *planner.JoinInfo)
		registerJoinInScope = func(j *planner.JoinInfo) {
			if j == nil {
				return
			}
			if jSch, err := s.getTable(cs, cleanIdentifier(j.Table)); err == nil && jSch != nil {
				_ = scope.Register(j.Table, j.Alias, jSch)
			}
			for _, nj := range j.Nested {
				registerJoinInScope(nj)
			}
		}
		for _, j := range qInfo.Joins {
			registerJoinInScope(j)
		}
		if qInfo.Join != nil {
			if jSch, err := s.getTable(cs, cleanIdentifier(qInfo.Join.Table)); err == nil && jSch != nil {
				_ = scope.Register(qInfo.Join.Table, qInfo.Join.Alias, jSch)
			}
		}

		var allJoinSchemas []*storage.TableSchema
		allJoinSchemas = append(allJoinSchemas, schemas...)
		for _, j := range qInfo.Joins {
			if strings.EqualFold(j.Type, "SEMI") || strings.EqualFold(j.Type, "ANTI") || strings.EqualFold(j.Type, "ANTI_NULL_AWARE") {
				if jSch, err := s.getTable(cs, cleanIdentifier(j.Table)); err == nil && jSch != nil {
					allJoinSchemas = append(allJoinSchemas, jSch)
				}
			}
		}
		if qInfo.Join != nil && (strings.EqualFold(qInfo.Join.Type, "SEMI") || strings.EqualFold(qInfo.Join.Type, "ANTI") || strings.EqualFold(qInfo.Join.Type, "ANTI_NULL_AWARE")) {
			if jSch, err := s.getTable(cs, cleanIdentifier(qInfo.Join.Table)); err == nil && jSch != nil {
				allJoinSchemas = append(allJoinSchemas, jSch)
			}
		}

		if cs != nil && cs.IsPostgres() {
			qInfo.IsPostgres = true
		}
		rowToJSONExpanded := expandRowToJSONProjections(qInfo, schemas)
		if err := ValidateSelectScope(qInfo, schemas, allJoinSchemas); err != nil {
			return nil, err
		}

		// If query has joins, table/query hints, DISTINCT ON, or row-to-json expansions, execute via Volcano CBO Engine
		if rowToJSONExpanded || len(qInfo.Joins) > 0 || qInfo.Join != nil || len(qInfo.TableHints) > 0 || len(qInfo.QueryHints) > 0 || len(qInfo.DistinctOn) > 0 {
			return s.execVolcanoSelect(qInfo, start, cs)
		}

		// PERF-MIN-MAX-INDEX-SEEK-1: O(1) single-leaf index seek for global MIN / MAX queries
		if res, err, ok := s.tryMinMaxIndexSeek(qInfo, tblSch, start, cs); ok {
			return res, err
		}

		if qInfo.WhereClause != "" {
			resolved, err := s.resolveSubqueriesWithSession(cleaned, cs, tableName, qInfo.TableAlias)
			if err != nil {
				return nil, err
			}
			if resolved != cleaned {
				cleaned = resolved
				if newQInfo, pErr := p.ParseSelect(cleaned); pErr == nil && newQInfo != nil {
					if err := s.rewriteQueryInfoTableNames(cs, newQInfo); err != nil {
						return nil, err
					}
					qInfo = newQInfo
				}
			}
		}

		// If query has unresolved subqueries in WHERE (e.g. correlated), execute via Volcano
		if sqlutil.ContainsKeyword(qInfo.WhereClause, "EXISTS", true) || sqlutil.ContainsKeyword(qInfo.WhereClause, "SELECT", true) {
			return s.execVolcanoSelect(qInfo, start, cs)
		}

		// Composite / single-column index-accelerated SELECT path.
		// Try this before VDBE so that equality conditions on indexed columns
		// benefit from prefix scans even for single-column composite indexes.
		if qInfo.WhereClause != "" && !qInfo.HasAggregates && len(qInfo.GroupByCols) == 0 && !(qInfo.Distinct && (qInfo.LimitCount >= 0 || qInfo.OffsetCount > 0)) {
			if res, ok := s.execIndexSelect(qInfo, tableName, start, cs); ok {
				if qInfo.Distinct {
					res.Rows, res.Values = deduplicateRowsAndValues(res.Rows, res.Values)
					res.RowsAffected = int64(len(res.Rows))
				}
				return res, nil
			}
		}

		// Execute via unified VDBE Virtual Machine Engine (Primary Fast-Path)
		hasComplexInProj := false
		for _, p := range qInfo.Projections {
			pUpper := strings.ToUpper(p)
			if strings.Contains(pUpper, "SELECT") || strings.Contains(pUpper, "OVER") || strings.Contains(pUpper, "FILTER") {
				hasComplexInProj = true
				break
			}
		}
		if !hasComplexInProj && (sqlutil.ContainsKeyword(qInfo.HavingClause, "SELECT", true) || sqlutil.ContainsKeyword(qInfo.HavingClause, "EXISTS", true) || sqlutil.ContainsKeyword(qInfo.OrderByClause, "SELECT", true) || sqlutil.ContainsKeyword(qInfo.OrderByClause, "EXISTS", true)) {
			hasComplexInProj = true
		}
		preferVolcanoParallelAgg := false
		if qInfo.HasAggregates && len(qInfo.GroupByCols) <= execution.MaxGroupByColumns && s.catalog != nil {
			if st, ok := s.catalog.GetTableStats(tableName); ok && st != nil && st.RowCount >= 1000 {
				preferVolcanoParallelAgg = true
			}
		}
		if !preferVolcanoParallelAgg && s.activeLogicalDB(cs) == "" && !strings.HasPrefix(tableName, "__db_") && cs != nil && cs.ID != "internal-vm-subquery" && !hasComplexInProj && len(qInfo.WindowDefs) == 0 && !sqlutil.ContainsKeyword(cleaned, "OVER", true) && !(qInfo.Distinct && (qInfo.LimitCount >= 0 || qInfo.OffsetCount > 0)) {
			if res, err := s.execVDBESelect(cleaned, start, cs); err == nil {
				if qInfo.Distinct {
					res.Rows, res.Values = deduplicateRowsAndValues(res.Rows, res.Values)
					res.RowsAffected = int64(len(res.Rows))
				}
				return res, nil
			}
		}

		// Secondary Execution: Direct Volcano CBO execution
		res, err := s.execVolcanoSelect(qInfo, start, cs)
		if err == nil && res != nil {
			return res, nil
		}
		if err != nil {
			return nil, err
		}
	}

	// 이 부분에 800라인짜리 구형 정규식 스캔 코드가 있었으나 삭제되었습니다 (KISS-5 / REV-ENG-008).
	// ARCH-NOTE(KISS-5 / REV-ENG-008): Formerly, ~800 lines of prototype legacy regex-based table scan (reSelectStmt),
	// manual in-memory filtering, and bubble/slice sorting resided here. That redundant 3rd execution
	// path was retired in favor of the unified 2-tier engine (VDBE Fast-Path + Volcano CBO).
	// Full architectural context is documented in doc/internal/QUERY_EXECUTION_2TIER_ARCHITECTURE.ko.md.
	if parseErr != nil {
		return nil, fmt.Errorf("invalid or unsupported SELECT syntax: %w", parseErr)
	}
	if sqlutil.FindTopLevelKeyword(cleaned, "FROM") == -1 {
		return s.execScalarSelect(cleaned, start, cs)
	}
	return nil, fmt.Errorf("query execution failed")
}

func getRowMapVal(r map[string]any, col string) any {
	if v, ok := r[col]; ok {
		return v
	}
	bareCol := ""
	if q, bare, ok := proc.ParseQualifiedIdent(col); ok && q != "" {
		bareCol = bare
		if v, ok := r[bareCol]; ok {
			return v
		}
	}
	for k, v := range r {
		if strings.EqualFold(k, col) {
			return v
		}
		if bareCol != "" && strings.EqualFold(k, bareCol) {
			return v
		}
	}
	return nil
}

type aggItem struct {
	RawStr     string
	Alias      string
	FuncType   string // "COUNT", "SUM", "AVG", "MIN", "MAX", "NONE"
	ArgCol     string
	IsDistinct bool
}

func parseAggItem(proj string) aggItem {
	proj = strings.TrimSpace(proj)
	alias := ""
	rawExpr := proj
	if idx := sqlutil.FindTopLevelKeyword(proj, "AS"); idx != -1 {
		rawExpr = strings.TrimSpace(proj[:idx])
		alias = cleanIdentifier(strings.TrimSpace(proj[idx+len("AS"):]))
	} else if tokens := strings.Fields(proj); len(tokens) == 2 && !strings.Contains(tokens[1], "(") {
		rawExpr = strings.TrimSpace(tokens[0])
		alias = cleanIdentifier(tokens[1])
	}

	upper := strings.ToUpper(rawExpr)
	var funcType, argCol string
	if strings.HasPrefix(upper, "COUNT(") && strings.HasSuffix(upper, ")") {
		funcType = "COUNT"
		argCol = strings.TrimSpace(rawExpr[6 : len(rawExpr)-1])
	} else if strings.HasPrefix(upper, "SUM(") && strings.HasSuffix(upper, ")") {
		funcType = "SUM"
		argCol = strings.TrimSpace(rawExpr[4 : len(rawExpr)-1])
	} else if strings.HasPrefix(upper, "AVG(") && strings.HasSuffix(upper, ")") {
		funcType = "AVG"
		argCol = strings.TrimSpace(rawExpr[4 : len(rawExpr)-1])
	} else if strings.HasPrefix(upper, "MIN(") && strings.HasSuffix(upper, ")") {
		funcType = "MIN"
		argCol = strings.TrimSpace(rawExpr[4 : len(rawExpr)-1])
	} else if strings.HasPrefix(upper, "MAX(") && strings.HasSuffix(upper, ")") {
		funcType = "MAX"
		argCol = strings.TrimSpace(rawExpr[4 : len(rawExpr)-1])
	} else {
		funcType = "NONE"
		argCol = rawExpr
	}

	isDistinct := false
	if rem, ok := sqlutil.TrimPrefixKeyword(argCol, "DISTINCT"); ok {
		isDistinct = true
		argCol = rem
	}
	argCol = cleanIdentifier(argCol)

	return aggItem{
		RawStr:     rawExpr,
		Alias:      alias,
		FuncType:   funcType,
		ArgCol:     argCol,
		IsDistinct: isDistinct,
	}
}

func compareAggValues(a, b any) int {
	return sqlutil.CompareAny(a, b)
}

func (s *Coordinator) execAggregate(rows []map[string]any, qInfo *planner.QueryInfo, start time.Time) (*QueryResult, error) {
	// 1. Parse projections into aggItems
	var items []aggItem
	var colHeaders []string
	for _, p := range qInfo.Projections {
		item := parseAggItem(p)
		items = append(items, item)
		header := item.Alias
		if header == "" {
			header = item.RawStr
		}
		colHeaders = append(colHeaders, header)
	}

	// 2. Grouping
	type groupBucket struct {
		keys map[string]any
		rows []map[string]any
	}

	var groupOrder []string
	groups := make(map[string]*groupBucket)

	if len(qInfo.GroupByCols) == 0 {
		groupOrder = append(groupOrder, "")
		groups[""] = &groupBucket{
			keys: make(map[string]any),
			rows: rows,
		}
	} else {
		for _, r := range rows {
			var keyParts []string
			keyMap := make(map[string]any)
			sRow := NewSQLRow(r)
			for _, gCol := range qInfo.GroupByCols {
				gClean := cleanIdentifier(gCol)
				v, _ := sRow.Get(gClean)
				keyParts = append(keyParts, fmt.Sprintf("%v", v))
				keyMap[gClean] = v
				if idx := strings.Index(gClean, "."); idx != -1 {
					keyMap[gClean[idx+1:]] = v
				}
			}
			compositeKey := strings.Join(keyParts, "|")
			if _, exists := groups[compositeKey]; !exists {
				groups[compositeKey] = &groupBucket{
					keys: keyMap,
					rows: make([]map[string]any, 0),
				}
				groupOrder = append(groupOrder, compositeKey)
			}
			groups[compositeKey].rows = append(groups[compositeKey].rows, r)
		}
	}

	// 3. Compute Aggregates per bucket
	var aggRows []map[string]any

	for _, gKey := range groupOrder {
		bucket := groups[gKey]
		aggRow := make(map[string]any)
		if len(bucket.rows) > 0 {
			for k, v := range bucket.rows[0] {
				aggRow[k] = v
			}
		}
		for k, v := range bucket.keys {
			aggRow[k] = v
		}

		for _, item := range items {
			var val any
			seenDistinct := make(map[string]struct{})
			switch item.FuncType {
			case "COUNT":
				if item.ArgCol == "*" || item.ArgCol == "" {
					val = int64(len(bucket.rows))
				} else {
					var count int64 = 0
					for _, r := range bucket.rows {
						sRow := NewSQLRow(r)
						v, ok := sRow.Get(item.ArgCol)
						if ok && v != nil && !sRow.IsNull(item.ArgCol) {
							if item.IsDistinct {
								dKey := fmt.Sprintf("%v", v)
								if _, seen := seenDistinct[dKey]; seen {
									continue
								}
								seenDistinct[dKey] = struct{}{}
							}
							count++
						}
					}
					val = count
				}
			case "SUM":
				var sum float64 = 0
				var decSum storage.Decimal
				isDec := false
				hasVal := false
				for _, r := range bucket.rows {
					sRow := NewSQLRow(r)
					v, ok := sRow.Get(item.ArgCol)
					if ok && v != nil && !sRow.IsNull(item.ArgCol) {
						if item.IsDistinct {
							dKey := fmt.Sprintf("%v", v)
							if _, seen := seenDistinct[dKey]; seen {
								continue
							}
							seenDistinct[dKey] = struct{}{}
						}
						strVal := fmt.Sprintf("%v", v)
						if strings.Contains(strVal, ".") {
							isDec = true
						}
						if d, err := storage.ParseDecimal(strVal); err == nil {
							decSum = decSum.Add(d)
							hasVal = true
						} else if n, err := strconv.ParseFloat(strVal, 64); err == nil {
							sum += n
							hasVal = true
						}
					}
				}
				if hasVal {
					if isDec {
						val = decSum.String()
					} else {
						val = decSum.Int64()
					}
				} else {
					val = nil
				}
			case "AVG":
				var sum float64 = 0
				var decSum storage.Decimal
				isDec := false
				var count int64 = 0
				for _, r := range bucket.rows {
					sRow := NewSQLRow(r)
					v, ok := sRow.Get(item.ArgCol)
					if ok && v != nil && !sRow.IsNull(item.ArgCol) {
						if item.IsDistinct {
							dKey := fmt.Sprintf("%v", v)
							if _, seen := seenDistinct[dKey]; seen {
								continue
							}
							seenDistinct[dKey] = struct{}{}
						}
						strVal := fmt.Sprintf("%v", v)
						if strings.Contains(strVal, ".") {
							isDec = true
						}
						if d, err := storage.ParseDecimal(strVal); err == nil {
							decSum = decSum.Add(d)
							count++
						} else if n, err := strconv.ParseFloat(strVal, 64); err == nil {
							sum += n
							count++
						}
					}
				}
				if count > 0 {
					if isDec {
						cDec := storage.NewDecimalFromInt(count, 0)
						if q, err := decSum.Div(cDec, 4); err == nil {
							val = q.String()
						} else {
							val = decSum.String()
						}
					} else {
						val = decSum.Int64() / count
					}
				} else {
					val = nil
				}
			case "MIN":
				var minVal any
				for _, r := range bucket.rows {
					sRow := NewSQLRow(r)
					v, ok := sRow.Get(item.ArgCol)
					if ok && v != nil && !sRow.IsNull(item.ArgCol) {
						if minVal == nil || compareAggValues(v, minVal) < 0 {
							minVal = v
						}
					}
				}
				val = minVal
			case "MAX":
				var maxVal any
				for _, r := range bucket.rows {
					sRow := NewSQLRow(r)
					v, ok := sRow.Get(item.ArgCol)
					if ok && v != nil && !sRow.IsNull(item.ArgCol) {
						if maxVal == nil || compareAggValues(v, maxVal) > 0 {
							maxVal = v
						}
					}
				}
				val = maxVal
			default:
				if v, ok := bucket.keys[item.ArgCol]; ok {
					val = v
				} else if len(bucket.rows) > 0 {
					sRow := NewSQLRow(bucket.rows[0])
					val, _ = sRow.Get(item.ArgCol)
				}
			}

			header := item.Alias
			if header == "" {
				header = item.RawStr
			}
			aggRow[header] = val
			aggRow[item.RawStr] = val
			if item.Alias != "" {
				aggRow[item.Alias] = val
			}
			if item.FuncType != "NONE" {
				aggRow[strings.ToLower(item.RawStr)] = val
				aggRow[strings.ToUpper(item.RawStr)] = val
			}
		}

		// 4. Evaluate HAVING clause
		if qInfo.HavingClause != "" && !evaluateWhereConditionMap(aggRow, qInfo.HavingClause) {
			continue
		}

		// Collect aggregated row
		aggRows = append(aggRows, aggRow)
	}

	// 5. Apply ORDER BY
	if qInfo.OrderByClause != "" && len(aggRows) > 0 {
		orderItems := sqlutil.ParseOrderBy(qInfo.OrderByClause)
		if len(orderItems) > 0 {
			k := int(qInfo.LimitCount + qInfo.OffsetCount)
			if qInfo.LimitCount > 0 && k > 0 && k < len(aggRows) {
				// Top-N heapsort optimization for coordinator execution
				h := &topNRowHeap{
					items:      make([]map[string]any, 0, k),
					itemsOrder: orderItems,
				}
				heap.Init(h)
				for _, row := range aggRows {
					if h.Len() < k {
						heap.Push(h, row)
					} else if compareAggRows(row, h.items[0], orderItems) < 0 {
						h.items[0] = row
						heap.Fix(h, 0)
					}
				}
				aggRows = h.items
				sort.SliceStable(aggRows, func(i, j int) bool {
					return compareAggRows(aggRows[i], aggRows[j], orderItems) < 0
				})
			} else {
				sort.SliceStable(aggRows, func(i, j int) bool {
					return compareAggRows(aggRows[i], aggRows[j], orderItems) < 0
				})
			}
		}
	}

	// 6. Apply OFFSET & LIMIT
	if qInfo.OffsetCount > 0 {
		if int64(len(aggRows)) > qInfo.OffsetCount {
			aggRows = aggRows[qInfo.OffsetCount:]
		} else {
			aggRows = nil
		}
	}
	effectiveLimit := qInfo.LimitCount
	if qInfo.IsTopPercent && effectiveLimit >= 0 {
		effectiveLimit = int64(math.Ceil(float64(len(aggRows)) * float64(effectiveLimit) / 100.0))
	}
	if effectiveLimit >= 0 && int64(len(aggRows)) > effectiveLimit {
		aggRows = aggRows[:effectiveLimit]
	}

	// 7. Project final rows strictly to colHeaders
	finalRows := make([]map[string]any, len(aggRows))
	for i, r := range aggRows {
		fr := make(map[string]any, len(colHeaders))
		for _, h := range colHeaders {
			fr[h] = r[h]
		}
		finalRows[i] = fr
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      colHeaders,
		Rows:         finalRows,
		RowsAffected: int64(len(finalRows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func isSingleQuotedLiteral(s string) bool {
	if (strings.HasPrefix(s, "N'") || strings.HasPrefix(s, "n'")) && strings.HasSuffix(s, "'") && len(s) >= 3 {
		for i := 2; i < len(s)-1; i++ {
			if s[i] == '\'' {
				if i+1 < len(s)-1 && s[i+1] == '\'' {
					i++ // escaped quote ''
					continue
				}
				return false // closed before end of string
			}
		}
		return true
	}
	if len(s) < 2 {
		return false
	}
	quote := s[0]
	if quote != '\'' && quote != '"' {
		return false
	}
	if s[len(s)-1] != quote {
		return false
	}
	for i := 1; i < len(s)-1; i++ {
		if s[i] == quote {
			if i+1 < len(s)-1 && s[i+1] == quote {
				i++ // escaped quote '' or ""
				continue
			}
			return false // closed before end of string
		}
	}
	return true
}

func desugarBareTableIn(sql string) string {
	return sqlutil.DesugarBareTableIn(sql)
}

type selectVarAssignment struct {
	varName string
	exprStr string
}

func parseSelectVarAssignments(query string) (assignments []selectVarAssignment, fromClause string, isAssign bool, err error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	cleaned = StripLeadingComments(cleaned)
	cleaned = sqlutil.UnwrapOuterParens(cleaned)

	if !sqlutil.HasPrefixKeyword(cleaned, "SELECT") {
		return nil, "", false, nil
	}

	fromIdx := sqlutil.FindTopLevelKeyword(cleaned, "FROM")
	var projectionsStr string
	if fromIdx != -1 {
		projectionsStr = cleaned[6:fromIdx]
		fromClause = strings.TrimSpace(cleaned[fromIdx:])
	} else {
		projectionsStr = cleaned[6:]
		fromClause = ""
	}

	projectionsStr = strings.TrimSpace(projectionsStr)
	for {
		if rem, ok := sqlutil.TrimPrefixKeyword(projectionsStr, "ALL"); ok {
			projectionsStr = strings.TrimSpace(rem)
		} else if rem, ok := sqlutil.TrimPrefixKeyword(projectionsStr, "DISTINCT"); ok {
			projectionsStr = strings.TrimSpace(rem)
		} else {
			break
		}
	}

	projItems := sqlutil.SplitTopLevel(projectionsStr, ',')
	if len(projItems) == 0 {
		return nil, "", false, nil
	}

	hasAssign := false
	hasNonAssign := false
	for _, item := range projItems {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		eqIdx := sqlutil.FindTopLevelChar(item, '=')
		if eqIdx == -1 {
			hasNonAssign = true
			continue
		}
		if eqIdx > 0 && (item[eqIdx-1] == '!' || item[eqIdx-1] == '<' || item[eqIdx-1] == '>') {
			hasNonAssign = true
			continue
		}
		if eqIdx+1 < len(item) && item[eqIdx+1] == '=' {
			hasNonAssign = true
			continue
		}

		lhs := strings.TrimSpace(item[:eqIdx])
		rhs := strings.TrimSpace(item[eqIdx+1:])

		if eqIdx > 0 && (item[eqIdx-1] == '+' || item[eqIdx-1] == '-' || item[eqIdx-1] == '*' || item[eqIdx-1] == '/') {
			op := item[eqIdx-1]
			lhs = strings.TrimSpace(item[:eqIdx-1])
			rhs = fmt.Sprintf("%s %c (%s)", lhs, op, rhs)
		}

		if strings.HasPrefix(lhs, "@") && !strings.HasPrefix(lhs, "@@") && !strings.HasPrefix(lhs, "[") {
			hasAssign = true
			assignments = append(assignments, selectVarAssignment{
				varName: lhs,
				exprStr: rhs,
			})
		} else {
			hasNonAssign = true
		}
	}

	if hasAssign && hasNonAssign {
		return nil, "", true, fmt.Errorf("Msg 141, Level 15, State 1: A SELECT statement that assigns a value to a variable must not be combined with data-retrieval operations.")
	}

	if hasAssign {
		return assignments, fromClause, true, nil
	}
	return nil, "", false, nil
}

func (s *Coordinator) setSessionVar(cs *ClientSession, varName string, val any) error {
	if cs == nil {
		return nil
	}
	if sv, ok := val.(storage.Value); ok {
		val = formatStorageValue(sv)
	}
	return cs.CoerceAndSetVar(varName, val)
}

func (s *Coordinator) tryExecSelectVarAssignment(query string, start time.Time, cs *ClientSession) (bool, *QueryResult, error) {
	assignments, fromClause, isAssign, err := parseSelectVarAssignments(query)
	if err != nil {
		return true, nil, err
	}
	if !isAssign {
		return false, nil, nil
	}

	// Case 1: Table-less assignment: SELECT @x = 100, @y = 200
	if fromClause == "" {
		for _, a := range assignments {
			exprStr := a.exprStr
			if sqlutil.ContainsKeyword(exprStr, "SELECT", true) {
				resolved, err := s.resolveSubqueriesWithSession(exprStr, cs)
				if err != nil {
					return true, nil, err
				}
				if resolved != exprStr {
					exprStr = resolved
				}
			}
			val, _ := s.evalScalarExpr(exprStr, cs)
			if val == exprStr {
				p := proc.NewParser(proc.NewLexer(exprStr))
				if ast := p.ParseExpr(); ast != nil {
					var varRow map[string]any
					if cs != nil {
						cs.Mu.Lock()
						if len(cs.Vars) > 0 {
							varRow = make(map[string]any, len(cs.Vars))
							for k, v := range cs.Vars {
								varRow[k] = v
							}
						}
						cs.Mu.Unlock()
					}
					if res, err := proc.EvalRowExpr(ast, varRow, nil); err == nil && res != nil {
						val = res
					}
				}
			}
			if err := s.setSessionVar(cs, a.varName, val); err != nil {
				return true, nil, err
			}
		}

		return true, &QueryResult{
			Success:      true,
			Command:      "SELECT",
			Columns:      nil,
			Rows:         nil,
			Values:       nil,
			RowsAffected: 1,
			DurationUS:   time.Since(start).Microseconds(),
		}, nil
	}

	// Case 2: Relational assignment with FROM clause: SELECT @price = price FROM items WHERE id = 1
	hasAtVar := false
	var projParts []string
	for i, a := range assignments {
		if strings.Contains(a.exprStr, "@") {
			hasAtVar = true
		}
		projParts = append(projParts, fmt.Sprintf("%s AS __assign_%d", a.exprStr, i))
	}
	var rewrittenSQL string
	if hasAtVar {
		rewrittenSQL = fmt.Sprintf("SELECT *, %s %s", strings.Join(projParts, ", "), fromClause)
	} else {
		rewrittenSQL = fmt.Sprintf("SELECT %s %s", strings.Join(projParts, ", "), fromClause)
	}

	selRes, err := s.execSelect(rewrittenSQL, start, cs)
	if err != nil {
		return true, nil, err
	}
	if !selRes.Success {
		return true, selRes, nil
	}

	for _, row := range selRes.Rows {
		evalMap := make(map[string]any, len(row)+16)
		for k, v := range row {
			evalMap[k] = v
			evalMap[strings.ToLower(k)] = v
		}
		if cs != nil {
			cs.Mu.Lock()
			for k, v := range cs.Vars {
				evalMap[k] = v
			}
			cs.Mu.Unlock()
		}

		for i, a := range assignments {
			aliasKey := fmt.Sprintf("__assign_%d", i)
			var finalVal any

			if strings.Contains(a.exprStr, "@") {
				p := proc.NewParser(proc.NewLexer(a.exprStr))
				if ast := p.ParseExpr(); ast != nil {
					if res, err := proc.EvalRowExpr(ast, evalMap, nil); err == nil && res != nil {
						finalVal = res
					}
				}
			}

			if finalVal == nil {
				if v, ok := row[aliasKey]; ok {
					finalVal = v
				} else {
					p := proc.NewParser(proc.NewLexer(a.exprStr))
					if ast := p.ParseExpr(); ast != nil {
						if res, err := proc.EvalRowExpr(ast, evalMap, nil); err == nil {
							finalVal = res
						}
					}
				}
			}

			if err := s.setSessionVar(cs, a.varName, finalVal); err != nil {
				return true, nil, err
			}
			clean := strings.TrimPrefix(a.varName, "@")
			evalMap["@"+clean] = finalVal
			evalMap[clean] = finalVal
			evalMap["@"+strings.ToLower(clean)] = finalVal
			evalMap[strings.ToLower(clean)] = finalVal
		}
	}

	return true, &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      nil,
		Rows:         nil,
		Values:       nil,
		RowsAffected: int64(len(selRes.Rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) evalIntArg(exprStr string, cs *ClientSession) (int64, error) {
	exprStr = strings.TrimSpace(exprStr)
	if n, err := strconv.ParseInt(exprStr, 10, 64); err == nil {
		return n, nil
	}
	val, _ := s.evalScalarExpr(exprStr, cs)
	switch v := val.(type) {
	case int64:
		return v, nil
	case int:
		return int64(v), nil
	case storage.Value:
		if v.Type == storage.TypeInt {
			return v.IVal, nil
		}
		if n, err := strconv.ParseInt(v.String(), 10, 64); err == nil {
			return n, nil
		}
	case string:
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n, nil
		}
	}
	if n, err := strconv.ParseInt(fmt.Sprintf("%v", val), 10, 64); err == nil {
		return n, nil
	}
	return 0, fmt.Errorf("invalid integer argument %q in generate_series", exprStr)
}

func (s *Coordinator) execGenerateSeries(argsRaw string, qInfo *planner.QueryInfo, start time.Time, cs *ClientSession) (*QueryResult, error) {
	args := sqlutil.SplitTopLevel(argsRaw, ',')
	if len(args) < 2 {
		return nil, fmt.Errorf("generate_series requires at least 2 arguments (start, stop)")
	}

	startVal, err := s.evalIntArg(args[0], cs)
	if err != nil {
		return nil, err
	}
	stopVal, err := s.evalIntArg(args[1], cs)
	if err != nil {
		return nil, err
	}
	stepVal := int64(1)
	if len(args) >= 3 {
		step, err := s.evalIntArg(args[2], cs)
		if err != nil {
			return nil, err
		}
		if step == 0 {
			return nil, fmt.Errorf("step size cannot equal zero")
		}
		stepVal = step
	}

	const maxGenerateSeriesRows = uint64(1000000)
	var count int64
	if stepVal > 0 && stopVal >= startVal {
		diff := uint64(stopVal) - uint64(startVal)
		steps := diff / uint64(stepVal)
		if steps >= maxGenerateSeriesRows {
			return nil, fmt.Errorf("generate_series exceeded maximum row limit of 1,000,000")
		}
		count = int64(steps) + 1
	} else if stepVal < 0 && stopVal <= startVal {
		diff := uint64(startVal) - uint64(stopVal)
		absStep := uint64(-stepVal)
		steps := diff / absStep
		if steps >= maxGenerateSeriesRows {
			return nil, fmt.Errorf("generate_series exceeded maximum row limit of 1,000,000")
		}
		count = int64(steps) + 1
	}

	alias := "generate_series"
	if qInfo != nil && qInfo.TableAlias != "" {
		alias = qInfo.TableAlias
	}

	isWildcard := qInfo == nil || len(qInfo.Projections) == 0 || (len(qInfo.Projections) == 1 && (qInfo.Projections[0] == "*" || qInfo.Projections[0] == ""))

	var columns []string
	if isWildcard {
		columns = []string{"value"}
	} else {
		for _, p := range qInfo.Projections {
			colName := p
			if _, asPart, ok := sqlutil.SplitAsAlias(p); ok {
				colName = cleanIdentifier(asPart)
			} else if eqIdx := sqlutil.FindTopLevelChar(p, '='); eqIdx != -1 {
				colName = cleanIdentifier(p[:eqIdx])
			} else if _, ident, ok := proc.ParseQualifiedIdent(p); ok {
				colName = ident
			}
			columns = append(columns, colName)
		}
	}

	rows := make([]map[string]any, 0, count)
	values := make([][]any, 0, count)

	curr := startVal
	for i := int64(0); i < count; i++ {
		rowMap := map[string]any{
			"value":           curr,
			"generate_series": curr,
		}
		if alias != "" {
			rowMap[alias+".value"] = curr
			rowMap[alias+".generate_series"] = curr
		}
		if cs != nil {
			cs.Mu.Lock()
			for k, v := range cs.Vars {
				rowMap[k] = v
			}
			cs.Mu.Unlock()
		}

		if isWildcard {
			rows = append(rows, map[string]any{"value": curr})
			values = append(values, []any{curr})
		} else {
			outRow := make(map[string]any, len(columns))
			outVals := make([]any, len(columns))
			for cIdx, proj := range qInfo.Projections {
				exprStr := proj
				if beforeAs, _, ok := sqlutil.SplitAsAlias(proj); ok {
					exprStr = strings.TrimSpace(beforeAs)
				} else if eqIdx := strings.Index(proj, "="); eqIdx != -1 {
					exprStr = strings.TrimSpace(proj[eqIdx+1:])
				}

				p := proc.NewParser(proc.NewLexer(exprStr))
				ast := p.ParseExpr()
				if ast != nil {
					res, _ := proc.EvalRowExpr(ast, rowMap, nil)
					outRow[columns[cIdx]] = res
					outVals[cIdx] = res
				} else {
					outRow[columns[cIdx]] = curr
					outVals[cIdx] = curr
				}
			}
			rows = append(rows, outRow)
			values = append(values, outVals)
		}

		curr += stepVal
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      columns,
		Rows:         rows,
		Values:       values,
		RowsAffected: int64(len(rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func isScalarFromFunction(name string) bool {
	clean := strings.TrimPrefix(strings.ToLower(proc.CleanSchemaPrefix(name)), "pg_catalog.")
	switch clean {
	case "current_schema", "current_schemas", "current_database", "current_catalog", "to_regclass", "pg_get_viewdef":
		return true
	default:
		return false
	}
}

func (s *Coordinator) resolveViewDef(rawTarget string) (string, bool) {
	if s == nil || s.catalog == nil {
		return "", false
	}
	target := strings.TrimSpace(rawTarget)
	if idx := strings.Index(target, "::"); idx != -1 {
		target = strings.TrimSpace(target[:idx])
	}
	_, rel := sqlutil.NormalizeRelationName(target)
	if rel == "" {
		return "", false
	}
	if v, err := s.catalog.GetView(rel); err == nil && v != nil {
		return v.Query, true
	}
	return "", false
}

func (s *Coordinator) execScalarFunctionFrom(fnName, argsRaw string, qInfo *planner.QueryInfo, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleanFn := strings.TrimPrefix(strings.ToLower(proc.CleanSchemaPrefix(fnName)), "pg_catalog.")
	exprCall := fmt.Sprintf("%s(%s)", cleanFn, argsRaw)
	val, defCol := s.evalScalarExprCore(exprCall, cs)
	if errVal, isErr := val.(error); isErr {
		return nil, errVal
	}
	if defCol == "" || defCol == "?column?" {
		defCol = cleanFn
	}

	alias := defCol
	if qInfo != nil && qInfo.TableAlias != "" {
		alias = qInfo.TableAlias
	}

	rowMap := map[string]any{
		defCol: val,
	}
	if alias != "" {
		rowMap[alias] = val
		rowMap[alias+"."+defCol] = val
	}
	if cs != nil {
		cs.Mu.Lock()
		for k, v := range cs.Vars {
			rowMap[k] = v
		}
		cs.Mu.Unlock()
	}

	// Optional WHERE filtering
	if qInfo != nil && strings.TrimSpace(qInfo.WhereClause) != "" {
		wp := proc.NewParser(proc.NewLexer(qInfo.WhereClause))
		if wAst := wp.ParseExpr(); wAst != nil && len(wp.Errors()) == 0 {
			wRes, err := proc.EvalBoolExprWithErr(wAst, rowMap, nil)
			if err != nil {
				return nil, err
			}
			if !wRes {
				return &QueryResult{
					Success:      true,
					Command:      "SELECT",
					Columns:      []string{defCol},
					Rows:         []map[string]any{},
					Values:       [][]any{},
					RowsAffected: 0,
					DurationUS:   time.Since(start).Microseconds(),
				}, nil
			}
		}
	}

	isWildcard := qInfo == nil || len(qInfo.Projections) == 0 || (len(qInfo.Projections) == 1 && (qInfo.Projections[0] == "*" || qInfo.Projections[0] == ""))
	var columns []string
	var rows []map[string]any
	var values [][]any

	if isWildcard {
		columns = []string{defCol}
		rows = []map[string]any{{defCol: val}}
		values = [][]any{{val}}
	} else {
		outRow := make(map[string]any, len(qInfo.Projections))
		outVals := make([]any, len(qInfo.Projections))
		for cIdx, proj := range qInfo.Projections {
			colName := proj
			exprStr := proj
			if beforeAs, asPart, ok := sqlutil.SplitAsAlias(proj); ok {
				exprStr = strings.TrimSpace(beforeAs)
				colName = cleanIdentifier(asPart)
			} else if eqIdx := sqlutil.FindTopLevelChar(proj, '='); eqIdx != -1 {
				colName = cleanIdentifier(proj[:eqIdx])
				exprStr = strings.TrimSpace(proj[eqIdx+1:])
			} else if _, ident, ok := proc.ParseQualifiedIdent(proj); ok {
				colName = ident
			} else {
				colName = cleanIdentifier(proj)
			}
			columns = append(columns, colName)

			if strings.EqualFold(strings.TrimSpace(exprStr), defCol) || strings.EqualFold(strings.TrimSpace(exprStr), alias) || strings.EqualFold(strings.TrimSpace(exprStr), alias+"."+defCol) {
				outRow[colName] = val
				outVals[cIdx] = val
				continue
			}

			ep := proc.NewParser(proc.NewLexer(exprStr))
			if eAst := ep.ParseExpr(); eAst != nil && len(ep.Errors()) == 0 {
				res, _ := proc.EvalRowExpr(eAst, rowMap, nil)
				outRow[colName] = res
				outVals[cIdx] = res
			} else {
				outRow[colName] = val
				outVals[cIdx] = val
			}
		}
		rows = []map[string]any{outRow}
		values = [][]any{outVals}
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      columns,
		Rows:         rows,
		Values:       values,
		RowsAffected: int64(len(rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

// compareAggRows compares two row maps based on the given order items.
func compareAggRows(r1, r2 map[string]any, orderItems []sqlutil.OrderByItem) int {
	for _, item := range orderItems {
		orderCol := cleanIdentifier(item.Column)
		bareCol := orderCol
		if idx := strings.Index(bareCol, "."); idx != -1 {
			bareCol = bareCol[idx+1:]
		}
		v1, ok1 := r1[orderCol]
		if !ok1 || v1 == nil {
			v1 = r1[bareCol]
		}
		v2, ok2 := r2[orderCol]
		if !ok2 || v2 == nil {
			v2 = r2[bareCol]
		}
		if v1 == nil && v2 == nil {
			continue
		}
		if (v1 == nil || v2 == nil) && item.NullsFirst != nil {
			if *item.NullsFirst {
				if v1 == nil {
					return -1
				}
				return 1
			}
			if v1 == nil {
				return 1
			}
			return -1
		}
		cmp := sqlutil.CompareAny(v1, v2)
		if cmp == 0 {
			continue
		}
		if item.Desc {
			return -cmp
		}
		return cmp
	}
	return 0
}

type topNRowHeap struct {
	items      []map[string]any
	itemsOrder []sqlutil.OrderByItem
}

func (h topNRowHeap) Len() int { return len(h.items) }
func (h topNRowHeap) Less(i, j int) bool {
	return compareAggRows(h.items[i], h.items[j], h.itemsOrder) > 0
} // root is worst
func (h topNRowHeap) Swap(i, j int) { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *topNRowHeap) Push(x any)   { h.items = append(h.items, x.(map[string]any)) }
func (h *topNRowHeap) Pop() any {
	old := h.items
	n := len(old)
	item := old[n-1]
	h.items = old[0 : n-1]
	return item
}

func isTVFIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$'
}

// replaceTVFParams substitutes TVF parameter names at identifier boundaries outside string literals and comments.
func replaceTVFParams(sqlStr string, replacements map[string]string) string {
	if len(replacements) == 0 || sqlStr == "" {
		return sqlStr
	}
	lowerRepl := make(map[string]string, len(replacements))
	for k, v := range replacements {
		lowerRepl[strings.ToLower(k)] = v
	}
	var sb strings.Builder
	sb.Grow(len(sqlStr))
	n := len(sqlStr)
	for i := 0; i < n; {
		ch := sqlStr[i]
		if ch == '\'' {
			start := i
			i++
			for i < n {
				if sqlStr[i] == '\'' {
					i++
					if i < n && sqlStr[i] == '\'' {
						i++
						continue
					}
					break
				}
				i++
			}
			sb.WriteString(sqlStr[start:i])
			continue
		}
		if ch == '-' && i+1 < n && sqlStr[i+1] == '-' {
			start := i
			i += 2
			for i < n && sqlStr[i] != '\n' {
				i++
			}
			sb.WriteString(sqlStr[start:i])
			continue
		}
		if ch == '/' && i+1 < n && sqlStr[i+1] == '*' {
			start := i
			i += 2
			for i+1 < n && !(sqlStr[i] == '*' && sqlStr[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			}
			sb.WriteString(sqlStr[start:i])
			continue
		}
		if ch == '@' || isTVFIdentChar(ch) {
			start := i
			if ch == '@' {
				i++
				if i < n && sqlStr[i] == '@' {
					// System variable @@... is never a TVF parameter.
					for i < n && (sqlStr[i] == '@' || isTVFIdentChar(sqlStr[i])) {
						i++
					}
					sb.WriteString(sqlStr[start:i])
					continue
				}
			}
			for i < n && isTVFIdentChar(sqlStr[i]) {
				i++
			}
			tok := sqlStr[start:i]
			if rep, ok := lowerRepl[strings.ToLower(tok)]; ok {
				sb.WriteString(rep)
			} else {
				sb.WriteString(tok)
			}
			continue
		}
		sb.WriteByte(ch)
		i++
	}
	return sb.String()
}

// expandRowToJSONProjections expands PostgreSQL row-serialization calls such as
// `to_json(obj)`, `to_jsonb(obj)`, or `row_to_json(obj)` (where `obj` is a table
// or derived-subquery alias in the FROM/JOIN list) into `JSON_BUILD_OBJECT(..., '__OPT:NULL')`
// so that NULL fields are preserved and all column references resolve cleanly.
func expandRowToJSONProjections(qInfo *planner.QueryInfo, schemas []*storage.TableSchema) bool {
	if qInfo == nil || len(qInfo.Projections) == 0 || len(schemas) == 0 {
		return false
	}
	aliasSchemas := make(map[string]*storage.TableSchema, len(schemas)*2)
	register := func(tblName, alias string, sch *storage.TableSchema) {
		if sch == nil {
			return
		}
		if alias != "" {
			aliasSchemas[strings.ToLower(sqlutil.CleanIdentifier(alias))] = sch
		}
		if tblName != "" {
			aliasSchemas[strings.ToLower(sqlutil.CleanIdentifier(tblName))] = sch
			aliasSchemas[strings.ToLower(proc.CleanSchemaPrefix(tblName))] = sch
		}
	}
	if qInfo.TableName != "" {
		var priSch *storage.TableSchema
		cleanPri := strings.ToLower(proc.CleanSchemaPrefix(qInfo.TableName))
		for _, sch := range schemas {
			if sch != nil && (strings.EqualFold(sch.Name, qInfo.TableName) || strings.EqualFold(proc.CleanSchemaPrefix(sch.Name), cleanPri)) {
				priSch = sch
				break
			}
		}
		if priSch == nil && len(schemas) == 1 && len(qInfo.Joins) == 0 && qInfo.Join == nil {
			priSch = schemas[0]
		}
		register(qInfo.TableName, qInfo.TableAlias, priSch)
	} else if qInfo.TableAlias != "" && len(schemas) == 1 {
		register("", qInfo.TableAlias, schemas[0])
	}
	findJoinSchema := func(tbl string) *storage.TableSchema {
		cleanJ := strings.ToLower(proc.CleanSchemaPrefix(tbl))
		for _, sch := range schemas {
			if sch != nil && (strings.EqualFold(sch.Name, tbl) || strings.EqualFold(proc.CleanSchemaPrefix(sch.Name), cleanJ)) {
				return sch
			}
		}
		return nil
	}
	for _, j := range qInfo.Joins {
		if j == nil || strings.EqualFold(j.Type, "SEMI") || strings.EqualFold(j.Type, "ANTI") || strings.EqualFold(j.Type, "ANTI_NULL_AWARE") {
			continue
		}
		register(j.Table, j.Alias, findJoinSchema(j.Table))
	}
	if qInfo.Join != nil && !strings.EqualFold(qInfo.Join.Type, "SEMI") && !strings.EqualFold(qInfo.Join.Type, "ANTI") && !strings.EqualFold(qInfo.Join.Type, "ANTI_NULL_AWARE") {
		register(qInfo.Join.Table, qInfo.Join.Alias, findJoinSchema(qInfo.Join.Table))
	}
	if len(aliasSchemas) == 0 {
		return false
	}

	buildObjExpr := func(qualIdent string, sch *storage.TableSchema) proc.Expr {
		args := make([]proc.Expr, 0, len(sch.Columns)*2+1)
		for _, col := range sch.Columns {
			args = append(args,
				&proc.LiteralExpr{Val: storage.StringValue(col.Name)},
				&proc.ColumnRefExpr{Name: `"` + strings.ReplaceAll(qualIdent, `"`, `""`) + `"."` + strings.ReplaceAll(col.Name, `"`, `""`) + `"`},
			)
		}
		args = append(args, &proc.LiteralExpr{Val: storage.StringValue("__OPT:NULL")})
		return &proc.FunctionCallExpr{
			Name: "JSON_BUILD_OBJECT",
			Args: args,
		}
	}

	var rewriteExpr func(e proc.Expr) (proc.Expr, bool, string)
	rewriteExpr = func(e proc.Expr) (proc.Expr, bool, string) {
		if e == nil {
			return nil, false, ""
		}
		switch node := e.(type) {
		case *proc.FunctionCallExpr:
			upperFn := strings.ToUpper(node.Name)
			isRowToJSON := upperFn == "TO_JSON" || upperFn == "TO_JSONB" || upperFn == "ROW_TO_JSON"
			isAggToJSON := upperFn == "JSON_AGG" || upperFn == "JSONB_AGG" || upperFn == "JSON_ARRAYAGG"
			if (isRowToJSON || isAggToJSON) && len(node.Args) == 1 {
				if colRef, ok := node.Args[0].(*proc.ColumnRefExpr); ok {
					cleanArg := strings.ToLower(sqlutil.CleanIdentifier(colRef.Name))
					if sch, found := aliasSchemas[cleanArg]; found && sch != nil && len(sch.Columns) > 0 {
						if _, _, colExists := sch.FindColumn(cleanArg); !colExists {
							objExpr := buildObjExpr(sqlutil.CleanIdentifier(colRef.Name), sch)
							if isRowToJSON {
								return objExpr, true, strings.ToLower(node.Name)
							}
							cloned := *node
							cloned.Args = []proc.Expr{objExpr}
							return &cloned, true, strings.ToLower(node.Name)
						}
					}
				}
			}
			changed := false
			newArgs := make([]proc.Expr, len(node.Args))
			for idx, arg := range node.Args {
				if na, ok, _ := rewriteExpr(arg); ok {
					newArgs[idx] = na
					changed = true
				} else {
					newArgs[idx] = arg
				}
			}
			if changed {
				cloned := *node
				cloned.Args = newArgs
				return &cloned, true, ""
			}
		case *proc.BinaryExpr:
			nl, cl, _ := rewriteExpr(node.Left)
			nr, cr, _ := rewriteExpr(node.Right)
			if cl || cr {
				cloned := *node
				if cl {
					cloned.Left = nl
				}
				if cr {
					cloned.Right = nr
				}
				return &cloned, true, ""
			}
		case *proc.CastExpr:
			if ni, ci, _ := rewriteExpr(node.Expr); ci {
				cloned := *node
				cloned.Expr = ni
				return &cloned, true, ""
			}
		case *proc.WithinGroupExpr:
			if node.Function != nil {
				if nf, cf, fnAlias := rewriteExpr(node.Function); cf {
					if fnCall, ok := nf.(*proc.FunctionCallExpr); ok {
						cloned := *node
						cloned.Function = fnCall
						return &cloned, true, fnAlias
					}
				}
			}
		}
		return e, false, ""
	}

	expandedAny := false
	for i, proj := range qInfo.Projections {
		exprPart, aliasPart, hasAlias := sqlutil.SplitProjectionAlias(proj)
		parsed, ok := proc.ParseExpr(exprPart)
		if !ok {
			continue
		}
		rewritten, changed, defaultAlias := rewriteExpr(parsed)
		if !changed {
			continue
		}
		expandedAny = true
		newExprStr := rewritten.String()
		if hasAlias && aliasPart != "" {
			outAlias := sqlutil.CleanIdentifier(aliasPart)
			qInfo.Projections[i] = newExprStr + ` AS "` + strings.ReplaceAll(outAlias, `"`, `""`) + `"`
		} else if defaultAlias != "" {
			qInfo.Projections[i] = newExprStr + ` AS "` + strings.ReplaceAll(defaultAlias, `"`, `""`) + `"`
		} else {
			qInfo.Projections[i] = newExprStr
		}
		if qInfo.AST != nil && i < len(qInfo.AST.Projections) {
			qInfo.AST.Projections[i].Expr = rewritten
			if qInfo.AST.Projections[i].Alias == "" && defaultAlias != "" {
				qInfo.AST.Projections[i].Alias = defaultAlias
			}
		}
	}
	return expandedAny
}

// extractSingleCallArgs checks whether trimmed is a single top-level function call matching funcPrefix
// (e.g. "CHARINDEX(") with its matching closing ')' at the end of the string, and splits its
// top-level comma-separated arguments respecting quotes and nested parentheses (Invariant 12).
func extractSingleCallArgs(trimmed, upper, funcPrefix string) ([]string, bool) {
	if !strings.HasPrefix(upper, funcPrefix) || !strings.HasSuffix(upper, ")") {
		return nil, false
	}
	openIdx := len(funcPrefix) - 1
	if sqlutil.FindMatchingParen(trimmed, openIdx) != len(trimmed)-1 {
		return nil, false
	}
	inner := strings.TrimSpace(trimmed[openIdx+1 : len(trimmed)-1])
	return sqlutil.SplitTopLevel(inner, ','), true
}




func resolveSessionWorkMem(cs *ClientSession, defaultWM int64) int64 {
	wm := defaultWM
	if cs == nil {
		return wm
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	var wmVal any
	var ok bool
	if wmVal, ok = cs.LocalVars["work_mem"]; !ok {
		wmVal, ok = cs.Vars["work_mem"]
	}
	if !ok {
		return wm
	}
	switch v := wmVal.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case string:
		if b, err := execution.ParseMemSize(v); err == nil {
			return b
		}
	}
	return wm
}
