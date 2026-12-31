package execution

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// ErrWindowWorkMemExceeded is returned when the window function materialization exceeds work_mem.
var ErrWindowWorkMemExceeded = errors.New("window function memory budget exceeded")

// WindowIterator evaluates SQL window functions over partitions of materialized rows.
type WindowIterator struct {
	child       Iterator
	windowDefs  []planner.WindowDef
	rows        []Tuple
	currIdx     int
	schema      []string
	colIndexMap *ColumnIndexMap
	workMem     int64
	accumMemory int64
	sessionVars map[string]any
	cmp         ValueComparator
	evalErr     error
}

// SetSessionVars sets session variables context for dialect-aware window evaluation.
func (w *WindowIterator) SetSessionVars(vars map[string]any) {
	w.sessionVars = vars
	w.cmp = NewValueComparator(vars)
}

func (w *WindowIterator) valueComparator() ValueComparator {
	if w.cmp != nil {
		return w.cmp
	}
	return CompareValues
}

// NewWindowIterator creates a new Volcano iterator for window functions.
func NewWindowIterator(child Iterator, defs []planner.WindowDef) *WindowIterator {
	var cols []string
	if child != nil {
		cols = append(cols, child.Schema()...)
	}
	for _, winDef := range defs {
		newColName := winDef.Alias
		if newColName == "" {
			newColName = winDef.RawExpr
		}
		if newColName == "" {
			newColName = winDef.Function
		}
		cols = append(cols, newColName)
	}
	return &WindowIterator{
		child:       child,
		windowDefs:  defs,
		currIdx:     0,
		workMem:     DefaultWorkMem,
		schema:      cols,
		colIndexMap: NewColumnIndexMapFromCols(cols),
	}
}

// SetWorkMem sets the maximum memory budget for materializing window rows ([RULE:BoundedBuffers]).
func (w *WindowIterator) SetWorkMem(bytes int64) {
	if bytes > 0 {
		w.workMem = bytes
	}
}

func (w *WindowIterator) Open(ctx context.Context) (retErr error) {
	if w.child == nil {
		return fmt.Errorf("window: child iterator is nil")
	}
	if err := w.child.Open(ctx); err != nil {
		return err
	}
	defer func() {
		if retErr != nil && w.child != nil {
			_ = w.child.Close()
		}
	}()

	w.rows = nil
	w.accumMemory = 0
	w.evalErr = nil
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, err := w.child.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		tSize := EstimateTupleSize(t)
		if w.workMem > 0 && w.accumMemory+tSize > w.workMem {
			_ = w.child.Close()
			return fmt.Errorf("%w: %s > work_mem (%s)",
				ErrWindowWorkMemExceeded, FormatMemSize(w.accumMemory+tSize), FormatMemSize(w.workMem))
		}
		w.accumMemory += tSize
		w.rows = append(w.rows, t)
	}

	currCols := append([]string(nil), w.child.Schema()...)
	currIndexMap := w.child.ColIndexMap()
	if currIndexMap == nil {
		currIndexMap = NewColumnIndexMapFromCols(currCols)
	}

	if len(w.rows) == 0 {
		for _, winDef := range w.windowDefs {
			if err := w.validateWindowDef(winDef, currIndexMap); err != nil {
				_ = w.child.Close()
				return err
			}
			newColName := winDef.Alias
			if newColName == "" {
				newColName = winDef.RawExpr
			}
			if newColName == "" {
				newColName = winDef.Function
			}
			currCols = append(currCols, newColName)
		}
		w.schema = currCols
		w.colIndexMap = NewColumnIndexMapFromCols(currCols)
		return nil
	}

	// Process each window definition and augment rows with the computed values
	for _, winDef := range w.windowDefs {
		// Validate partition, order by, and argument columns exist in the child schema
		if err := w.validateWindowDef(winDef, currIndexMap); err != nil {
			_ = w.child.Close()
			return err
		}

		// Pre-resolve partition and order column indices for O(1) direct slot lookup
		pColIdxs := make([]int, len(winDef.PartitionKeys))
		pParsed := make([]proc.Expr, len(winDef.PartitionKeys))
		for k, pCol := range winDef.PartitionKeys {
			pColIdxs[k] = -1
			trimmedPCol := strings.TrimSpace(pCol)
			if strings.HasPrefix(trimmedPCol, "'") {
				pParsed[k] = parseWindowExpr(trimmedPCol)
				continue
			}
			cleanPCol := strings.TrimSpace(cleanIdentifierParts(pCol))
			if idx, ok := currIndexMap.Index(cleanPCol); ok {
				pColIdxs[k] = idx
			} else {
				bare := cleanPCol
				if dot := strings.Index(bare, "."); dot != -1 {
					bare = bare[dot+1:]
				}
				if idx2, ok2 := currIndexMap.Index(bare); ok2 {
					pColIdxs[k] = idx2
				}
			}
			if pColIdxs[k] < 0 {
				pParsed[k] = parseWindowExpr(pCol)
			}
		}

		ordColIdxs := make([]int, len(winDef.OrderByKeys))
		ordParsed := make([]proc.Expr, len(winDef.OrderByKeys))
		for k, ord := range winDef.OrderByKeys {
			ordColIdxs[k] = -1
			cleanOrd := strings.TrimSpace(cleanIdentifierParts(ord.Column))
			if idx, ok := currIndexMap.Index(cleanOrd); ok {
				ordColIdxs[k] = idx
			} else {
				bare := cleanOrd
				if dot := strings.Index(bare, "."); dot != -1 {
					bare = bare[dot+1:]
				}
				if idx2, ok2 := currIndexMap.Index(bare); ok2 {
					ordColIdxs[k] = idx2
				}
			}
			if ordColIdxs[k] < 0 {
				ordParsed[k] = parseWindowExpr(ord.Column)
			}
		}

		winValues := make([]any, len(w.rows))

		// 1. Group rows into partitions: map of partitionKey -> []int (row indices)
		partitions := make(map[string][]int)
		var partitionOrder []string
		pgCompat := isPostgresCompat(w.sessionVars)

		for rowIdx, t := range w.rows {
			pKey := ""
			if len(winDef.PartitionKeys) > 0 {
				var b strings.Builder
				for k, pCol := range winDef.PartitionKeys {
					var val any
					if pIdx := pColIdxs[k]; pIdx >= 0 {
						val, _ = t.GetIdx(pIdx)
					} else if pParsed[k] != nil {
						val = getValFromRow(t, pCol, pParsed[k])
					} else {
						val = t.Get(pCol)
					}
					if val == nil {
						b.WriteString("\x00NULL\x1f")
					} else if nc, ok := val.(interface{ IsNullValue() bool }); ok && nc.IsNullValue() {
						b.WriteString("\x00NULL\x1f")
					} else if s, ok := val.(string); ok {
						b.WriteString("str:")
						if pgCompat {
							b.WriteString(s)
						} else {
							b.WriteString(strings.TrimRight(strings.ToLower(s), " "))
						}
						b.WriteString("\x1f")
					} else if sv, ok := val.(storage.Value); ok && sv.Type == storage.TypeVarChar {
						b.WriteString("str:")
						if pgCompat {
							b.WriteString(sv.SVal)
						} else {
							b.WriteString(strings.TrimRight(strings.ToLower(sv.SVal), " "))
						}
						b.WriteString("\x1f")
					} else {
						fmt.Fprintf(&b, "%T:%v\x1f", val, val)
					}
				}
				pKey = b.String()
			}
			if _, exists := partitions[pKey]; !exists {
				partitionOrder = append(partitionOrder, pKey)
			}
			partitions[pKey] = append(partitions[pKey], rowIdx)
		}

		cmpFn := w.valueComparator()
		// 2. Sort within each partition and compute the window function
		for _, pKey := range partitionOrder {
			indices := partitions[pKey]

			if len(winDef.OrderByKeys) > 0 {
				sort.SliceStable(indices, func(i, j int) bool {
					ti := w.rows[indices[i]]
					tj := w.rows[indices[j]]
					for k, ord := range winDef.OrderByKeys {
						var vi, vj any
						if ordIdx := ordColIdxs[k]; ordIdx >= 0 {
							vi, _ = ti.GetIdx(ordIdx)
							vj, _ = tj.GetIdx(ordIdx)
						} else if ordParsed[k] != nil {
							vi = getValFromRow(ti, ord.Column, ordParsed[k])
							vj = getValFromRow(tj, ord.Column, ordParsed[k])
						} else {
							vi = ti.Get(ord.Column)
							vj = tj.Get(ord.Column)
						}
						if vi == nil && vj == nil {
							continue
						}
						if (vi == nil || vj == nil) && ord.NullsFirst != nil {
							if *ord.NullsFirst {
								return vi == nil
							}
							return vi != nil
						}
						cmp := cmpFn(vi, vj)
						if cmp == 0 {
							continue
						}
						if strings.EqualFold(ord.Direction, "DESC") {
							return cmp > 0
						}
						return cmp < 0
					}
					return false
				})
			}

			w.computeWindowFunction(winDef, indices, winValues)
			if w.evalErr != nil {
				return w.evalErr
			}
		}

		// 3. Augment schema and each row with the computed window column
		newColName := winDef.Alias
		if newColName == "" {
			newColName = winDef.RawExpr
		}
		currCols = append(currCols, newColName)

		newIndexMap := &ColumnIndexMap{
			indices: make(map[string]int, len(currIndexMap.indices)+4),
			cols:    currCols,
		}
		for k, v := range currIndexMap.indices {
			newIndexMap.indices[k] = v
		}
		newColIdx := len(currCols) - 1
		newIndexMap.indices[newColName] = newColIdx
		newIndexMap.indices[strings.ToLower(newColName)] = newColIdx
		if winDef.Alias != "" {
			newIndexMap.indices[winDef.Alias] = newColIdx
			newIndexMap.indices[strings.ToLower(winDef.Alias)] = newColIdx
		}
		if winDef.RawExpr != "" {
			newIndexMap.indices[winDef.RawExpr] = newColIdx
			newIndexMap.indices[strings.ToLower(winDef.RawExpr)] = newColIdx
		}

		for i := range w.rows {
			w.rows[i].Values = append(w.rows[i].Values, winValues[i])
			w.rows[i].Index = newIndexMap
		}
		currIndexMap = newIndexMap
	}

	w.schema = currCols
	w.colIndexMap = currIndexMap
	w.currIdx = 0
	return nil
}

func (w *WindowIterator) validateWindowDef(winDef planner.WindowDef, indexMap *ColumnIndexMap) error {
	fn := strings.ToUpper(winDef.Function)
	// Check if window function is recognized
	switch fn {
	case "ROW_NUMBER", "RANK", "DENSE_RANK", "NTILE", "LAG", "LEAD", "PERCENT_RANK", "CUME_DIST",
		"SUM", "COUNT", "AVG", "MIN", "MAX", "FIRST_VALUE", "LAST_VALUE", "NTH_VALUE",
		"PERCENTILE_CONT", "PERCENTILE_DISC", "APPROX_PERCENTILE", "MEDIAN":
		// supported
	default:
		return storage.ClassErrorf(storage.ErrObjectNotFound, "function %s does not exist or is unsupported as a window function", strings.ToLower(fn))
	}

	// Validate function arity
	if err := proc.ValidateBuiltinArity(fn, len(winDef.Args)); err != nil {
		return err
	}
	if fn == "NTH_VALUE" && len(winDef.Args) >= 2 {
		if n, err := strconv.Atoi(strings.TrimSpace(winDef.Args[1])); err == nil && n <= 0 {
			return fmt.Errorf("argument of nth_value must be greater than zero")
		}
	}
	// T-SQL requires ORDER BY in OVER clause for ranking, offset and distribution window functions
	switch fn {
	case "ROW_NUMBER", "RANK", "DENSE_RANK", "NTILE", "LAG", "LEAD", "PERCENT_RANK", "CUME_DIST":
		if len(winDef.OrderByKeys) == 0 {
			return fmt.Errorf("The function %q must have an OVER clause with ORDER BY.", fn)
		}
	}
	if fn == "NTILE" && len(winDef.Args) > 0 {
		n, err := strconv.ParseInt(strings.TrimSpace(winDef.Args[0]), 10, 64)
		if err != nil || n <= 0 {
			return fmt.Errorf("ERROR 22003: Msg 7812, Level 16, State 1: The argument of NTILE must be greater than zero.")
		}
	}
	if (fn == "PERCENTILE_CONT" || fn == "PERCENTILE_DISC") && len(winDef.Args) > 0 {
		// Args[0] is percentile fraction if 1 arg or within group, or Args[1]
		targetFractionStr := winDef.Args[0]
		if len(winDef.Args) > 1 {
			targetFractionStr = winDef.Args[1]
		}
		if p, err := strconv.ParseFloat(strings.TrimSpace(targetFractionStr), 64); err == nil {
			if p < 0.0 || p > 1.0 {
				return fmt.Errorf("ERROR 22003: Msg 8704, Level 16, State 1: Percentile value %v must be between 0.0 and 1.0.", p)
			}
		}
	}
	if (fn == "LAG" || fn == "LEAD") && len(winDef.Args) > 1 {
		argStr := strings.TrimSpace(winDef.Args[1])
		argStr = strings.ReplaceAll(argStr, " ", "")
		if offset, err := strconv.ParseInt(argStr, 10, 64); err == nil && offset < 0 {
			return fmt.Errorf("Msg 8730, Level 16, State 1: Offset argument of LAG or LEAD function must be a non-negative integer.")
		}
	}
	// Validate window frame bounds if frame is present
	if f := winDef.Frame; f != nil {
		if f.Start.Type == planner.FrameUnboundedFollowing {
			return fmt.Errorf("Window frame start cannot be UNBOUNDED FOLLOWING.")
		}
		if f.End.Type == planner.FrameUnboundedPreceding {
			return fmt.Errorf("Window frame end cannot be UNBOUNDED PRECEDING.")
		}
		if f.Start.Type == planner.FrameFollowing && f.End.Type == planner.FramePreceding {
			return fmt.Errorf("Window frame start cannot be FOLLOWING if frame end is PRECEDING.")
		}
		if f.Start.Type == planner.FrameFollowing && f.End.Type == planner.FrameFollowing {
			if f.Start.Offset > f.End.Offset {
				return fmt.Errorf("Window frame start offset cannot exceed frame end offset.")
			}
		}
		if f.Start.Type == planner.FramePreceding && f.End.Type == planner.FramePreceding {
			if f.Start.Offset < f.End.Offset {
				return fmt.Errorf("Window frame start offset cannot be smaller than frame end offset.")
			}
		}
	}
	// Validate partition columns
	for _, pCol := range winDef.PartitionKeys {
		trimmed := strings.TrimSpace(pCol)
		if strings.HasPrefix(trimmed, "'") {
			continue
		}
		cleanPCol := strings.TrimSpace(cleanIdentifierParts(pCol))
		_, bare, ok := proc.ParseQualifiedIdent(cleanPCol)
		if !ok {
			continue
		}
		if _, found := indexMap.Index(cleanPCol); !found {
			if _, found2 := indexMap.Index(bare); !found2 {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", pCol)
			}
		}
	}
	// Validate order by columns
	for _, ord := range winDef.OrderByKeys {
		trimmed := strings.TrimSpace(ord.Column)
		if strings.HasPrefix(trimmed, "'") {
			continue
		}
		cleanOrd := strings.TrimSpace(cleanIdentifierParts(ord.Column))
		_, bare, ok := proc.ParseQualifiedIdent(cleanOrd)
		if !ok {
			continue
		}
		if _, found := indexMap.Index(cleanOrd); !found {
			if _, found2 := indexMap.Index(bare); !found2 {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", ord.Column)
			}
		}
	}
	// Validate function arguments
	for _, arg := range winDef.Args {
		trimmedArg := strings.TrimSpace(arg)
		if trimmedArg == "" || trimmedArg == "*" || strings.HasPrefix(trimmedArg, "'") {
			continue
		}
		cleanArg := strings.TrimSpace(cleanIdentifierParts(arg))
		if cleanArg == "" || cleanArg == "*" || strings.HasPrefix(cleanArg, "'") {
			continue
		}
		if _, err := strconv.ParseFloat(cleanArg, 64); err == nil {
			continue
		}
		refs := planner.ExtractColumnRefs(arg)
		if len(refs) == 0 {
			if _, bare, ok := proc.ParseQualifiedIdent(cleanArg); ok {
				if _, found := indexMap.Index(cleanArg); !found {
					if _, found2 := indexMap.Index(bare); !found2 {
						return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", arg)
					}
				}
			}
		} else {
			for _, ref := range refs {
				col := ref.Column
				if _, ok := indexMap.Index(col); !ok {
					qualified := col
					if ref.TableOrAlias != "" {
						qualified = ref.TableOrAlias + "." + col
					}
					if _, ok2 := indexMap.Index(qualified); !ok2 {
						if sqlutil.IsSQLTypeName(col) {
							continue
						}
						return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", col)
					}
				}
			}
		}
	}
	return nil
}

func (w *WindowIterator) computeWindowFunction(winDef planner.WindowDef, indices []int, winValues []any) {
	fn := strings.ToUpper(winDef.Function)
	switch fn {
	case "ROW_NUMBER":
		for rank, rowIdx := range indices {
			winValues[rowIdx] = int64(rank + 1)
		}

	case "RANK":
		currentRank := int64(1)
		for i, rowIdx := range indices {
			if i > 0 {
				prevIdx := indices[i-1]
				if !sameSortKeysCS(w.rows[rowIdx], w.rows[prevIdx], winDef.OrderByKeys, isPostgresCompat(w.sessionVars)) {
					currentRank = int64(i + 1)
				}
			}
			winValues[rowIdx] = currentRank
		}

	case "DENSE_RANK":
		currentRank := int64(1)
		for i, rowIdx := range indices {
			if i > 0 {
				prevIdx := indices[i-1]
				if !sameSortKeysCS(w.rows[rowIdx], w.rows[prevIdx], winDef.OrderByKeys, isPostgresCompat(w.sessionVars)) {
					currentRank++
				}
			}
			winValues[rowIdx] = currentRank
		}

	case "NTILE":
		buckets := int64(1)
		if len(winDef.Args) > 0 {
			if n, err := strconv.ParseInt(strings.TrimSpace(winDef.Args[0]), 10, 64); err == nil && n > 0 {
				buckets = n
			}
		}
		totalRows := int64(len(indices))
		base := totalRows / buckets
		rem := totalRows % buckets
		for i, rowIdx := range indices {
			idx := int64(i)
			var b int64
			if idx < rem*(base+1) {
				b = 1 + idx/(base+1)
			} else {
				idxPrime := idx - rem*(base+1)
				if base > 0 {
					b = 1 + rem + idxPrime/base
				} else {
					b = buckets
				}
			}
			winValues[rowIdx] = b
		}

	case "PERCENT_RANK":
		n := len(indices)
		if n <= 1 {
			for _, rowIdx := range indices {
				winValues[rowIdx] = float64(0)
			}
		} else {
			currentRank := int64(1)
			for i, rowIdx := range indices {
				if i > 0 {
					prevIdx := indices[i-1]
					if !sameSortKeysCS(w.rows[rowIdx], w.rows[prevIdx], winDef.OrderByKeys, isPostgresCompat(w.sessionVars)) {
						currentRank = int64(i + 1)
					}
				}
				pct := float64(currentRank-1) / float64(n-1)
				winValues[rowIdx] = pct
			}
		}

	case "CUME_DIST":
		n := len(indices)
		for i := 0; i < n; {
			j := i
			for j+1 < n && sameSortKeysCS(w.rows[indices[j+1]], w.rows[indices[i]], winDef.OrderByKeys, isPostgresCompat(w.sessionVars)) {
				j++
			}
			cume := float64(j+1) / float64(n)
			for k := i; k <= j; k++ {
				winValues[indices[k]] = cume
			}
			i = j + 1
		}

	case "LEAD":
		targetCol := ""
		offset := 1
		var defVal any = nil
		if len(winDef.Args) > 0 {
			targetCol = winDef.Args[0]
		}
		targetExpr := parseWindowExpr(targetCol)
		if len(winDef.Args) > 1 {
			if n, err := strconv.Atoi(winDef.Args[1]); err == nil {
				offset = n
			}
		}
		if len(winDef.Args) > 2 {
			defVal = parseLiteralValue(winDef.Args[2])
			if defVal != nil && len(indices) > 0 {
				var sample any
				for _, idx := range indices {
					if v := getValFromRow(w.rows[idx], targetCol, targetExpr); v != nil {
						sample = v
						break
					}
				}
				defVal = coerceDefaultValue(sample, defVal)
			}
		}

		for i, rowIdx := range indices {
			targetI := i + offset
			if targetI >= 0 && targetI < len(indices) {
				targetRowIdx := indices[targetI]
				winValues[rowIdx] = getValFromRow(w.rows[targetRowIdx], targetCol, targetExpr)
			} else {
				winValues[rowIdx] = defVal
			}
		}

	case "LAG":
		targetCol := ""
		offset := 1
		var defVal any = nil
		if len(winDef.Args) > 0 {
			targetCol = winDef.Args[0]
		}
		targetExpr := parseWindowExpr(targetCol)
		if len(winDef.Args) > 1 {
			if n, err := strconv.Atoi(winDef.Args[1]); err == nil {
				offset = n
			}
		}
		if len(winDef.Args) > 2 {
			defVal = parseLiteralValue(winDef.Args[2])
			if defVal != nil && len(indices) > 0 {
				var sample any
				for _, idx := range indices {
					if v := getValFromRow(w.rows[idx], targetCol, targetExpr); v != nil {
						sample = v
						break
					}
				}
				defVal = coerceDefaultValue(sample, defVal)
			}
		}

		for i, rowIdx := range indices {
			targetI := i - offset
			if targetI >= 0 && targetI < len(indices) {
				targetRowIdx := indices[targetI]
				winValues[rowIdx] = getValFromRow(w.rows[targetRowIdx], targetCol, targetExpr)
			} else {
				winValues[rowIdx] = defVal
			}
		}

	case "SUM", "COUNT", "AVG", "MIN", "MAX", "FIRST_VALUE", "LAST_VALUE", "NTH_VALUE":
		w.computeWindowAggregate(winDef, indices, winValues)

	case "PERCENTILE_CONT", "PERCENTILE_DISC", "APPROX_PERCENTILE", "MEDIAN":
		w.computeWindowPercentile(winDef, indices, winValues)
	}
}

func parseWindowExpr(col string) proc.Expr {
	if col == "" || col == "*" {
		return nil
	}
	if _, _, ok := proc.ParseQualifiedIdent(col); ok {
		return nil
	}
	p := proc.NewParser(proc.NewLexer(col))
	if expr := p.ParseExpr(); expr != nil && len(p.Errors()) == 0 {
		return expr
	}
	return nil
}

func getValFromRow(t Tuple, col string, parsed proc.Expr) any {
	if val, ok := t.GetOK(col); ok {
		return val
	}
	if parsed != nil {
		if val, ok := EvalTupleExpr(t, parsed); ok {
			return val
		}
	}
	val, _ := lookupVal(t, col)
	return val
}

func (w *WindowIterator) computeWindowPercentile(winDef planner.WindowDef, indices []int, winValues []any) {
	fn := strings.ToUpper(winDef.Function)
	targetCol := ""
	percentile := 0.5

	if len(winDef.Args) > 0 {
		targetCol = winDef.Args[0]
	}
	parsedExpr := parseWindowExpr(targetCol)
	if len(winDef.Args) > 1 {
		if p, err := strconv.ParseFloat(winDef.Args[1], 64); err == nil {
			percentile = p
		}
	}

	var vals []float64
	for _, rowIdx := range indices {
		if v := getValFromRow(w.rows[rowIdx], targetCol, parsedExpr); v != nil {
			if f, ok := toFloat64(v); ok {
				vals = append(vals, f)
			}
		}
	}

	var computedVal any
	if len(vals) == 0 {
		computedVal = nil
	} else {
		sort.Float64s(vals)
		var res float64
		switch fn {
		case "PERCENTILE_DISC":
			res = ComputePercentileDisc(vals, percentile)
		default: // PERCENTILE_CONT, APPROX_PERCENTILE, MEDIAN
			res = ComputePercentileCont(vals, percentile)
		}
		if res == math.Trunc(res) && res >= float64(math.MinInt64) && res < float64(math.MaxInt64) {
			computedVal = int64(res)
		} else {
			computedVal = res
		}
	}

	for _, rowIdx := range indices {
		winValues[rowIdx] = computedVal
	}
}

func (w *WindowIterator) matchesWindowFilter(t Tuple, filter proc.Expr) bool {
	if filter == nil {
		return true
	}
	matched, err := EvalTupleBoolExprWithContextErr(t, filter, nil, w.sessionVars)
	if err != nil {
		if w.evalErr == nil {
			w.evalErr = err
		}
		return false
	}
	return matched
}

func (w *WindowIterator) computeWindowAggregate(winDef planner.WindowDef, indices []int, winValues []any) {
	fn := strings.ToUpper(winDef.Function)
	targetCol := ""
	if len(winDef.Args) > 0 {
		targetCol = winDef.Args[0]
	}
	parsedExpr := parseWindowExpr(targetCol)

	frame := winDef.Frame
	if frame == nil && len(winDef.OrderByKeys) > 0 {
		// ANSI SQL default with ORDER BY: RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW
		frame = &planner.WindowFrame{
			Unit:  planner.FrameRange,
			Start: planner.FrameBound{Type: planner.FrameUnboundedPreceding},
			End:   planner.FrameBound{Type: planner.FrameCurrentRow},
		}
	}

	if frame == nil {
		// Fast-path: Entire partition computation (no frame / no ORDER BY)
		switch fn {
		case "COUNT":
			cnt := int64(0)
			for _, rowIdx := range indices {
				if !w.matchesWindowFilter(w.rows[rowIdx], winDef.FilterExpr) {
					if w.evalErr != nil {
						return
					}
					continue
				}
				if targetCol == "" || targetCol == "*" || getValFromRow(w.rows[rowIdx], targetCol, parsedExpr) != nil {
					cnt++
				}
			}
			for _, rowIdx := range indices {
				winValues[rowIdx] = cnt
			}
		case "SUM":
			acc := sumAccumulator{
				isPG:    isPostgresCompat(w.sessionVars),
				isInt32: isTsqlInt32Column(w.child, targetCol, w.sessionVars),
			}
			for _, rowIdx := range indices {
				if !w.matchesWindowFilter(w.rows[rowIdx], winDef.FilterExpr) {
					if w.evalErr != nil {
						return
					}
					continue
				}
				if v := getValFromRow(w.rows[rowIdx], targetCol, parsedExpr); v != nil {
					acc.add(v)
					if acc.err != nil {
						w.evalErr = acc.err
						return
					}
				}
			}
			finalVal := acc.value()
			if acc.err != nil {
				w.evalErr = acc.err
				return
			}
			for _, rowIdx := range indices {
				winValues[rowIdx] = finalVal
			}
		case "AVG":
			sum := float64(0)
			count := 0
			for _, rowIdx := range indices {
				if !w.matchesWindowFilter(w.rows[rowIdx], winDef.FilterExpr) {
					if w.evalErr != nil {
						return
					}
					continue
				}
				if v := getValFromRow(w.rows[rowIdx], targetCol, parsedExpr); v != nil {
					if f, ok := toFloat64(v); ok {
						sum += f
						count++
					}
				}
			}
			var avg any = nil
			if count > 0 {
				avg = sum / float64(count)
			}
			for _, rowIdx := range indices {
				winValues[rowIdx] = avg
			}
		case "MIN":
			cmpFn := w.valueComparator()
			var minVal any = nil
			for _, rowIdx := range indices {
				if !w.matchesWindowFilter(w.rows[rowIdx], winDef.FilterExpr) {
					if w.evalErr != nil {
						return
					}
					continue
				}
				v := getValFromRow(w.rows[rowIdx], targetCol, parsedExpr)
				if v != nil {
					if minVal == nil || cmpFn(v, minVal) < 0 {
						minVal = v
					}
				}
			}
			for _, rowIdx := range indices {
				winValues[rowIdx] = minVal
			}
		case "MAX":
			cmpFn := w.valueComparator()
			var maxVal any = nil
			for _, rowIdx := range indices {
				if !w.matchesWindowFilter(w.rows[rowIdx], winDef.FilterExpr) {
					if w.evalErr != nil {
						return
					}
					continue
				}
				v := getValFromRow(w.rows[rowIdx], targetCol, parsedExpr)
				if v != nil {
					if maxVal == nil || cmpFn(v, maxVal) > 0 {
						maxVal = v
					}
				}
			}
			for _, rowIdx := range indices {
				winValues[rowIdx] = maxVal
			}
		case "FIRST_VALUE":
			firstVal := getValFromRow(w.rows[indices[0]], targetCol, parsedExpr)
			for _, rowIdx := range indices {
				winValues[rowIdx] = firstVal
			}
		case "LAST_VALUE":
			lastVal := getValFromRow(w.rows[indices[len(indices)-1]], targetCol, parsedExpr)
			for _, rowIdx := range indices {
				winValues[rowIdx] = lastVal
			}
		case "NTH_VALUE":
			var nthVal any
			if len(winDef.Args) >= 2 {
				if n, err := strconv.Atoi(strings.TrimSpace(winDef.Args[1])); err == nil && n >= 1 && n <= len(indices) {
					nthVal = getValFromRow(w.rows[indices[n-1]], targetCol, parsedExpr)
				}
			}
			for _, rowIdx := range indices {
				winValues[rowIdx] = nthVal
			}
		}
		return
	}

	// Frame-based sliding window computation
	total := len(indices)
	pgCompat := isPostgresCompat(w.sessionVars)
	cmpFn := w.valueComparator()
	for i := 0; i < total; i++ {
		rowIdx := indices[i]
		startK, endK := getFrameBoundsCS(frame, i, total, w.rows, indices, winDef.OrderByKeys, pgCompat)
		if startK >= total || endK < 0 || endK < startK {
			if fn == "COUNT" {
				winValues[rowIdx] = int64(0)
			} else {
				winValues[rowIdx] = nil
			}
			continue
		}
		if startK < 0 {
			startK = 0
		}
		if endK >= total {
			endK = total - 1
		}

		isExcluded := func(k int) bool {
			return frame != nil && frame.ExcludeCurrentRow && k == i
		}

		switch fn {
		case "COUNT":
			cnt := int64(0)
			for k := startK; k <= endK; k++ {
				if isExcluded(k) {
					continue
				}
				kRowIdx := indices[k]
				if !w.matchesWindowFilter(w.rows[kRowIdx], winDef.FilterExpr) {
					continue
				}
				if w.evalErr != nil {
					return
				}
				if targetCol == "" || targetCol == "*" || getValFromRow(w.rows[kRowIdx], targetCol, parsedExpr) != nil {
					cnt++
				}
			}
			winValues[rowIdx] = cnt

		case "SUM":
			acc := sumAccumulator{
				isPG:    isPostgresCompat(w.sessionVars),
				isInt32: isTsqlInt32Column(w.child, targetCol, w.sessionVars),
			}
			for k := startK; k <= endK; k++ {
				if isExcluded(k) {
					continue
				}
				kRowIdx := indices[k]
				if !w.matchesWindowFilter(w.rows[kRowIdx], winDef.FilterExpr) {
					continue
				}
				if w.evalErr != nil {
					return
				}
				if v := getValFromRow(w.rows[kRowIdx], targetCol, parsedExpr); v != nil {
					acc.add(v)
					if acc.err != nil {
						w.evalErr = acc.err
						return
					}
				}
			}
			winValues[rowIdx] = acc.value()
			if acc.err != nil {
				w.evalErr = acc.err
				return
			}

		case "AVG":
			sum := float64(0)
			count := 0
			for k := startK; k <= endK; k++ {
				if isExcluded(k) {
					continue
				}
				kRowIdx := indices[k]
				if !w.matchesWindowFilter(w.rows[kRowIdx], winDef.FilterExpr) {
					continue
				}
				if w.evalErr != nil {
					return
				}
				if v := getValFromRow(w.rows[kRowIdx], targetCol, parsedExpr); v != nil {
					if f, ok := toFloat64(v); ok {
						sum += f
						count++
					}
				}
			}
			if count > 0 {
				winValues[rowIdx] = sum / float64(count)
			} else {
				winValues[rowIdx] = nil
			}

		case "MIN":
			var minVal any = nil
			for k := startK; k <= endK; k++ {
				if isExcluded(k) {
					continue
				}
				kRowIdx := indices[k]
				if !w.matchesWindowFilter(w.rows[kRowIdx], winDef.FilterExpr) {
					continue
				}
				if w.evalErr != nil {
					return
				}
				v := getValFromRow(w.rows[kRowIdx], targetCol, parsedExpr)
				if v != nil {
					if minVal == nil || cmpFn(v, minVal) < 0 {
						minVal = v
					}
				}
			}
			winValues[rowIdx] = minVal

		case "MAX":
			var maxVal any = nil
			for k := startK; k <= endK; k++ {
				if isExcluded(k) {
					continue
				}
				kRowIdx := indices[k]
				if !w.matchesWindowFilter(w.rows[kRowIdx], winDef.FilterExpr) {
					continue
				}
				if w.evalErr != nil {
					return
				}
				v := getValFromRow(w.rows[kRowIdx], targetCol, parsedExpr)
				if v != nil {
					if maxVal == nil || cmpFn(v, maxVal) > 0 {
						maxVal = v
					}
				}
			}
			winValues[rowIdx] = maxVal

		case "FIRST_VALUE":
			firstK := startK
			for firstK <= endK && isExcluded(firstK) {
				firstK++
			}
			if firstK <= endK {
				winValues[rowIdx] = getValFromRow(w.rows[indices[firstK]], targetCol, parsedExpr)
			} else {
				winValues[rowIdx] = nil
			}

		case "LAST_VALUE":
			lastK := endK
			for lastK >= startK && isExcluded(lastK) {
				lastK--
			}
			if lastK >= startK {
				winValues[rowIdx] = getValFromRow(w.rows[indices[lastK]], targetCol, parsedExpr)
			} else {
				winValues[rowIdx] = nil
			}

		case "NTH_VALUE":
			var nthVal any
			if len(winDef.Args) >= 2 {
				if n, err := strconv.Atoi(strings.TrimSpace(winDef.Args[1])); err == nil && n >= 1 {
					seen := 0
					for k := startK; k <= endK; k++ {
						if isExcluded(k) {
							continue
						}
						seen++
						if seen == n {
							nthVal = getValFromRow(w.rows[indices[k]], targetCol, parsedExpr)
							break
						}
					}
				}
			}
			winValues[rowIdx] = nthVal
		}
	}
}

func getFrameBounds(frame *planner.WindowFrame, i, total int, rows []Tuple, indices []int, orderKeys []planner.SortKeyDef) (int, int) {
	return getFrameBoundsCS(frame, i, total, rows, indices, orderKeys, false)
}

func getOrderKeyNumeric(t Tuple, ord planner.SortKeyDef) (float64, bool) {
	var v any
	if t.Index != nil {
		if idx, ok := t.Index.Index(ord.Column); ok && idx >= 0 {
			v, _ = t.GetIdx(idx)
		} else if pe := parseWindowExpr(ord.Column); pe != nil {
			v = getValFromRow(t, ord.Column, pe)
		} else {
			v = t.Get(ord.Column)
		}
	} else {
		v = t.Get(ord.Column)
	}
	return toFloat64(v)
}

func getFrameBoundsCS(frame *planner.WindowFrame, i, total int, rows []Tuple, indices []int, orderKeys []planner.SortKeyDef, caseSensitive bool) (int, int) {
	if total <= 0 {
		return 0, -1
	}
	if frame == nil {
		return 0, total - 1
	}
	if frame.Start.Offset < 0 || frame.End.Offset < 0 {
		return 0, -1
	}

	// SQL standard RANGE mode with numeric offset: RANGE BETWEEN n PRECEDING AND m FOLLOWING
	if frame.Unit == planner.FrameRange && len(orderKeys) > 0 && len(rows) > 0 && len(indices) == total && i >= 0 && i < total {
		hasNumericOffset := (frame.Start.Type == planner.FramePreceding || frame.Start.Type == planner.FrameFollowing) ||
			(frame.End.Type == planner.FramePreceding || frame.End.Type == planner.FrameFollowing)
		if hasNumericOffset {
			isDesc := strings.EqualFold(orderKeys[0].Direction, "DESC")
			curNum, curOK := getOrderKeyNumeric(rows[indices[i]], orderKeys[0])
			if !curOK {
				// NULL peers only match NULL peers
				startIdx := i
				for startIdx > 0 && sameSortKeysCS(rows[indices[startIdx-1]], rows[indices[i]], orderKeys, caseSensitive) {
					startIdx--
				}
				endIdx := i
				for endIdx+1 < total && sameSortKeysCS(rows[indices[endIdx+1]], rows[indices[i]], orderKeys, caseSensitive) {
					endIdx++
				}
				return startIdx, endIdx
			}

			startIdx := 0
			switch frame.Start.Type {
			case planner.FrameUnboundedPreceding:
				startIdx = 0
			case planner.FrameCurrentRow:
				startIdx = i
				for startIdx > 0 && sameSortKeysCS(rows[indices[startIdx-1]], rows[indices[i]], orderKeys, caseSensitive) {
					startIdx--
				}
			case planner.FramePreceding, planner.FrameFollowing:
				off := float64(frame.Start.Offset)
				var bound float64
				if frame.Start.Type == planner.FramePreceding {
					if isDesc {
						bound = curNum + off
					} else {
						bound = curNum - off
					}
				} else {
					if isDesc {
						bound = curNum - off
					} else {
						bound = curNum + off
					}
				}
				startIdx = total
				for k := 0; k < total; k++ {
					kNum, kOK := getOrderKeyNumeric(rows[indices[k]], orderKeys[0])
					if !kOK {
						continue
					}
					if (!isDesc && kNum >= bound) || (isDesc && kNum <= bound) {
						startIdx = k
						break
					}
				}
			case planner.FrameUnboundedFollowing:
				startIdx = total - 1
			}

			endIdx := total - 1
			switch frame.End.Type {
			case planner.FrameUnboundedFollowing:
				endIdx = total - 1
			case planner.FrameCurrentRow:
				endIdx = i
				for endIdx+1 < total && sameSortKeysCS(rows[indices[endIdx+1]], rows[indices[i]], orderKeys, caseSensitive) {
					endIdx++
				}
			case planner.FrameFollowing, planner.FramePreceding:
				off := float64(frame.End.Offset)
				var bound float64
				if frame.End.Type == planner.FrameFollowing {
					if isDesc {
						bound = curNum - off
					} else {
						bound = curNum + off
					}
				} else {
					if isDesc {
						bound = curNum + off
					} else {
						bound = curNum - off
					}
				}
				endIdx = -1
				for k := total - 1; k >= 0; k-- {
					kNum, kOK := getOrderKeyNumeric(rows[indices[k]], orderKeys[0])
					if !kOK {
						continue
					}
					if (!isDesc && kNum <= bound) || (isDesc && kNum >= bound) {
						endIdx = k
						break
					}
				}
			case planner.FrameUnboundedPreceding:
				endIdx = 0
			}
			return startIdx, endIdx
		}
	}

	startIdx := 0
	switch frame.Start.Type {
	case planner.FrameUnboundedPreceding:
		startIdx = 0
	case planner.FramePreceding:
		startIdx = i - frame.Start.Offset
	case planner.FrameCurrentRow:
		startIdx = i
	case planner.FrameFollowing:
		startIdx = i + frame.Start.Offset
	case planner.FrameUnboundedFollowing:
		startIdx = total - 1
	}
	if startIdx < 0 {
		startIdx = 0
	}
	if startIdx >= total {
		startIdx = total
	}

	endIdx := total - 1
	switch frame.End.Type {
	case planner.FrameCurrentRow:
		endIdx = i
	case planner.FrameUnboundedFollowing:
		endIdx = total - 1
	case planner.FrameFollowing:
		endIdx = i + frame.End.Offset
	case planner.FramePreceding:
		endIdx = i - frame.End.Offset
	case planner.FrameUnboundedPreceding:
		endIdx = 0
	}
	if endIdx < 0 {
		endIdx = -1
	}
	if endIdx >= total {
		endIdx = total - 1
	}

	// SQL standard RANGE mode: expand peer rows having identical ORDER BY values
	if frame.Unit == planner.FrameRange && len(orderKeys) > 0 && len(rows) > 0 && len(indices) == total && i >= 0 && i < total {
		if frame.Start.Type == planner.FrameCurrentRow && startIdx >= 0 && startIdx <= total {
			for startIdx > 0 && sameSortKeysCS(rows[indices[startIdx-1]], rows[indices[i]], orderKeys, caseSensitive) {
				startIdx--
			}
		}
		if frame.End.Type == planner.FrameCurrentRow && endIdx >= 0 && endIdx < total {
			for endIdx+1 < total && sameSortKeysCS(rows[indices[endIdx+1]], rows[indices[i]], orderKeys, caseSensitive) {
				endIdx++
			}
		}
	}

	return startIdx, endIdx
}

func sameSortKeys(t1, t2 Tuple, orderKeys []planner.SortKeyDef) bool {
	return sameSortKeysCS(t1, t2, orderKeys, false)
}

func sameSortKeysCS(t1, t2 Tuple, orderKeys []planner.SortKeyDef, caseSensitive bool) bool {
	for _, ord := range orderKeys {
		var v1, v2 any
		if t1.Index != nil {
			if idx, ok := t1.Index.Index(ord.Column); ok && idx >= 0 {
				v1, _ = t1.GetIdx(idx)
				v2, _ = t2.GetIdx(idx)
			} else if pe := parseWindowExpr(ord.Column); pe != nil {
				v1 = getValFromRow(t1, ord.Column, pe)
				v2 = getValFromRow(t2, ord.Column, pe)
			} else {
				v1 = t1.Get(ord.Column)
				v2 = t2.Get(ord.Column)
			}
		} else {
			v1 = t1.Get(ord.Column)
			v2 = t2.Get(ord.Column)
		}
		if CompareValuesCS(v1, v2, caseSensitive) != 0 {
			return false
		}
	}
	return true
}

func (w *WindowIterator) Next(ctx context.Context) (Tuple, error) {
	if w.currIdx >= len(w.rows) {
		return Tuple{}, io.EOF
	}
	t := w.rows[w.currIdx]
	w.currIdx++
	return t, nil
}

func (w *WindowIterator) Close() error {
	w.rows = nil
	w.accumMemory = 0
	if w.child != nil {
		return w.child.Close()
	}
	return nil
}

func (w *WindowIterator) Schema() []string {
	return w.schema
}

func (w *WindowIterator) ColIndexMap() *ColumnIndexMap {
	return w.colIndexMap
}

func coerceDefaultValue(sampleVal any, defVal any) any {
	if sampleVal == nil || defVal == nil {
		return defVal
	}
	switch sampleVal.(type) {
	case float64:
		switch v := defVal.(type) {
		case float64:
			return v
		case int64:
			return float64(v)
		case int:
			return float64(v)
		case storage.Decimal:
			return v.Float64()
		case string:
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return f
			}
		}
	case float32:
		switch v := defVal.(type) {
		case float32:
			return v
		case float64:
			return float32(v)
		case int64:
			return float32(v)
		case int:
			return float32(v)
		case storage.Decimal:
			return float32(v.Float64())
		case string:
			if f, err := strconv.ParseFloat(v, 32); err == nil {
				return float32(f)
			}
		}
	case int64:
		switch v := defVal.(type) {
		case int64:
			return v
		case int:
			return int64(v)
		case float64:
			return int64(v)
		case storage.Decimal:
			return v.Int64()
		case string:
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				return n
			}
		}
	case int:
		switch v := defVal.(type) {
		case int:
			return v
		case int64:
			return int(v)
		case float64:
			return int(v)
		case storage.Decimal:
			return int(v.Int64())
		case string:
			if n, err := strconv.Atoi(v); err == nil {
				return n
			}
		}
	case string:
		switch v := defVal.(type) {
		case string:
			return v
		default:
			return fmt.Sprintf("%v", v)
		}
	}
	return defVal
}

type sumAccumulator struct {
	intSum        int64
	floatSum      float64
	decSum        storage.Decimal
	hasInt        bool
	hasFloat      bool
	hasDec        bool
	intOverflowed bool
	hasVal        bool
	isPG          bool
	isInt32       bool
	err           error
}

// finalizeTsqlIntSum validates and normalizes integer SUM accumulators at finalization time
// so intermediate scan order never triggers spurious T-SQL Msg 8115 arithmetic overflows.
func finalizeTsqlIntSum(intSum int64, decSum storage.Decimal, hasInt, isDecimal, intOverflowed, isPG, isInt32 bool) (any, error) {
	if isDecimal {
		if intOverflowed && !isPG {
			if !decSum.IsInt64() {
				if isInt32 {
					return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "Msg 8115, Level 16, State 2: Arithmetic overflow error converting expression to data type int.")
				}
				return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "Msg 8115, Level 16, State 2: Arithmetic overflow error converting expression to data type bigint.")
			}
			iv := decSum.Int64()
			if isInt32 && (iv > math.MaxInt32 || iv < math.MinInt32) {
				return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "Msg 8115, Level 16, State 2: Arithmetic overflow error converting expression to data type int.")
			}
			return iv, nil
		}
		return storage.DecimalValueFromDecimal(decSum), nil
	}
	if hasInt {
		if !isPG && isInt32 && (intSum > math.MaxInt32 || intSum < math.MinInt32) {
			return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "Msg 8115, Level 16, State 2: Arithmetic overflow error converting expression to data type int.")
		}
		return intSum, nil
	}
	return int64(0), nil
}

func (s *sumAccumulator) addInt(iv int64) {
	if s.err != nil {
		return
	}
	if s.hasDec {
		s.decSum = s.decSum.Add(storage.NewDecimalFromInt(iv, 0))
		s.hasVal = true
		return
	}
	if (iv > 0 && s.intSum > math.MaxInt64-iv) || (iv < 0 && s.intSum < math.MinInt64-iv) {
		s.decSum = storage.NewDecimalFromInt(s.intSum, 0).Add(storage.NewDecimalFromInt(iv, 0))
		s.hasDec = true
		s.intOverflowed = true
		s.intSum = 0
		s.hasInt = false
		s.hasVal = true
		return
	}
	s.intSum += iv
	s.hasInt = true
	s.hasVal = true
}

func (s *sumAccumulator) add(v any) {
	if v == nil || s.err != nil {
		return
	}
	switch val := v.(type) {
	case storage.Decimal:
		s.decSum = s.decSum.Add(val)
		s.hasDec = true
		s.hasVal = true
	case float64:
		s.floatSum += val
		s.hasFloat = true
		s.hasVal = true
	case float32:
		s.floatSum += float64(val)
		s.hasFloat = true
		s.hasVal = true
	case int64:
		s.addInt(val)
	case int:
		s.addInt(int64(val))
	case int32:
		s.addInt(int64(val))
	case int16:
		s.addInt(int64(val))
	case int8:
		s.addInt(int64(val))
	case uint, uint64, uint32, uint16, uint8:
		if iv, ok := toInt64(v); ok {
			s.addInt(iv)
		}
	default:
		if iv, ok := toInt64(v); ok {
			s.addInt(iv)
		} else if f, ok := toFloat64(v); ok {
			s.floatSum += f
			s.hasFloat = true
			s.hasVal = true
		}
	}
}

func (s *sumAccumulator) value() any {
	if !s.hasVal {
		return nil
	}
	if s.hasDec {
		if s.hasFloat {
			base := s.decSum.Float64() + s.floatSum
			if s.hasInt {
				base += float64(s.intSum)
			}
			return base
		}
		if s.hasInt {
			combined := s.decSum.Add(storage.NewDecimalFromInt(s.intSum, 0))
			if s.intOverflowed && !s.isPG {
				v, err := finalizeTsqlIntSum(0, combined, false, true, true, s.isPG, s.isInt32)
				if err != nil {
					s.err = err
					return nil
				}
				return v
			}
			return combined
		}
		if s.intOverflowed && !s.isPG {
			v, err := finalizeTsqlIntSum(0, s.decSum, false, true, true, s.isPG, s.isInt32)
			if err != nil {
				s.err = err
				return nil
			}
			return v
		}
		return s.decSum
	}
	if s.hasFloat {
		return s.floatSum + float64(s.intSum)
	}
	if s.hasInt {
		v, err := finalizeTsqlIntSum(s.intSum, storage.Decimal{}, true, false, false, s.isPG, s.isInt32)
		if err != nil {
			s.err = err
			return nil
		}
		return v
	}
	return s.floatSum
}


