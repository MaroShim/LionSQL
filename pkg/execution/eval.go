package execution

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func tsqlDatetimeIntEqual(v1, v2 any) bool {
	extractDT := func(v any) (time.Time, bool) {
		switch tv := v.(type) {
		case time.Time:
			return tv, true
		case storage.Value:
			if tv.Type == storage.TypeDateTime || tv.Type == storage.TypeDate {
				return tv.TVal, true
			}
		}
		return time.Time{}, false
	}
	if dt, ok := extractDT(v1); ok {
		if iv, okI := toExactInt64(v2); okI {
			target := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(iv))
			return dt.UTC().Equal(target)
		}
	}
	if dt, ok := extractDT(v2); ok {
		if iv, okI := toExactInt64(v1); okI {
			target := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(iv))
			return dt.UTC().Equal(target)
		}
	}
	return false
}

func tsqlValuesEqual(v1, v2 any, isCS bool) bool {
	if CompareValuesCS(v1, v2, isCS) == 0 {
		return true
	}
	return !isCS && tsqlDatetimeIntEqual(v1, v2)
}

func isNullVal(v any) bool {
	if v == nil {
		return true
	}
	if sv, ok := v.(storage.Value); ok && sv.IsNull {
		return true
	}
	return false
}

func isTruthyVal(v any) bool {
	if v == nil {
		return false
	}
	if _, isErr := v.(error); isErr {
		return false
	}
	switch val := v.(type) {
	case bool:
		return val
	case int64:
		return val != 0
	case int:
		return val != 0
	case float64:
		return val != 0.0
	case float32:
		return val != 0.0
	case string:
		return len(val) > 0 && !strings.EqualFold(val, "false") && val != "0"
	case storage.Value:
		if val.IsNull {
			return false
		}
		switch val.Type {
		case storage.TypeBool:
			return val.BVal
		case storage.TypeInt:
			return val.IVal != 0
		case storage.TypeFloat, storage.TypeReal:
			return val.FVal != 0.0
		case storage.TypeDecimal:
			return !val.Decimal().IsZero()
		case storage.TypeVarChar:
			return len(val.SVal) > 0 && !strings.EqualFold(val.SVal, "false") && val.SVal != "0"
		default:
			return true
		}
	default:
		return true
	}
}

// eval3VLAnd computes the SQL 3-valued logic AND of two nullable booleans.
// A nil *bool represents NULL (unknown).
func eval3VLAnd(a, b *bool) *bool {
	if (a != nil && !*a) || (b != nil && !*b) {
		f := false
		return &f
	}
	if a != nil && *a && b != nil && *b {
		t := true
		return &t
	}
	return nil
}

// EvalTupleExpr recursively evaluates an AST expression directly against a Tuple
// with zero heap allocations for standard column lookups, literals, and binary arithmetic.
func EvalTupleExpr(t Tuple, expr proc.Expr) (any, bool) {
	return EvalTupleExprWithSubquery(t, expr, nil)
}

// EvalTupleExprWithSubquery recursively evaluates an AST expression directly against a Tuple
// with optional SubqueryExecutor callback for correlated or scalar subqueries.
func EvalTupleExprWithSubquery(t Tuple, expr proc.Expr, execSubquery proc.SubqueryExecutor) (any, bool) {
	return EvalTupleExprWithContext(t, expr, execSubquery, nil)
}

// EvalTupleExprWithContext recursively evaluates an AST expression directly against a Tuple
// with optional SubqueryExecutor callback and session variables.
func EvalTupleExprWithContext(t Tuple, expr proc.Expr, execSubquery proc.SubqueryExecutor, sessionVars map[string]any) (any, bool) {
	if expr == nil {
		return nil, false
	}

	switch e := expr.(type) {
	case *proc.TupleExpr:
		vals := make([]any, len(e.Elements))
		for i, elem := range e.Elements {
			v, okElem := EvalTupleExprWithContext(t, elem, execSubquery, sessionVars)
			if err, isErr := v.(error); isErr {
				return err, true
			}
			if okElem {
				vals[i] = v
			}
		}
		return vals, true

	case *planner.BoundColumnRef:
		if e.TupleSlot >= 0 {
			if val, ok := t.GetIdx(e.TupleSlot); ok {
				return val, true
			}
		}
		if val, ok := t.GetOK(e.Name); ok {
			return val, true
		}
		return nil, false

	case *planner.BoundLiteral:
		if e.Val.IsNull {
			return nil, true
		}
		switch e.Val.Type {
		case storage.TypeInt:
			return e.Val, true
		case storage.TypeFloat:
			return e.Val.FVal, true
		case storage.TypeBool:
			return e.Val.BVal, true
		case storage.TypeDateTime:
			return e.Val.TVal, true
		default:
			return formatStorageVal(e.Val), true
		}

	case *planner.BoundBinaryExpr:
		return evalTupleBinaryExprWithContext(t, &proc.BinaryExpr{Left: e.Left, Op: e.Op, Right: e.Right}, execSubquery, sessionVars)

	case *planner.BoundUnaryExpr:
		return EvalTupleExprWithContext(t, &proc.UnaryExpr{Op: e.Op, Expr: e.Expr}, execSubquery, sessionVars)

	case *planner.BoundFunctionCall:
		var rawArgs []proc.Expr
		for _, a := range e.Args {
			rawArgs = append(rawArgs, a)
		}
		return EvalTupleExprWithContext(t, &proc.FunctionCallExpr{Name: e.Name, Args: rawArgs, HasOver: e.HasOver}, execSubquery, sessionVars)

	case *planner.BoundGenericExpr:
		return EvalTupleExprWithContext(t, e.Inner, execSubquery, sessionVars)

	case *planner.BoundSubqueryExpr:
		if e.Subquery != nil && e.Subquery.RawStmt != nil {
			return EvalTupleExprWithContext(t, &proc.ScalarSubqueryExpr{Query: e.Subquery.RawStmt}, execSubquery, sessionVars)
		}
		return nil, false

	case *planner.BoundExistsExpr:
		if e.Subquery != nil && e.Subquery.RawStmt != nil {
			return EvalTupleExprWithContext(t, &proc.ExistsExpr{Query: e.Subquery.RawStmt, Not: e.Not}, execSubquery, sessionVars)
		}
		return false, false

	case *planner.BoundInSubqueryExpr:
		if e.Subquery != nil && e.Subquery.RawStmt != nil {
			return EvalTupleExprWithContext(t, &proc.InExpr{Expr: e.Expr, Query: e.Subquery.RawStmt, Not: e.Not}, execSubquery, sessionVars)
		}
		return false, false

	case *planner.BoundInListExpr:
		var rawList []proc.Expr
		for _, itm := range e.List {
			rawList = append(rawList, itm)
		}
		return EvalTupleExprWithContext(t, &proc.InExpr{Expr: e.Expr, List: rawList, Not: e.Not}, execSubquery, sessionVars)

	case *planner.BoundQuantifiedComparisonExpr:
		if e.Subquery != nil && e.Subquery.RawStmt != nil {
			return EvalTupleExprWithContext(t, &proc.QuantifiedComparisonExpr{
				Expr:       e.Expr,
				Op:         e.Op,
				Quantifier: e.Quantifier,
				Query:      e.Subquery.RawStmt,
			}, execSubquery, sessionVars)
		}
		return false, false

	case *proc.ColumnRefExpr:
		name := e.Name
		if val, ok := t.GetOK(name); ok {
			return val, true
		}
		// Try bare column name if qualified (e.g. "lo.lo_extendedprice" -> "lo_extendedprice")
		// ONLY if the tuple's relation matches the qualifier prefix or has no known table qualifiers.
		if dotIdx := strings.Index(name, "."); dotIdx != -1 {
			prefix := strings.ToLower(cleanIdentifierParts(name[:dotIdx]))
			cmap := t.Index
			if cmap == nil || len(cmap.tableCols) == 0 || cmap.tableCols[prefix] != nil {
				bare := name[dotIdx+1:]
				if val, ok := t.GetOK(bare); ok {
					return val, true
				}
			}
		}
		// Try trimmed identifier
		trimmed := strings.Trim(name, "\"`[]")
		if trimmed != name {
			if val, ok := t.GetOK(trimmed); ok {
				return val, true
			}
			if dotIdx := strings.Index(trimmed, "."); dotIdx != -1 {
				prefix := strings.ToLower(cleanIdentifierParts(trimmed[:dotIdx]))
				cmap := t.Index
				if cmap == nil || len(cmap.tableCols) == 0 || cmap.tableCols[prefix] != nil {
					bare := trimmed[dotIdx+1:]
					if val, ok := t.GetOK(bare); ok {
						return val, true
					}
				}
			}
		}
		return nil, false

	case *proc.LiteralExpr:
		if e.Val.IsNull {
			return nil, true
		}
		switch e.Val.Type {
		case storage.TypeInt:
			return e.Val, true
		case storage.TypeFloat:
			return e.Val.FVal, true
		case storage.TypeBool:
			return e.Val.BVal, true
		case storage.TypeDateTime:
			return e.Val.TVal, true
		case storage.TypeDecimal:
			return e.Val.DVal, true
		default:
			return e.Val.SVal, true
		}

	case *proc.VariableExpr:
		if val, ok := t.GetOK(e.Name); ok {
			return val, true
		}
		if sessionVars != nil {
			if val, ok := sessionVars[e.Name]; ok {
				return val, true
			}
			lower := strings.ToLower(e.Name)
			if val, ok := sessionVars[lower]; ok {
				return val, true
			}
			bare := strings.TrimPrefix(lower, "@")
			if val, ok := sessionVars[bare]; ok {
				return val, true
			}
			if val, ok := sessionVars["@"+bare]; ok {
				return val, true
			}
		}
		return nil, false

	case *proc.UnaryExpr:
		val, ok := EvalTupleExprWithContext(t, e.Expr, execSubquery, sessionVars)
		if err, isErr := val.(error); isErr {
			return err, true
		}
		if !ok {
			return nil, false
		}
		if val == nil {
			return nil, true
		}
		if sv, ok := val.(storage.Value); ok && sv.IsNull {
			return nil, true
		}
		switch e.Op {
		case proc.TokenPlus:
			if d, ok := val.(storage.Decimal); ok {
				return d, true
			}
			if sv, ok := val.(storage.Value); ok && sv.Type == storage.TypeDecimal {
				return sv.Decimal(), true
			}
			if fVal, ok := val.(float64); ok {
				return fVal, true
			}
			if fVal, ok := val.(float32); ok {
				return float64(fVal), true
			}
			if iVal, ok := toInt64(val); ok {
				return iVal, true
			}
			if fVal, ok := toFloat64(val); ok {
				return fVal, true
			}
			return val, true
		case proc.TokenMinus:
			if d, ok := val.(storage.Decimal); ok {
				return d.Neg(), true
			}
			if sv, ok := val.(storage.Value); ok && sv.Type == storage.TypeDecimal {
				return sv.Decimal().Neg(), true
			}
			if fVal, ok := val.(float64); ok {
				return -fVal, true
			}
			if fVal, ok := val.(float32); ok {
				return -float64(fVal), true
			}
			if iVal, ok := toInt64(val); ok {
				return -iVal, true
			}
			if fVal, ok := toFloat64(val); ok {
				return -fVal, true
			}
			return nil, false
		case proc.TokenNot:
			if bVal, ok := val.(bool); ok {
				return !bVal, true
			}
			return nil, false
		case proc.TokenBitwiseNot:
			if iVal, ok := toInt64(val); ok {
				return ^iVal, true
			}
			return nil, false
		default:
			return nil, false
		}

	case *proc.BinaryExpr:
		res, ok := evalTupleBinaryExprWithContext(t, e, execSubquery, sessionVars)
		if ok {
			return res, true
		}
		// Fallback for complex binary expressions (e.g. JSON operators ->, ->>, etc.)
		evalMap := t.ToEvalMap()
		if len(sessionVars) > 0 {
			combined := make(map[string]any, len(evalMap)+len(sessionVars))
			for k, v := range evalMap {
				combined[k] = v
			}
			for k, v := range sessionVars {
				combined[k] = v
			}
			evalMap = combined
		}
		res, err := proc.EvalRowExpr(e, evalMap, execSubquery)
		if err == nil {
			return res, true
		}
		return nil, false

	case *proc.BetweenExpr:
		if proc.IsLiteralNull(e.Low) && proc.IsLiteralNull(e.High) {
			return nil, true
		}
		val, ok := EvalTupleExprWithContext(t, e.Expr, execSubquery, sessionVars)
		if err, isErr := val.(error); isErr {
			return err, true
		}
		if !ok || val == nil {
			val = nil
		}
		if sv, ok := val.(storage.Value); ok && sv.IsNull {
			val = nil
		}
		if val == nil {
			return nil, true
		}

		low, okL := EvalTupleExprWithContext(t, e.Low, execSubquery, sessionVars)
		if err, isErr := low.(error); isErr {
			return err, true
		}
		if !okL || low == nil {
			low = nil
		}
		if sv, ok := low.(storage.Value); ok && sv.IsNull {
			low = nil
		}

		cs := isPostgresCompat(sessionVars)
		if low != nil && CompareValuesCS(val, low, cs) < 0 {
			res := false
			if e.Not {
				res = true
			}
			return res, true
		}

		high, okH := EvalTupleExprWithContext(t, e.High, execSubquery, sessionVars)
		if err, isErr := high.(error); isErr {
			return err, true
		}
		if !okH || high == nil {
			high = nil
		}
		if sv, ok := high.(storage.Value); ok && sv.IsNull {
			high = nil
		}

		var condLow, condHigh *bool
		if val != nil && low != nil {
			res := CompareValuesCS(val, low, cs) >= 0
			condLow = &res
		}
		if val != nil && high != nil {
			res := CompareValuesCS(val, high, cs) <= 0
			condHigh = &res
		}

		betweenRes := eval3VLAnd(condLow, condHigh)
		if betweenRes == nil {
			return nil, true
		}
		if e.Not {
			return !*betweenRes, true
		}
		return *betweenRes, true

	case *proc.InExpr:
		if len(e.List) == 0 && e.Query == nil {
			return e.Not, true
		}
		val, ok := EvalTupleExprWithContext(t, e.Expr, execSubquery, sessionVars)
		if err, isErr := val.(error); isErr {
			return err, true
		}
		lhsIsNull := !ok || val == nil
		if !lhsIsNull {
			if sv, ok := val.(storage.Value); ok && sv.IsNull {
				lhsIsNull = true
			}
		}

		// Fast-Path: Materialized In-Memory Subquery HashSet ($O(1)$)
		if len(e.List) == 1 {
			if colRef, ok := e.List[0].(*proc.ColumnRefExpr); ok && sqlutil.IsSubqueryHashSetToken(colRef.Name) {
				if set, found := proc.LookupSubqueryHashSet(colRef.Name); found {
					if set.Count == 0 {
						return e.Not, true
					}
					if lhsIsNull {
						return nil, true
					}
					normKey, isNull := proc.NormalizeSubqueryKey(val)
					res := set.Evaluate(normKey, isNull, e.Not)
					return res, true
				}
			}
		}

		found := false
		hasNull := false
		if e.Query != nil {
			if execSubquery == nil {
				return nil, false
			}
			subRows, cols, err := execSubquery(e.Query.String())
			if err != nil {
				return err, true
			}
			if len(subRows) == 0 {
				return e.Not, true
			}
			if lhsIsNull {
				return nil, true
			}
			if valSlice, isTuple := val.([]any); isTuple {
				if len(cols) != len(valSlice) {
					return fmt.Errorf("subquery must return %d columns, returned %d", len(valSlice), len(cols)), true
				}
				for _, r := range subRows {
					rowMatched := true
					rowHasNull := false
					for k, lhsVal := range valSlice {
						itemVal := r[cols[k]]
						if lhsVal == nil || itemVal == nil {
							rowHasNull = true
							rowMatched = false
							continue
						}
						if sv, ok := lhsVal.(storage.Value); ok && sv.IsNull {
							rowHasNull = true
							rowMatched = false
							continue
						}
						if sv, ok := itemVal.(storage.Value); ok && sv.IsNull {
							rowHasNull = true
							rowMatched = false
							continue
						}
						if CompareValuesCS(lhsVal, itemVal, isPostgresCompat(sessionVars)) != 0 {
							rowMatched = false
							break
						}
					}
					if rowMatched {
						found = true
						break
					}
					if rowHasNull {
						hasNull = true
					}
				}
			} else {
				if len(cols) > 1 {
					return fmt.Errorf("subquery must return only one column, returned %d", len(cols)), true
				}
				for _, r := range subRows {
					var itemVal any
					if len(cols) > 0 {
						itemVal = r[cols[0]]
					} else {
						for _, v := range r {
							itemVal = v
							break
						}
					}
					if itemVal == nil {
						hasNull = true
						continue
					}
					if sv, ok := itemVal.(storage.Value); ok && sv.IsNull {
						hasNull = true
						continue
					}
					if CompareValuesCS(val, itemVal, isPostgresCompat(sessionVars)) == 0 {
						found = true
						break
					}
				}
			}
		} else {
			if lhsIsNull {
				return nil, true
			}
			for _, item := range e.List {
				itemVal, okItem := EvalTupleExprWithContext(t, item, execSubquery, sessionVars)
				if !okItem || itemVal == nil {
					hasNull = true
					continue
				}
				if sv, ok := itemVal.(storage.Value); ok && sv.IsNull {
					hasNull = true
					continue
				}
				if CompareValuesCS(val, itemVal, isPostgresCompat(sessionVars)) == 0 {
					found = true
					break
				}
			}
		}
		if found {
			return !e.Not, true
		}
		if hasNull {
			return nil, true
		}
		return e.Not, true

	case *proc.IsNullExpr:
		val, ok := EvalTupleExprWithContext(t, e.Expr, execSubquery, sessionVars)
		if err, isErr := val.(error); isErr {
			return err, true
		}
		if !ok || val == nil {
			return !e.Not, true
		}
		if sVal, ok := val.(storage.Value); ok && sVal.IsNull {
			return !e.Not, true
		}
		return e.Not, true

	case *proc.IsDistinctExpr:
		left, okL := EvalTupleExprWithContext(t, e.Left, execSubquery, sessionVars)
		if errL, isErr := left.(error); isErr {
			return errL, true
		}
		if !okL {
			return nil, false
		}
		right, okR := EvalTupleExprWithContext(t, e.Right, execSubquery, sessionVars)
		if errR, isErr := right.(error); isErr {
			return errR, true
		}
		if !okR {
			return nil, false
		}
		lNull, rNull := isNullVal(left), isNullVal(right)
		var eq bool
		if lNull && rNull {
			eq = true
		} else if lNull || rNull {
			eq = false
		} else {
			eq = CompareValuesCS(left, right, isPostgresCompat(sessionVars)) == 0
		}
		if e.Not {
			return eq, true
		}
		return !eq, true

	case *proc.CastExpr:
		val, ok := EvalTupleExprWithContext(t, e.Expr, execSubquery, sessionVars)
		if err, isErr := val.(error); isErr {
			return err, true
		}
		if !ok {
			return nil, false
		}
		if val == nil {
			return nil, true
		}
		if e.IsInterval {
			iv, ok := proc.ParseSQLInterval(fmt.Sprintf("%v", val))
			if !ok {
				if e.Try {
					return nil, true
				}
				return fmt.Errorf("invalid input syntax for type interval: %v", val), true
			}
			return iv, true
		}
		sVal := toStorageValFromAny(val)
		casted, err := proc.EvalCast(sVal, e.TargetType, e.Precision, e.Scale, e.Style, e.Try, e.IsFixed)
		if err != nil {
			return nil, false
		}
		return formatStorageVal(casted), true

	case *proc.ExistsExpr:
		evalMap := t.ToEvalMap()
		if len(sessionVars) > 0 {
			combined := make(map[string]any, len(evalMap)+len(sessionVars))
			for k, v := range evalMap {
				combined[k] = v
			}
			for k, v := range sessionVars {
				combined[k] = v
			}
			evalMap = combined
		}
		val, err := proc.EvalRowExpr(e, evalMap, execSubquery)
		if err != nil || val == nil {
			return false, false
		}
		if b, ok := val.(bool); ok {
			return b, true
		}
		return false, false

	case *proc.CollateExpr:
		return EvalTupleExprWithContext(t, e.Expr, execSubquery, sessionVars)

	case *proc.LikeExpr:
		val, okV := EvalTupleExprWithContext(t, e.Expr, execSubquery, sessionVars)
		if err, isErr := val.(error); isErr {
			return err, true
		}
		pat, okP := EvalTupleExprWithContext(t, e.Pattern, execSubquery, sessionVars)
		if err, isErr := pat.(error); isErr {
			return err, true
		}
		if !okV || !okP {
			return nil, false
		}
		if val == nil || pat == nil {
			return nil, true
		}
		if sVal, ok := val.(storage.Value); ok && sVal.IsNull {
			return nil, true
		}
		if sVal, ok := pat.(storage.Value); ok && sVal.IsNull {
			return nil, true
		}
		valStr := fmt.Sprintf("%v", val)
		patStr := fmt.Sprintf("%v", pat)
		caseInsensitive := true
		if !e.CaseInsensitive && isPostgresCompat(sessionVars) {
			caseInsensitive = false
		}
		if e.Collation != "" {
			caseInsensitive = !sqlutil.IsCaseSensitiveCollation(e.Collation)
		} else if !e.CaseInsensitive {
			if c, ok := e.Expr.(*proc.CollateExpr); ok && sqlutil.IsCaseSensitiveCollation(c.Collation) {
				caseInsensitive = false
			}
		}
		matched := sqlutil.MatchLike(patStr, valStr, caseInsensitive)
		if e.Not {
			matched = !matched
		}
		return matched, true

	case *proc.ScalarSubqueryExpr:
		evalMap := t.ToEvalMap()
		if len(sessionVars) > 0 {
			combined := make(map[string]any, len(evalMap)+len(sessionVars))
			for k, v := range evalMap {
				combined[k] = v
			}
			for k, v := range sessionVars {
				combined[k] = v
			}
			evalMap = combined
		}
		val, err := proc.EvalRowExpr(e, evalMap, execSubquery)
		if err != nil {
			return err, true
		}
		return val, true

	case *proc.CaseExpr:
		hasNumericBranch := false
		if !isPostgresCompat(sessionVars) {
			for _, w := range e.Whens {
				if isNumericLiteralExpr(w.Result) {
					hasNumericBranch = true
					break
				}
			}
			if !hasNumericBranch && isNumericLiteralExpr(e.Else) {
				hasNumericBranch = true
			}
		}
		evalCaseResult := func(resExpr proc.Expr) (any, bool) {
			resVal, okRes := EvalTupleExprWithContext(t, resExpr, execSubquery, sessionVars)
			if err, isErr := resVal.(error); isErr {
				return err, true
			}
			if hasNumericBranch && okRes && !isNullVal(resVal) {
				if err := checkTsqlNumericCoercion(resVal); err != nil {
					return err, true
				}
			}
			return resVal, okRes
		}

		if e.Operand != nil {
			opVal, okOp := EvalTupleExprWithContext(t, e.Operand, execSubquery, sessionVars)
			if err, isErr := opVal.(error); isErr {
				return err, true
			}
			if !okOp || isNullVal(opVal) {
				if e.Else != nil {
					return evalCaseResult(e.Else)
				}
				return nil, true
			}
			for _, w := range e.Whens {
				condVal, okC := EvalTupleExprWithContext(t, w.Condition, execSubquery, sessionVars)
				if err, isErr := condVal.(error); isErr {
					return err, true
				}
				if okC && !isNullVal(condVal) && tsqlValuesEqual(opVal, condVal, isPostgresCompat(sessionVars)) {
					return evalCaseResult(w.Result)
				}
			}
			if e.Else != nil {
				return evalCaseResult(e.Else)
			}
			return nil, true
		}
		for _, w := range e.Whens {
			condVal, okC := EvalTupleExprWithContext(t, w.Condition, execSubquery, sessionVars)
			if err, isErr := condVal.(error); isErr {
				return err, true
			}
			if okC && isTruthyVal(condVal) {
				return evalCaseResult(w.Result)
			}
		}
		if e.Else != nil {
			return evalCaseResult(e.Else)
		}
		return nil, true

	case *proc.FunctionCallExpr:
		if t.Index != nil && (e.HasOver || proc.IsAggregateFunctionName(e.Name)) {
			if idx, ok := t.Index.Index(e.String()); ok {
				val, _ := t.GetIdx(idx)
				return val, true
			}
		}
		if e.HasOver && t.Index != nil {
			if idx, ok := t.Index.Index(e.String()); ok {
				val, _ := t.GetIdx(idx)
				return val, true
			}
			uName := strings.ToUpper(strings.TrimSpace(e.Name))
			argStrs := make([]string, 0, len(e.Args))
			for _, a := range e.Args {
				if a != nil {
					argStrs = append(argStrs, a.String())
				}
			}
			cand := fmt.Sprintf("%s(%s) OVER (%s)", uName, strings.Join(argStrs, ", "), e.OverClause)
			if idx, ok := t.Index.Index(cand); ok {
				val, _ := t.GetIdx(idx)
				return val, true
			}
		}
		uName := strings.ToUpper(e.Name)
		if uName == "COALESCE" || uName == "IFNULL" || uName == "NVL" {
			hasNumericFallback := false
			if uName == "COALESCE" && !isPostgresCompat(sessionVars) {
				for _, a := range e.Args {
					if isNumericLiteralExpr(a) {
						hasNumericFallback = true
						break
					}
				}
			}
			for _, a := range e.Args {
				val, ok := EvalTupleExprWithContext(t, a, execSubquery, sessionVars)
				if err, isErr := val.(error); isErr {
					return err, true
				}
				if ok && !isNullVal(val) {
					if hasNumericFallback {
						if err := checkTsqlNumericCoercion(val); err != nil {
							return err, true
						}
					}
					return val, true
				}
			}
			return nil, true
		}
		if uName == "IIF" && len(e.Args) == 3 {
			condVal, okC := EvalTupleExprWithContext(t, e.Args[0], execSubquery, sessionVars)
			if err, isErr := condVal.(error); isErr {
				return err, true
			}
			if okC && isTruthyVal(condVal) {
				return EvalTupleExprWithContext(t, e.Args[1], execSubquery, sessionVars)
			}
			return EvalTupleExprWithContext(t, e.Args[2], execSubquery, sessionVars)
		}
		if uName == "NULLIF" && len(e.Args) == 2 {
			v1, ok1 := EvalTupleExprWithContext(t, e.Args[0], execSubquery, sessionVars)
			if err, isErr := v1.(error); isErr {
				return err, true
			}
			if !ok1 || isNullVal(v1) {
				return nil, true
			}
			v2, ok2 := EvalTupleExprWithContext(t, e.Args[1], execSubquery, sessionVars)
			if err, isErr := v2.(error); isErr {
				return err, true
			}
			if ok2 && !isNullVal(v2) && !isPostgresCompat(sessionVars) {
				if err := checkTsqlPairNumericCoercion(v1, v2); err != nil {
					return err, true
				}
			}
			if ok2 && !isNullVal(v2) {
				if tsqlValuesEqual(v1, v2, isPostgresCompat(sessionVars)) {
					return nil, true
				}
			}
			return v1, true
		}
		evalMap := t.ToEvalMap()
		if len(sessionVars) > 0 {
			combined := make(map[string]any, len(evalMap)+len(sessionVars))
			for k, v := range evalMap {
				combined[k] = v
			}
			for k, v := range sessionVars {
				combined[k] = v
			}
			evalMap = combined
		}
		res, err := proc.EvalRowExpr(e, evalMap, execSubquery)
		if err != nil {
			return err, true
		}
		return res, true

	case *proc.WithinGroupExpr:
		if e.HasOver && t.Index != nil {
			if idx, ok := t.Index.Index(e.String()); ok {
				val, _ := t.GetIdx(idx)
				return val, true
			}
		}
		evalMap := t.ToEvalMap()
		res, err := proc.EvalRowExpr(e, evalMap, execSubquery)
		if err != nil {
			return err, true
		}
		return res, true

	default:
		// Fallback for complex functions or expressions: use ToEvalMap
		evalMap := t.ToEvalMap()
		if len(sessionVars) > 0 {
			combined := make(map[string]any, len(evalMap)+len(sessionVars))
			for k, v := range evalMap {
				combined[k] = v
			}
			for k, v := range sessionVars {
				combined[k] = v
			}
			evalMap = combined
		}
		res, err := proc.EvalRowExpr(expr, evalMap, execSubquery)
		if err != nil {
			if _, isCol := expr.(*proc.ColumnRefExpr); !isCol {
				return err, true
			}
			return nil, false
		}
		return res, true
	}
}

// evalTupleBinaryExpr evaluates binary operations (arithmetic, comparison, logical) with zero heap allocs.
func evalTupleBinaryExpr(t Tuple, e *proc.BinaryExpr) (any, bool) {
	return evalTupleBinaryExprWithSubquery(t, e, nil)
}

// evalTupleBinaryExprWithSubquery evaluates binary operations with optional SubqueryExecutor.
func evalTupleBinaryExprWithSubquery(t Tuple, e *proc.BinaryExpr, execSubquery proc.SubqueryExecutor) (any, bool) {
	return evalTupleBinaryExprWithContext(t, e, execSubquery, nil)
}

func isPostgresCompat(sessionVars map[string]any) bool {
	if sessionVars == nil {
		return false
	}
	if v, ok := sessionVars["__postgres_compat__"]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}

func isArithAbortOff(sessionVars map[string]any) bool {
	if sessionVars == nil {
		return false
	}
	if v, ok := sessionVars["arithabort"]; ok {
		if b, ok := v.(bool); ok && !b {
			return true
		}
		if s, ok := v.(string); ok && strings.EqualFold(s, "off") {
			return true
		}
	}
	return false
}

// evalTupleBinaryExprWithContext evaluates binary operations with optional SubqueryExecutor and session variables.
func evalTupleBinaryExprWithContext(t Tuple, e *proc.BinaryExpr, execSubquery proc.SubqueryExecutor, sessionVars map[string]any) (any, bool) {
	// Fast-Path: In SQL 3-Valued Logic, any arithmetic or comparison with a statically known NULL literal
	// yields NULL (UNKNOWN) without evaluating the other branch, short-circuiting overflow errors.
	if proc.IsLiteralNull(e.Left) || proc.IsLiteralNull(e.Right) {
		switch e.Op {
		case proc.TokenPlus, proc.TokenMinus, proc.TokenAsterisk, proc.TokenSlash, proc.TokenDiv, proc.TokenPercent,
			proc.TokenBitwiseAnd, proc.TokenBitwiseOr, proc.TokenBitwiseXor,
			proc.TokenEq, proc.TokenNeq, proc.TokenLt, proc.TokenLte, proc.TokenGt, proc.TokenGte:
			return nil, true
		}
	}

	// Logical AND/OR short-circuiting with SQL 3-Valued Logic (NULL = UNKNOWN)
	if e.Op == proc.TokenAnd {
		leftVal, okL := EvalTupleExprWithContext(t, e.Left, execSubquery, sessionVars)
		var errL error
		if err, isErr := leftVal.(error); isErr {
			errL = err
		} else if okL && leftVal != nil && !isNullVal(leftVal) && !isTruthyVal(leftVal) {
			return false, true
		}

		rightVal, okR := EvalTupleExprWithContext(t, e.Right, execSubquery, sessionVars)
		var errR error
		if err, isErr := rightVal.(error); isErr {
			errR = err
		} else if okR && rightVal != nil && !isNullVal(rightVal) && !isTruthyVal(rightVal) {
			return false, true
		}

		if errL != nil {
			return errL, true
		}
		if errR != nil {
			return errR, true
		}
		if !okL || !okR {
			return false, false
		}
		if isNullVal(leftVal) || isNullVal(rightVal) {
			return nil, true
		}
		return true, true
	}

	if e.Op == proc.TokenOr {
		leftVal, okL := EvalTupleExprWithContext(t, e.Left, execSubquery, sessionVars)
		var errL error
		if err, isErr := leftVal.(error); isErr {
			errL = err
		} else if okL && leftVal != nil && !isNullVal(leftVal) && isTruthyVal(leftVal) {
			return true, true
		}

		rightVal, okR := EvalTupleExprWithContext(t, e.Right, execSubquery, sessionVars)
		var errR error
		if err, isErr := rightVal.(error); isErr {
			errR = err
		} else if okR && rightVal != nil && !isNullVal(rightVal) && isTruthyVal(rightVal) {
			return true, true
		}

		if errL != nil {
			return errL, true
		}
		if errR != nil {
			return errR, true
		}
		if !okL || !okR {
			return false, false
		}
		if isNullVal(leftVal) || isNullVal(rightVal) {
			return nil, true
		}
		return false, true
	}

	left, okL := EvalTupleExprWithContext(t, e.Left, execSubquery, sessionVars)
	if errL, isErr := left.(error); isErr {
		return errL, true
	}
	if !okL {
		return nil, false
	}
	if isNullVal(left) {
		switch e.Op {
		case proc.TokenEq, proc.TokenNeq, proc.TokenLt, proc.TokenLte, proc.TokenGt, proc.TokenGte, proc.TokenTSMatch:
			return nil, true
		}
	}

	right, okR := EvalTupleExprWithContext(t, e.Right, execSubquery, sessionVars)
	if errR, isErr := right.(error); isErr {
		return errR, true
	}
	if !okR {
		return nil, false
	}
	if isNullVal(right) {
		switch e.Op {
		case proc.TokenEq, proc.TokenNeq, proc.TokenLt, proc.TokenLte, proc.TokenGt, proc.TokenGte, proc.TokenTSMatch:
			return nil, true
		}
	}
	if left == nil || right == nil {
		return nil, true
	}
	if sVal, ok := left.(storage.Value); ok && sVal.IsNull {
		return nil, true
	}
	if sVal, ok := right.(storage.Value); ok && sVal.IsNull {
		return nil, true
	}

	isCS := isPostgresCompat(sessionVars)
	if c, ok := e.Left.(*proc.CollateExpr); ok && sqlutil.IsCaseSensitiveCollation(c.Collation) {
		isCS = true
	} else if c, ok := e.Right.(*proc.CollateExpr); ok && sqlutil.IsCaseSensitiveCollation(c.Collation) {
		isCS = true
	}

	// 1. Arithmetic Operators (+, -, *, /, DIV, %) and Bitwise Operators (|, &, ^)
	switch e.Op {
	case proc.TokenBitwiseOr, proc.TokenBitwiseAnd, proc.TokenBitwiseXor:
		if e.Op == proc.TokenBitwiseXor && proc.IsPostgresCompat(sessionVars) {
			lf, okL := toFloat64(left)
			rf, okR := toFloat64(right)
			if okL && okR {
				return math.Pow(lf, rf), true
			}
			return nil, false
		}
		lInt, lOk := toInt64(left)
		rInt, rOk := toInt64(right)
		if lOk && rOk {
			switch e.Op {
			case proc.TokenBitwiseOr:
				return lInt | rInt, true
			case proc.TokenBitwiseAnd:
				return lInt & rInt, true
			case proc.TokenBitwiseXor:
				return lInt ^ rInt, true
			}
		}
		return nil, false

	case proc.TokenPlus, proc.TokenMinus, proc.TokenAsterisk, proc.TokenSlash, proc.TokenDiv, proc.TokenPercent:
		if e.Op == proc.TokenPlus || e.Op == proc.TokenMinus {
			if res, ok := proc.ApplyIntervalArithmetic(left, right, e.Op); ok {
				return res, true
			}
		}
		// Decimal support
		if isDecValue(left) || isDecValue(right) {
			lDec, _ := tryDecimal(left)
			rDec, _ := tryDecimal(right)
			switch e.Op {
			case proc.TokenPlus:
				return lDec.Add(rDec), true
			case proc.TokenMinus:
				return lDec.Sub(rDec), true
			case proc.TokenAsterisk:
				return lDec.Mul(rDec), true
			case proc.TokenSlash:
				divRes, err := lDec.Div(rDec, 4)
				if err != nil {
					return err, true
				}
				return divRes, true
			case proc.TokenPercent:
				modRes, err := lDec.Mod(rDec)
				if err != nil {
					return err, true
				}
				return modRes, true
			}
		}

		// Float arithmetic: if either operand is explicitly a float, evaluate as float
		if isFloatValue(left) || isFloatValue(right) {
			lF, lOkF := toFloat64(left)
			rF, rOkF := toFloat64(right)
			if lOkF && rOkF {
				switch e.Op {
				case proc.TokenPlus:
					return lF + rF, true
				case proc.TokenMinus:
					return lF - rF, true
				case proc.TokenAsterisk:
					return lF * rF, true
				case proc.TokenSlash:
					if rF == 0 {
						if isArithAbortOff(sessionVars) {
							return nil, true
						}
						return storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered"), true
					}
					return lF / rF, true
				case proc.TokenPercent:
					if int64(rF) == 0 {
						if isArithAbortOff(sessionVars) {
							return nil, true
						}
						return storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered"), true
					}
					return int64(lF) % int64(rF), true
				}
			}
		}

		// Fast-path: both operands are integer
		lInt, lOk := toInt64(left)
		rInt, rOk := toInt64(right)
		if lOk && rOk {
			if isInt32Val(left) && isInt32Val(right) {
				errMsg := "Msg 8115, Level 16, State 2: Arithmetic overflow error converting expression to data type int."
				if isPostgresCompat(sessionVars) {
					errMsg = "ERROR 22003: integer out of range"
				}
				switch e.Op {
				case proc.TokenPlus:
					res := lInt + rInt
					if res < math.MinInt32 || res > math.MaxInt32 {
						if isArithAbortOff(sessionVars) {
							return nil, true
						}
						return storage.ClassErrorf(storage.ErrArithmeticOverflow, "%s", errMsg), true
					}
					return res, true
				case proc.TokenMinus:
					res := lInt - rInt
					if res < math.MinInt32 || res > math.MaxInt32 {
						if isArithAbortOff(sessionVars) {
							return nil, true
						}
						return storage.ClassErrorf(storage.ErrArithmeticOverflow, "%s", errMsg), true
					}
					return res, true
				case proc.TokenAsterisk:
					res := lInt * rInt
					if (lInt != 0 && res/lInt != rInt) || res < math.MinInt32 || res > math.MaxInt32 {
						if isArithAbortOff(sessionVars) {
							return nil, true
						}
						return storage.ClassErrorf(storage.ErrArithmeticOverflow, "%s", errMsg), true
					}
					return res, true
				}
			}
			switch e.Op {
			case proc.TokenPlus:
				if (rInt > 0 && lInt > math.MaxInt64-rInt) || (rInt < 0 && lInt < math.MinInt64-rInt) {
					if isArithAbortOff(sessionVars) {
						return nil, true
					}
					return storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range"), true
				}
				return lInt + rInt, true
			case proc.TokenMinus:
				if (rInt < 0 && lInt > math.MaxInt64+rInt) || (rInt > 0 && lInt < math.MinInt64+rInt) {
					if isArithAbortOff(sessionVars) {
						return nil, true
					}
					return storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range"), true
				}
				return lInt - rInt, true
			case proc.TokenAsterisk:
				if lInt != 0 && rInt != 0 {
					if (lInt == -1 && rInt == math.MinInt64) || (rInt == -1 && lInt == math.MinInt64) || lInt*rInt/rInt != lInt {
						if isArithAbortOff(sessionVars) {
							return nil, true
						}
						return storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range"), true
					}
				}
				return lInt * rInt, true
			case proc.TokenSlash, proc.TokenDiv:
				if rInt == 0 {
					if isArithAbortOff(sessionVars) {
						return nil, true
					}
					return storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered"), true
				}
				if lInt == math.MinInt64 && rInt == -1 {
					return nil, true
				}
				return lInt / rInt, true
			case proc.TokenPercent:
				if rInt == 0 {
					if isArithAbortOff(sessionVars) {
						return nil, true
					}
					return storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered"), true
				}
				if lInt == math.MinInt64 && rInt == -1 {
					return int64(0), true
				}
				return lInt % rInt, true
			}
			return nil, false
		}

		// Float arithmetic
		lF, lOkF := toFloat64(left)
		rF, rOkF := toFloat64(right)
		if lOkF && rOkF {
			switch e.Op {
			case proc.TokenPlus:
				return lF + rF, true
			case proc.TokenMinus:
				return lF - rF, true
			case proc.TokenAsterisk:
				return lF * rF, true
			case proc.TokenSlash:
				if rF == 0 {
					if isArithAbortOff(sessionVars) {
						return nil, true
					}
					return storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered"), true
				}
				return lF / rF, true
			}
		}
		return nil, false

	case proc.TokenConcat:
		if left == nil || right == nil {
			return nil, true
		}
		if sv, ok := left.(storage.Value); ok && sv.IsNull {
			return nil, true
		}
		if sv, ok := right.(storage.Value); ok && sv.IsNull {
			return nil, true
		}
		s1 := fmt.Sprintf("%v", left)
		s2 := fmt.Sprintf("%v", right)
		if (sqlutil.IsTSVectorString(s1) && (strings.TrimSpace(s2) == "" || sqlutil.IsTSVectorString(s2))) ||
			((strings.TrimSpace(s1) == "" || sqlutil.IsTSVectorString(s1)) && sqlutil.IsTSVectorString(s2)) {
			return sqlutil.ConcatTSVector(s1, s2), true
		}
		if ((strings.HasPrefix(s1, "{") && strings.HasSuffix(s1, "}")) || (strings.HasPrefix(s1, "[") && strings.HasSuffix(s1, "]"))) &&
			((strings.HasPrefix(s2, "{") && strings.HasSuffix(s2, "}")) || (strings.HasPrefix(s2, "[") && strings.HasSuffix(s2, "]"))) {
			if merged, err := storage.ConcatJSON(s1, s2); err == nil {
				return merged, true
			}
		}
		return fmt.Sprintf("%v%v", left, right), true

	// 2. Comparison Operators (=, ==, !=, <>, <, <=, >, >=)
	case proc.TokenEq, proc.TokenNeq, proc.TokenLt, proc.TokenLte, proc.TokenGt, proc.TokenGte:
		if !isPostgresCompat(sessionVars) {
			if err := checkTsqlPairNumericCoercion(left, right); err != nil {
				return err, true
			}
		}
		cmp := CompareValuesCS(left, right, isCS)
		switch e.Op {
		case proc.TokenEq:
			return cmp == 0 || (!isCS && tsqlDatetimeIntEqual(left, right)), true
		case proc.TokenNeq:
			return cmp != 0 && (isCS || !tsqlDatetimeIntEqual(left, right)), true
		case proc.TokenLt:
			return cmp < 0, true
		case proc.TokenLte:
			return cmp <= 0, true
		case proc.TokenGt:
			return cmp > 0, true
		case proc.TokenGte:
			return cmp >= 0, true
		}

	// 3. JSON Extract Operators (->, ->>)
	case proc.TokenJSONExtract:
		docStr := fmt.Sprintf("%v", left)
		switch r := right.(type) {
		case int:
			res, ok := storage.ExtractJSON(docStr, r)
			return res, ok
		case int64:
			res, ok := storage.ExtractJSON(docStr, int(r))
			return res, ok
		case float64:
			res, ok := storage.ExtractJSON(docStr, int(r))
			return res, ok
		default:
			res, ok := storage.ExtractJSON(docStr, fmt.Sprintf("%v", right))
			return res, ok
		}

	case proc.TokenJSONExtractText:
		docStr := fmt.Sprintf("%v", left)
		switch r := right.(type) {
		case int:
			res, ok := storage.ExtractJSONText(docStr, r)
			return res, ok
		case int64:
			res, ok := storage.ExtractJSONText(docStr, int(r))
			return res, ok
		case float64:
			res, ok := storage.ExtractJSONText(docStr, int(r))
			return res, ok
		default:
			res, ok := storage.ExtractJSONText(docStr, fmt.Sprintf("%v", right))
			return res, ok
		}

	case proc.TokenJSONPath, proc.TokenJSONPathText:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		res, ok := storage.ExtractJSONPath(fmt.Sprintf("%v", left), fmt.Sprintf("%v", right), e.Op == proc.TokenJSONPathText)
		if !ok {
			return nil, true
		}
		return res, true

	case proc.TokenJSONContains:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		docStr := fmt.Sprintf("%v", left)
		subStr := fmt.Sprintf("%v", right)
		return storage.JSONContains(docStr, subStr), true

	case proc.TokenTSMatch:
		return sqlutil.TSMatch(fmt.Sprintf("%v", left), fmt.Sprintf("%v", right)), true

	case proc.TokenJSONContained:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		docStr := fmt.Sprintf("%v", left)
		subStr := fmt.Sprintf("%v", right)
		return storage.JSONContains(subStr, docStr), true

	case proc.TokenJSONKeyExists:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		docStr := fmt.Sprintf("%v", left)
		keyStr := fmt.Sprintf("%v", right)
		return storage.JSONKeyExists(docStr, keyStr), true

	case proc.TokenJSONKeyExistsAny:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		docStr := fmt.Sprintf("%v", left)
		keys := storage.ParseStringArray(fmt.Sprintf("%v", right))
		return storage.JSONKeyExistsAny(docStr, keys), true

	case proc.TokenJSONKeyExistsAll:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		docStr := fmt.Sprintf("%v", left)
		keys := storage.ParseStringArray(fmt.Sprintf("%v", right))
		return storage.JSONKeyExistsAll(docStr, keys), true

	// 4. POSIX Regular Expression Operators (~, ~*, !~, !~*)
	case proc.TokenBitwiseNot, proc.TokenRegexMatch:
		leftStr := fmt.Sprintf("%v", left)
		rightStr := fmt.Sprintf("%v", right)
		matched, err := sqlutil.MatchPOSIXRegex(rightStr, leftStr, false)
		if err != nil {
			return err, true
		}
		return matched, true

	case proc.TokenRegexMatchCI:
		leftStr := fmt.Sprintf("%v", left)
		rightStr := fmt.Sprintf("%v", right)
		matched, err := sqlutil.MatchPOSIXRegex(rightStr, leftStr, true)
		if err != nil {
			return err, true
		}
		return matched, true

	case proc.TokenNotRegexMatch:
		leftStr := fmt.Sprintf("%v", left)
		rightStr := fmt.Sprintf("%v", right)
		matched, err := sqlutil.MatchPOSIXRegex(rightStr, leftStr, false)
		if err != nil {
			return err, true
		}
		return !matched, true

	case proc.TokenNotRegexMatchCI:
		leftStr := fmt.Sprintf("%v", left)
		rightStr := fmt.Sprintf("%v", right)
		matched, err := sqlutil.MatchPOSIXRegex(rightStr, leftStr, true)
		if err != nil {
			return err, true
		}
		return !matched, true
	}

	return nil, false
}

// EvalTupleBoolExpr evaluates a boolean condition directly against a Tuple with zero allocations.
func EvalTupleBoolExpr(t Tuple, expr proc.Expr) bool {
	return EvalTupleBoolExprWithSubquery(t, expr, nil)
}

// EvalTupleBoolExprWithSubquery evaluates a boolean condition directly against a Tuple with optional SubqueryExecutor.
func EvalTupleBoolExprWithSubquery(t Tuple, expr proc.Expr, execSubquery proc.SubqueryExecutor) bool {
	return EvalTupleBoolExprWithContext(t, expr, execSubquery, nil)
}

// EvalTupleBoolExprWithContext evaluates a boolean condition directly against a Tuple with optional SubqueryExecutor and session variables.
func EvalTupleBoolExprWithContext(t Tuple, expr proc.Expr, execSubquery proc.SubqueryExecutor, sessionVars map[string]any) bool {
	b, _ := EvalTupleBoolExprWithContextErr(t, expr, execSubquery, sessionVars)
	return b
}

// EvalTupleBoolExprWithContextErr evaluates a boolean condition directly against a Tuple, returning any evaluation error.
func EvalTupleBoolExprWithContextErr(t Tuple, expr proc.Expr, execSubquery proc.SubqueryExecutor, sessionVars map[string]any) (bool, error) {
	res, ok := EvalTupleExprWithContext(t, expr, execSubquery, sessionVars)
	if !ok {
		evalMap := t.ToEvalMap()
		if len(sessionVars) > 0 {
			combined := make(map[string]any, len(evalMap)+len(sessionVars))
			for k, v := range evalMap {
				combined[k] = v
			}
			for k, v := range sessionVars {
				combined[k] = v
			}
			evalMap = combined
		}
		return proc.EvalBoolExprWithErr(expr, evalMap, execSubquery)
	}
	if err, isErr := res.(error); isErr {
		return false, err
	}
	if res == nil {
		return false, nil
	}
	return proc.IsTruthyValue(res), nil
}

func isInt32Val(v any) bool {
	return proc.IsInt32Val(v)
}

func isNumericLiteralExpr(a proc.Expr) bool {
	if lit, ok := a.(*proc.LiteralExpr); ok && !lit.Val.IsNull {
		return lit.Val.Type == storage.TypeInt || lit.Val.Type == storage.TypeFloat || lit.Val.Type == storage.TypeDecimal
	}
	if un, ok := a.(*proc.UnaryExpr); ok && (un.Op == proc.TokenMinus || un.Op == proc.TokenPlus) {
		if lit, ok := un.Expr.(*proc.LiteralExpr); ok && !lit.Val.IsNull {
			return lit.Val.Type == storage.TypeInt || lit.Val.Type == storage.TypeFloat || lit.Val.Type == storage.TypeDecimal
		}
	}
	return false
}

func checkTsqlNumericCoercion(val any) error {
	if sv, ok := val.(storage.Value); ok && sv.Type == storage.TypeVarChar {
		if _, pErr := strconv.ParseFloat(strings.TrimSpace(sv.SVal), 64); pErr != nil {
			return fmt.Errorf("Msg 245, Level 16, State 1: Conversion failed when converting the varchar value %q to data type int.", sv.SVal)
		}
	} else if s, ok := val.(string); ok {
		if _, pErr := strconv.ParseFloat(strings.TrimSpace(s), 64); pErr != nil {
			return fmt.Errorf("Msg 245, Level 16, State 1: Conversion failed when converting the varchar value %q to data type int.", s)
		}
	}
	return nil
}

func isStrictNumericVal(v any) bool {
	switch val := v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, storage.Decimal:
		return true
	case storage.Value:
		return !val.IsNull && (val.Type == storage.TypeInt || val.Type == storage.TypeFloat || val.Type == storage.TypeReal || val.Type == storage.TypeDecimal)
	default:
		return false
	}
}

func checkTsqlPairNumericCoercion(left, right any) error {
	if isStrictNumericVal(right) {
		return checkTsqlNumericCoercion(left)
	}
	if isStrictNumericVal(left) {
		return checkTsqlNumericCoercion(right)
	}
	return nil
}
