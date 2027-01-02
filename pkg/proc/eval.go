package proc

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// ErrDivisionByZero is re-exported for expression division-by-zero checks.
var ErrDivisionByZero = storage.ErrDivisionByZero

func asFloat(v storage.Value) float64 {
	if v.Type == storage.TypeInt {
		return float64(v.IVal)
	}
	return v.FVal
}

func compareValues(a, b storage.Value) int {
	if a.Type == storage.TypeInt && b.Type == storage.TypeInt {
		if a.IVal < b.IVal {
			return -1
		} else if a.IVal > b.IVal {
			return 1
		}
		return 0
	}
	if a.Type == storage.TypeFloat || b.Type == storage.TypeFloat || a.Type == storage.TypeReal || b.Type == storage.TypeReal {
		fa, fb := asFloat(a), asFloat(b)
		if fa < fb {
			return -1
		} else if fa > fb {
			return 1
		}
		return 0
	}
	if a.Type == storage.TypeVarChar && b.Type == storage.TypeVarChar {
		if a.SVal < b.SVal {
			return -1
		} else if a.SVal > b.SVal {
			return 1
		}
		return 0
	}
	if a.Type == storage.TypeBinary && b.Type == storage.TypeBinary {
		return bytes.Compare(a.Bytes(), b.Bytes())
	}
	return 0
}

// SubqueryExecutor is a callback function to evaluate nested subqueries.
type SubqueryExecutor func(sql string) ([]map[string]any, []string, error)

// ExprHasSubquery reports whether an expression AST contains any subquery nodes
// (ScalarSubqueryExpr, ExistsExpr, QuantifiedComparisonExpr, or InExpr with Query).
func ExprHasSubquery(expr Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *ScalarSubqueryExpr, *ExistsExpr, *QuantifiedComparisonExpr:
		return true
	case *InExpr:
		if e.Query != nil {
			return true
		}
		for _, itm := range e.List {
			if ExprHasSubquery(itm) {
				return true
			}
		}
		return ExprHasSubquery(e.Expr)
	case *BinaryExpr:
		return ExprHasSubquery(e.Left) || ExprHasSubquery(e.Right)
	case *UnaryExpr:
		return ExprHasSubquery(e.Expr)
	case *CastExpr:
		return ExprHasSubquery(e.Expr)
	case *CaseExpr:
		if ExprHasSubquery(e.Operand) || ExprHasSubquery(e.Else) {
			return true
		}
		for _, b := range e.Whens {
			if ExprHasSubquery(b.Condition) || ExprHasSubquery(b.Result) {
				return true
			}
		}
		return false
	case *FunctionCallExpr:
		for _, a := range e.Args {
			if ExprHasSubquery(a) {
				return true
			}
		}
		return false
	case *BetweenExpr:
		return ExprHasSubquery(e.Expr) || ExprHasSubquery(e.Low) || ExprHasSubquery(e.High)
	case *LikeExpr:
		return ExprHasSubquery(e.Expr) || ExprHasSubquery(e.Pattern) || ExprHasSubquery(e.Escape)
	case *CollateExpr:
		return ExprHasSubquery(e.Expr)
	case *IsNullExpr:
		return ExprHasSubquery(e.Expr)
	case *IsDistinctExpr:
		return ExprHasSubquery(e.Left) || ExprHasSubquery(e.Right)
	default:
		return false
	}
}

// EvalBoolExpr evaluates an AST Expr in a boolean context against a row map.
func EvalBoolExpr(expr Expr, row map[string]any, execSubquery SubqueryExecutor) bool {
	b, _ := EvalBoolExprWithErr(expr, row, execSubquery)
	return b
}

// EvalBoolExprWithErr evaluates an AST Expr in a boolean context against a row map, returning any evaluation error.
func EvalBoolExprWithErr(expr Expr, row map[string]any, execSubquery SubqueryExecutor) (bool, error) {
	if expr == nil {
		return true, nil
	}
	val, err := EvalRowExpr(expr, row, execSubquery)
	if err != nil {
		return false, err
	}
	if val == nil {
		return false, nil
	}
	switch v := val.(type) {
	case bool:
		return v, nil
	case int64:
		return v != 0, nil
	case int:
		return v != 0, nil
	case float64:
		return v != 0.0, nil
	case string:
		return len(v) > 0 && !strings.EqualFold(v, "false") && v != "0", nil
	default:
		return true, nil
	}
}

// ValidateRecordChecks validates all column-level and table-level CHECK constraints on a storage.Record.
// Per SQL standard, a CHECK constraint is satisfied if the expression evaluates to TRUE or UNKNOWN (NULL),
// and fails only when it explicitly evaluates to FALSE.
func ValidateRecordChecks(schema *storage.TableSchema, rec storage.Record) error {
	if schema == nil || !schema.HasCheckConstraints() {
		return nil
	}
	rowMap := make(map[string]any, len(schema.Columns)*2)
	for _, col := range schema.Columns {
		if v, ok := rec[col.Name]; ok && !v.IsNull {
			var anyVal any
			switch v.Type {
			case storage.TypeInt:
				anyVal = v.IVal
			case storage.TypeFloat:
				anyVal = v.FVal
			case storage.TypeDecimal:
				anyVal = v.Decimal().String()
			case storage.TypeBool:
				anyVal = v.BVal
			case storage.TypeVarChar, storage.TypeJSON, storage.TypeUUID:
				anyVal = v.SVal
			default:
				anyVal = v.String()
			}
			rowMap[col.Name] = anyVal
			rowMap[strings.ToLower(col.Name)] = anyVal
		} else {
			rowMap[col.Name] = nil
			rowMap[strings.ToLower(col.Name)] = nil
		}
	}

	evalCheck := func(checkStr string) error {
		checkStr = strings.TrimSpace(checkStr)
		if checkStr == "" {
			return nil
		}
		p := NewParser(NewLexer(checkStr))
		expr := p.ParseExpr()
		if expr == nil || len(p.Errors()) > 0 {
			errStr := "syntax error in CHECK constraint"
			if len(p.Errors()) > 0 {
				errStr = p.Errors()[0]
			}
			return fmt.Errorf("%w: invalid CHECK constraint (%s): %s", storage.ErrCheckViolation, checkStr, errStr)
		}
		val, err := EvalRowExpr(expr, rowMap, nil)
		if err != nil {
			return fmt.Errorf("%w: evaluation error in check constraint (%s): %w", storage.ErrCheckViolation, checkStr, err)
		}
		if isNullVal(val) {
			return nil // SQL standard: UNKNOWN (NULL) passes CHECK constraint
		}
		if !isTruthyValue(val) {
			return fmt.Errorf("%w: new row for relation %q violates check constraint (%s)", storage.ErrCheckViolation, schema.Name, checkStr)
		}
		return nil
	}

	for _, col := range schema.Columns {
		if col.CheckExpr != "" {
			chk := col.CheckExpr
			if idx := strings.Index(chk, ":"); idx != -1 {
				chk = chk[idx+1:]
			}
			if err := evalCheck(chk); err != nil {
				return err
			}
		}
	}
	for _, chk := range schema.CheckConstraints {
		expr := chk
		if idx := strings.Index(expr, ":"); idx != -1 {
			expr = expr[idx+1:]
		}
		if err := evalCheck(expr); err != nil {
			return err
		}
	}
	return nil
}

// eval3VLAnd computes the SQL 3-valued logic AND of two nullable booleans.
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

// EvalUpdateRowExpr evaluates an assignment expression for UPDATE statements,
// returning ErrDivisionByZero if any division or modulo by zero occurs.
func EvalUpdateRowExpr(expr Expr, row map[string]any, execSubquery SubqueryExecutor) (any, error) {
	if err := checkDivByZero(expr, row, execSubquery); err != nil {
		return nil, err
	}
	return EvalRowExpr(expr, row, execSubquery)
}

func checkDivByZero(expr Expr, row map[string]any, execSubquery SubqueryExecutor) error {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *BinaryExpr:
		if err := checkDivByZero(e.Left, row, execSubquery); err != nil {
			return err
		}
		if err := checkDivByZero(e.Right, row, execSubquery); err != nil {
			return err
		}
		if e.Op == TokenSlash || e.Op == TokenDiv || e.Op == TokenPercent {
			rVal, err := EvalRowExpr(e.Right, row, execSubquery)
			if err == nil && !isNullVal(rVal) {
				if n, ok := toArithmeticFloat(rVal); ok && n == 0 {
					return ErrDivisionByZero
				}
			}
		}
	case *UnaryExpr:
		return checkDivByZero(e.Expr, row, execSubquery)
	}
	return nil
}

// EvalRowExpr recursively evaluates an AST expression against a row map.
func EvalRowExpr(expr Expr, row map[string]any, execSubquery SubqueryExecutor) (any, error) {
	if expr == nil {
		return nil, nil
	}

	switch e := expr.(type) {
	case *TupleExpr:
		vals := make([]any, len(e.Elements))
		for i, elem := range e.Elements {
			v, err := EvalRowExpr(elem, row, execSubquery)
			if err != nil {
				return nil, err
			}
			vals[i] = v
		}
		return vals, nil

	case *LiteralExpr:
		if e.Val.IsNull {
			return nil, nil
		}
		switch e.Val.Type {
		case storage.TypeInt:
			return e.Val.IVal, nil
		case storage.TypeFloat, storage.TypeReal:
			return e.Val.FVal, nil
		case storage.TypeDecimal:
			return e.Val.Decimal(), nil
		case storage.TypeBool:
			return e.Val.BVal, nil
		case storage.TypeDateTime:
			return e.Val.TVal, nil
		case storage.TypeBinary:
			return e.Val.Interface(), nil
		default:
			return e.Val.SVal, nil
		}

	case *VariableExpr:
		if row != nil {
			unwrap := func(v any) any {
				if sv, ok := v.(storage.Value); ok {
					return storageValToAny(sv)
				}
				return v
			}
			if v, ok := row[e.Name]; ok {
				return unwrap(v), nil
			}
			lower := strings.ToLower(e.Name)
			if v, ok := row[lower]; ok {
				return unwrap(v), nil
			}
			bare := strings.TrimPrefix(lower, "@")
			if v, ok := row[bare]; ok {
				return unwrap(v), nil
			}
			if v, ok := row["@"+bare]; ok {
				return unwrap(v), nil
			}
		}
		if strings.HasPrefix(e.Name, "@@") && IsBuiltinFunction(e.Name) {
			sv := EvalBuiltin(e.Name, nil)
			return storageValToAny(sv), nil
		}
		return e.Name, nil

	case *ColumnRefExpr:
		if row == nil {
			return nil, nil
		}
		col := cleanSchemaPrefix(e.Name)
		if v, ok := row[e.Name]; ok {
			return v, nil
		}
		if v, ok := row[col]; ok {
			return v, nil
		}
		// Try bare column without table prefix if present (e.g. u.id -> id)
		if dotIdx := strings.Index(col, "."); dotIdx != -1 {
			bare := col[dotIdx+1:]
			if v, ok := row[bare]; ok {
				return v, nil
			}
		}
		// Try matching case-insensitively
		for k, v := range row {
			if strings.EqualFold(k, e.Name) || strings.EqualFold(k, col) {
				return v, nil
			}
			if dotIdx := strings.Index(k, "."); dotIdx != -1 && strings.EqualFold(k[dotIdx+1:], col) {
				return v, nil
			}
		}
		return nil, nil

	case *UnaryExpr:
		val, err := EvalRowExpr(e.Expr, row, execSubquery)
		if err != nil {
			return nil, err
		}
		if isNullVal(val) {
			return nil, nil
		}
		switch e.Op {
		case TokenPlus:
			if isDecimalVal(val) {
				if d, ok := toDecimalVal(val); ok {
					return d, nil
				}
			}
			if n, ok := toFloat(val); ok {
				if n == math.Trunc(n) && n >= float64(math.MinInt64) && n < float64(math.MaxInt64) {
					return int64(n), nil
				}
				return n, nil
			}
			return val, nil
		case TokenMinus:
			if isDecimalVal(val) {
				if d, ok := toDecimalVal(val); ok {
					return d.Neg(), nil
				}
			}
			switch iv := val.(type) {
			case int64:
				if iv == math.MinInt64 {
					return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range")
				}
				return -iv, nil
			case int:
				return -int64(iv), nil
			case int32:
				return -int64(iv), nil
			}
			if n, ok := toFloat(val); ok {
				neg := -n
				if neg == math.Trunc(neg) && neg >= float64(math.MinInt64) && neg < float64(math.MaxInt64) {
					return int64(neg), nil
				}
				return neg, nil
			}
			return nil, fmt.Errorf("cannot negate non-numeric value: %v", val)
		case TokenNot:
			return !isTruthyValue(val), nil
		case TokenBitwiseNot:
			if i, ok := isInteger(val); ok {
				return ^i, nil
			}
			return nil, fmt.Errorf("cannot bitwise NOT non-integer value: %v", val)
		}

	case *BinaryExpr:
		switch e.Op {
		case TokenAnd:
			leftVal, errL := EvalRowExpr(e.Left, row, execSubquery)
			if errL == nil && !isNullVal(leftVal) && !isTruthyValue(leftVal) {
				return false, nil
			}
			rightVal, errR := EvalRowExpr(e.Right, row, execSubquery)
			if errR == nil && !isNullVal(rightVal) && !isTruthyValue(rightVal) {
				return false, nil
			}
			if errL != nil {
				return nil, errL
			}
			if errR != nil {
				return nil, errR
			}
			if isNullVal(leftVal) || isNullVal(rightVal) {
				return nil, nil
			}
			return true, nil

		case TokenOr:
			leftVal, errL := EvalRowExpr(e.Left, row, execSubquery)
			if errL == nil && !isNullVal(leftVal) && isTruthyValue(leftVal) {
				return true, nil
			}
			rightVal, errR := EvalRowExpr(e.Right, row, execSubquery)
			if errR == nil && !isNullVal(rightVal) && isTruthyValue(rightVal) {
				return true, nil
			}
			if errL != nil {
				return nil, errL
			}
			if errR != nil {
				return nil, errR
			}
			if isNullVal(leftVal) || isNullVal(rightVal) {
				return nil, nil
			}
			return false, nil

		default:
			if fn, ok := e.Right.(*FunctionCallExpr); ok && (strings.EqualFold(fn.Name, "ANY") || strings.EqualFold(fn.Name, "SOME")) && len(fn.Args) == 1 {
				leftVal, err := EvalRowExpr(e.Left, row, execSubquery)
				if err != nil {
					return nil, err
				}
				rightVal, err := EvalRowExpr(fn.Args[0], row, execSubquery)
				if err != nil {
					return nil, err
				}
				return evalRowAnyComparison(e.Op, leftVal, rightVal)
			}
			if fn, ok := e.Right.(*FunctionCallExpr); ok && strings.EqualFold(fn.Name, "ALL") && len(fn.Args) == 1 {
				leftVal, err := EvalRowExpr(e.Left, row, execSubquery)
				if err != nil {
					return nil, err
				}
				rightVal, err := EvalRowExpr(fn.Args[0], row, execSubquery)
				if err != nil {
					return nil, err
				}
				return evalRowAllComparison(e.Op, leftVal, rightVal)
			}
			leftVal, err := EvalRowExpr(e.Left, row, execSubquery)
			if err != nil {
				return nil, err
			}
			rightVal, err := EvalRowExpr(e.Right, row, execSubquery)
			if err != nil {
				return nil, err
			}
			var collate string
			if c, ok := e.Left.(*CollateExpr); ok {
				collate = c.Collation
			} else if c, ok := e.Right.(*CollateExpr); ok {
				collate = c.Collation
			}
			return evalRowBinaryOpWithCollation(e.Op, leftVal, rightVal, collate, isPostgresCompat(row), isArithAbortOff(row))
		}

	case *InExpr:
		if len(e.List) == 0 && e.Query == nil {
			return e.Not, nil
		}
		val, err := EvalRowExpr(e.Expr, row, execSubquery)
		if err != nil {
			return nil, err
		}
		lhsIsNull := isNullVal(val)

		// Fast-Path: Materialized In-Memory Subquery HashSet ($O(1)$)
		if len(e.List) == 1 {
			if colRef, ok := e.List[0].(*ColumnRefExpr); ok && sqlutil.IsSubqueryHashSetToken(colRef.Name) {
				if set, found := LookupSubqueryHashSet(colRef.Name); found {
					if set.Count == 0 {
						return e.Not, nil
					}
					if lhsIsNull {
						return nil, nil
					}
					normKey, isNull := NormalizeSubqueryKey(val)
					res := set.Evaluate(normKey, isNull, e.Not)
					return res, nil
				}
			}
		}
		found := false
		hasNull := false
		if e.Query != nil {
			if execSubquery == nil {
				return nil, fmt.Errorf("subquery executor not available for IN expression")
			}
			subRows, cols, err := execSubquery(e.Query.String())
			if err != nil {
				return nil, err
			}
			if len(subRows) == 0 {
				return e.Not, nil
			}
			if lhsIsNull {
				return nil, nil
			}
			if valSlice, isTuple := val.([]any); isTuple {
				if len(cols) != len(valSlice) {
					return nil, fmt.Errorf("subquery must return %d columns, returned %d", len(valSlice), len(cols))
				}
				for _, r := range subRows {
					rowMatched := true
					rowHasNull := false
					for k, lhsVal := range valSlice {
						itemVal := r[cols[k]]
						if isNullVal(lhsVal) || isNullVal(itemVal) {
							rowHasNull = true
							rowMatched = false
							continue
						}
						matched, _ := evalRowBinaryOp(TokenEq, lhsVal, itemVal)
						if matched == nil {
							rowHasNull = true
							rowMatched = false
						} else if b, ok := matched.(bool); !ok || !b {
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
					return nil, fmt.Errorf("subquery must return only one column, returned %d", len(cols))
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
					if isNullVal(itemVal) {
						hasNull = true
						continue
					}
					matched, _ := evalRowBinaryOp(TokenEq, val, itemVal)
					if matched == nil {
						hasNull = true
					} else if b, ok := matched.(bool); ok && b {
						found = true
						break
					}
				}
			}
		} else {
			if lhsIsNull {
				return nil, nil
			}
			for _, item := range e.List {
				itemVal, err := EvalRowExpr(item, row, execSubquery)
				if err != nil {
					return nil, err
				}
				if isNullVal(itemVal) {
					hasNull = true
					continue
				}
				matched, _ := evalRowBinaryOp(TokenEq, val, itemVal)
				if matched == nil {
					hasNull = true
				} else if b, ok := matched.(bool); ok && b {
					found = true
					break
				}
			}
		}
		if found {
			return !e.Not, nil
		}
		if hasNull {
			return nil, nil
		}
		return e.Not, nil

	case *BetweenExpr:
		if IsLiteralNull(e.Low) && IsLiteralNull(e.High) {
			return nil, nil
		}
		val, err := EvalRowExpr(e.Expr, row, execSubquery)
		if err != nil || isNullVal(val) {
			val = nil
		}
		lowVal, err := EvalRowExpr(e.Low, row, execSubquery)
		if err != nil || isNullVal(lowVal) {
			lowVal = nil
		}
		highVal, err := EvalRowExpr(e.High, row, execSubquery)
		if err != nil || isNullVal(highVal) {
			highVal = nil
		}

		var condLow, condHigh *bool
		if val != nil && lowVal != nil {
			res, err := evalRowBinaryOp(TokenGte, val, lowVal)
			if err == nil && res != nil {
				if b, ok := res.(bool); ok {
					condLow = &b
				}
			}
		}
		if val != nil && highVal != nil {
			res, err := evalRowBinaryOp(TokenLte, val, highVal)
			if err == nil && res != nil {
				if b, ok := res.(bool); ok {
					condHigh = &b
				}
			}
		}

		betweenRes := eval3VLAnd(condLow, condHigh)
		if betweenRes == nil {
			return nil, nil
		}
		if e.Not {
			return !*betweenRes, nil
		}
		return *betweenRes, nil

	case *LikeExpr:
		val, err := EvalRowExpr(e.Expr, row, execSubquery)
		if err != nil {
			return nil, err
		}
		if isNullVal(val) {
			return nil, nil
		}
		patVal, err := EvalRowExpr(e.Pattern, row, execSubquery)
		if err != nil {
			return nil, err
		}
		if isNullVal(patVal) {
			return nil, nil
		}
		strVal := fmt.Sprintf("%v", val)
		if sv, ok := val.(storage.Value); ok {
			strVal = fmt.Sprintf("%v", sv.Interface())
		}
		strPat := fmt.Sprintf("%v", patVal)
		if sv, ok := patVal.(storage.Value); ok {
			strPat = fmt.Sprintf("%v", sv.Interface())
		}
		escStr := ""
		if e.Escape != nil {
			escVal, err := EvalRowExpr(e.Escape, row, execSubquery)
			if err != nil {
				return nil, err
			}
			if !isNullVal(escVal) {
				escStr = fmt.Sprintf("%v", escVal)
				if sv, ok := escVal.(storage.Value); ok {
					escStr = fmt.Sprintf("%v", sv.Interface())
				}
				if len([]rune(escStr)) != 1 {
					return nil, fmt.Errorf("The ESCAPE clause must be a single character")
				}
			}
		}
		ci := true
		if isPostgresCompat(row) {
			ci = false
		}
		if e.CaseInsensitive {
			ci = true
		}
		matched := sqlutil.MatchLikeEscape(strPat, strVal, escStr, ci)
		if e.Collation != "" {
			matched = sqlutil.MatchLikeEscape(strPat, strVal, escStr, !sqlutil.IsCaseSensitiveCollation(e.Collation))
		} else if c, ok := e.Expr.(*CollateExpr); ok {
			matched = sqlutil.MatchLikeEscape(strPat, strVal, escStr, !sqlutil.IsCaseSensitiveCollation(c.Collation))
		}
		if e.Not {
			return !matched, nil
		}
		return matched, nil

	case *IsNullExpr:
		val, err := EvalRowExpr(e.Expr, row, execSubquery)
		if err != nil {
			return nil, err
		}
		isNull := isNullVal(val)
		if e.Not {
			return !isNull, nil
		}
		return isNull, nil

	case *IsDistinctExpr:
		lVal, err := EvalRowExpr(e.Left, row, execSubquery)
		if err != nil {
			return nil, err
		}
		rVal, err := EvalRowExpr(e.Right, row, execSubquery)
		if err != nil {
			return nil, err
		}
		lNull, rNull := isNullVal(lVal), isNullVal(rVal)
		var eq bool
		if lNull && rNull {
			eq = true
		} else if lNull || rNull {
			eq = false
		} else {
			eqRes, eqErr := evalRowBinaryOpWithCollation(TokenEq, lVal, rVal, "", false, false)
			if eqErr != nil {
				return nil, eqErr
			}
			eq = isTruthyValue(eqRes)
		}
		if e.Not {
			return eq, nil
		}
		return !eq, nil

	case *CaseExpr:
		var resultVal any
		var resultErr error
		if e.Operand != nil {
			opVal, err := EvalRowExpr(e.Operand, row, execSubquery)
			if err != nil {
				return nil, err
			}
			opStVal := anyToStorageVal(opVal)
			matched := false
			if !opStVal.IsNull {
				for _, w := range e.Whens {
					condVal, err := EvalRowExpr(w.Condition, row, execSubquery)
					if err != nil {
						return nil, err
					}
					condStVal := anyToStorageVal(condVal)
					if !condStVal.IsNull && opStVal.Equal(condStVal) {
						resultVal, resultErr = EvalRowExpr(w.Result, row, execSubquery)
						matched = true
						break
					}
				}
			}
			if !matched && e.Else != nil {
				resultVal, resultErr = EvalRowExpr(e.Else, row, execSubquery)
			}
		} else {
			matched := false
			for _, w := range e.Whens {
				condVal, condErr := EvalBoolExprWithErr(w.Condition, row, execSubquery)
				if condErr != nil {
					return nil, condErr
				}
				if condVal {
					resultVal, resultErr = EvalRowExpr(w.Result, row, execSubquery)
					matched = true
					break
				}
			}
			if !matched && e.Else != nil {
				resultVal, resultErr = EvalRowExpr(e.Else, row, execSubquery)
			}
		}
		if resultErr != nil {
			return nil, resultErr
		}
		// Invariant: Verify type compatibility across all candidate branch results if present
		if err := validateCaseBranchResultTypes(e, resultVal, row, execSubquery); err != nil {
			return nil, err
		}
		return resultVal, nil

	case *CastExpr:
		val, err := EvalRowExpr(e.Expr, row, execSubquery)
		if err != nil {
			if e.Try {
				return nil, nil
			}
			return nil, err
		}
		stVal := anyToStorageVal(val)
		if e.IsInterval {
			if stVal.IsNull {
				return nil, nil
			}
			iv, ok := ParseSQLInterval(valToString(stVal))
			if !ok {
				if e.Try {
					return nil, nil
				}
				return nil, fmt.Errorf("invalid input syntax for type interval: %q", valToString(stVal))
			}
			return iv, nil
		}
		res, err := EvalCastData(stVal, &CastData{
			TargetType:     e.TargetType,
			Precision:      e.Precision,
			Scale:          e.Scale,
			Style:          e.Style,
			Try:            e.Try,
			IsFixed:        e.IsFixed,
			IsRegNamespace: e.IsRegNamespace,
			IsRegType:      e.IsRegType,
		})
		if err != nil {
			return nil, err
		}
		if res.IsNull {
			return nil, nil
		}
		switch res.Type {
		case storage.TypeInt:
			if e.Precision == 8 {
				return storage.Value{Type: storage.TypeInt, IVal: res.IVal, Precision: 8}, nil
			}
			return res.IVal, nil
		case storage.TypeFloat, storage.TypeReal:
			return res.FVal, nil
		case storage.TypeBool:
			return res.BVal, nil
		case storage.TypeDateTime, storage.TypeDate, storage.TypeTime:
			return res.TVal, nil
		case storage.TypeBinary:
			return res, nil
		case storage.TypeDecimal:
			return res, nil
		default:
			return res.SVal, nil
		}

	case *CollateExpr:
		return EvalRowExpr(e.Expr, row, execSubquery)

	case *FunctionCallExpr:
		return evalRowFunction(e, e.Name, e.Args, row, execSubquery)

	case *WithinGroupExpr:
		if row != nil {
			cand := e.String()
			if v, ok := row[cand]; ok {
				return v, nil
			}
			for k, v := range row {
				if strings.EqualFold(k, cand) {
					return v, nil
				}
			}
		}
		return nil, nil

	case *ExistsExpr:
		if execSubquery == nil || e.Query == nil {
			return false, nil
		}
		subquerySQL := e.Query.String()
		if e.Query.Limit < 0 && e.Query.LimitExpr == nil {
			clone := *e.Query
			clone.Limit = 1
			subquerySQL = clone.String()
		}
		rows, _, err := execSubquery(subquerySQL)
		if err != nil {
			return nil, err
		}
		hasRows := len(rows) > 0
		if e.Not {
			return !hasRows, nil
		}
		return hasRows, nil

	case *ScalarSubqueryExpr:
		if e.Query != nil && e.Query.From.Name == "" && len(e.Query.Projections) > 0 && e.Query.Projections[0].Expr != nil {
			return EvalRowExpr(e.Query.Projections[0].Expr, row, execSubquery)
		}
		if execSubquery == nil {
			return nil, nil
		}
		var sql string
		if e.Query != nil {
			sql = e.Query.String()
		} else {
			sql = sqlutil.UnwrapOuterParens(e.String())
		}
		rows, cols, err := execSubquery(sql)
		if err != nil {
			return nil, err
		}
		if len(rows) > 1 {
			return nil, fmt.Errorf("Msg 512, Level 16, State 4: Subquery returned more than 1 value. This is not permitted when the subquery follows =, !=, <, <= , >, >= or when the subquery is used as an expression.")
		}
		if len(rows) == 0 {
			return nil, nil
		}
		firstRow := rows[0]
		if len(cols) > 0 {
			if v, ok := firstRow[cols[0]]; ok {
				return v, nil
			}
			for k, v := range firstRow {
				if strings.EqualFold(k, cols[0]) {
					return v, nil
				}
			}
		}
		for _, v := range firstRow {
			return v, nil
		}
		return nil, nil

	case *QuantifiedComparisonExpr:
		val, err := EvalRowExpr(e.Expr, row, execSubquery)
		if err != nil {
			return nil, err
		}
		if isNullVal(val) {
			return nil, nil
		}
		var targetVals []any
		if e.Query != nil {
			if execSubquery == nil {
				return nil, fmt.Errorf("subquery executor not available for quantified expression")
			}
			sql := e.Query.String()
			subRows, cols, err := execSubquery(sql)
			if err != nil {
				return nil, err
			}
			for _, r := range subRows {
				if r == nil {
					targetVals = append(targetVals, nil)
					continue
				}
				var foundVal any
				if len(cols) > 0 {
					if v, ok := r[cols[0]]; ok {
						foundVal = v
					} else {
						for k, v := range r {
							if strings.EqualFold(k, cols[0]) {
								foundVal = v
								break
							}
						}
					}
				} else {
					for _, v := range r {
						foundVal = v
						break
					}
				}
				targetVals = append(targetVals, foundVal)
			}
		} else {
			for _, item := range e.List {
				iVal, err := EvalRowExpr(item, row, execSubquery)
				if err != nil {
					return nil, err
				}
				targetVals = append(targetVals, iVal)
			}
		}

		if (e.Quantifier == TokenAny || e.Quantifier == TokenSome) && len(targetVals) == 1 && isArrayValue(targetVals[0]) {
			return evalRowAnyComparison(e.Op, val, targetVals[0])
		} else if e.Quantifier == TokenAll && len(targetVals) == 1 && isArrayValue(targetVals[0]) {
			return evalRowAllComparison(e.Op, val, targetVals[0])
		}

		if len(targetVals) == 0 {
			if e.Quantifier == TokenAll {
				return true, nil
			}
			return false, nil
		}

		isAll := e.Quantifier == TokenAll
		hasNull := false

		for _, tVal := range targetVals {
			if isNullVal(tVal) {
				hasNull = true
				continue
			}
			cmpRes, err := evalRowBinaryOp(e.Op, val, tVal)
			if err != nil {
				return nil, err
			}
			if isNullVal(cmpRes) {
				hasNull = true
				continue
			}
			boolRes, ok := cmpRes.(bool)
			if !ok {
				continue
			}
			if isAll {
				if !boolRes {
					return false, nil
				}
			} else { // ANY or SOME
				if boolRes {
					return true, nil
				}
			}
		}

		if isAll {
			if hasNull {
				return nil, nil
			}
			return true, nil
		} else {
			if hasNull {
				return nil, nil
			}
			return false, nil
		}
	}

	return nil, fmt.Errorf("unsupported AST expression: %T", expr)
}

func isArrayValue(v any) bool {
	if isNullVal(v) {
		return false
	}
	if sv, ok := v.(storage.Value); ok {
		v = sv.Interface()
	}
	switch val := v.(type) {
	case []string, []any:
		return true
	case string:
		trimmed := strings.TrimSpace(val)
		return strings.HasPrefix(trimmed, "{") ||
			strings.HasPrefix(trimmed, "'{") ||
			strings.HasPrefix(trimmed, "[") ||
			strings.HasPrefix(strings.ToUpper(trimmed), "ARRAY[")
	default:
		return false
	}
}

// EvalArrayOverlapOp evaluates PostgreSQL array overlap (&&).
// Falls back to boolean AND when neither operand is an array value.
func EvalArrayOverlapOp(left, right any) (any, bool) {
	if isArrayValue(left) || isArrayValue(right) {
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		leftElems := extractArrayElements(left)
		rightElems := extractArrayElements(right)
		if len(leftElems) == 0 || len(rightElems) == 0 {
			return false, true
		}
		rightSet := make(map[string]struct{}, len(rightElems))
		for _, re := range rightElems {
			if !strings.EqualFold(re, "NULL") {
				rightSet[re] = struct{}{}
			}
		}
		for _, le := range leftElems {
			if strings.EqualFold(le, "NULL") {
				continue
			}
			if _, ok := rightSet[le]; ok {
				return true, true
			}
		}
		return false, true
	}
	if isNullVal(left) || isNullVal(right) {
		if !isNullVal(left) && !isTruthyValue(left) {
			return false, true
		}
		if !isNullVal(right) && !isTruthyValue(right) {
			return false, true
		}
		return nil, true
	}
	return isTruthyValue(left) && isTruthyValue(right), true
}

func extractArrayElements(rightVal any) []string {
	const maxArrayElements = 100000
	if sv, ok := rightVal.(storage.Value); ok {
		if sv.IsNull {
			return nil
		}
		rightVal = sv.Interface()
	}
	var elements []string
	switch arr := rightVal.(type) {
	case []string:
		if len(arr) > maxArrayElements {
			return arr[:maxArrayElements]
		}
		elements = arr
	case []any:
		limit := len(arr)
		if limit > maxArrayElements {
			limit = maxArrayElements
		}
		for _, item := range arr[:limit] {
			if isNullVal(item) {
				elements = append(elements, "NULL")
			} else if sv, ok := item.(storage.Value); ok {
				elements = append(elements, fmt.Sprintf("%v", sv.Interface()))
			} else {
				elements = append(elements, fmt.Sprintf("%v", item))
			}
		}
	default:
		raw := strings.TrimSpace(fmt.Sprintf("%v", rightVal))
		if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
			var jsonArr []any
			if err := json.Unmarshal([]byte(raw), &jsonArr); err == nil {
				limit := len(jsonArr)
				if limit > maxArrayElements {
					limit = maxArrayElements
				}
				for _, item := range jsonArr[:limit] {
					if item == nil {
						elements = append(elements, "NULL")
					} else {
						elements = append(elements, fmt.Sprintf("%v", item))
					}
				}
				return elements
			}
		}
		raw = strings.TrimPrefix(raw, "ARRAY[")
		raw = strings.TrimPrefix(raw, "array[")
		raw = strings.TrimPrefix(raw, "[")
		raw = strings.TrimSuffix(raw, "]")
		raw = strings.Trim(raw, "'\"")
		raw = strings.TrimPrefix(raw, "{")
		raw = strings.TrimSuffix(raw, "}")
		for _, item := range sqlutil.SplitTopLevel(raw, ',') {
			if len(elements) >= maxArrayElements {
				break
			}
			cleaned := strings.TrimSpace(strings.Trim(item, "'\""))
			if cleaned != "" {
				elements = append(elements, cleaned)
			}
		}
	}
	return elements
}

func validateCaseBranchResultTypes(e *CaseExpr, resVal any, row map[string]any, execSubquery SubqueryExecutor) error {
	if e == nil {
		return nil
	}
	var branchTypes []storage.DataType
	for _, w := range e.Whens {
		if w.Result != nil {
			if lit, isLit := w.Result.(*LiteralExpr); isLit && !lit.Val.IsNull {
				branchTypes = append(branchTypes, lit.Val.Type)
			}
		}
	}
	if e.Else != nil {
		if lit, isLit := e.Else.(*LiteralExpr); isLit && !lit.Val.IsNull {
			branchTypes = append(branchTypes, lit.Val.Type)
		}
	}
	if len(branchTypes) > 1 {
		for i := 0; i < len(branchTypes); i++ {
			for j := i + 1; j < len(branchTypes); j++ {
				t1, t2 := branchTypes[i], branchTypes[j]
				if t1 != t2 && !areCaseTypesCompatible(t1, t2) {
					return fmt.Errorf("incompatible types in CASE branches: cannot match %s and %s", t1.String(), t2.String())
				}
			}
		}
	}
	return nil
}

func areCaseTypesCompatible(t1, t2 storage.DataType) bool {
	if t1 == t2 {
		return true
	}
	isNum := func(t storage.DataType) bool {
		return t == storage.TypeInt || t == storage.TypeFloat || t == storage.TypeReal || t == storage.TypeDecimal
	}
	if isNum(t1) && isNum(t2) {
		return true
	}
	// In T-SQL / SQL standards, binary/hex literals (e.g. 0x200, 0x01) are integers / bitmasks and seamlessly coerce with integer numeric types.
	if (t1 == storage.TypeBinary && isNum(t2)) || (t2 == storage.TypeBinary && isNum(t1)) {
		return true
	}
	if (t1 == storage.TypeDateTime || t1 == storage.TypeDate) && (t2 == storage.TypeDateTime || t2 == storage.TypeDate) {
		return true
	}
	return false
}

func coerceQuantifiedPair(leftVal any, elem string) (any, any) {
	lv := leftVal
	if sv, ok := leftVal.(storage.Value); ok {
		lv = sv.Interface()
	}
	switch lv.(type) {
	case int, int32, int64:
		if iv, err := strconv.ParseInt(elem, 10, 64); err == nil {
			return lv, iv
		}
		if fv, err := strconv.ParseFloat(elem, 64); err == nil {
			return lv, fv
		}
	case float32, float64:
		if fv, err := strconv.ParseFloat(elem, 64); err == nil {
			return lv, fv
		}
	case bool:
		if bv, err := strconv.ParseBool(elem); err == nil {
			return lv, bv
		}
	}
	return fmt.Sprintf("%v", lv), elem
}

func evalRowQuantifiedComparison(op TokenType, leftVal, rightVal any, isAll bool) (any, error) {
	if leftVal == nil || isNullVal(leftVal) || rightVal == nil || isNullVal(rightVal) {
		return nil, nil
	}
	elements := extractArrayElements(rightVal)
	if len(elements) == 0 {
		return isAll, nil
	}

	hasUnknown := false
	for _, elem := range elements {
		if strings.EqualFold(elem, "NULL") {
			hasUnknown = true
			continue
		}
		lhs, rhs := coerceQuantifiedPair(leftVal, elem)
		cmp, err := evalRowBinaryOp(op, lhs, rhs)
		if err != nil {
			return nil, err
		}
		if isNullVal(cmp) {
			hasUnknown = true
			continue
		}
		truth := isTruthyValue(cmp)
		if !isAll && truth {
			return true, nil
		}
		if isAll && !truth {
			return false, nil
		}
	}
	if hasUnknown {
		return nil, nil
	}
	return isAll, nil
}

func evalRowAnyComparison(op TokenType, leftVal, rightVal any) (any, error) {
	return evalRowQuantifiedComparison(op, leftVal, rightVal, false)
}

func evalRowAllComparison(op TokenType, leftVal, rightVal any) (any, error) {
	return evalRowQuantifiedComparison(op, leftVal, rightVal, true)
}

// IsNullVal reports whether an arbitrary SQL evaluation value is nil or a NULL storage.Value.
func IsNullVal(v any) bool {
	if v == nil {
		return true
	}
	if sv, ok := v.(storage.Value); ok && sv.IsNull {
		return true
	}
	return false
}

func isNullVal(v any) bool {
	return IsNullVal(v)
}

func isStringType(v any) (string, bool) {
	switch s := v.(type) {
	case string:
		return s, true
	case storage.Value:
		if s.Type == storage.TypeVarChar || s.Type == storage.TypeUUID || s.Type == storage.TypeJSON {
			return s.SVal, true
		}
	}
	return "", false
}

func typeOfVal(v any) string {
	if v == nil {
		return "unknown"
	}
	switch val := v.(type) {
	case string:
		return "text"
	case int, int32, int64:
		return "integer"
	case float32, float64:
		return "numeric"
	case bool:
		return "boolean"
	case storage.Value:
		return val.Type.String()
	default:
		return fmt.Sprintf("%T", v)
	}
}

// IsPostgresCompat reports whether the evaluation context has PostgreSQL compatibility enabled.
func IsPostgresCompat(row map[string]any) bool {
	return isPostgresCompat(row)
}

func isPostgresCompat(row map[string]any) bool {
	if row == nil {
		return false
	}
	if v, ok := row["__postgres_compat__"]; ok {
		if b, bOk := v.(bool); bOk {
			return b
		}
	}
	return false
}

func isArithAbortOff(row map[string]any) bool {
	if row == nil {
		return false
	}
	if v, ok := row["arithabort"]; ok {
		if b, bOk := v.(bool); bOk && !b {
			return true
		}
		if s, sOk := v.(string); sOk && strings.EqualFold(s, "off") {
			return true
		}
	}
	return false
}

func evalRowBinaryOpWithCollation(op TokenType, left, right any, collate string, isPostgres bool, arithAbortOff bool) (any, error) {
	isPG := isPostgres
	if collate != "" && sqlutil.IsCaseSensitiveCollation(collate) {
		switch op {
		case TokenEq:
			if isNullVal(left) || isNullVal(right) {
				return nil, nil
			}
			if s1, ok1 := isStringType(left); ok1 {
				if s2, ok2 := isStringType(right); ok2 {
					return s1 == s2 || strings.TrimRight(s1, " ") == strings.TrimRight(s2, " "), nil
				}
			}
		case TokenNeq:
			if isNullVal(left) || isNullVal(right) {
				return nil, nil
			}
			if s1, ok1 := isStringType(left); ok1 {
				if s2, ok2 := isStringType(right); ok2 {
					return !(s1 == s2 || strings.TrimRight(s1, " ") == strings.TrimRight(s2, " ")), nil
				}
			}
		}
	}
	return evalRowBinaryOpWithContext(op, left, right, isPG, arithAbortOff)
}

func evalRowBinaryOp(op TokenType, left, right any) (any, error) {
	return evalRowBinaryOpWithContext(op, left, right, false, false)
}

func evalRowBinaryOpWithContext(op TokenType, left, right any, isPostgres bool, arithAbortOff bool) (any, error) {
	isPG := isPostgres
	if isNullVal(left) || isNullVal(right) {
		switch op {
		case TokenPlus, TokenMinus, TokenAsterisk, TokenSlash, TokenDiv, TokenPercent:
			return nil, nil
		case TokenEq, TokenNeq, TokenLt, TokenLte, TokenGt, TokenGte:
			return nil, nil
		}
	}
	if lSlice, okL := left.([]any); okL {
		if rSlice, okR := right.([]any); okR {
			if len(lSlice) != len(rSlice) {
				if op == TokenEq {
					return false, nil
				}
				if op == TokenNeq {
					return true, nil
				}
				return nil, fmt.Errorf("tuple length mismatch: %d vs %d", len(lSlice), len(rSlice))
			}
			for i := range lSlice {
				res, err := evalRowBinaryOpWithContext(TokenEq, lSlice[i], rSlice[i], isPG, arithAbortOff)
				if err != nil {
					return nil, err
				}
				if res == nil {
					if op == TokenEq {
						return nil, nil // 3VL NULL
					}
				} else if b, ok := res.(bool); ok {
					if !b {
						if op == TokenEq {
							return false, nil
						}
						if op == TokenNeq {
							return true, nil
						}
					}
				}
			}
			if op == TokenEq {
				return true, nil
			}
			if op == TokenNeq {
				return false, nil
			}
		}
	}

	if (isDecimalVal(left) || isDecimalVal(right)) && !isFloatVal(left) && !isFloatVal(right) {
		if d1, ok1 := toDecimalVal(left); ok1 {
			if d2, ok2 := toDecimalVal(right); ok2 {
				switch op {
				case TokenEq:
					return d1.Cmp(d2) == 0, nil
				case TokenNeq:
					return d1.Cmp(d2) != 0, nil
				case TokenLt:
					return d1.Cmp(d2) < 0, nil
				case TokenLte:
					return d1.Cmp(d2) <= 0, nil
				case TokenGt:
					return d1.Cmp(d2) > 0, nil
				case TokenGte:
					return d1.Cmp(d2) >= 0, nil
				case TokenPlus:
					return d1.Add(d2), nil
				case TokenMinus:
					return d1.Sub(d2), nil
				case TokenAsterisk:
					return d1.Mul(d2), nil
				case TokenSlash, TokenDiv:
					if d2.IsZero() {
						if arithAbortOff {
							return nil, nil
						}
						return nil, storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered")
					}
					scale := d1.Scale()
					if d2.Scale() > scale {
						scale = d2.Scale()
					}
					if scale < 4 {
						scale = 4
					}
					return d1.Div(d2, scale)
				}
			}
		}
	}
	switch op {
	case TokenEq:
		if isNullVal(left) || isNullVal(right) {
			return nil, nil
		}
		if storage.IsStrictBoolAny(left) || storage.IsStrictBoolAny(right) {
			if b1, ok1 := storage.ToBoolAny(left); ok1 {
				if b2, ok2 := storage.ToBoolAny(right); ok2 {
					return b1 == b2, nil
				}
			}
		}
		if s1, ok1 := isStringType(left); ok1 {
			if s2, ok2 := isStringType(right); ok2 {
				return strings.EqualFold(s1, s2) || strings.EqualFold(strings.TrimRight(s1, " "), strings.TrimRight(s2, " ")), nil
			}
		}
		n1, isNum1 := toFloat(left)
		n2, isNum2 := toFloat(right)
		if !isNum1 && isNum2 {
			n1, isNum1 = toArithmeticFloat(left)
		} else if isNum1 && !isNum2 {
			n2, isNum2 = toArithmeticFloat(right)
		}
		if isNum1 && isNum2 {
			return n1 == n2, nil
		}
		return strings.EqualFold(fmt.Sprintf("%v", left), fmt.Sprintf("%v", right)), nil

	case TokenNeq:
		if isNullVal(left) || isNullVal(right) {
			return nil, nil
		}
		if storage.IsStrictBoolAny(left) || storage.IsStrictBoolAny(right) {
			if b1, ok1 := storage.ToBoolAny(left); ok1 {
				if b2, ok2 := storage.ToBoolAny(right); ok2 {
					return b1 != b2, nil
				}
			}
		}
		if s1, ok1 := isStringType(left); ok1 {
			if s2, ok2 := isStringType(right); ok2 {
				return !strings.EqualFold(s1, s2), nil
			}
		}
		n1, isNum1 := toFloat(left)
		n2, isNum2 := toFloat(right)
		if !isNum1 && isNum2 {
			n1, isNum1 = toArithmeticFloat(left)
		} else if isNum1 && !isNum2 {
			n2, isNum2 = toArithmeticFloat(right)
		}
		if isNum1 && isNum2 {
			return n1 != n2, nil
		}
		return !strings.EqualFold(fmt.Sprintf("%v", left), fmt.Sprintf("%v", right)), nil

	case TokenLt:
		if isNullVal(left) || isNullVal(right) {
			return nil, nil
		}
		if s1, ok1 := isStringType(left); ok1 {
			if s2, ok2 := isStringType(right); ok2 {
				return strings.ToLower(strings.TrimRight(s1, " ")) < strings.ToLower(strings.TrimRight(s2, " ")), nil
			}
		}
		n1, isNum1 := toFloat(left)
		n2, isNum2 := toFloat(right)
		if !isNum1 && isNum2 {
			n1, isNum1 = toArithmeticFloat(left)
		} else if isNum1 && !isNum2 {
			n2, isNum2 = toArithmeticFloat(right)
		}
		if isNum1 && isNum2 {
			return n1 < n2, nil
		}
		return strings.ToLower(fmt.Sprintf("%v", left)) < strings.ToLower(fmt.Sprintf("%v", right)), nil

	case TokenLte:
		if isNullVal(left) || isNullVal(right) {
			return nil, nil
		}
		if s1, ok1 := isStringType(left); ok1 {
			if s2, ok2 := isStringType(right); ok2 {
				return strings.ToLower(strings.TrimRight(s1, " ")) <= strings.ToLower(strings.TrimRight(s2, " ")), nil
			}
		}
		n1, isNum1 := toFloat(left)
		n2, isNum2 := toFloat(right)
		if !isNum1 && isNum2 {
			n1, isNum1 = toArithmeticFloat(left)
		} else if isNum1 && !isNum2 {
			n2, isNum2 = toArithmeticFloat(right)
		}
		if isNum1 && isNum2 {
			return n1 <= n2, nil
		}
		return strings.ToLower(fmt.Sprintf("%v", left)) <= strings.ToLower(fmt.Sprintf("%v", right)), nil

	case TokenGt:
		if isNullVal(left) || isNullVal(right) {
			return nil, nil
		}
		if s1, ok1 := isStringType(left); ok1 {
			if s2, ok2 := isStringType(right); ok2 {
				return strings.ToLower(strings.TrimRight(s1, " ")) > strings.ToLower(strings.TrimRight(s2, " ")), nil
			}
		}
		n1, isNum1 := toFloat(left)
		n2, isNum2 := toFloat(right)
		if !isNum1 && isNum2 {
			n1, isNum1 = toArithmeticFloat(left)
		} else if isNum1 && !isNum2 {
			n2, isNum2 = toArithmeticFloat(right)
		}
		if isNum1 && isNum2 {
			return n1 > n2, nil
		}
		return strings.ToLower(fmt.Sprintf("%v", left)) > strings.ToLower(fmt.Sprintf("%v", right)), nil

	case TokenGte:
		if isNullVal(left) || isNullVal(right) {
			return nil, nil
		}
		if s1, ok1 := isStringType(left); ok1 {
			if s2, ok2 := isStringType(right); ok2 {
				return strings.ToLower(strings.TrimRight(s1, " ")) >= strings.ToLower(strings.TrimRight(s2, " ")), nil
			}
		}
		n1, isNum1 := toFloat(left)
		n2, isNum2 := toFloat(right)
		if !isNum1 && isNum2 {
			n1, isNum1 = toArithmeticFloat(left)
		} else if isNum1 && !isNum2 {
			n2, isNum2 = toArithmeticFloat(right)
		}
		if isNum1 && isNum2 {
			return n1 >= n2, nil
		}
		return strings.ToLower(fmt.Sprintf("%v", left)) >= strings.ToLower(fmt.Sprintf("%v", right)), nil

	case TokenPlus:
		if left == nil || right == nil {
			return nil, nil
		}
		if res, ok := ApplyIntervalArithmetic(left, right, TokenPlus); ok {
			return res, nil
		}
		if res, ok := addDaysIfDate(left, right, 1); ok {
			return res, nil
		}
		if res, ok := addDaysIfDate(right, left, 1); ok {
			return res, nil
		}
		if isPG {
			_, isStr1 := isStringType(left)
			_, isStr2 := isStringType(right)
			if isStr1 != isStr2 {
				return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "operator does not exist: %v + %v (use || for string concatenation)", typeOfVal(left), typeOfVal(right))
			}
		}
		if i1, isInt1 := isInteger(left); isInt1 {
			if i2, isInt2 := isInteger(right); isInt2 {
				if isInt32Val(left) && isInt32Val(right) {
					res := i1 + i2
					if res < math.MinInt32 || res > math.MaxInt32 {
						if arithAbortOff {
							return nil, nil
						}
						if isPG {
							return nil, fmt.Errorf("ERROR 22003: integer out of range")
						}
						return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "Msg 8115, Level 16, State 2: Arithmetic overflow error converting expression to data type int.")
					}
					return storage.Value{Type: storage.TypeInt, IVal: res, Precision: 4}, nil
				}
				if (i2 > 0 && i1 > math.MaxInt64-i2) || (i2 < 0 && i1 < math.MinInt64-i2) {
					if arithAbortOff {
						return nil, nil
					}
					return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range")
				}
				return i1 + i2, nil
			}
		}
		n1, isNum1 := toFloat(left)
		n2, isNum2 := toFloat(right)
		if isNum1 && isNum2 {
			sum := n1 + n2
			if sum == math.Trunc(sum) && sum >= float64(math.MinInt64) && sum < float64(math.MaxInt64) {
				return int64(sum), nil
			}
			return sum, nil
		}
		return fmt.Sprintf("%v%v", left, right), nil

	case TokenMinus:
		if left == nil || right == nil {
			return nil, nil
		}
		if res, ok := ApplyIntervalArithmetic(left, right, TokenMinus); ok {
			return res, nil
		}
		if res, ok := diffDaysIfDates(left, right); ok {
			return res, nil
		}
		if res, ok := addDaysIfDate(left, right, -1); ok {
			return res, nil
		}
		if i1, isInt1 := isInteger(left); isInt1 {
			if i2, isInt2 := isInteger(right); isInt2 {
				if isInt32Val(left) && isInt32Val(right) {
					res := i1 - i2
					if res < math.MinInt32 || res > math.MaxInt32 {
						if arithAbortOff {
							return nil, nil
						}
						if isPG {
							return nil, fmt.Errorf("ERROR 22003: integer out of range")
						}
						return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "Msg 8115, Level 16, State 2: Arithmetic overflow error converting expression to data type int.")
					}
					return storage.Value{Type: storage.TypeInt, IVal: res, Precision: 4}, nil
				}
				if (i2 < 0 && i1 > math.MaxInt64+i2) || (i2 > 0 && i1 < math.MinInt64+i2) {
					if arithAbortOff {
						return nil, nil
					}
					return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range")
				}
				return i1 - i2, nil
			}
		}
		n1, isNum1 := toArithmeticFloat(left)
		n2, isNum2 := toArithmeticFloat(right)
		if isNum1 && isNum2 {
			diff := n1 - n2
			if diff == math.Trunc(diff) && diff >= float64(math.MinInt64) && diff < float64(math.MaxInt64) {
				return int64(diff), nil
			}
			return diff, nil
		}

		// PostgreSQL jsonb - text / jsonb - int operator: delete key from json object or array
		leftStr := fmt.Sprintf("%v", left)
		if v, ok := left.(storage.Value); ok {
			leftStr = v.String()
		}
		if storage.IsValidJSON(leftStr) {
			rightVal := right
			if v, ok := right.(storage.Value); ok {
				if v.Type == storage.TypeVarChar {
					rightVal = v.SVal
				} else if v.Type == storage.TypeInt {
					rightVal = v.IVal
				}
			}
			res, err := storage.DeleteJSONKey(leftStr, rightVal)
			if err == nil {
				return res, nil
			}
		}

		return nil, fmt.Errorf("conversion failed when converting varchar value to numeric: invalid input syntax")

	case TokenAsterisk:
		if left == nil || right == nil {
			return nil, nil
		}
		if i1, isInt1 := isInteger(left); isInt1 {
			if i2, isInt2 := isInteger(right); isInt2 {
				if isInt32Val(left) && isInt32Val(right) {
					res := i1 * i2
					if i1 != 0 && res/i1 != i2 || res < math.MinInt32 || res > math.MaxInt32 {
						if arithAbortOff {
							return nil, nil
						}
						if isPG {
							return nil, fmt.Errorf("ERROR 22003: integer out of range")
						}
						return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "Msg 8115, Level 16, State 2: Arithmetic overflow error converting expression to data type int.")
					}
					return storage.Value{Type: storage.TypeInt, IVal: res, Precision: 4}, nil
				}
				if i1 != 0 && i2 != 0 {
					if (i1 == -1 && i2 == math.MinInt64) || (i2 == -1 && i1 == math.MinInt64) {
						if arithAbortOff {
							return nil, nil
						}
						return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range")
					}
					res := i1 * i2
					if res/i2 != i1 {
						if arithAbortOff {
							return nil, nil
						}
						return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range")
					}
					return res, nil
				}
				return int64(0), nil
			}
		}
		n1, isNum1 := toArithmeticFloat(left)
		n2, isNum2 := toArithmeticFloat(right)
		if isNum1 && isNum2 {
			prod := n1 * n2
			if prod == math.Trunc(prod) && prod >= float64(math.MinInt64) && prod < float64(math.MaxInt64) {
				return int64(prod), nil
			}
			return prod, nil
		}
		return nil, fmt.Errorf("conversion failed when converting varchar value to numeric: invalid input syntax")

	case TokenSlash:
		if left == nil || right == nil {
			return nil, nil
		}
		if i1, isInt1 := isInteger(left); isInt1 {
			if i2, isInt2 := isInteger(right); isInt2 {
				if i2 == 0 {
					if arithAbortOff {
						return nil, nil
					}
					return nil, storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered")
				}
				if i1 == math.MinInt64 && i2 == -1 {
					if arithAbortOff {
						return nil, nil
					}
					return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range")
				}
				return i1 / i2, nil
			}
		}
		n1, isNum1 := toArithmeticFloat(left)
		n2, isNum2 := toArithmeticFloat(right)
		if isNum1 && isNum2 {
			if n2 == 0 {
				if arithAbortOff {
					return nil, nil
				}
				return nil, storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered")
			}
			div := n1 / n2
			if div == math.Trunc(div) && div >= float64(math.MinInt64) && div < float64(math.MaxInt64) {
				return int64(div), nil
			}
			return div, nil
		}
		return nil, fmt.Errorf("conversion failed when converting varchar value to numeric: invalid input syntax")

	case TokenDiv:
		if left == nil || right == nil {
			return nil, nil
		}
		if i1, isInt1 := isInteger(left); isInt1 {
			if i2, isInt2 := isInteger(right); isInt2 {
				if i2 == 0 {
					if arithAbortOff {
						return nil, nil
					}
					return nil, storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered")
				}
				if i1 == math.MinInt64 && i2 == -1 {
					if arithAbortOff {
						return nil, nil
					}
					return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error encountered")
				}
				return i1 / i2, nil
			}
		}
		n1, isNum1 := toArithmeticFloat(left)
		n2, isNum2 := toArithmeticFloat(right)
		if isNum1 && isNum2 {
			i2 := int64(n2)
			if i2 == 0 {
				if arithAbortOff {
					return nil, nil
				}
				return nil, storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered")
			}
			if int64(n1) == math.MinInt64 && i2 == -1 {
				if arithAbortOff {
					return nil, nil
				}
				return nil, storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error encountered")
			}
			return int64(n1) / i2, nil
		}
		return nil, fmt.Errorf("conversion failed when converting varchar value to numeric: invalid input syntax")

	case TokenPercent:
		if left == nil || right == nil {
			return nil, nil
		}
		if i1, isInt1 := isInteger(left); isInt1 {
			if i2, isInt2 := isInteger(right); isInt2 {
				if i2 == 0 {
					if arithAbortOff {
						return nil, nil
					}
					return nil, ErrDivisionByZero
				}
				if i1 == math.MinInt64 && i2 == -1 {
					return int64(0), nil
				}
				return i1 % i2, nil
			}
		}
		n1, isNum1 := toArithmeticFloat(left)
		n2, isNum2 := toArithmeticFloat(right)
		if isNum1 && isNum2 {
			i1 := int64(n1)
			i2 := int64(n2)
			if i2 == 0 {
				if arithAbortOff {
					return nil, nil
				}
				return nil, ErrDivisionByZero
			}
			if i1 == math.MinInt64 && i2 == -1 {
				return int64(0), nil
			}
			return i1 % i2, nil
		}
		return nil, fmt.Errorf("conversion failed when converting varchar value to numeric: invalid input syntax")

	case TokenOverlap:
		val, _ := EvalArrayOverlapOp(left, right)
		return val, nil

	case TokenJSONExtract, TokenJSONExtractText, TokenJSONPath, TokenJSONPathText,
		TokenJSONContains, TokenJSONContained,
		TokenJSONKeyExists, TokenJSONKeyExistsAny, TokenJSONKeyExistsAll:
		val, _ := EvalJSONBinaryOp(op, left, right)
		return val, nil

	case TokenConcat:
		if isNullVal(left) || isNullVal(right) {
			return nil, nil
		}
		s1 := fmt.Sprintf("%v", left)
		s2 := fmt.Sprintf("%v", right)
		if (sqlutil.IsTSVectorString(s1) && (strings.TrimSpace(s2) == "" || sqlutil.IsTSVectorString(s2))) ||
			((strings.TrimSpace(s1) == "" || sqlutil.IsTSVectorString(s1)) && sqlutil.IsTSVectorString(s2)) {
			return sqlutil.ConcatTSVector(s1, s2), nil
		}
		if ((strings.HasPrefix(s1, "{") && strings.HasSuffix(s1, "}")) || (strings.HasPrefix(s1, "[") && strings.HasSuffix(s1, "]"))) &&
			((strings.HasPrefix(s2, "{") && strings.HasSuffix(s2, "}")) || (strings.HasPrefix(s2, "[") && strings.HasSuffix(s2, "]"))) {
			if merged, err := storage.ConcatJSON(s1, s2); err == nil {
				return merged, nil
			}
		}
		return fmt.Sprintf("%v%v", left, right), nil

	case TokenBitwiseOr, TokenBitwiseAnd, TokenBitwiseXor, TokenPgXor:
		if isNullVal(left) || isNullVal(right) {
			return nil, nil
		}
		if op == TokenBitwiseXor && isPG {
			lf, okL := toFloat(left)
			rf, okR := toFloat(right)
			if okL && okR {
				return math.Pow(lf, rf), nil
			}
			return nil, fmt.Errorf("exponentiation operands must be numeric")
		}
		i1, ok1 := isInteger(left)
		i2, ok2 := isInteger(right)
		if ok1 && ok2 {
			switch op {
			case TokenBitwiseOr:
				return i1 | i2, nil
			case TokenBitwiseAnd:
				return i1 & i2, nil
			case TokenBitwiseXor, TokenPgXor:
				return i1 ^ i2, nil
			}
		}
		return nil, fmt.Errorf("bitwise operands must be integers")

	case TokenTSMatch:
		if isNullVal(left) || isNullVal(right) {
			return nil, nil
		}
		s1 := jsonArgToString(left)
		s2 := jsonArgToString(right)
		return sqlutil.TSMatch(s1, s2), nil

	case TokenBitwiseNot, TokenRegexMatch, TokenRegexMatchCI, TokenNotRegexMatch, TokenNotRegexMatchCI:
		res, _ := EvalPOSIXRegexOp(op, left, right)
		if err, isErr := res.(error); isErr {
			return nil, err
		}
		return res, nil
	}

	return nil, fmt.Errorf("unsupported binary operator %v", op)
}

func asDateTimeVal(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case storage.Value:
		if !x.IsNull && (x.Type == storage.TypeDate || x.Type == storage.TypeDateTime) {
			return x.TVal, true
		}
	}
	return time.Time{}, false
}

func addDaysIfDate(dateVal, intVal any, sign int) (any, bool) {
	t, ok := asDateTimeVal(dateVal)
	if !ok {
		return nil, false
	}
	days, okInt := isInteger(intVal)
	if !okInt {
		return nil, false
	}
	return t.AddDate(0, 0, sign*int(days)), true
}

func diffDaysIfDates(a, b any) (any, bool) {
	t1, ok1 := asDateTimeVal(a)
	t2, ok2 := asDateTimeVal(b)
	if !ok1 || !ok2 {
		return nil, false
	}
	d1 := time.Date(t1.Year(), t1.Month(), t1.Day(), 0, 0, 0, 0, time.UTC)
	d2 := time.Date(t2.Year(), t2.Month(), t2.Day(), 0, 0, 0, 0, time.UTC)
	return int64(d1.Sub(d2) / (24 * time.Hour)), true
}

// IsAggregateFunctionName reports whether a function name is an aggregate function.
func IsAggregateFunctionName(name string) bool {
	uName := strings.ToUpper(strings.TrimSpace(name))
	return uName == "COUNT" || uName == "COUNT_BIG" || uName == "SUM" || uName == "TOTAL" || uName == "AVG" || uName == "MIN" || uName == "MAX" ||
		uName == "STRING_AGG" || uName == "GROUP_CONCAT" ||
		uName == "STDEV" || uName == "STDEVP" || uName == "STDDEV" || uName == "STDDEV_POP" || uName == "STDDEV_SAMP" ||
		uName == "VAR" || uName == "VARP" || uName == "VAR_POP" || uName == "VAR_SAMP" || uName == "VARIANCE" ||
		uName == "CHECKSUM_AGG" || uName == "BOOL_AND" || uName == "BOOL_OR" || uName == "EVERY" ||
		uName == "ARRAY_AGG" || uName == "JSON_AGG" || uName == "JSONB_AGG" || uName == "JSON_ARRAYAGG" || uName == "JSON_OBJECTAGG" || uName == "GROUPING" || uName == "MEDIAN" || uName == "APPROX_PERCENTILE"
}

// CheckTsqlNumericCoercion validates implicit string-to-int coercion in T-SQL COALESCE/CASE expressions,
// matching SQL Server 2022 behavior: Msg 8152 (truncation) for strings > 8000 bytes and Msg 245 otherwise.
func CheckTsqlNumericCoercion(val any) error {
	var s string
	if sv, ok := val.(storage.Value); ok && sv.Type == storage.TypeVarChar {
		s = sv.SVal
	} else if str, ok := val.(string); ok {
		s = str
	} else {
		return nil
	}
	if _, pErr := strconv.ParseFloat(strings.TrimSpace(s), 64); pErr != nil {
		if len(s) > 8000 {
			return fmt.Errorf("Msg 8152, Level 16, State 14: String or binary data would be truncated.") //nolint:staticcheck // SQL Server Msg format
		}
		preview := s
		if len(preview) > 256 {
			preview = preview[:256] + "..."
		}
		return fmt.Errorf("Msg 245, Level 16, State 1: Conversion failed when converting the varchar value %q to data type int", preview) //nolint:staticcheck // SQL Server Msg format
	}
	return nil
}

// ValidateCoalesceLiteralTypes rejects COALESCE calls mixing non-numeric string literals with numeric literals,
// matching PostgreSQL (22P02) and SQL Server (Msg 245) type resolution rules.
func ValidateCoalesceLiteralTypes(args []Expr) error {
	var nonNumStr string
	hasNonNumStr := false
	hasNumeric := false
	for _, a := range args {
		lit, ok := a.(*LiteralExpr)
		if !ok || lit.Val.IsNull {
			continue
		}
		switch lit.Val.Type {
		case storage.TypeInt, storage.TypeFloat, storage.TypeReal, storage.TypeDecimal:
			hasNumeric = true
		case storage.TypeVarChar:
			s := strings.TrimSpace(lit.Val.SVal)
			if _, err := strconv.ParseFloat(s, 64); err != nil {
				if !hasNonNumStr {
					nonNumStr = lit.Val.SVal
					hasNonNumStr = true
				}
			}
		}
	}
	if hasNonNumStr && hasNumeric {
		return fmt.Errorf("invalid input syntax for type integer: %q", nonNumStr)
	}
	return nil
}

func evalRowFunction(fn *FunctionCallExpr, name string, args []Expr, row map[string]any, execSubquery SubqueryExecutor) (any, error) {
	uName := strings.ToUpper(strings.TrimSpace(name))
	if err := ValidateBuiltinArity(uName, len(args)); err != nil {
		return nil, err
	}
	isAggFn := IsAggregateFunctionName(uName)
	isWindowFn := fn != nil && fn.HasOver
	if row != nil {
		var argStrs []string
		for _, a := range args {
			if a != nil {
				argStrs = append(argStrs, a.String())
			}
		}
		rawArgs := strings.Join(argStrs, ", ")
		var candidates []string
		if fn != nil {
			candidates = append(candidates, fn.String())
		}
		if fn != nil && fn.Filter != nil {
			// fn.String() already includes FILTER
		} else {
			if fn != nil && fn.Distinct {
				candidates = append(candidates, fmt.Sprintf("%s(DISTINCT %s)", uName, rawArgs))
			}
			if isWindowFn {
				candidates = append(candidates,
					fn.String(),
					fmt.Sprintf("%s(%s) OVER (%s)", uName, rawArgs, fn.OverClause),
				)
			}
			candidates = append(candidates,
				fmt.Sprintf("%s(%s)", uName, rawArgs),
				fmt.Sprintf("%s(DISTINCT %s)", uName, rawArgs),
				fmt.Sprintf("%s(ALL %s)", uName, rawArgs),
			)
		}
		for _, cand := range candidates {
			if v, ok := row[cand]; ok && (v != nil || isAggFn || isWindowFn) {
				return v, nil
			}
			for k, v := range row {
				if strings.EqualFold(k, cand) && (v != nil || isAggFn || isWindowFn) {
					return v, nil
				}
			}
		}
	}

	if isAggFn {
		if fn != nil && fn.HasOver {
			// Window aggregate must NOT fall back to single-row scalar evaluation
			return nil, nil
		}
		if uName == "COUNT" {
			if len(args) == 0 {
				return int64(1), nil
			}
			if colRef, ok := args[0].(*ColumnRefExpr); ok && colRef.Name == "*" {
				return int64(1), nil
			}
			v, err := EvalRowExpr(args[0], row, execSubquery)
			if err != nil {
				return nil, err
			}
			if v == nil || isNullVal(v) {
				return int64(0), nil
			}
			return int64(1), nil
		}
		if len(args) > 0 {
			v, err := EvalRowExpr(args[0], row, execSubquery)
			if err != nil {
				return nil, err
			}
			if v == nil || isNullVal(v) {
				return nil, nil
			}
			return v, nil
		}
		return nil, nil
	}

	if uName == "SCOPE_IDENTITY" {
		if row != nil {
			if v, ok := row["scope_identity"]; ok && v != nil {
				if id, okInt := v.(int64); okInt && id > 0 {
					return id, nil
				}
				if id, okInt := v.(int); okInt && id > 0 {
					return int64(id), nil
				}
			}
		}
		return nil, nil
	}

	if uName == "AT_TIME_ZONE" || uName == "AT TIME ZONE" {
		if len(args) != 2 {
			return nil, fmt.Errorf("AT TIME ZONE requires 2 arguments")
		}
		v, err := EvalRowExpr(args[0], row, execSubquery)
		if err != nil || v == nil || isNullVal(v) {
			return v, err
		}
		zoneVal, err := EvalRowExpr(args[1], row, execSubquery)
		if err != nil || zoneVal == nil || isNullVal(zoneVal) {
			return v, err
		}
		zoneStr := fmt.Sprintf("%v", zoneVal)
		return evalAtTimeZone(v, zoneStr)
	}

	if uName == "PG_GET_EXPR" || uName == "PG_CATALOG.PG_GET_EXPR" {
		if len(args) < 2 {
			return nil, fmt.Errorf("pg_get_expr requires at least 2 arguments")
		}
		v, err := EvalRowExpr(args[0], row, execSubquery)
		if err != nil || v == nil || isNullVal(v) {
			return nil, err
		}
		return fmt.Sprintf("%v", v), nil
	}

	if uName == "ISNULL" {
		if len(args) < 2 {
			return nil, fmt.Errorf("ISNULL requires 2 arguments")
		}
		v0, err := EvalRowExpr(args[0], row, execSubquery)
		if err != nil {
			return nil, err
		}
		if v0 != nil && !isNullVal(v0) {
			return v0, nil
		}
		v1, err := EvalRowExpr(args[1], row, execSubquery)
		if err != nil {
			return nil, err
		}
		if v1 == nil || isNullVal(v1) {
			return nil, nil
		}
		// In T-SQL, ISNULL binds to data type and length of check_expression!
		if castExpr, ok := args[0].(*CastExpr); ok {
			if castExpr.TargetType == storage.TypeFloat || castExpr.TargetType == storage.TypeReal {
				if d, okD := v1.(storage.Decimal); okD {
					v1 = d.Float64()
				}
			} else if castExpr.Precision > 0 {
				if s, isStr := v1.(string); isStr {
					runes := []rune(s)
					if len(runes) > castExpr.Precision {
						v1 = string(runes[:castExpr.Precision])
					}
				}
			}
		} else if colRef, ok := args[0].(*ColumnRefExpr); ok && row != nil {
			if colTypes, okT := row["__col_types"].(map[string]storage.DataType); okT {
				targetType := colTypes[colRef.Name]
				if targetType == 0 {
					targetType = colTypes[strings.ToLower(colRef.Name)]
				}
				if targetType == storage.TypeFloat || targetType == storage.TypeReal {
					if d, okD := v1.(storage.Decimal); okD {
						v1 = d.Float64()
					}
				} else if targetType == storage.TypeInt {
					if d, okD := v1.(storage.Decimal); okD {
						v1 = d.Int64()
					}
				}
			}
		}
		return v1, nil
	}

	if uName == "COALESCE" {
		if err := ValidateCoalesceLiteralTypes(args); err != nil {
			return nil, err
		}
		hasNumericFallback := false
		for _, a := range args {
			if lit, ok := a.(*LiteralExpr); ok && !lit.Val.IsNull && (lit.Val.Type == storage.TypeInt || lit.Val.Type == storage.TypeFloat || lit.Val.Type == storage.TypeDecimal) {
				hasNumericFallback = true
				break
			}
			if un, ok := a.(*UnaryExpr); ok && (un.Op == TokenMinus || un.Op == TokenPlus) {
				if lit, ok := un.Expr.(*LiteralExpr); ok && !lit.Val.IsNull && (lit.Val.Type == storage.TypeInt || lit.Val.Type == storage.TypeFloat || lit.Val.Type == storage.TypeDecimal) {
					hasNumericFallback = true
					break
				}
			}
		}
		for _, a := range args {
			v, err := EvalRowExpr(a, row, execSubquery)
			if err != nil {
				return nil, err
			}
			if v != nil && !isNullVal(v) {
				if hasNumericFallback && !isPostgresCompat(row) {
					if err := CheckTsqlNumericCoercion(v); err != nil {
						return nil, err
					}
				}
				return v, nil
			}
		}
		return nil, nil
	}

	if uName == "IIF" {
		if _, isLit := args[0].(*LiteralExpr); isLit {
			if lit, ok := args[0].(*LiteralExpr); ok && lit.Val.IsNull {
				return nil, fmt.Errorf("An expression of non-boolean type specified in a context where a condition is expected, near ','.")
			}
		}
		condVal, condErr := EvalBoolExprWithErr(args[0], row, execSubquery)
		if condErr != nil {
			return nil, condErr
		}
		if condVal {
			return EvalRowExpr(args[1], row, execSubquery)
		}
		return EvalRowExpr(args[2], row, execSubquery)
	}

	if (uName == "DB_NAME" || uName == "CURRENT_DATABASE") && len(args) == 0 && row != nil {
		for _, k := range []string{"db_name", "current_database", "database_name", "database"} {
			if v, ok := row[k]; ok && v != nil {
				if s, ok := v.(string); ok && s != "" {
					return s, nil
				}
			}
		}
	}

	stArgs := make([]storage.Value, len(args))
	for i, a := range args {
		v, err := EvalRowExpr(a, row, execSubquery)
		if err != nil {
			return nil, err
		}
		if v == nil && a != nil {
			if colRef, ok := a.(*ColumnRefExpr); ok {
				inRow := false
				if row != nil {
					col := cleanSchemaPrefix(colRef.Name)
					if _, ok := row[colRef.Name]; ok {
						inRow = true
					} else if _, ok := row[col]; ok {
						inRow = true
					} else {
						for k := range row {
							if strings.EqualFold(k, colRef.Name) || strings.EqualFold(k, col) {
								inRow = true
								break
							}
						}
					}
				}
				if !inRow {
					v = colRef.Name
				}
			}
		}
		stArgs[i] = anyToStorageVal(v)
		if (uName == "JSON_BUILD_OBJECT" || uName == "JSONB_BUILD_OBJECT" || uName == "JSON_OBJECT" || uName == "JSON_ARRAY" || uName == "JSON_BUILD_ARRAY" || uName == "JSONB_BUILD_ARRAY") &&
			stArgs[i].Type == storage.TypeVarChar && !stArgs[i].IsNull &&
			isJSONProducingExpr(args[i]) && json.Valid([]byte(stArgs[i].SVal)) {
			stArgs[i].Type = storage.TypeJSON
		}
	}

	if !IsBuiltinFunction(name) && !isAggFn && uName != "ISNULL" && uName != "COALESCE" && uName != "NULLIF" {
		return nil, fmt.Errorf("unknown scalar function %s", name)
	}

	if uName == "MAKE_INTERVAL" {
		slotFloat := func(idx int) float64 {
			if idx >= len(stArgs) || stArgs[idx].IsNull {
				return 0
			}
			switch stArgs[idx].Type {
			case storage.TypeInt:
				return float64(stArgs[idx].IVal)
			case storage.TypeFloat, storage.TypeReal:
				return stArgs[idx].FVal
			default:
				f, _ := strconv.ParseFloat(valToString(stArgs[idx]), 64)
				return f
			}
		}
		years := int(slotFloat(0))
		months := int(slotFloat(1))
		weeks := int(slotFloat(2))
		days := int(slotFloat(3))
		hours := slotFloat(4)
		mins := slotFloat(5)
		secs := slotFloat(6)
		iv := IntervalValue{
			Months: years*12 + months,
			Days:   weeks*7 + days,
			Duration: time.Duration(hours*float64(time.Hour)) +
				time.Duration(mins*float64(time.Minute)) +
				time.Duration(secs*float64(time.Second)),
		}
		iv.Raw = fmt.Sprintf("%d mons %d days %s", iv.Months, iv.Days, iv.Duration)
		return iv, nil
	}

	var sessID string
	if row != nil {
		if sid, ok := row["__session_id__"].(string); ok {
			sessID = sid
		}
	}
	res, err := EvalBuiltinWithSession(name, stArgs, sessID)
	if err != nil {
		return nil, err
	}
	if res.IsNull {
		return nil, nil
	}
	switch res.Type {
	case storage.TypeInt:
		return res.IVal, nil
	case storage.TypeFloat:
		return res.FVal, nil
	case storage.TypeBool:
		return res.BVal, nil
	case storage.TypeDateTime:
		return res.TVal, nil
	case storage.TypeBinary:
		return res, nil
	default:
		return res.SVal, nil
	}
}

func storageValToAny(res storage.Value) any {
	if res.IsNull {
		return nil
	}
	switch res.Type {
	case storage.TypeInt:
		return res.IVal
	case storage.TypeFloat, storage.TypeReal:
		return res.FVal
	case storage.TypeBool:
		return res.BVal
	case storage.TypeDateTime, storage.TypeDate, storage.TypeTime:
		return res.TVal
	case storage.TypeBinary:
		return res
	case storage.TypeDecimal:
		return res
	default:
		return res.SVal
	}
}

func anyToStorageVal(v any) storage.Value {
	if v == nil {
		return storage.NullValue(storage.TypeUnknown)
	}
	switch val := v.(type) {
	case storage.Value:
		return val
	case storage.Decimal:
		return storage.DecimalValueFromDecimal(val)
	case int64:
		return storage.IntValue(val)
	case int:
		return storage.IntValue(int64(val))
	case float64:
		return storage.FloatValue(val)
	case float32:
		return storage.FloatValue(float64(val))
	case bool:
		return storage.BoolValue(val)
	case string:
		return storage.StringValue(val)
	case time.Time:
		return storage.DateTimeValue(val)
	default:
		return storage.StringValue(fmt.Sprintf("%v", val))
	}
}

// IsInt32Val reports whether v represents a 32-bit (or narrower) integer value.
func IsInt32Val(v any) bool {
	if v == nil {
		return false
	}
	switch val := v.(type) {
	case int32, int16, int8, uint16, uint8:
		return true
	case int:
		return val >= math.MinInt32 && val <= math.MaxInt32
	case int64:
		return val >= math.MinInt32 && val <= math.MaxInt32
	case storage.Value:
		if val.Type == storage.TypeInt {
			if val.Precision == 8 {
				return false
			}
			return val.Precision == 4 || (val.Precision == 0 && val.IVal >= math.MinInt32 && val.IVal <= math.MaxInt32)
		}
		return false
	default:
		return false
	}
}

func isInt32Val(v any) bool {
	return IsInt32Val(v)
}

func isInteger(v any) (int64, bool) {
	if v == nil {
		return 0, false
	}
	switch val := v.(type) {
	case int:
		return int64(val), true
	case int64:
		return val, true
	case int32:
		return int64(val), true
	case int16:
		return int64(val), true
	case int8:
		return int64(val), true
	case uint:
		return int64(val), true
	case uint64:
		return int64(val), true
	case uint32:
		return int64(val), true
	case uint16:
		return int64(val), true
	case uint8:
		return int64(val), true
	case storage.Value:
		if val.Type == storage.TypeInt {
			return val.IVal, true
		}
	case string:
		if iv, err := strconv.ParseInt(strings.TrimSpace(val), 0, 64); err == nil {
			return iv, true
		}
	}
	return 0, false
}

func toArithmeticFloat(v any) (float64, bool) {
	if f, ok := toFloat(v); ok {
		return f, true
	}
	if s, ok := v.(string); ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

func isFloatVal(v any) bool {
	if v == nil {
		return false
	}
	switch val := v.(type) {
	case float64, float32:
		return true
	case storage.Value:
		return val.Type == storage.TypeFloat || val.Type == storage.TypeReal
	}
	return false
}

func isDecimalVal(v any) bool {
	if v == nil {
		return false
	}
	switch val := v.(type) {
	case storage.Decimal:
		return true
	case storage.Value:
		return val.Type == storage.TypeDecimal
	}
	return false
}

func toDecimalVal(v any) (storage.Decimal, bool) {
	if v == nil {
		return storage.Decimal{}, false
	}
	switch val := v.(type) {
	case storage.Decimal:
		return val, true
	case storage.Value:
		if val.Type == storage.TypeDecimal {
			return val.Decimal(), true
		}
		if val.Type == storage.TypeInt {
			return storage.NewDecimalFromInt(val.IVal, 0), true
		}
	case int64:
		return storage.NewDecimalFromInt(val, 0), true
	case int:
		return storage.NewDecimalFromInt(int64(val), 0), true
	}
	return storage.Decimal{}, false
}

func toFloat(v any) (float64, bool) {
	if v == nil {
		return 0, false
	}
	switch val := v.(type) {
	case bool:
		if val {
			return 1.0, true
		}
		return 0.0, true
	case storage.Value:
		if val.Type == storage.TypeBool {
			if val.BVal {
				return 1.0, true
			}
			return 0.0, true
		} else if val.Type == storage.TypeInt {
			return float64(val.IVal), true
		} else if val.Type == storage.TypeFloat || val.Type == storage.TypeReal {
			return val.FVal, true
		} else if val.Type == storage.TypeDecimal {
			return val.Decimal().Float64(), true
		}
	case storage.Decimal:
		return val.Float64(), true
	case int64:
		return float64(val), true
	case int:
		return float64(val), true
	case float64:
		return val, true
	case float32:
		return float64(val), true
	}
	return 0, false
}

// IsTruthyValue determines if an arbitrary value is truthy in SQL boolean context.
func IsTruthyValue(v any) bool {
	return isTruthyValue(v)
}

func isTruthyValue(v any) bool {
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
		default:
			return len(val.SVal) > 0 && !strings.EqualFold(val.SVal, "false") && val.SVal != "0"
		}
	default:
		return false
	}
}

// EvalRegNamespaceCast converts between PostgreSQL schema names and OIDs for ::regnamespace casts.
func EvalRegNamespaceCast(stVal storage.Value) storage.Value {
	if stVal.IsNull {
		return storage.NullValue(storage.TypeVarChar)
	}
	if stVal.Type == storage.TypeInt {
		switch stVal.IVal {
		case 2200:
			return storage.StringValue("public")
		case 2201:
			return storage.StringValue("dbo")
		case 11:
			return storage.StringValue("pg_catalog")
		case 13000:
			return storage.StringValue("information_schema")
		default:
			return storage.StringValue(fmt.Sprintf("%d", stVal.IVal))
		}
	}
	switch strings.ToLower(strings.TrimSpace(valToString(stVal))) {
	case "public":
		return storage.IntValue(2200)
	case "dbo":
		return storage.IntValue(2201)
	case "pg_catalog":
		return storage.IntValue(11)
	case "information_schema":
		return storage.IntValue(13000)
	default:
		return storage.IntValue(0)
	}
}

// EvalRegTypeCast maps PostgreSQL type OIDs to canonical SQL type names for ::regtype casts.
func EvalRegTypeCast(stVal storage.Value) storage.Value {
	if stVal.IsNull {
		return storage.NullValue(storage.TypeVarChar)
	}
	oid := stVal.IVal
	if stVal.Type != storage.TypeInt {
		if parsed, perr := strconv.ParseInt(strings.TrimSpace(valToString(stVal)), 10, 64); perr == nil {
			oid = parsed
		} else {
			return storage.StringValue(valToString(stVal))
		}
	}
	switch oid {
	case 16:
		return storage.StringValue("boolean")
	case 17:
		return storage.StringValue("bytea")
	case 20:
		return storage.StringValue("bigint")
	case 21:
		return storage.StringValue("smallint")
	case 23:
		return storage.StringValue("integer")
	case 25:
		return storage.StringValue("text")
	case 114:
		return storage.StringValue("json")
	case 700:
		return storage.StringValue("real")
	case 701:
		return storage.StringValue("double precision")
	case 1042:
		return storage.StringValue("character")
	case 1043:
		return storage.StringValue("character varying")
	case 1082:
		return storage.StringValue("date")
	case 1083:
		return storage.StringValue("time without time zone")
	case 1114:
		return storage.StringValue("timestamp without time zone")
	case 1184:
		return storage.StringValue("timestamp with time zone")
	case 1700:
		return storage.StringValue("numeric")
	case 2950:
		return storage.StringValue("uuid")
	case 3802:
		return storage.StringValue("jsonb")
	default:
		return storage.StringValue(fmt.Sprintf("%d", oid))
	}
}

// EvalCastData is the single source of truth for evaluating CAST / TRY_CAST / ::
// across both Row-Eval (EvalRowExpr) and the VDBE bytecode VM (OpCast).
func EvalCastData(v storage.Value, d *CastData) (storage.Value, error) {
	if d == nil {
		return storage.Value{}, fmt.Errorf("invalid cast metadata")
	}
	if d.IsRegNamespace {
		return EvalRegNamespaceCast(v), nil
	}
	if d.IsRegType {
		return EvalRegTypeCast(v), nil
	}
	return EvalCast(v, d.TargetType, d.Precision, d.Scale, d.Style, d.Try, d.IsFixed)
}

// EvalCast performs type conversion matching SQL Server CAST and CONVERT semantics.
func EvalCast(v storage.Value, targetType storage.DataType, prec, scale, style int, try bool, isFixed ...bool) (storage.Value, error) {
	if v.IsNull {
		nv := storage.NullValue(targetType)
		nv.Precision = prec
		return nv, nil
	}

	fail := func(err error) (storage.Value, error) {
		if try {
			return storage.NullValue(targetType), nil
		}
		return storage.Value{}, err
	}

	switch targetType {
	case storage.TypeInt:
		var i int64
		switch v.Type {
		case storage.TypeInt:
			i = v.IVal
		case storage.TypeFloat:
			if math.IsNaN(v.FVal) || math.IsInf(v.FVal, 0) || v.FVal < -9223372036854775808.0 || v.FVal >= 9223372036854775808.0 {
				return fail(storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error converting float to data type bigint"))
			}
			i = int64(v.FVal)
		case storage.TypeBool:
			if v.BVal {
				i = 1
			} else {
				i = 0
			}
		case storage.TypeVarChar:
			s := strings.TrimSpace(v.SVal)
			parsed, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return fail(fmt.Errorf("conversion failed when converting %q to data type int", v.SVal))
			}
			i = parsed
		case storage.TypeDateTime, storage.TypeDate, storage.TypeTime:
			i = v.TVal.Unix()
		case storage.TypeDecimal:
			if !v.DVal.IsInt64() {
				return fail(storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error converting numeric to data type bigint"))
			}
			i = v.DVal.Int64()
		default:
			return fail(fmt.Errorf("unsupported conversion from %v to int", v.Type))
		}

		switch prec {
		case 1:
			if i < 0 || i > 255 {
				return fail(storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error converting %d to data type tinyint", i))
			}
		case 2:
			if i < math.MinInt16 || i > math.MaxInt16 {
				return fail(storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error converting %d to data type smallint", i))
			}
		case 4:
			if i < math.MinInt32 || i > math.MaxInt32 {
				return fail(storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error converting %d to data type int", i))
			}
		}
		return storage.Value{Type: storage.TypeInt, IVal: i, Precision: prec}, nil

	case storage.TypeFloat, storage.TypeReal:
		switch v.Type {
		case storage.TypeFloat, storage.TypeReal:
			if targetType == storage.TypeReal {
				return storage.RealValue(float32(v.FVal)), nil
			}
			return storage.FloatValue(v.FVal), nil
		case storage.TypeInt:
			if targetType == storage.TypeReal {
				return storage.RealValue(float32(v.IVal)), nil
			}
			return storage.FloatValue(float64(v.IVal)), nil
		case storage.TypeBool:
			var f float64
			if v.BVal {
				f = 1.0
			}
			if targetType == storage.TypeReal {
				return storage.RealValue(float32(f)), nil
			}
			return storage.FloatValue(f), nil
		case storage.TypeVarChar:
			s := strings.TrimSpace(v.SVal)
			f, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return fail(fmt.Errorf("conversion failed when converting %q to data type float/real", v.SVal))
			}
			if targetType == storage.TypeReal {
				return storage.RealValue(float32(f)), nil
			}
			return storage.FloatValue(f), nil
		case storage.TypeDecimal:
			f := v.DVal.Float64()
			if targetType == storage.TypeReal {
				return storage.RealValue(float32(f)), nil
			}
			return storage.FloatValue(f), nil
		default:
			return fail(fmt.Errorf("unsupported conversion from %v to float/real", v.Type))
		}

	case storage.TypeVarChar:
		var str string
		switch v.Type {
		case storage.TypeDateTime, storage.TypeDate:
			if v.Type == storage.TypeDate && (style <= 0 || style == 100) {
				str = v.TVal.Format("2006-01-02")
			} else if style == -1 {
				str = v.TVal.Format("2006-01-02 15:04:05.999999-07:00")
			} else {
				formatted, err := formatDateTimeByStyleChecked(v.TVal, style)
				if err != nil {
					return fail(err)
				}
				str = formatted
			}
		case storage.TypeTime:
			if v.SVal != "" {
				str = v.SVal
			} else {
				str = v.TVal.Format("15:04:05")
			}
		case storage.TypeBinary:
			if style == 1 {
				str = "0x" + strings.ToUpper(hex.EncodeToString(v.Bytes()))
			} else if style == 2 {
				str = strings.ToUpper(hex.EncodeToString(v.Bytes()))
			} else {
				str = string(v.Bytes())
			}
		case storage.TypeDecimal:
			if v.DVal.Scale() == 4 {
				str = formatMoneyToString(v.DVal, style)
			} else {
				str = v.String()
			}
		default:
			if style > 0 {
				if t, err := parseDateTimeByStyle(v.String(), 120); err == nil {
					formatted, err := formatDateTimeByStyleChecked(t, style)
					if err != nil {
						return fail(err)
					}
					str = formatted
				} else if dt, err := storage.DateTimeValueFromAny(v); err == nil && !dt.IsNull {
					formatted, err := formatDateTimeByStyleChecked(dt.TVal, style)
					if err != nil {
						return fail(err)
					}
					str = formatted
				} else {
					str = v.String()
				}
			} else {
				str = v.String()
			}
		}
		if prec > 0 {
			runes := []rune(str)
			if len(runes) > prec {
				str = string(runes[:prec])
			} else if len(isFixed) > 0 && isFixed[0] && len(runes) < prec {
				if prec > storage.MaxRowSize {
					return storage.NullValue(storage.TypeVarChar), fmt.Errorf("CAST CHAR(%d) exceeds maximum row size %d", prec, storage.MaxRowSize)
				}
				str = str + strings.Repeat(" ", prec-len(runes))
			}
		}
		return storage.StringValue(str), nil

	case storage.TypeBool:
		switch v.Type {
		case storage.TypeBool:
			return v, nil
		case storage.TypeInt:
			return storage.BoolValue(v.IVal != 0), nil
		case storage.TypeFloat:
			return storage.BoolValue(v.FVal != 0.0), nil
		case storage.TypeDecimal:
			return storage.BoolValue(!v.Decimal().IsZero()), nil
		case storage.TypeVarChar:
			s := strings.Trim(strings.TrimSpace(strings.ToUpper(v.SVal)), "'\"")
			if s == "1" || s == "TRUE" || s == "T" {
				return storage.BoolValue(true), nil
			} else if s == "0" || s == "FALSE" || s == "F" {
				return storage.BoolValue(false), nil
			}
			return fail(fmt.Errorf("conversion failed when converting %q to data type bit/bool", v.SVal))
		default:
			return fail(fmt.Errorf("unsupported conversion from %v to bit/bool", v.Type))
		}

	case storage.TypeDateTime:
		switch v.Type {
		case storage.TypeDateTime:
			return v, nil
		case storage.TypeDate:
			return storage.DateTimeValue(v.TVal), nil
		case storage.TypeTime:
			return storage.DateTimeValue(v.TVal), nil
		case storage.TypeVarChar:
			t, err := parseDateTimeByStyle(v.SVal, style)
			if err != nil {
				dtVal, err2 := storage.DateTimeValueFromAny(v)
				if err2 != nil {
					return fail(fmt.Errorf("conversion failed when converting date and/or time from character string: %w", err))
				}
				return dtVal, nil
			}
			return storage.DateTimeValue(t), nil
		default:
			return fail(fmt.Errorf("unsupported conversion from %v to datetime", v.Type))
		}

	case storage.TypeDate:
		switch v.Type {
		case storage.TypeDate:
			return v, nil
		case storage.TypeDateTime:
			return storage.DateValue(v.TVal), nil
		case storage.TypeVarChar:
			t, err := parseDateTimeByStyle(v.SVal, style)
			if err != nil {
				t2, err2 := storage.ParseDate(v.SVal)
				if err2 != nil {
					return fail(fmt.Errorf("conversion failed when converting %q to data type date", v.SVal))
				}
				return storage.DateValue(t2), nil
			}
			return storage.DateValue(t), nil
		default:
			return fail(fmt.Errorf("unsupported conversion from %v to date", v.Type))
		}

	case storage.TypeTime:
		switch v.Type {
		case storage.TypeTime:
			return v, nil
		case storage.TypeDateTime:
			return storage.TimeValue(v.TVal), nil
		case storage.TypeVarChar:
			t, _, err := storage.ParseTime(v.SVal)
			if err != nil {
				return fail(fmt.Errorf("conversion failed when converting %q to data type time", v.SVal))
			}
			return storage.TimeValue(t), nil
		default:
			return fail(fmt.Errorf("unsupported conversion from %v to time", v.Type))
		}

	case storage.TypeDecimal:
		decVal := storage.DecimalValue(v.String())
		if scale > 0 {
			decVal = storage.DecimalValueFromDecimal(decVal.DVal.Rescale(int32(scale)))
		}
		return decVal, nil

	case storage.TypeUUID:
		norm, err := storage.ParseUUID(v.String())
		if err != nil {
			return fail(fmt.Errorf("conversion failed when converting %q to uniqueidentifier: %w", v.String(), err))
		}
		return storage.UUIDValue(norm), nil

	case storage.TypeBinary:
		bv := storage.BinaryValueFromString(v.String())
		fixed := len(isFixed) > 0 && isFixed[0]
		if prec > 0 {
			raw := bv.Bytes()
			if len(raw) < prec && fixed {
				if prec > storage.MaxRowSize {
					return storage.NullValue(storage.TypeBinary), fmt.Errorf("CAST BINARY(%d) exceeds maximum row size %d", prec, storage.MaxRowSize)
				}
				padded := make([]byte, prec)
				copy(padded, raw)
				return storage.BinaryValue(padded), nil
			} else if len(raw) > prec {
				return storage.BinaryValue(raw[:prec]), nil
			}
		}
		return bv, nil

	default:
		return v, nil
	}
}

func formatMoneyToString(d storage.Decimal, style int) string {
	switch style {
	case 1:
		// Style 1: commas every three digits to the left of the decimal point, and two digits to the right
		rescaled := d.Rescale(2)
		s := rescaled.String()
		negative := false
		if strings.HasPrefix(s, "-") {
			negative = true
			s = s[1:]
		}
		parts := strings.Split(s, ".")
		intPart := parts[0]
		fracPart := "00"
		if len(parts) > 1 {
			fracPart = parts[1]
		}
		var b strings.Builder
		n := len(intPart)
		for i, r := range intPart {
			if i > 0 && (n-i)%3 == 0 {
				b.WriteByte(',')
			}
			b.WriteRune(r)
		}
		out := b.String() + "." + fracPart
		if negative {
			out = "-" + out
		}
		return out

	case 2, 126:
		// Style 2 and 126: no commas, four digits to the right of the decimal point
		return d.Rescale(4).String()

	default:
		// Style 0 (default): no commas, and two digits to the right of the decimal point
		return d.Rescale(2).String()
	}
}

func formatDateTimeByStyle(t time.Time, style int) string {
	str, _ := formatDateTimeByStyleChecked(t, style)
	return str
}

func formatDateTimeByStyleChecked(t time.Time, style int) (string, error) {
	switch style {
	case -1, 0, 100:
		return t.Format("Jan 02 2006 03:04PM"), nil
	case 1:
		return t.Format("01/02/06"), nil
	case 101:
		return t.Format("01/02/2006"), nil
	case 2:
		return t.Format("06.01.02"), nil
	case 102:
		return t.Format("2006.01.02"), nil
	case 3:
		return t.Format("02/01/06"), nil
	case 103:
		return t.Format("02/01/2006"), nil
	case 4:
		return t.Format("02.01.06"), nil
	case 104:
		return t.Format("02.01.2006"), nil
	case 5:
		return t.Format("02-01-06"), nil
	case 105:
		return t.Format("02-01-2006"), nil
	case 6:
		return t.Format("02 Jan 06"), nil
	case 106:
		return t.Format("02 Jan 2006"), nil
	case 7:
		return t.Format("Jan 02, 06"), nil
	case 107:
		return t.Format("Jan 02, 2006"), nil
	case 8, 108, 24:
		return t.Format("15:04:05"), nil
	case 9, 109:
		return t.Format("Jan 02 2006 03:04:05:000PM"), nil
	case 10, 110:
		return t.Format("01-02-2006"), nil
	case 11:
		return t.Format("06/01/02"), nil
	case 111:
		return t.Format("2006/01/02"), nil
	case 12:
		return t.Format("060102"), nil
	case 112:
		return t.Format("20060102"), nil
	case 13, 113:
		return t.Format("02 Jan 2006 15:04:05:000"), nil
	case 14, 114:
		return t.Format("15:04:05:000"), nil
	case 20, 120:
		return t.Format("2006-01-02 15:04:05"), nil
	case 21, 121:
		return t.Format("2006-01-02 15:04:05.000"), nil
	case 23:
		return t.Format("2006-01-02"), nil
	case 126:
		return t.Format(time.RFC3339), nil
	case 127:
		return t.Format(time.RFC3339Nano), nil
	case 130, 131:
		return t.Format("02/01/2006 15:04:05"), nil
	default:
		return "", fmt.Errorf("Msg 281, Level 16, State 1: Cannot convert date and/or time to character string using style %d.", style)
	}
}

func parseDateTimeByStyle(s string, style int) (time.Time, error) {
	s = strings.Trim(strings.TrimSpace(s), "'\"")
	var layout string
	switch style {
	case -1, 0, 100:
		if t, ok := parseDateValueTSQL(storage.StringValue(s)); ok {
			return t, nil
		}
		return time.Time{}, fmt.Errorf("Msg 241, Level 16, State 1: Conversion failed when converting date and/or time from character string.")
	case 1:
		layout = "01/02/06"
	case 101:
		layout = "01/02/2006"
	case 2:
		layout = "06.01.02"
	case 102:
		layout = "2006.01.02"
	case 3:
		layout = "02/01/06"
	case 103:
		layout = "02/01/2006"
	case 12:
		layout = "060102"
	case 112:
		layout = "20060102"
	case 23:
		layout = "2006-01-02"
	case 120, 20:
		layout = "2006-01-02 15:04:05"
	case 121, 21:
		layout = "2006-01-02 15:04:05.000"
	case 126:
		layout = time.RFC3339
	case 8, 108, 24:
		layout = "15:04:05"
	default:
		return time.Time{}, fmt.Errorf("unknown date style: %d", style)
	}
	return time.Parse(layout, s)
}

// IsLiteralNull reports whether expr statically resolves to a literal NULL.
func IsLiteralNull(expr Expr) bool {
	if expr == nil {
		return true
	}
	if u, ok := expr.(*UnaryExpr); ok && (u.Op == TokenMinus || u.Op == TokenPlus) {
		return IsLiteralNull(u.Expr)
	}
	if c, ok := expr.(*CastExpr); ok {
		return IsLiteralNull(c.Expr)
	}
	if lit, ok := expr.(*LiteralExpr); ok {
		return lit.Val.IsNull
	}
	if b, ok := expr.(*BinaryExpr); ok {
		switch b.Op {
		case TokenPlus, TokenMinus, TokenAsterisk, TokenSlash, TokenDiv, TokenPercent,
			TokenBitwiseAnd, TokenBitwiseOr, TokenBitwiseXor:
			return IsLiteralNull(b.Left) || IsLiteralNull(b.Right)
		}
	}
	return false
}

func isJSONProducingExpr(expr Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *CastExpr:
		return e.TargetType == storage.TypeJSON
	case *FunctionCallExpr:
		switch strings.ToUpper(strings.TrimSpace(e.Name)) {
		case "JSON_OBJECT", "JSON_BUILD_OBJECT", "JSONB_BUILD_OBJECT",
			"JSON_ARRAY", "JSON_BUILD_ARRAY", "JSONB_BUILD_ARRAY", "TO_JSON", "TO_JSONB", "ROW_TO_JSON",
			"JSON_AGG", "JSONB_AGG", "JSON_ARRAYAGG", "JSON_OBJECTAGG",
			"JSON_SET", "JSONB_SET", "JSON_QUERY":
			return true
		case "COALESCE", "IFNULL", "NULLIF":
			for _, a := range e.Args {
				if isJSONProducingExpr(a) {
					return true
				}
			}
		}
	}
	return false
}

var windowsToIANATimeZone = map[string]string{
	"UTC":                            "UTC",
	"COORDINATED UNIVERSAL TIME":     "UTC",
	"GMT STANDARD TIME":              "Europe/London",
	"GREENWICH STANDARD TIME":        "Atlantic/Reykjavik",
	"W. EUROPE STANDARD TIME":        "Europe/Berlin",
	"CENTRAL EUROPE STANDARD TIME":   "Europe/Budapest",
	"ROMANCE STANDARD TIME":          "Europe/Paris",
	"CENTRAL EUROPEAN STANDARD TIME": "Europe/Warsaw",
	"EASTERN STANDARD TIME":          "America/New_York",
	"CENTRAL STANDARD TIME":          "America/Chicago",
	"MOUNTAIN STANDARD TIME":         "America/Denver",
	"PACIFIC STANDARD TIME":          "America/Los_Angeles",
	"ALASKAN STANDARD TIME":          "America/Anchorage",
	"HAWAIIAN STANDARD TIME":         "Pacific/Honolulu",
	"KOREA STANDARD TIME":            "Asia/Seoul",
	"TOKYO STANDARD TIME":            "Asia/Tokyo",
	"CHINA STANDARD TIME":            "Asia/Shanghai",
	"SINGAPORE STANDARD TIME":        "Asia/Singapore",
	"INDIA STANDARD TIME":            "Asia/Kolkata",
	"AUS EASTERN STANDARD TIME":      "Australia/Sydney",
}

func resolveTimeZoneLocation(zoneStr string) *time.Location {
	zoneStr = strings.Trim(strings.TrimSpace(zoneStr), "'\"")
	if iana, ok := windowsToIANATimeZone[strings.ToUpper(zoneStr)]; ok {
		zoneStr = iana
	}
	if loc, err := time.LoadLocation(zoneStr); err == nil {
		return loc
	}
	// Support fixed numeric offsets such as +09:00 or -05:00
	if len(zoneStr) == 6 && (zoneStr[0] == '+' || zoneStr[0] == '-') && zoneStr[3] == ':' {
		if t, err := time.Parse("-07:00", zoneStr); err == nil {
			_, offset := t.Zone()
			return time.FixedZone(zoneStr, offset)
		}
	}
	return time.UTC
}

func jsonArgToString(v any) string {
	if sv, ok := v.(storage.Value); ok {
		return sv.String()
	}
	return fmt.Sprintf("%v", v)
}

// EvalJSONBinaryOp evaluates PostgreSQL JSON/JSONB binary operators (->, ->>, #>, #>>, @>, <@, ?, ?|, ?&)
// with uniform NULL propagation across both proc and execution evaluators.
func EvalJSONBinaryOp(op TokenType, left, right any) (any, bool) {
	switch op {
	case TokenJSONExtract, TokenJSONExtractText:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		docStr := jsonArgToString(left)
		extractFn := storage.ExtractJSON
		if op == TokenJSONExtractText {
			extractFn = storage.ExtractJSONText
		}
		var res string
		var ok bool
		switch r := right.(type) {
		case int:
			res, ok = extractFn(docStr, r)
		case int64:
			res, ok = extractFn(docStr, int(r))
		case float64:
			res, ok = extractFn(docStr, int(r))
		default:
			res, ok = extractFn(docStr, jsonArgToString(right))
		}
		if !ok {
			return nil, true
		}
		return res, true

	case TokenJSONPath, TokenJSONPathText:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		res, ok := storage.ExtractJSONPath(jsonArgToString(left), jsonArgToString(right), op == TokenJSONPathText)
		if !ok {
			return nil, true
		}
		return res, true

	case TokenJSONContains:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		return storage.JSONContains(jsonArgToString(left), jsonArgToString(right)), true

	case TokenJSONContained:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		return storage.JSONContains(jsonArgToString(right), jsonArgToString(left)), true

	case TokenJSONKeyExists:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		return storage.JSONKeyExists(jsonArgToString(left), jsonArgToString(right)), true

	case TokenJSONKeyExistsAny:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		return storage.JSONKeyExistsAny(jsonArgToString(left), storage.ParseStringArray(jsonArgToString(right))), true

	case TokenJSONKeyExistsAll:
		if isNullVal(left) || isNullVal(right) {
			return nil, true
		}
		return storage.JSONKeyExistsAll(jsonArgToString(left), storage.ParseStringArray(jsonArgToString(right))), true
	}
	return nil, false
}

// EvalPOSIXRegexOp evaluates PostgreSQL POSIX regular expression binary operators
// (~, ~*, !~, !~*) with uniform NULL propagation across proc and execution evaluators.
func EvalPOSIXRegexOp(op TokenType, left, right any) (any, bool) {
	var caseInsensitive, negate bool
	switch op {
	case TokenBitwiseNot, TokenRegexMatch:
	case TokenRegexMatchCI:
		caseInsensitive = true
	case TokenNotRegexMatch:
		negate = true
	case TokenNotRegexMatchCI:
		caseInsensitive = true
		negate = true
	default:
		return nil, false
	}
	if IsNullVal(left) || IsNullVal(right) {
		return nil, true
	}
	matched, err := sqlutil.MatchPOSIXRegex(fmt.Sprintf("%v", right), fmt.Sprintf("%v", left), caseInsensitive)
	if err != nil {
		return err, true
	}
	if negate {
		return !matched, true
	}
	return matched, true
}

func evalAtTimeZone(val any, zoneStr string) (any, error) {
	loc := resolveTimeZoneLocation(zoneStr)
	switch t := val.(type) {
	case time.Time:
		return t.In(loc), nil
	case storage.Value:
		if t.Type == storage.TypeDateTime {
			dt := time.Unix(t.IVal, 0).UTC()
			return dt.In(loc), nil
		}
		if s := t.String(); s != "" {
			if parsed, pErr := time.Parse("2006-01-02 15:04:05.999999999", s); pErr == nil {
				return parsed.In(loc), nil
			}
			if parsed, pErr := time.Parse(time.RFC3339, s); pErr == nil {
				return parsed.In(loc), nil
			}
			if parsed, pErr := time.Parse("2006-01-02 15:04:05", s); pErr == nil {
				return parsed.In(loc), nil
			}
		}
		return t, nil
	case string:
		if parsed, pErr := time.Parse("2006-01-02 15:04:05.999999999", t); pErr == nil {
			return parsed.In(loc), nil
		}
		if parsed, pErr := time.Parse(time.RFC3339, t); pErr == nil {
			return parsed.In(loc), nil
		}
		if parsed, pErr := time.Parse("2006-01-02 15:04:05", t); pErr == nil {
			return parsed.In(loc), nil
		}
		return t, nil
	default:
		return val, nil
	}
}

