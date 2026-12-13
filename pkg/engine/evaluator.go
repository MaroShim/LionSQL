package engine

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// EvalBinaryOp evaluates an arithmetic binary operator (+, -, *, /, %) on two storage.Values
// and casts the result to targetType, preventing integer divide-by-zero panics and
// honoring the SQL type promotion lattice (Decimal > Float > Int > Bool) ([RULE:PanicRecovery] & [RULE:DefensiveIndexing]).
func EvalBinaryOp(op byte, leftVal, rightVal storage.Value, targetType storage.DataType) (storage.Value, error) {
	if leftVal.IsNull || rightVal.IsNull {
		return storage.NullValue(targetType), nil
	}

	leftF, leftI, num1 := ToNumeric(leftVal)
	rightF, rightI, num2 := ToNumeric(rightVal)
	if !num1 || !num2 {
		return storage.NullValue(targetType), fmt.Errorf("incompatible operand types for arithmetic operator %c", op)
	}

	// 1. Division / Modulo zero guard ([RULE:PanicRecovery] & [RULE:DefensiveIndexing])
	if op == '/' || op == '%' {
		if rightF == 0 || (targetType == storage.TypeInt && rightI == 0) {
			return storage.NullValue(targetType), storage.ClassErrorf(storage.ErrDivisionByZero, "divide by zero error encountered")
		}
		if targetType == storage.TypeInt && leftI == math.MinInt64 && rightI == -1 {
			if op == '/' {
				return storage.NullValue(targetType), storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error converting expression to data type int")
			}
			return storage.IntValue(0), nil
		}
	}

	switch targetType {
	case storage.TypeInt:
		var res int64
		switch op {
		case '+':
			res = leftI + rightI
		case '-':
			res = leftI - rightI
		case '*':
			res = leftI * rightI
		case '/':
			res = leftI / rightI
		case '%':
			res = leftI % rightI
		default:
			return storage.NullValue(targetType), fmt.Errorf("unsupported operator %c for TypeInt", op)
		}
		return storage.IntValue(res), nil

	case storage.TypeReal:
		var res float64
		switch op {
		case '+':
			res = leftF + rightF
		case '-':
			res = leftF - rightF
		case '*':
			res = leftF * rightF
		case '/':
			res = leftF / rightF
		default:
			return storage.NullValue(targetType), fmt.Errorf("unsupported operator %c for TypeReal", op)
		}
		return storage.RealValue(float32(res)), nil

	case storage.TypeFloat:
		var res float64
		switch op {
		case '+':
			res = leftF + rightF
		case '-':
			res = leftF - rightF
		case '*':
			res = leftF * rightF
		case '/':
			res = leftF / rightF
		default:
			return storage.NullValue(targetType), fmt.Errorf("unsupported operator %c for TypeFloat", op)
		}
		return storage.FloatValue(res), nil

	case storage.TypeDecimal:
		da := leftVal.Decimal()
		db := rightVal.Decimal()
		switch op {
		case '+':
			return storage.DecimalValueFromDecimal(da.Add(db)), nil
		case '-':
			return storage.DecimalValueFromDecimal(da.Sub(db)), nil
		case '*':
			return storage.DecimalValueFromDecimal(da.Mul(db)), nil
		case '/':
			if db.IsZero() {
				return storage.NullValue(targetType), storage.ClassErrorf(storage.ErrDivisionByZero, "divide by zero error encountered")
			}
			targetScale := da.Scale()
			if db.Scale() > targetScale {
				targetScale = db.Scale()
			}
			if targetScale < 4 {
				targetScale = 4
			}
			divDec, err := da.Div(db, targetScale)
			if err != nil {
				return storage.NullValue(targetType), err
			}
			return storage.DecimalValueFromDecimal(divDec), nil
		default:
			return storage.NullValue(targetType), fmt.Errorf("unsupported operator %c for TypeDecimal", op)
		}

	default:
		return CoerceAndCalculate(op, leftVal, rightVal)
	}
}

// CoerceAndCalculate evaluates a binary operation by promoting operands using
// the Type Promotion Lattice (Decimal > Float > Int) from pkg/storage/coerce.go.
func CoerceAndCalculate(op byte, left, right storage.Value) (storage.Value, error) {
	cLeft, cRight, _ := storage.CoerceBinaryValues(left, right)
	promotedType := cLeft.Type
	if promotedType == storage.TypeUnknown || promotedType == 0 {
		promotedType = storage.TypeInt
	}
	return EvalBinaryOp(op, cLeft, cRight, promotedType)
}

// ToNumeric converts a storage.Value into float64 and int64 representations if numeric.
func ToNumeric(val storage.Value) (float64, int64, bool) {
	if val.IsNull {
		return 0, 0, false
	}
	switch val.Type {
	case storage.TypeInt:
		return float64(val.IVal), val.IVal, true
	case storage.TypeFloat, storage.TypeReal:
		return val.FVal, int64(val.FVal), true
	case storage.TypeDecimal:
		f, err := strconv.ParseFloat(val.String(), 64)
		if err == nil {
			return f, int64(f), true
		}
		return 0, 0, false
	case storage.TypeVarChar:
		s := strings.TrimSpace(val.SVal)
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return float64(i), i, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f, int64(f), true
		}
		return 0, 0, false
	default:
		return 0, 0, false
	}
}

// ResolveOperand resolves a token string (column identifier or numeric literal) against a record.
func ResolveOperand(token string, rec storage.Record) (storage.Value, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return storage.NullValue(storage.TypeVarChar), false
	}
	if idx := strings.Index(token, "::"); idx != -1 {
		token = strings.TrimSpace(token[:idx])
	}
	clean := cleanIdentifier(token)
	if val, ok := rec.Get(clean); ok {
		return val, true
	}
	unquoted := strings.Trim(token, "'")
	if i, err := strconv.ParseInt(unquoted, 10, 64); err == nil {
		return storage.IntValue(i), true
	}
	if f, err := strconv.ParseFloat(unquoted, 64); err == nil {
		if strings.ContainsAny(unquoted, "eE") {
			return storage.FloatValue(f), true
		}
		return storage.DecimalValue(unquoted), true
	}
	return storage.NullValue(storage.TypeVarChar), false
}

// EvalUpdateExpr evaluates an update assignment expression (e.g. "price + 20", "val / 2", "[Price]")
// against an existing record, writing the computed result into targetType.
func EvalUpdateExpr(exprStr string, rec storage.Record, targetType storage.DataType) (storage.Value, error) {
	return EvalUpdateExprWithSubquery(exprStr, rec, targetType, nil)
}

// EvalUpdateExprWithSubquery evaluates an update assignment expression with an optional SubqueryExecutor.
func EvalUpdateExprWithSubquery(exprStr string, rec storage.Record, targetType storage.DataType, execSubquery proc.SubqueryExecutor) (storage.Value, error) {
	exprStr = strings.TrimSpace(exprStr)
	if opIdx, op := sqlutil.FindTopLevelArithmeticOp(exprStr); opIdx != -1 {
		leftStr := strings.TrimSpace(exprStr[:opIdx])
		rightStr := strings.TrimSpace(exprStr[opIdx+1:])

		leftVal, ok1 := ResolveOperand(leftStr, rec)
		rightVal, ok2 := ResolveOperand(rightStr, rec)
		if ok1 && ok2 {
			return EvalBinaryOp(byte(op), leftVal, rightVal, targetType)
		}
	}

	clean := cleanIdentifier(exprStr)
	if val, ok := rec.Get(clean); ok {
		return val, nil
	}

	// Full AST expression fallback (e.g. CURRENT_TIMESTAMP, casts ::int4/::text, parenthesized arithmetic, functions, subqueries)
	p := proc.NewParser(proc.NewLexer(exprStr))
	if astExpr := p.ParseExpr(); astExpr != nil && len(p.Errors()) == 0 {
		rMap := make(map[string]any, len(rec))
		for k, v := range rec {
			rMap[k] = formatStorageValue(v)
		}
		resVal, err := proc.EvalUpdateRowExpr(astExpr, rMap, execSubquery)
		if err != nil {
			return storage.NullValue(targetType), err
		}
		if resVal == nil {
			return storage.NullValue(targetType), nil
		}
		return ConvertValue(resVal, targetType), nil
	}

	return parseLiteralValue(exprStr, targetType), nil
}

// Unexported package-level compatibility aliases
func evalUpdateExpr(exprStr string, rec storage.Record, targetType storage.DataType) (storage.Value, error) {
	return EvalUpdateExpr(exprStr, rec, targetType)
}

func resolveOperand(token string, rec storage.Record) (storage.Value, bool) {
	return ResolveOperand(token, rec)
}

func toNumeric(val storage.Value) (float64, int64, bool) {
	return ToNumeric(val)
}
