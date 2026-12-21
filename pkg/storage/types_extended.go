package storage

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ParseUUID normalizes a UUID string into canonical 8-4-4-4-12 lowercase format.
// Matches T-SQL UNIQUEIDENTIFIER conversion rules: braced forms require a
// matching closing brace at position 37, while unbraced canonical 8-4-4-4-12
// inputs truncate trailing characters beyond 36 bytes.
func ParseUUID(s string) (string, error) {
	trimmed := strings.Trim(strings.TrimSpace(s), "'\"")
	if strings.HasPrefix(trimmed, "{") {
		if len(trimmed) < 38 || trimmed[37] != '}' {
			return "", fmt.Errorf("invalid braced UUID %q", s)
		}
		trimmed = trimmed[1:37]
	} else if len(trimmed) > 36 && trimmed[8] == '-' && trimmed[13] == '-' && trimmed[18] == '-' && trimmed[23] == '-' {
		trimmed = trimmed[:36]
	}

	var cleaned string
	if len(trimmed) == 36 {
		if trimmed[8] != '-' || trimmed[13] != '-' || trimmed[18] != '-' || trimmed[23] != '-' {
			return "", fmt.Errorf("invalid UUID hyphen layout: %q", s)
		}
		cleaned = trimmed[0:8] + trimmed[9:13] + trimmed[14:18] + trimmed[19:23] + trimmed[24:36]
	} else if len(trimmed) == 32 {
		cleaned = trimmed
	} else {
		return "", fmt.Errorf("invalid UUID length %d: %q", len(trimmed), s)
	}

	if _, err := hex.DecodeString(cleaned); err != nil {
		return "", fmt.Errorf("invalid hex in UUID %q: %w", s, err)
	}
	cleaned = strings.ToLower(cleaned)
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		cleaned[0:8], cleaned[8:12], cleaned[12:16], cleaned[16:20], cleaned[20:32]), nil
}

// UUIDValue creates a storage.Value of TypeUUID with canonical normalization.
func UUIDValue(s string) Value {
	norm, err := ParseUUID(s)
	if err != nil {
		norm = strings.ToLower(strings.TrimSpace(s))
	}
	return Value{
		Type: TypeUUID,
		SVal: norm,
	}
}

// ParseBinaryBytes decodes binary representation from hex strings (0x..., \x...) or raw bytes.
func ParseBinaryBytes(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "'\"")
	isHexPrefixed := false
	var hexStr string
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		isHexPrefixed = true
		hexStr = s[2:]
	} else if strings.HasPrefix(s, "\\\\x") || strings.HasPrefix(s, "\\\\X") {
		isHexPrefixed = true
		hexStr = s[3:]
	} else if strings.HasPrefix(s, "\\x") || strings.HasPrefix(s, "\\X") {
		isHexPrefixed = true
		hexStr = s[2:]
	}

	if isHexPrefixed {
		if len(hexStr)%2 != 0 {
			hexStr = "0" + hexStr
		}
		b, err := hex.DecodeString(hexStr)
		if err != nil {
			return nil, fmt.Errorf("invalid hex literal: %w", err)
		}
		return b, nil
	}

	// Try direct hex decoding if even length
	if len(s) > 0 && len(s)%2 == 0 {
		if b, err := hex.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return []byte(s), nil
}

// BinaryValue creates a storage.Value of TypeBinary from raw bytes.
// Enforces Invariant 13 Layer 2 MaxRowSize limit to prevent OOM memory exhaustion.
func BinaryValue(b []byte) Value {
	if len(b) > MaxRowSize {
		return NullValue(TypeBinary)
	}
	return Value{
		Type:   TypeBinary,
		BinVal: string(b),
		SVal:   "0x" + hex.EncodeToString(b),
	}
}

// BinaryValueFromString parses a hex or string representation into a TypeBinary value.
func BinaryValueFromString(s string) Value {
	b, err := ParseBinaryBytes(s)
	if err != nil {
		return NullValue(TypeBinary)
	}
	if len(b) > MaxRowSize {
		return NullValue(TypeBinary)
	}
	return BinaryValue(b)
}

// ParseDate parses various common date string formats into midnight UTC time.Time.
func ParseDate(s string) (time.Time, error) {
	s = strings.Trim(strings.TrimSpace(s), "'\"")
	layouts := []string{
		"2006-01-02",
		"2006/01/02",
		"2006.01.02",
		"20060102",
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05.999999999 -0700 MST",
	}
	var lastErr error
	for _, l := range layouts {
		t, err := time.Parse(l, s)
		if err == nil {
			return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), nil
		}
		if isTimeParseOutOfRange(err) {
			return time.Time{}, ClassErrorf(ErrDateTimeOutOfRange, "%w", err)
		}
		lastErr = err
	}
	return time.Time{}, lastErr
}

// isTimeParseOutOfRange inspects a typed *time.ParseError to detect out-of-range calendar fields
// (e.g., month 13, day 32) without matching err.Error() strings.
func isTimeParseOutOfRange(err error) bool {
	var pe *time.ParseError
	return errors.As(err, &pe) && strings.Contains(pe.Message, "out of range")
}

// DateValue creates a storage.Value of TypeDate truncated to midnight UTC.
func DateValue(t time.Time) Value {
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return Value{
		Type: TypeDate,
		TVal: d,
		SVal: d.Format("2006-01-02"),
		IVal: d.Unix(),
	}
}

// DateValueFromString creates a storage.Value of TypeDate from string.
func DateValueFromString(s string) Value {
	t, err := ParseDate(s)
	if err != nil {
		return NullValue(TypeDate)
	}
	return DateValue(t)
}

// DateValueFromAny converts an existing storage.Value to TypeDate.
func DateValueFromAny(v Value) Value {
	if v.IsNull {
		return NullValue(TypeDate)
	}
	if v.Type == TypeDate {
		return v
	}
	if v.Type == TypeDateTime {
		return DateValue(v.TVal)
	}
	return DateValueFromString(v.String())
}

// DateValueFromAnyStrict converts an existing storage.Value to TypeDate, returning an error if parsing fails.
func DateValueFromAnyStrict(v Value) (Value, error) {
	if v.IsNull {
		return NullValue(TypeDate), nil
	}
	if v.Type == TypeDate {
		return v, nil
	}
	if v.Type == TypeDateTime {
		return DateValue(v.TVal), nil
	}
	s := v.String()
	t, err := ParseDate(s)
	if err != nil {
		if errors.Is(err, ErrDateTimeOutOfRange) {
			return NullValue(TypeDate), ClassErrorf(ErrDateTimeOutOfRange, "date/time field value out of range: %q", s)
		}
		return NullValue(TypeDate), ClassErrorf(ErrInvalidDataType, "invalid input syntax for type date: %q", s)
	}
	return DateValue(t), nil
}

// ParseTime parses a time-of-day string into nanoseconds from midnight and time.Time.
func ParseTime(s string) (time.Time, int64, error) {
	s = strings.Trim(strings.TrimSpace(s), "'\"")
	layouts := []string{
		"15:04:05.999999999",
		"15:04:05.999999",
		"15:04:05.999",
		"15:04:05",
		"15:04",
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05.999999999 -0700 MST",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			ns := int64(t.Hour())*3600*1e9 + int64(t.Minute())*60*1e9 + int64(t.Second())*1e9 + int64(t.Nanosecond())
			base := time.Date(1970, 1, 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
			return base, ns, nil
		}
	}
	return time.Time{}, 0, fmt.Errorf("cannot parse time: %q", s)
}

// TimeValue creates a storage.Value of TypeTime.
func TimeValue(t time.Time) Value {
	base := time.Date(1970, 1, 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
	ns := int64(t.Hour())*3600*1e9 + int64(t.Minute())*60*1e9 + int64(t.Second())*1e9 + int64(t.Nanosecond())
	sVal := base.Format("15:04:05")
	if base.Nanosecond() > 0 {
		sVal = base.Format("15:04:05.999999999")
	}
	return Value{
		Type: TypeTime,
		TVal: base,
		IVal: ns,
		SVal: sVal,
	}
}

// TimeValueFromString creates a storage.Value of TypeTime from string.
func TimeValueFromString(s string) Value {
	clean := strings.Trim(strings.TrimSpace(s), "'\"")
	t, _, err := ParseTime(clean)
	if err != nil {
		t = time.Time{}
	}
	v := TimeValue(t)
	if clean != "" {
		v.SVal = clean
	}
	return v
}

// TimeValueFromAny converts an existing storage.Value to TypeTime.
func TimeValueFromAny(v Value) Value {
	if v.IsNull {
		return NullValue(TypeTime)
	}
	if v.Type == TypeTime {
		return v
	}
	if v.Type == TypeDateTime {
		return TimeValue(v.TVal)
	}
	return TimeValueFromString(v.String())
}

// ParseDateTime parses various date/time formats into time.Time.
func ParseDateTime(s string) (time.Time, error) {
	val, err := DateTimeValueFromAny(Value{Type: TypeVarChar, SVal: s})
	if err != nil {
		return time.Time{}, err
	}
	return val.TVal, nil
}

// DateTimeValueFromAny converts an existing storage.Value to TypeDateTime.
func DateTimeValueFromAny(v Value) (Value, error) {
	if v.IsNull {
		return NullValue(TypeDateTime), nil
	}
	if v.Type == TypeDateTime && !v.TVal.IsZero() {
		return v, nil
	}
	str := strings.Trim(strings.TrimSpace(v.String()), "'\"")
	if idx := strings.Index(str, " m="); idx != -1 {
		str = strings.TrimSpace(str[:idx])
	}
	// Normalize single-digit timezone hour e.g. " +8:00" -> " +08:00"
	if len(str) >= 5 {
		tail := str[len(str)-5:]
		if (tail[0] == '+' || tail[0] == '-') && tail[1] >= '0' && tail[1] <= '9' && tail[2] == ':' && tail[3] >= '0' && tail[3] <= '9' && tail[4] >= '0' && tail[4] <= '9' {
			prefix := str[:len(str)-5]
			str = prefix + string(tail[0]) + "0" + tail[1:]
		}
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999Z",
		"2006-01-02 15:04:05.999999999 -0700 MST",
		"2006-01-02 15:04:05.999999999 -0700",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999 -07:00",
		"2006-01-02 15:04:05.999999999-07",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05.999999 -0700 MST",
		"2006-01-02 15:04:05.999999 -0700",
		"2006-01-02 15:04:05.999999-07:00",
		"2006-01-02 15:04:05.999999 -07:00",
		"2006-01-02 15:04:05.999999-07",
		"2006-01-02 15:04:05.999999",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05Z",
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05 -07:00",
		"2006-01-02 15:04:05-07",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04:05.000000",
		"2006-01-02 15:04:05.000",
		"2006-01-02T15:04:05",
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02",
		"2006/01/02",
	}
	for _, l := range layouts {
		t, err := time.Parse(l, str)
		if err == nil {
			return DateTimeValue(t), nil
		}
		if isTimeParseOutOfRange(err) {
			return NullValue(TypeDateTime), ClassErrorf(ErrDateTimeOutOfRange, "%w", err)
		}
	}
	return NullValue(TypeDateTime), ClassErrorf(ErrInvalidDataType, "cannot parse %q as DATETIME", str)
}

// CompareExtendedValues compares non-standard types (UUID, Binary, Date, Time).
func CompareExtendedValues(v, other Value) int {
	switch v.Type {
	case TypeUUID:
		return strings.Compare(strings.ToLower(v.SVal), strings.ToLower(other.SVal))
	case TypeBinary:
		return strings.Compare(v.BinVal, other.BinVal)
	case TypeDate:
		if v.TVal.Before(other.TVal) {
			return -1
		} else if v.TVal.After(other.TVal) {
			return 1
		}
		return 0
	case TypeTime:
		if v.IVal < other.IVal {
			return -1
		} else if v.IVal > other.IVal {
			return 1
		}
		return 0
	default:
		return 0
	}
}
