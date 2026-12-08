package storage

import (
	"strconv"
	"strings"

	"lionsql/pkg/sqlutil"
)

// MatchPartialIndexRecord reports whether rec satisfies idx.WhereClause.
// Non-partial indexes (empty WhereClause) always return true.
func MatchPartialIndexRecord(idx *IndexSchema, rec Record) bool {
	if idx == nil || strings.TrimSpace(idx.WhereClause) == "" {
		return true
	}
	val, isNull := evalPartialExpr(idx.WhereClause, func(col string) (Value, bool) {
		leaf := sqlutil.ExtractLeafColumn(col)
		if v, ok := rec.Get(leaf); ok {
			return v, true
		}
		return NullValue(TypeUnknown), false
	}, 0)
	return val && !isNull
}

// MatchPartialIndexRow reports whether row satisfies idx.WhereClause under schema.
// Non-partial indexes (empty WhereClause) always return true.
func MatchPartialIndexRow(schema *TableSchema, idx *IndexSchema, row Row) bool {
	if idx == nil || strings.TrimSpace(idx.WhereClause) == "" {
		return true
	}
	val, isNull := evalPartialExpr(idx.WhereClause, func(col string) (Value, bool) {
		if schema == nil {
			return NullValue(TypeUnknown), false
		}
		leaf := sqlutil.ExtractLeafColumn(col)
		if _, colIdx, ok := schema.FindColumn(leaf); ok && colIdx >= 0 && colIdx < len(row.Values) {
			return row.Values[colIdx], true
		}
		return NullValue(TypeUnknown), false
	}, 0)
	return val && !isNull
}

func evalPartialExpr(expr string, lookup func(string) (Value, bool), depth int) (bool, bool) {
	if depth > 64 {
		return false, true
	}
	s := sqlutil.UnwrapOuterParens(strings.TrimSpace(expr))
	if s == "" {
		return true, false
	}

	if orParts := sqlutil.SplitTopLevelKeyword(s, "OR"); len(orParts) > 1 {
		hasNull := false
		for _, part := range orParts {
			v, isNull := evalPartialExpr(part, lookup, depth+1)
			if !isNull && v {
				return true, false
			}
			if isNull {
				hasNull = true
			}
		}
		if hasNull {
			return false, true
		}
		return false, false
	}

	if andParts := sqlutil.SplitTopLevelKeyword(s, "AND"); len(andParts) > 1 {
		hasNull := false
		for _, part := range andParts {
			v, isNull := evalPartialExpr(part, lookup, depth+1)
			if !isNull && !v {
				return false, false
			}
			if isNull {
				hasNull = true
			}
		}
		if hasNull {
			return false, true
		}
		return true, false
	}

	if sqlutil.HasPrefixKeyword(s, "NOT") {
		rest := strings.TrimSpace(s[3:])
		v, isNull := evalPartialExpr(rest, lookup, depth+1)
		if isNull {
			return false, true
		}
		return !v, false
	}

	if isNullPred, ok := sqlutil.ParseIsNullPredicate(s); ok {
		val, found := resolvePartialOperand(isNullPred.RawCol, lookup)
		if !found || val.IsNull {
			return !isNullPred.IsNot, false
		}
		return isNullPred.IsNot, false
	}

	// IS [NOT] TRUE / FALSE
	if lhs, isNot, targetBool, ok := parseIsBoolPredicate(s); ok {
		val, found := resolvePartialOperand(lhs, lookup)
		if !found || val.IsNull {
			return isNot, false
		}
		b, okBool := valueAsBool(val)
		if !okBool {
			return isNot, false
		}
		if isNot {
			return b != targetBool, false
		}
		return b == targetBool, false
	}

	if inPred, ok := sqlutil.ParseInPredicate(s); ok {
		lhs, found := resolvePartialOperand(inPred.RawCol, lookup)
		if !found || lhs.IsNull {
			return false, true
		}
		hasNullItem := false
		for _, item := range inPred.Items {
			rhs, itemFound := resolvePartialOperand(item, lookup)
			if !itemFound || rhs.IsNull {
				hasNullItem = true
				continue
			}
			if comparePartialValues(lhs, rhs) == 0 {
				return !inPred.IsNot, false
			}
		}
		if hasNullItem {
			return false, true
		}
		return inPred.IsNot, false
	}

	if cmp, ok := sqlutil.ParseBinaryComparison(s); ok {
		lhs, lFound := resolvePartialOperand(cmp.RawCol, lookup)
		rhs, rFound := resolvePartialOperand(cmp.RightRaw, lookup)
		if !lFound || !rFound || lhs.IsNull || rhs.IsNull {
			return false, true
		}
		c := comparePartialValues(lhs, rhs)
		switch cmp.Op {
		case "=":
			return c == 0, false
		case "!=", "<>":
			return c != 0, false
		case "<":
			return c < 0, false
		case "<=":
			return c <= 0, false
		case ">":
			return c > 0, false
		case ">=":
			return c >= 0, false
		}
	}

	// Bare boolean literal or boolean column
	val, found := resolvePartialOperand(s, lookup)
	if !found || val.IsNull {
		return false, true
	}
	if b, ok := valueAsBool(val); ok {
		return b, false
	}
	return false, true
}

func parseIsBoolPredicate(s string) (lhs string, isNot bool, target bool, ok bool) {
	parts := sqlutil.SplitTopLevelKeyword(s, "IS")
	if len(parts) != 2 {
		return "", false, false, false
	}
	rhs := strings.TrimSpace(parts[1])
	if sqlutil.HasPrefixKeyword(rhs, "NOT") {
		isNot = true
		rhs = strings.TrimSpace(rhs[3:])
	}
	switch strings.ToUpper(rhs) {
	case "TRUE":
		return strings.TrimSpace(parts[0]), isNot, true, true
	case "FALSE":
		return strings.TrimSpace(parts[0]), isNot, false, true
	default:
		return "", false, false, false
	}
}

func resolvePartialOperand(tok string, lookup func(string) (Value, bool)) (Value, bool) {
	t := strings.TrimSpace(tok)
	if t == "" {
		return NullValue(TypeUnknown), false
	}
	if strings.EqualFold(t, "NULL") {
		return NullValue(TypeUnknown), true
	}
	if strings.EqualFold(t, "TRUE") {
		return BoolValue(true), true
	}
	if strings.EqualFold(t, "FALSE") {
		return BoolValue(false), true
	}
	if len(t) >= 2 && t[0] == '\'' && t[len(t)-1] == '\'' {
		return StringValue(sqlutil.UnquoteSQLString(t)), true
	}
	if i, err := strconv.ParseInt(t, 10, 64); err == nil {
		return IntValue(i), true
	}
	if f, err := strconv.ParseFloat(t, 64); err == nil {
		return FloatValue(f), true
	}
	return lookup(t)
}

func valueAsBool(v Value) (bool, bool) {
	if v.IsNull {
		return false, false
	}
	switch v.Type {
	case TypeBool:
		return v.BVal, true
	case TypeInt:
		return v.IVal != 0, true
	default:
		s := strings.TrimSpace(strings.ToLower(v.String()))
		switch s {
		case "true", "t", "1":
			return true, true
		case "false", "f", "0":
			return false, true
		}
	}
	return false, false
}

func comparePartialValues(a, b Value) int {
	if a.Type == TypeBool || b.Type == TypeBool {
		ab, aOk := valueAsBool(a)
		bb, bOk := valueAsBool(b)
		if aOk && bOk {
			if ab == bb {
				return 0
			}
			if !ab && bb {
				return -1
			}
			return 1
		}
	}
	return a.Compare(b)
}
