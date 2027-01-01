package proc

import (
	"fmt"
	"math"
	"math/bits"
	mathrand "math/rand/v2"

	"lionsql/pkg/storage"
)


func isMathBuiltin(name string) bool {
	switch name {
	case "ABS", "ROUND", "CEILING", "CEIL", "FLOOR", "POWER", "POW", "SQRT", "CBRT", "SQUARE", "SIGN", "PI",
		"MOD", "DIV", "TRUNC", "TRUNCATE",
		"EXP", "LOG", "LN", "LOG10", "SIN", "COS", "TAN", "COT", "ASIN", "ACOS", "ATAN", "ATN2", "ATAN2", "DEGREES", "RADIANS", "RAND", "RANDOM",
		"BIT_COUNT", "GET_BIT", "SET_BIT", "LEFT_SHIFT", "RIGHT_SHIFT":
		return true
	default:
		return false
	}
}

func evalMathBuiltinWithErr(upper string, args []storage.Value) (storage.Value, error) {
	switch upper {
	case "SQRT":
		if len(args) > 0 && !args[0].IsNull {
			if n, ok := toFloatNum(args[0]); ok && n < 0 {
				return storage.NullValue(storage.TypeFloat), fmt.Errorf("Msg 3623, Level 16, State 1: An invalid floating point operation occurred.")
			}
		}
	case "LOG", "LN":
		if len(args) > 0 && !args[0].IsNull {
			if n, ok := toFloatNum(args[0]); ok && n <= 0 {
				return storage.NullValue(storage.TypeFloat), fmt.Errorf("Msg 3623, Level 16, State 1: An invalid floating point operation occurred.")
			}
		}
		if len(args) >= 2 && !args[1].IsNull {
			if base, ok := toFloatNum(args[1]); ok && (base <= 0 || base == 1) {
				return storage.NullValue(storage.TypeFloat), fmt.Errorf("Msg 3623, Level 16, State 1: An invalid floating point operation occurred.")
			}
		}
	case "LOG10":
		if len(args) > 0 && !args[0].IsNull {
			if n, ok := toFloatNum(args[0]); ok && n <= 0 {
				return storage.NullValue(storage.TypeFloat), fmt.Errorf("Msg 3623, Level 16, State 1: An invalid floating point operation occurred.")
			}
		}
	case "MOD", "DIV":
		if len(args) >= 2 && !args[1].IsNull {
			if n, ok := toFloatNum(args[1]); ok && n == 0 {
				return storage.NullValue(storage.TypeInt), storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered (%w)", storage.ErrDivisionByZero)
			}
		}
	case "COT":
		if len(args) > 0 && !args[0].IsNull {
			if n, ok := toFloatNum(args[0]); ok && math.Tan(n) == 0 {
				return storage.NullValue(storage.TypeFloat), storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero in COT(%v) (%w)", n, storage.ErrDivisionByZero)
			}
		}
	case "ASIN", "ACOS":
		if len(args) > 0 && !args[0].IsNull {
			if n, ok := toFloatNum(args[0]); ok && (n < -1 || n > 1) {
				return storage.NullValue(storage.TypeFloat), fmt.Errorf("Msg 3623, Level 16, State 1: An invalid floating point operation occurred.")
			}
		}
	}
	return evalMathBuiltin(upper, args), nil
}

func floatToIntOrFloat(f float64) storage.Value {
	if f == math.Trunc(f) && f >= float64(math.MinInt64) && f < float64(math.MaxInt64) {
		return storage.IntValue(int64(f))
	}
	return storage.FloatValue(f)
}

func evalMathBuiltin(upper string, args []storage.Value) storage.Value {
	switch upper {
	// 3. Mathematical Functions
	// ----------------------------------------------------
	case "ABS":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if args[0].Type == storage.TypeInt {
			if args[0].IVal == math.MinInt64 {
				return storage.FloatValue(math.Abs(float64(args[0].IVal)))
			}
			if args[0].IVal < 0 {
				return storage.IntValue(-args[0].IVal)
			}
			return storage.IntValue(args[0].IVal)
		}
		if args[0].Type == storage.TypeDecimal {
			d := args[0].DVal
			if d.UnscaledValue() != nil && d.UnscaledValue().Sign() < 0 {
				return storage.DecimalValueFromDecimal(d.Neg())
			}
			return storage.DecimalValueFromDecimal(d)
		}
		if n, ok := toFloatNum(args[0]); ok {
			absVal := math.Abs(n)
			if args[0].Type != storage.TypeFloat && args[0].Type != storage.TypeReal {
				return floatToIntOrFloat(absVal)
			}
			return storage.FloatValue(absVal)
		}
		return storage.NullValue(storage.TypeFloat)

	case "DIV":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		if args[0].Type == storage.TypeInt && args[1].Type == storage.TypeInt {
			if args[1].IVal == 0 {
				return storage.NullValue(storage.TypeInt)
			}
			if args[0].IVal == math.MinInt64 && args[1].IVal == -1 {
				return storage.FloatValue(float64(args[0].IVal) / float64(args[1].IVal))
			}
			return storage.IntValue(args[0].IVal / args[1].IVal)
		}
		n1, ok1 := toFloatNum(args[0])
		n2, ok2 := toFloatNum(args[1])
		if ok1 && ok2 && n2 != 0 {
			q := math.Trunc(n1 / n2)
			if q >= float64(math.MinInt64) && q < float64(math.MaxInt64) {
				return storage.IntValue(int64(q))
			}
			return storage.FloatValue(q)
		}
		return storage.NullValue(storage.TypeInt)

	case "MOD":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		if args[0].Type == storage.TypeInt && args[1].Type == storage.TypeInt {
			if args[1].IVal == 0 {
				return storage.NullValue(storage.TypeInt)
			}
			if args[0].IVal == math.MinInt64 && args[1].IVal == -1 {
				return storage.IntValue(0)
			}
			return storage.IntValue(args[0].IVal % args[1].IVal)
		}
		n1, ok1 := toFloatNum(args[0])
		n2, ok2 := toFloatNum(args[1])
		if ok1 && ok2 {
			if n2 == 0 {
				return storage.NullValue(storage.TypeFloat)
			}
			rem := math.Mod(n1, n2)
			if rem == math.Trunc(rem) && rem >= float64(math.MinInt64) && rem < float64(math.MaxInt64) {
				return storage.IntValue(int64(rem))
			}
			return storage.FloatValue(rem)
		}
		return storage.NullValue(storage.TypeFloat)

	case "TRUNC", "TRUNCATE":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			decimals := 0
			if len(args) >= 2 && !args[1].IsNull {
				decimals = int(args[1].IVal)
				if args[1].Type == storage.TypeFloat || args[1].Type == storage.TypeReal {
					decimals = int(args[1].FVal)
				}
			}
			factor := math.Pow(10, float64(decimals))
			truncated := math.Trunc(n*factor) / factor
			if decimals == 0 {
				return floatToIntOrFloat(truncated)
			}
			return storage.FloatValue(truncated)
		}
		return storage.NullValue(storage.TypeFloat)

	case "ROUND":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			decimals := 0
			if len(args) >= 2 && !args[1].IsNull {
				decimals = int(args[1].IVal)
			}
			truncate := false
			if len(args) >= 3 && !args[2].IsNull && args[2].IVal != 0 {
				truncate = true
			}
			factor := math.Pow(10, float64(decimals))
			var resNum float64
			if truncate {
				resNum = math.Trunc(n*factor) / factor
			} else {
				resNum = math.Round(n*factor) / factor
			}
			if decimals == 0 {
				return floatToIntOrFloat(resNum)
			}
			return storage.FloatValue(resNum)
		}
		return storage.NullValue(storage.TypeFloat)

	case "CEILING", "CEIL":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return floatToIntOrFloat(math.Ceil(n))
		}
		return storage.NullValue(storage.TypeInt)

	case "FLOOR":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return floatToIntOrFloat(math.Floor(n))
		}
		return storage.NullValue(storage.TypeInt)

	case "POWER", "POW":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		b, ok1 := toFloatNum(args[0])
		e, ok2 := toFloatNum(args[1])
		if !ok1 || !ok2 {
			return storage.NullValue(storage.TypeFloat)
		}
		res := math.Pow(b, e)
		if res == math.Trunc(res) && math.Abs(res) < float64(math.MaxInt64) {
			return storage.IntValue(int64(res))
		}
		return storage.FloatValue(res)

	case "SQRT":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			if n < 0 {
				return storage.NullValue(storage.TypeFloat)
			}
			return storage.FloatValue(math.Sqrt(n))
		}
		return storage.NullValue(storage.TypeFloat)

	case "CBRT":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			res := math.Cbrt(n)
			if res == math.Trunc(res) && math.Abs(res) < float64(math.MaxInt64) {
				return storage.IntValue(int64(res))
			}
			return storage.FloatValue(res)
		}
		return storage.NullValue(storage.TypeFloat)

	case "SQUARE":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if args[0].Type == storage.TypeInt {
			v := args[0].IVal
			const maxSqrtInt64 = 3037000499
			if v > maxSqrtInt64 || v < -maxSqrtInt64 {
				return storage.FloatValue(float64(v) * float64(v))
			}
			return storage.IntValue(v * v)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return storage.FloatValue(n * n)
		}
		return storage.NullValue(storage.TypeFloat)

	case "SIGN":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		if n, ok := toFloatNum(args[0]); ok {
			if n > 0 {
				return storage.IntValue(1)
			} else if n < 0 {
				return storage.IntValue(-1)
			}
			return storage.IntValue(0)
		}
		return storage.NullValue(storage.TypeInt)

	case "PI":
		return storage.FloatValue(math.Pi)

	case "EXP":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return storage.FloatValue(math.Exp(n))
		}
		return storage.NullValue(storage.TypeFloat)

	case "LOG", "LN":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		n, ok := toFloatNum(args[0])
		if !ok || n <= 0 {
			return storage.NullValue(storage.TypeFloat)
		}
		if len(args) >= 2 && !args[1].IsNull {
			base, okBase := toFloatNum(args[1])
			if !okBase || base <= 0 || base == 1 {
				return storage.NullValue(storage.TypeFloat)
			}
			return storage.FloatValue(math.Log(n) / math.Log(base))
		}
		return storage.FloatValue(math.Log(n))

	case "LOG10":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		n, ok := toFloatNum(args[0])
		if !ok || n <= 0 {
			return storage.NullValue(storage.TypeFloat)
		}
		return storage.FloatValue(math.Log10(n))

	case "SIN":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return storage.FloatValue(math.Sin(n))
		}
		return storage.NullValue(storage.TypeFloat)

	case "COS":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return storage.FloatValue(math.Cos(n))
		}
		return storage.NullValue(storage.TypeFloat)

	case "TAN":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return storage.FloatValue(math.Tan(n))
		}
		return storage.NullValue(storage.TypeFloat)

	case "COT":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			tanVal := math.Tan(n)
			if tanVal == 0 {
				return storage.NullValue(storage.TypeFloat)
			}
			return storage.FloatValue(1.0 / tanVal)
		}
		return storage.NullValue(storage.TypeFloat)

	case "ASIN":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			if n < -1 || n > 1 {
				return storage.NullValue(storage.TypeFloat)
			}
			return storage.FloatValue(math.Asin(n))
		}
		return storage.NullValue(storage.TypeFloat)

	case "ACOS":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			if n < -1 || n > 1 {
				return storage.NullValue(storage.TypeFloat)
			}
			return storage.FloatValue(math.Acos(n))
		}
		return storage.NullValue(storage.TypeFloat)

	case "ATAN":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return storage.FloatValue(math.Atan(n))
		}
		return storage.NullValue(storage.TypeFloat)

	case "ATN2", "ATAN2":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		y, okY := toFloatNum(args[0])
		x, okX := toFloatNum(args[1])
		if !okY || !okX {
			return storage.NullValue(storage.TypeFloat)
		}
		return storage.FloatValue(math.Atan2(y, x))

	case "DEGREES":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return storage.FloatValue(n * 180.0 / math.Pi)
		}
		return storage.NullValue(storage.TypeFloat)

	case "RADIANS":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeFloat)
		}
		if n, ok := toFloatNum(args[0]); ok {
			return storage.FloatValue(n * math.Pi / 180.0)
		}
		return storage.NullValue(storage.TypeFloat)

	case "RAND", "RANDOM":
		if len(args) > 0 && !args[0].IsNull {
			seedVal := args[0].IVal
			if args[0].Type == storage.TypeFloat || args[0].Type == storage.TypeReal {
				seedVal = int64(args[0].FVal)
			}
			r := mathrand.New(mathrand.NewPCG(uint64(seedVal), uint64(seedVal*6364136223846793005+1)))
			return storage.FloatValue(r.Float64())
		}
		return storage.FloatValue(mathrand.Float64())

	case "BIT_COUNT":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		val := uint64(args[0].IVal)
		if args[0].Type == storage.TypeFloat || args[0].Type == storage.TypeReal {
			val = uint64(int64(args[0].FVal))
		}
		return storage.IntValue(int64(bits.OnesCount64(val)))

	case "GET_BIT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		val := uint64(args[0].IVal)
		offset := args[1].IVal
		if offset < 0 || offset > 63 {
			return storage.NullValue(storage.TypeInt)
		}
		bit := (val >> offset) & 1
		return storage.IntValue(int64(bit))

	case "SET_BIT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		val := uint64(args[0].IVal)
		offset := args[1].IVal
		if offset < 0 || offset > 63 {
			return storage.NullValue(storage.TypeInt)
		}
		bitVal := int64(1)
		if len(args) >= 3 && !args[2].IsNull {
			bitVal = args[2].IVal
		}
		if bitVal == 0 {
			val &^= (1 << offset)
		} else {
			val |= (1 << offset)
		}
		return storage.IntValue(int64(val))

	case "LEFT_SHIFT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		val := args[0].IVal
		shift := args[1].IVal
		if shift < 0 || shift > 63 {
			return storage.NullValue(storage.TypeInt)
		}
		return storage.IntValue(val << shift)

	case "RIGHT_SHIFT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		val := args[0].IVal
		shift := args[1].IVal
		if shift < 0 || shift > 63 {
			return storage.NullValue(storage.TypeInt)
		}
		return storage.IntValue(val >> shift)

	// ----------------------------------------------------
	default:
		return storage.NullValue(storage.TypeUnknown)
	}
}
