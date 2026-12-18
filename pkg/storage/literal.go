package storage

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	uuidv7Mu sync.Mutex
	lastV7Ms int64
	v7Seq    uint16
)

func generateUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("storage/literal: crypto/rand.Read failed: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant 10
	return strings.ToUpper(fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
}

func generateUUIDv7() string {
	var b [16]byte
	nowMs := time.Now().UnixMilli()

	uuidv7Mu.Lock()
	if nowMs > lastV7Ms {
		lastV7Ms = nowMs
		v7Seq = 0
	} else {
		v7Seq++
	}
	seq := v7Seq
	uuidv7Mu.Unlock()

	b[0] = byte(nowMs >> 40)
	b[1] = byte(nowMs >> 32)
	b[2] = byte(nowMs >> 24)
	b[3] = byte(nowMs >> 16)
	b[4] = byte(nowMs >> 8)
	b[5] = byte(nowMs)

	b[6] = 0x70 | byte((seq>>8)&0x0F)
	b[7] = byte(seq & 0xFF)

	var randBytes [8]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		panic(fmt.Sprintf("storage/literal: crypto/rand.Read failed: %v", err))
	}
	b[8] = (randBytes[0] & 0x3F) | 0x80
	copy(b[9:], randBytes[1:])

	return strings.ToUpper(fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
}

func stripOuterParens(s string) string {
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		depth := 0
		allWrapped := true
		for i := 0; i < len(s)-1; i++ {
			if s[i] == '(' {
				depth++
			} else if s[i] == ')' {
				depth--
				if depth == 0 {
					allWrapped = false
					break
				}
			}
		}
		if allWrapped && depth == 1 {
			s = strings.TrimSpace(s[1 : len(s)-1])
		} else {
			break
		}
	}
	return s
}

func isCurrentTimestampExpr(upper string) bool {
	switch upper {
	case "GETDATE()", "NOW()", "CURRENT_TIMESTAMP", "LOCALTIMESTAMP", "CLOCK_TIMESTAMP()", "TRANSACTION_TIMESTAMP()":
		return true
	}
	for _, prefix := range []string{"CURRENT_TIMESTAMP(", "NOW(", "LOCALTIMESTAMP("} {
		if strings.HasPrefix(upper, prefix) && strings.HasSuffix(upper, ")") {
			return true
		}
	}
	return false
}

// IsDynamicDefault returns true if the default value expression represents a volatile,
// non-deterministic runtime function (such as NEWID or GETDATE) that must be re-evaluated
// per row rather than evaluated once at parse time.
func IsDynamicDefault(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	s = stripOuterParens(s)
	upper := strings.ToUpper(s)
	switch upper {
	case "NEWID7()", "UUIDV7()", "UUID_GENERATE_V7()", "GEN_UUID_V7()", "NEWID()", "GEN_RANDOM_UUID()",
		"GETUTCDATE()", "SYSDATETIME()":
		return true
	}
	if isCurrentTimestampExpr(upper) {
		return true
	}
	if (strings.HasPrefix(upper, "NOW()") || strings.HasPrefix(upper, "CURRENT_TIMESTAMP") || strings.HasPrefix(upper, "GETDATE()")) && strings.Contains(upper, "AT TIME ZONE") {
		return true
	}
	return false
}

// ParseLiteralDefault parses a literal SQL expression or default value string into a Value.
// It handles outer parentheses (e.g. `((0))`), function calls (e.g. `GETDATE()`, `NEWID()`),
// string literals, and type-specific data parsing.
func ParseLiteralDefault(s string, targetType DataType) Value {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "NULL") || strings.EqualFold(s, "DEFAULT") {
		return NullValue(targetType)
	}

	// Strip matched outer parentheses: e.g. `((0))` -> `0`
	s = stripOuterParens(s)

	upper := strings.ToUpper(s)
	switch upper {
	case "NEWID7()", "UUIDV7()", "UUID_GENERATE_V7()", "GEN_UUID_V7()":
		return UUIDValue(generateUUIDv7())
	case "NEWID()", "GEN_RANDOM_UUID()":
		return UUIDValue(generateUUIDv4())
	case "GETUTCDATE()", "SYSDATETIME()":
		return DateTimeValue(time.Now().UTC())
	}
	if isCurrentTimestampExpr(upper) {
		return DateTimeValue(time.Now())
	}

	if (strings.HasPrefix(upper, "NOW()") || strings.HasPrefix(upper, "CURRENT_TIMESTAMP") || strings.HasPrefix(upper, "GETDATE()")) && strings.Contains(upper, "AT TIME ZONE") {
		return DateTimeValue(time.Now().UTC())
	}

	if strings.HasPrefix(upper, "CAST(") && strings.HasSuffix(upper, ")") {
		inner := strings.TrimSpace(s[5 : len(s)-1])
		if asIdx := strings.Index(strings.ToUpper(inner), " AS "); asIdx != -1 {
			castExpr := strings.TrimSpace(inner[:asIdx])
			castType := strings.TrimSpace(strings.ToUpper(inner[asIdx+4:]))
			if strings.HasPrefix(castType, "DATETIME") || strings.HasPrefix(castType, "TIMESTAMP") {
				return ParseLiteralDefault(castExpr, TypeDateTime)
			}
			if strings.HasPrefix(castType, "DATE") {
				return ParseLiteralDefault(castExpr, TypeDate)
			}
			if strings.HasPrefix(castType, "TIME") {
				return ParseLiteralDefault(castExpr, TypeTime)
			}
			if strings.HasPrefix(castType, "INT") {
				return ParseLiteralDefault(castExpr, TypeInt)
			}
		}
	}

	isNStr := (strings.HasPrefix(s, "N'") || strings.HasPrefix(s, "n'")) && strings.HasSuffix(s, "'") && len(s) >= 3
	isEStr := (strings.HasPrefix(s, "E'") || strings.HasPrefix(s, "e'")) && strings.HasSuffix(s, "'") && len(s) >= 3
	isRegularStr := strings.HasPrefix(s, "'") && strings.HasSuffix(s, "'") && len(s) >= 2
	if isNStr || isEStr || isRegularStr {
		var strVal string
		if isNStr || isEStr {
			strVal = s[2 : len(s)-1]
		} else {
			strVal = s[1 : len(s)-1]
		}
		if isEStr {
			strVal = unescapePostgresString(strVal)
		} else {
			strVal = strings.ReplaceAll(strVal, "''", "'")
		}
		if targetType == TypeInt {
			trimmed := strings.TrimSpace(strVal)
			if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
				return IntValue(i)
			}
			if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
				return IntValue(int64(f))
			}
		}
		if targetType == TypeFloat {
			if f, err := strconv.ParseFloat(strings.TrimSpace(strVal), 64); err == nil {
				return FloatValue(f)
			}
		}
		if targetType == TypeReal {
			if f, err := strconv.ParseFloat(strings.TrimSpace(strVal), 32); err == nil {
				return RealValue(float32(f))
			}
		}
		if targetType == TypeDecimal {
			return DecimalValue(strings.TrimSpace(strVal))
		}
		if targetType == TypeJSON {
			return JSONValue(strVal)
		}
		if targetType == TypeUUID {
			return UUIDValue(strVal)
		}
		if targetType == TypeDateTime {
			if dt, err := DateTimeValueFromAny(StringValue(strVal)); err == nil {
				return dt
			}
		}
		if targetType == TypeDate {
			return DateValueFromString(strVal)
		}
		if targetType == TypeTime {
			return TimeValueFromString(strVal)
		}
		if targetType == TypeBinary {
			return BinaryValueFromString(strVal)
		}
		if targetType == TypeBool {
			return BoolValueFromAny(StringValue(strVal))
		}
		return StringValue(strVal)
	}

	switch targetType {
	case TypeJSON:
		return JSONValue(s)
	case TypeUUID:
		return UUIDValue(s)
	case TypeBinary:
		return BinaryValueFromString(s)
	case TypeDate:
		return DateValueFromString(s)
	case TypeTime:
		return TimeValueFromString(s)
	case TypeDateTime:
		if dt, err := DateTimeValueFromAny(StringValue(s)); err == nil {
			return dt
		}
		return NullValue(TypeDateTime)
	case TypeInt:
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return IntValue(i)
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return IntValue(int64(f))
		}
		if parts := strings.Split(s, "<<"); len(parts) == 2 {
			lhs, err1 := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
			rhs, err2 := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 64)
			if err1 == nil && err2 == nil && rhs < 64 {
				return IntValue(int64(uint64(lhs) << rhs))
			}
		}
		if parts := strings.Split(s, ">>"); len(parts) == 2 {
			lhs, err1 := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
			rhs, err2 := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 64)
			if err1 == nil && err2 == nil && rhs < 64 {
				return IntValue(lhs >> rhs)
			}
		}
		return NullValue(TypeInt)
	case TypeFloat:
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return FloatValue(f)
		}
		return NullValue(TypeFloat)
	case TypeReal:
		if f, err := strconv.ParseFloat(s, 32); err == nil {
			return RealValue(float32(f))
		}
		return NullValue(TypeReal)
	case TypeDecimal:
		return DecimalValue(s)
	case TypeBool:
		return BoolValueFromAny(StringValue(s))
	}
	return StringValue(s)
}

func unescapePostgresString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	for i := 0; i < n; i++ {
		ch := s[i]
		if ch == '\'' && i+1 < n && s[i+1] == '\'' {
			b.WriteByte('\'')
			i++
			continue
		}
		if ch == '\\' && i+1 < n {
			i++
			esc := s[i]
			switch esc {
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '\\':
				b.WriteByte('\\')
			case '\'':
				b.WriteByte('\'')
			case '"':
				b.WriteByte('"')
			default:
				b.WriteByte(esc)
			}
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}
