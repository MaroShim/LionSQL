package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ValidateAndNormalizeValue validates a single field value against the target column schema
// and normalizes it (e.g. padding fixed CHAR, enforcing VARCHAR length limits,
// checking TINYINT/SMALLINT/INT overflow, checking DECIMAL precision and scale limits).
func ValidateAndNormalizeValue(col *Column, val Value, tableName string) (Value, error) {
	if val.IsNull {
		if !col.Nullable && !col.Identity && !col.IsRowVersion {
			return val, fmt.Errorf("null value in column %q of relation %q violates not-null constraint (%w)", col.Name, tableName, ErrNotNullViolation)
		}
		return val, nil
	}

	switch col.Type {
	case TypeBool:
		return BoolValueFromAny(val), nil

	case TypeVarChar:
		s := val.String()
		charLen := utf8.RuneCountInString(s)
		if col.Precision > 0 {
			if charLen > col.Precision {
				return val, fmt.Errorf("string or binary data would be truncated: table %q, column %q, max length %d, actual length %d",
					tableName, col.Name, col.Precision, charLen)
			}
			if col.IsFixed && charLen < col.Precision {
				s = s + strings.Repeat(" ", col.Precision-charLen)
				return StringValue(s), nil
			}
		} else if col.IsFixed {
			// default CHAR(1)
			if charLen > 1 {
				return val, fmt.Errorf("string or binary data would be truncated: table %q, column %q, max length 1, actual length %d",
					tableName, col.Name, charLen)
			}
			if charLen == 0 {
				return StringValue(" "), nil
			}
		}
		if s != val.SVal {
			return StringValue(s), nil
		}
		return val, nil

	case TypeInt:
		raw := strings.ToUpper(col.RawType)
		var i int64
		switch val.Type {
		case TypeInt:
			i = val.IVal
		case TypeFloat, TypeReal:
			if math.IsNaN(val.FVal) || math.IsInf(val.FVal, 0) || val.FVal < float64(math.MinInt64) || val.FVal >= 9223372036854775808.0 {
				return val, ClassErrorf(ErrArithmeticOverflow, "arithmetic overflow converting %v to data type integer (table %q, column %q)", val.FVal, tableName, col.Name)
			}
			i = int64(val.FVal)
		case TypeBool:
			if val.BVal {
				i = 1
			} else {
				i = 0
			}
		case TypeDecimal:
			dec := val.Decimal()
			intPart := new(big.Int).Quo(dec.UnscaledValue(), exp10(dec.scale))
			if !intPart.IsInt64() {
				return val, ClassErrorf(ErrArithmeticOverflow, "arithmetic overflow converting %s to data type integer (table %q, column %q)", dec.String(), tableName, col.Name)
			}
			i = intPart.Int64()
		case TypeVarChar:
			parsed, err := strconv.ParseInt(strings.TrimSpace(val.SVal), 10, 64)
			if err != nil {
				return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type integer: %q (table %q, column %q)", val.SVal, tableName, col.Name)
			}
			i = parsed
		default:
			return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type integer: %q (table %q, column %q)", val.String(), tableName, col.Name)
		}

		if raw == "TINYINT" {
			if i < 0 || i > 255 {
				return val, ClassErrorf(ErrArithmeticOverflow, "arithmetic overflow converting %d to data type tinyint: value out of range [0, 255] (table %q, column %q)",
					i, tableName, col.Name)
			}
		} else if raw == "SMALLINT" || raw == "INT2" {
			if i < -32768 || i > 32767 {
				return val, ClassErrorf(ErrArithmeticOverflow, "arithmetic overflow converting %d to data type smallint: value out of range [-32768, 32767] (table %q, column %q)",
					i, tableName, col.Name)
			}
		} else if raw == "INT" || raw == "INT4" {
			if i < -2147483648 || i > 2147483647 {
				return val, ClassErrorf(ErrArithmeticOverflow, "arithmetic overflow converting %d to data type int: value out of range [-2147483648, 2147483647] (table %q, column %q)",
					i, tableName, col.Name)
			}
		}
		if val.Type != TypeInt {
			val = IntValue(i)
		}
		if col.Precision > 0 {
			val.Precision = col.Precision
		}
		return val, nil

	case TypeFloat:
		return normalizeFloatValue(col, val, tableName, false)

	case TypeReal:
		return normalizeFloatValue(col, val, tableName, true)

	case TypeDecimal:
		var dec Decimal
		if val.Type == TypeDecimal {
			dec = val.Decimal()
		} else {
			var err error
			dec, err = ParseDecimal(val.String())
			if err != nil {
				return val, ClassErrorf(ErrInvalidDataType, "invalid decimal value %q for column %q: %v", val.String(), col.Name, err)
			}
		}
		if col.Precision > 0 {
			// Rescale to column scale
			rescaled := dec.Rescale(int32(col.Scale))

			// Check integer digit length against max allowed integer digits: (Precision - Scale)
			maxIntDigits := col.Precision - col.Scale
			if maxIntDigits < 0 {
				maxIntDigits = 0
			}

			intPart := new(big.Int).Quo(rescaled.UnscaledValue(), exp10(rescaled.scale))
			intPartAbs := new(big.Int).Abs(intPart)

			if maxIntDigits == 0 {
				if intPartAbs.Sign() != 0 {
					return val, ClassErrorf(ErrArithmeticOverflow, "arithmetic overflow converting numeric to data type numeric: precision %d, scale %d (table %q, column %q)",
						col.Precision, col.Scale, tableName, col.Name)
				}
			} else {
				intStr := intPartAbs.String()
				if len(intStr) > maxIntDigits {
					return val, ClassErrorf(ErrArithmeticOverflow, "arithmetic overflow converting numeric to data type numeric: precision %d, scale %d (table %q, column %q)",
						col.Precision, col.Scale, tableName, col.Name)
				}
			}

			return DecimalValueFromDecimal(rescaled), nil
		}
		return DecimalValueFromDecimal(dec), nil

	case TypeBinary:
		if val.Type != TypeBinary {
			if val.Type == TypeVarChar {
				b, err := ParseBinaryBytes(val.SVal)
				if err != nil {
					return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type bytea: %q (table %q, column %q)", val.SVal, tableName, col.Name)
				}
				val = BinaryValue(b)
			} else {
				return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type bytea: %q (table %q, column %q)", val.String(), tableName, col.Name)
			}
		}
		if col.Precision > 0 {
			byteLen := len(val.BinVal)
			if byteLen > col.Precision {
				return val, fmt.Errorf("string or binary data would be truncated: table %q, column %q, max length %d, actual length %d",
					tableName, col.Name, col.Precision, byteLen)
			}
			if col.IsFixed && byteLen < col.Precision {
				padded := val.BinVal + strings.Repeat("\x00", col.Precision-byteLen)
				return BinaryValue([]byte(padded)), nil
			}
		}
		return val, nil

	case TypeJSON:
		if val.Type != TypeJSON && val.Type != TypeVarChar {
			return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type json: %q (table %q, column %q)", val.String(), tableName, col.Name)
		}
		if !json.Valid([]byte(val.SVal)) {
			return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type json: %q (table %q, column %q)", val.SVal, tableName, col.Name)
		}
		return Value{Type: TypeJSON, SVal: val.SVal}, nil

	case TypeUUID:
		if val.Type != TypeUUID && val.Type != TypeVarChar {
			return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type uuid: %q (table %q, column %q)", val.String(), tableName, col.Name)
		}
		norm, err := ParseUUID(val.SVal)
		if err != nil {
			return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type uuid: %q (table %q, column %q)", val.SVal, tableName, col.Name)
		}
		return Value{Type: TypeUUID, SVal: norm}, nil

	case TypeTime:
		switch val.Type {
		case TypeTime:
			return val, nil
		case TypeDateTime:
			return TimeValue(val.TVal), nil
		case TypeVarChar:
			clean := strings.Trim(strings.TrimSpace(val.SVal), "'\"")
			t, _, err := ParseTime(clean)
			if err != nil {
				return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type time: %q (table %q, column %q)", val.SVal, tableName, col.Name)
			}
			return TimeValue(t), nil
		default:
			return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type time: %q (table %q, column %q)", val.String(), tableName, col.Name)
		}

	case TypeDate:
		dVal, err := DateValueFromAnyStrict(val)
		if err != nil {
			return val, err
		}
		return dVal, nil

	case TypeDateTime:
		dtVal, err := DateTimeValueFromAny(val)
		if err != nil {
			if errors.Is(err, ErrDateTimeOutOfRange) {
				return val, ClassErrorf(ErrDateTimeOutOfRange, "date/time field value out of range: %q", val.String())
			}
			return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type timestamp: %q", val.String())
		}
		return dtVal, nil
	}

	return val, nil
}

// ValidateAndNormalizeRecord validates all fields in a record against schema and returns normalized record.
func ValidateAndNormalizeRecord(schema *TableSchema, rec Record) (Record, error) {
	if schema == nil || rec == nil {
		return rec, nil
	}
	for _, col := range schema.Columns {
		key := col.Name
		val, exists := rec[key]
		if !exists {
			for k, v := range rec {
				if strings.EqualFold(k, col.Name) {
					key = k
					val = v
					exists = true
					break
				}
			}
		}
		if exists {
			norm, err := ValidateAndNormalizeValue(&col, val, schema.Name)
			if err != nil {
				return nil, err
			}
			rec[key] = norm
		} else {
			if !col.Nullable && !col.Identity && !col.Hidden && !col.IsRowVersion && !col.HasComputedExpr() && col.Default == "" {
				return nil, fmt.Errorf("null value in column %q of relation %q violates not-null constraint (%w)", col.Name, schema.Name, ErrNotNullViolation)
			}
		}
	}
	return rec, nil
}

// ValidateAndNormalizeRow validates all column values in an ordered row against schema and returns normalized row.
func ValidateAndNormalizeRow(schema *TableSchema, row Row) (Row, error) {
	if schema == nil || len(row.Values) == 0 {
		return row, nil
	}
	for i := 0; i < len(schema.Columns) && i < len(row.Values); i++ {
		norm, err := ValidateAndNormalizeValue(&schema.Columns[i], row.Values[i], schema.Name)
		if err != nil {
			return row, err
		}
		row.Values[i] = norm
	}
	for i := len(row.Values); i < len(schema.Columns); i++ {
		col := schema.Columns[i]
		if !col.Nullable && !col.Identity && !col.Hidden && !col.IsRowVersion && !col.HasComputedExpr() && col.Default == "" {
			return row, fmt.Errorf("null value in column %q of relation %q violates not-null constraint (%w)", col.Name, schema.Name, ErrNotNullViolation)
		}
	}
	return row, nil
}

func normalizeFloatValue(col *Column, val Value, tableName string, isReal bool) (Value, error) {
	var f float64
	switch val.Type {
	case TypeFloat, TypeReal:
		f = val.FVal
	case TypeInt:
		f = float64(val.IVal)
	case TypeBool:
		if val.BVal {
			f = 1
		}
	case TypeDecimal:
		f = val.Decimal().Float64()
	case TypeVarChar:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(val.SVal), 64)
		if err != nil {
			return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type double precision: %q (table %q, column %q)", val.SVal, tableName, col.Name)
		}
		f = parsed
	default:
		return val, ClassErrorf(ErrInvalidDataType, "invalid input syntax for type double precision: %q (table %q, column %q)", val.String(), tableName, col.Name)
	}
	if isReal {
		f32 := float32(f)
		if !math.IsInf(f, 0) && math.IsInf(float64(f32), 0) {
			return val, ClassErrorf(ErrArithmeticOverflow, "arithmetic overflow converting %v to data type real (table %q, column %q)", f, tableName, col.Name)
		}
		return RealValue(f32), nil
	}
	return FloatValue(f), nil
}
