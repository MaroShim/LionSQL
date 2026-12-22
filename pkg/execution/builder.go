package execution

import (
	"fmt"
	"strings"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// TableGetter fetches TableSchema by table name.
type TableGetter func(name string) (*storage.TableSchema, error)

// BuildExecutor recursively compiles a planner.PlanNode physical plan tree into an executable Volcano Iterator using default options.
func BuildExecutor(plan *planner.PlanNode, tx storage.Transaction, getTable TableGetter) (Iterator, error) {
	return BuildExecutorWithOptions(plan, tx, getTable, DefaultExecutorOptions())
}

// BuildInstrumentedExecutor compiles a planner.PlanNode physical plan tree into an executable
// Volcano Iterator tree where every operator node is wrapped with an InstrumentedIterator for runtime profiling (OBS-2).
func BuildInstrumentedExecutor(plan *planner.PlanNode, tx storage.Transaction, getTable TableGetter, opts ExecutorOptions) (Iterator, error) {
	return buildExecutorRecursive(plan, tx, getTable, opts, true)
}

// BuildExecutorWithOptions compiles a planner.PlanNode physical plan tree into an executable Volcano Iterator with custom memory limits.
func BuildExecutorWithOptions(plan *planner.PlanNode, tx storage.Transaction, getTable TableGetter, opts ExecutorOptions) (Iterator, error) {
	return buildExecutorRecursive(plan, tx, getTable, opts, false)
}

func buildExecutorRecursive(plan *planner.PlanNode, tx storage.Transaction, getTable TableGetter, opts ExecutorOptions, instrument bool) (Iterator, error) {
	if plan == nil {
		return nil, fmt.Errorf("cannot build executor: plan is nil")
	}

	var op Iterator

	switch plan.Type {
	case planner.NodeEmpty:
		var colMap *ColumnIndexMap
		var cols []string
		if plan.Relation != "" {
			schema, _ := getTable(plan.Relation)
			if schema != nil {
				colMap = NewColumnIndexMap(schema, plan.Alias)
				cols = make([]string, len(schema.Columns))
				for i, c := range schema.Columns {
					cols[i] = c.Name
				}
			}
		}
		op = NewEmptyIterator(cols, colMap)

	case planner.NodeGather:
		child := plan
		if len(plan.Children) > 0 && plan.Children[0] != nil {
			child = plan.Children[0]
		}
		schema, sErr := getTable(child.Relation)
		if sErr != nil {
			return nil, fmt.Errorf("gather table scan schema lookup failed for %q: %w", child.Relation, sErr)
		}
		gIter := NewGatherIterator(tx, child.Relation, child.Alias, schema)
		if plan.Workers > 0 {
			gIter.SetDOP(plan.Workers)
		} else if child.Workers > 0 {
			gIter.SetDOP(child.Workers)
		}
		if len(child.RequiredCols) > 0 {
			gIter.SetRequiredCols(child.RequiredCols)
		}
		if child.FilterCond != "" {
			gIter.SetFilterCond(child.FilterCond)
		}
		if opts.SessionVars != nil {
			gIter.SetSessionVars(opts.SessionVars)
		}
		if opts.Arena != nil {
			gIter.SetArena(opts.Arena)
		}
		op = gIter

	case planner.NodeTableScan:
		schema, sErr := getTable(plan.Relation)
		if sErr != nil {
			return nil, fmt.Errorf("table scan schema lookup failed for %q: %w", plan.Relation, sErr)
		}
		if plan.Workers > 1 {
			gIter := NewGatherIterator(tx, plan.Relation, plan.Alias, schema)
			gIter.SetDOP(plan.Workers)
			if len(plan.RequiredCols) > 0 {
				gIter.SetRequiredCols(plan.RequiredCols)
			}
			if plan.FilterCond != "" {
				gIter.SetFilterCond(plan.FilterCond)
			}
			if opts.SessionVars != nil {
				gIter.SetSessionVars(opts.SessionVars)
			}
			if opts.Arena != nil {
				gIter.SetArena(opts.Arena)
			}
			op = gIter
		} else {
			var sIter *SeqScanIterator
			if len(plan.Partitions) > 0 {
				sIter = NewSeqScanIteratorWithPartitions(tx, plan.Relation, plan.Alias, schema, plan.Partitions)
			} else {
				sIter = NewSeqScanIterator(tx, plan.Relation, plan.Alias, schema)
			}
			if len(plan.RequiredCols) > 0 {
				sIter.SetRequiredCols(plan.RequiredCols)
			}
			if plan.FilterCond != "" {
				sIter.SetFilterCond(plan.FilterCond)
			}
			if opts.SessionVars != nil {
				sIter.SetSessionVars(opts.SessionVars)
			}
			if opts.Arena != nil {
				sIter.SetArena(opts.Arena)
			}
			op = sIter
		}

	case planner.NodeIndexScan, planner.NodeIndexOnlyScan:
		schema, sErr := getTable(plan.Relation)
		if sErr != nil {
			return nil, fmt.Errorf("index scan schema lookup failed for %q: %w", plan.Relation, sErr)
		}

		var it *IndexScanIterator
		if seekKeys, isInList := planner.ParseIndexInListWithVars(plan.IndexCond, schema, opts.SessionVars); isInList {
			it = NewIndexMultiSeekIterator(tx, plan.Relation, plan.Alias, plan.IndexName, seekKeys, schema)
		} else {
			low, high := planner.ParseIndexCondWithVars(plan.IndexCond, schema, opts.SessionVars, plan.IndexName)
			it = NewIndexScanIterator(tx, plan.Relation, plan.Alias, plan.IndexName, low, high, schema)
		}
		it.IndexOnly = (plan.Type == planner.NodeIndexOnlyScan)
		it.Desc = plan.IndexDesc
		if len(plan.RequiredCols) > 0 {
			it.SetRequiredCols(plan.RequiredCols)
		}
		if plan.FilterCond != "" {
			it.SetFilterCond(plan.FilterCond)
		}
		if opts.SessionVars != nil {
			it.SetSessionVars(opts.SessionVars)
		}
		if opts.Arena != nil {
			it.SetArena(opts.Arena)
		}
		if plan.FilterCond != "" {
			fIter := NewFilterIterator(it, plan.FilterCond)
			if opts.SubqueryExecutor != nil {
				fIter.SetSubqueryExecutor(opts.SubqueryExecutor)
			}
			if opts.SessionVars != nil {
				fIter.SetSessionVars(opts.SessionVars)
			}
			op = fIter
		} else {
			op = it
		}

	case planner.NodeFilter:
		if len(plan.Children) == 0 {
			return nil, fmt.Errorf("filter node has no children")
		}
		// Scan-Filter Fusion Pushdown:
		// Push filter condition down directly into child scan for zero-GC early tuple rejection.
		// If instrumentation is requested (e.g. EXPLAIN ANALYZE node measurement), keep individual node counters intact.
		childPlan := plan.Children[0]
		if !instrument {
			if childPlan.Type == planner.NodeTableScan || childPlan.Type == planner.NodeIndexScan || childPlan.Type == planner.NodeIndexOnlyScan {
				if !sqlutil.ContainsKeyword(plan.FilterCond, "SELECT", true) && !sqlutil.ContainsKeyword(plan.FilterCond, "EXISTS", true) {
					cp := *childPlan
					if cp.FilterCond == "" {
						cp.FilterCond = plan.FilterCond
					} else {
						cp.FilterCond = "(" + cp.FilterCond + ") AND (" + plan.FilterCond + ")"
					}
					childPlan = &cp
				}
			}
		}
		child, cErr := buildExecutorRecursive(childPlan, tx, getTable, opts, instrument)
		if cErr != nil {
			return nil, cErr
		}
		fIter := NewFilterIterator(child, plan.FilterCond)
		if opts.SubqueryExecutor != nil {
			fIter.SetSubqueryExecutor(opts.SubqueryExecutor)
		}
		if opts.SessionVars != nil {
			fIter.SetSessionVars(opts.SessionVars)
		}
		op = fIter

	case planner.NodeProjection:
		if len(plan.Children) == 0 {
			return nil, fmt.Errorf("projection node has no children")
		}
		child, cErr := buildExecutorRecursive(plan.Children[0], tx, getTable, opts, instrument)
		if cErr != nil {
			return nil, cErr
		}
		if len(plan.DistinctOn) > 0 {
			child = NewDistinctOnIterator(child, plan.DistinctOn, opts.SessionVars)
		}
		pIter := NewProjectionIterator(child, plan.Projections)
		if opts.SubqueryExecutor != nil {
			pIter.SetSubqueryExecutor(opts.SubqueryExecutor)
		}
		if opts.SessionVars != nil {
			pIter.SetSessionVars(opts.SessionVars)
		}
		op = pIter

	case planner.NodeLimit:
		if len(plan.Children) == 0 {
			return nil, fmt.Errorf("limit node has no children")
		}
		child, cErr := buildExecutorRecursive(plan.Children[0], tx, getTable, opts, instrument)
		if cErr != nil {
			return nil, cErr
		}
		if plan.LimitCount >= 0 {
			k := plan.LimitCount + plan.OffsetCount
			if sIter, ok := child.(*SortIterator); ok {
				sIter.SetLimit(k)
			} else if pIter, ok := child.(*ProjectionIterator); ok {
				if sIter, ok := pIter.child.(*SortIterator); ok {
					sIter.SetLimit(k)
				}
			}
		}
		op = NewLimitIterator(child, plan.LimitCount, plan.OffsetCount)

	case planner.NodeSort:
		if len(plan.Children) == 0 {
			return nil, fmt.Errorf("sort node has no children")
		}
		child, cErr := buildExecutorRecursive(plan.Children[0], tx, getTable, opts, instrument)
		if cErr != nil {
			return nil, cErr
		}
		orderClause := plan.SortKey
		if plan.SortOrder != "" {
			orderClause += " " + plan.SortOrder
		}
		sIter := NewSortIterator(child, orderClause)
		sIter.SetSessionVars(opts.SessionVars)
		if plan.SortLimit > 0 {
			sIter.SetLimit(plan.SortLimit)
		}
		if opts.WorkMem > 0 {
			sIter.SetWorkMem(opts.WorkMem)
		}
		if opts.TempDir != "" {
			sIter.SetTempDir(opts.TempDir)
		}
		if opts.SubqueryExecutor != nil {
			sIter.SetSubqueryExecutor(opts.SubqueryExecutor)
		}
		if opts.Arena != nil {
			sIter.SetArena(opts.Arena)
		}
		op = sIter

	case planner.NodeAggregate:
		if len(plan.Children) == 0 {
			return nil, fmt.Errorf("aggregate node has no children")
		}
		child, cErr := buildExecutorRecursive(plan.Children[0], tx, getTable, opts, instrument)
		if cErr != nil {
			return nil, cErr
		}
		aIter := NewAggregateIteratorWithModifier(child, plan.GroupKeys, plan.GroupByModifier, plan.Projections, plan.HavingCond)
		if len(plan.GroupingSets) > 0 {
			aIter.SetGroupingSets(plan.GroupingSets)
		}
		if opts.WorkMem > 0 {
			aIter.SetWorkMem(opts.WorkMem)
		}
		if opts.Arena != nil {
			aIter.SetArena(opts.Arena)
		}
		if opts.SubqueryExecutor != nil {
			aIter.SetSubqueryExecutor(opts.SubqueryExecutor)
		}
		aIter.SetSessionVars(opts.SessionVars)
		op = aIter

	case planner.NodeWindow:
		if len(plan.Children) == 0 {
			return nil, fmt.Errorf("window node has no children")
		}
		child, cErr := buildExecutorRecursive(plan.Children[0], tx, getTable, opts, instrument)
		if cErr != nil {
			return nil, cErr
		}
		wIter := NewWindowIterator(child, plan.WindowDefs)
		if opts.WorkMem > 0 {
			wIter.SetWorkMem(opts.WorkMem)
		}
		wIter.SetSessionVars(opts.SessionVars)
		op = wIter

	case planner.NodeHashJoin:
		if len(plan.Children) < 2 {
			return nil, fmt.Errorf("hash join requires at least 2 children")
		}
		leftIter, lErr := buildExecutorRecursive(plan.Children[0], tx, getTable, opts, instrument)
		if lErr != nil {
			return nil, lErr
		}

		// Second child may be NodeHash, whose child is the inner scan
		var rightIter Iterator
		if plan.Children[1].Type == planner.NodeHash && len(plan.Children[1].Children) > 0 {
			hashChild, hErr := buildExecutorRecursive(plan.Children[1].Children[0], tx, getTable, opts, instrument)
			if hErr != nil {
				return nil, hErr
			}
			if instrument {
				rightIter = NewInstrumentedIterator(hashChild, plan.Children[1])
			} else {
				rightIter = hashChild
			}
		} else {
			var rErr error
			rightIter, rErr = buildExecutorRecursive(plan.Children[1], tx, getTable, opts, instrument)
			if rErr != nil {
				return nil, rErr
			}
		}

		leftKey, rightKey := ParseJoinCond(plan.HashCond)
		if leftKey == "" && rightKey == "" {
			leftKey, rightKey = ParseJoinCond(plan.JoinCond)
		}

		hIter := NewHashJoinIterator(leftIter, rightIter, plan.JoinType, leftKey, rightKey)
		if plan.BuildSide != "" {
			hIter.SetBuildSide(plan.BuildSide)
		}
		if plan.JoinCond != "" {
			hIter.SetJoinFilter(plan.JoinCond)
		}
		if opts.WorkMem > 0 {
			hIter.SetWorkMem(opts.WorkMem)
		}
		if opts.Arena != nil {
			hIter.SetArena(opts.Arena)
		}
		if opts.SessionVars != nil {
			hIter.SetSessionVars(opts.SessionVars)
		}
		op = hIter

	case planner.NodeMergeJoin:
		if len(plan.Children) < 2 {
			return nil, fmt.Errorf("merge join requires at least 2 children")
		}
		leftIter, lErr := buildExecutorRecursive(plan.Children[0], tx, getTable, opts, instrument)
		if lErr != nil {
			return nil, lErr
		}
		rightIter, rErr := buildExecutorRecursive(plan.Children[1], tx, getTable, opts, instrument)
		if rErr != nil {
			_ = leftIter.Close()
			return nil, rErr
		}

		leftKey, rightKey := ParseJoinCond(plan.MergeCond)
		if leftKey == "" && rightKey == "" {
			leftKey, rightKey = ParseJoinCond(plan.JoinCond)
		}

		if !isPlanSortedOnKey(plan.Children[0], leftKey) {
			sIter := NewSortIterator(leftIter, leftKey+" ASC")
			if opts.WorkMem > 0 {
				sIter.SetWorkMem(opts.WorkMem)
			}
			if opts.TempDir != "" {
				sIter.SetTempDir(opts.TempDir)
			}
			leftIter = sIter
		}
		if !isPlanSortedOnKey(plan.Children[1], rightKey) {
			sIter := NewSortIterator(rightIter, rightKey+" ASC")
			if opts.WorkMem > 0 {
				sIter.SetWorkMem(opts.WorkMem)
			}
			if opts.TempDir != "" {
				sIter.SetTempDir(opts.TempDir)
			}
			rightIter = sIter
		}

		mIter := NewMergeJoinIterator(leftIter, rightIter, plan.JoinType, leftKey, rightKey)
		if opts.WorkMem > 0 {
			mIter.SetWorkMem(opts.WorkMem)
		}
		op = mIter

	case planner.NodeNestedLoop:
		if len(plan.Children) < 2 {
			return nil, fmt.Errorf("nested loop join requires at least 2 children")
		}
		outerIter, oErr := buildExecutorRecursive(plan.Children[0], tx, getTable, opts, instrument)
		if oErr != nil {
			return nil, oErr
		}

		innerPlan := plan.Children[1]
		innerSchema, sErr := getTable(innerPlan.Relation)
		if sErr != nil {
			return nil, fmt.Errorf("nested loop inner schema error: %w", sErr)
		}

		leftKey, rightKey := ParseJoinCond(plan.JoinCond)

		var innerIdx *storage.IndexSchema
		if innerPlan.IndexName == "__pk__" {
			if pkCol, pkErr := innerSchema.PrimaryKeyColumn(); pkErr == nil && pkCol != nil && !innerSchema.IsCompositePK() {
				innerIdx = &storage.IndexSchema{Name: "__pk__", Columns: []string{pkCol.Name}, Unique: true}
			}
		} else if innerPlan.IndexName != "" {
			if idx, _, found := innerSchema.FindIndex(innerPlan.IndexName); found && len(idx.Columns) == 1 {
				innerIdx = idx
			}
		} else if rightKey != "" {
			for i := range innerSchema.Indexes {
				idx := &innerSchema.Indexes[i]
				if len(idx.Columns) == 1 && strings.EqualFold(idx.Columns[0], rightKey) {
					innerIdx = idx
					break
				}
			}
		}

		if innerIdx != nil {
			nIter := NewIndexNestedLoopJoinIterator(outerIter, tx, innerPlan.Relation, innerPlan.Alias, innerIdx, innerSchema, leftKey, plan.JoinType)
			if innerPlan.FilterCond != "" {
				nIter.SetFilter(innerPlan.FilterCond)
			}
			if opts.SessionVars != nil {
				nIter.SetSessionVars(opts.SessionVars)
			}
			if opts.Arena != nil {
				nIter.SetArena(opts.Arena)
			}
			if instrument {
				nIter.SetInnerPlan(innerPlan)
			}
			op = nIter
		} else {
			// Fallback to Hash Join if inner index is absent
			var rIter Iterator
			if len(innerPlan.Children) > 0 || (innerPlan.Type != planner.NodeTableScan && innerPlan.Type != planner.NodeIndexScan) {
				var rErr error
				rIter, rErr = buildExecutorRecursive(innerPlan, tx, getTable, opts, instrument)
				if rErr != nil {
					_ = outerIter.Close()
					return nil, rErr
				}
			} else {
				innerScan := NewSeqScanIterator(tx, innerPlan.Relation, innerPlan.Alias, innerSchema)
				if len(innerPlan.RequiredCols) > 0 {
					innerScan.SetRequiredCols(innerPlan.RequiredCols)
				}
				rIter = innerScan
				if innerPlan.FilterCond != "" {
					fIter := NewFilterIterator(rIter, innerPlan.FilterCond)
					if opts.SubqueryExecutor != nil {
						fIter.SetSubqueryExecutor(opts.SubqueryExecutor)
					}
					if opts.SessionVars != nil {
						fIter.SetSessionVars(opts.SessionVars)
					}
					rIter = fIter
				}
				if instrument {
					rIter = NewInstrumentedIterator(rIter, innerPlan)
				}
			}
			hIter := NewHashJoinIterator(outerIter, rIter, plan.JoinType, leftKey, rightKey)
			if opts.WorkMem > 0 {
				hIter.SetWorkMem(opts.WorkMem)
			}
			if opts.SessionVars != nil {
				hIter.SetSessionVars(opts.SessionVars)
			}
			op = hIter
		}

	case planner.NodeSetOp:
		if len(plan.Children) < 2 {
			return nil, fmt.Errorf("set operator requires at least 2 children")
		}
		leftIter, lErr := buildExecutorRecursive(plan.Children[0], tx, getTable, opts, instrument)
		if lErr != nil {
			return nil, lErr
		}
		rightIter, rErr := buildExecutorRecursive(plan.Children[1], tx, getTable, opts, instrument)
		if rErr != nil {
			_ = leftIter.Close()
			return nil, rErr
		}
		setOpType, sErr := ParseSetOpType(plan.SetOp)
		if sErr != nil {
			_ = leftIter.Close()
			_ = rightIter.Close()
			return nil, sErr
		}
		sOp := NewSetOpIterator(leftIter, rightIter, setOpType)
		if opts.WorkMem > 0 {
			sOp.SetWorkMem(opts.WorkMem)
		}
		op = sOp

	default:
		return nil, fmt.Errorf("unsupported plan node type: %s", plan.Type)
	}

	if instrument && op != nil {
		return NewInstrumentedIterator(op, plan), nil
	}
	return op, nil
}

func isColumnIdent(s string) bool {
	return sqlutil.IsColumnIdent(s)
}

// ParseJoinCond extracts left and right join keys from an equijoin condition expression.
func ParseJoinCond(cond string) (string, string) {
	conds := sqlutil.SplitAndConditions(cond)
	var leftKeys, rightKeys []string
	for _, c := range conds {
		l, r := sqlutil.SplitJoinCond(c)
		if l != "" && r != "" && isColumnIdent(l) && isColumnIdent(r) {
			leftKeys = append(leftKeys, l)
			rightKeys = append(rightKeys, r)
		}
	}
	if len(leftKeys) > 0 {
		return strings.Join(leftKeys, ", "), strings.Join(rightKeys, ", ")
	}
	l, r := sqlutil.SplitJoinCond(cond)
	if l != "" && r != "" && isColumnIdent(l) && isColumnIdent(r) {
		return l, r
	}
	return "", ""
}

func isPlanSortedOnKey(plan *planner.PlanNode, key string) bool {
	if plan == nil || key == "" {
		return false
	}
	cleanKey := strings.TrimSpace(key)
	tableQual := ""
	if q, ident, ok := proc.ParseQualifiedIdent(cleanKey); ok {
		tableQual = strings.ToLower(q)
		cleanKey = strings.ToLower(ident)
	} else {
		cleanKey = strings.ToLower(strings.Trim(cleanKey, "\"`[]"))
	}

	// If table qualifier exists (e.g. u.id or dbo.users.id), extract the trailing table name
	// and verify it matches this node's Relation or Alias.
	// This strictly prevents cross-table column collision where different tables have the same column name.
	if tableQual != "" {
		tParts := sqlutil.SplitTopLevel(tableQual, '.')
		tName := strings.ToLower(strings.Trim(tParts[len(tParts)-1], "\"`[]"))

		matchesTable := false
		if plan.Alias != "" && (strings.EqualFold(plan.Alias, tableQual) || strings.EqualFold(plan.Alias, tName)) {
			matchesTable = true
		} else if plan.Relation != "" && (strings.EqualFold(plan.Relation, tableQual) || strings.EqualFold(plan.Relation, tName)) {
			matchesTable = true
		}
		if !matchesTable {
			return false
		}
	}

	if plan.Type == planner.NodeSort {
		if strings.EqualFold(strings.TrimSpace(plan.SortOrder), "DESC") {
			return false
		}
		sKey := strings.TrimSpace(plan.SortKey)
		sTableQual := ""
		if q, ident, ok := proc.ParseQualifiedIdent(sKey); ok {
			sTableQual = strings.ToLower(q)
			sKey = strings.ToLower(ident)
		} else {
			sKey = strings.ToLower(strings.Trim(sKey, "\"`[]"))
		}

		if tableQual != "" && sTableQual != "" && !strings.EqualFold(tableQual, sTableQual) {
			return false
		}
		return sKey == cleanKey
	}

	if plan.Type == planner.NodeIndexScan || plan.Type == planner.NodeIndexOnlyScan {
		if plan.IndexDesc {
			return false
		}
		leadCol := planner.ExtractIndexLeadingColumn(plan.IndexCond)
		if leadCol != "" && strings.EqualFold(leadCol, cleanKey) {
			return true
		}
	}
	return false
}
