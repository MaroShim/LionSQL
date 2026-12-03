package storage

import "strings"

// IsStrictBoolAny reports whether v is a native Go bool or a non-null TypeBool Value.
func IsStrictBoolAny(v any) bool {
	if _, ok := v.(bool); ok {
		return true
	}
	if sv, ok := v.(Value); ok && !sv.IsNull && sv.Type == TypeBool {
		return true
	}
	return false
}

// ParseBoolText parses canonical SQL/PostgreSQL boolean text literals ("true", "t", "1", "false", "f", "0").
func ParseBoolText(s string) (bool, bool) {
	t := strings.TrimSpace(s)
	if strings.EqualFold(t, "true") || strings.EqualFold(t, "t") || t == "1" {
		return true, true
	}
	if strings.EqualFold(t, "false") || strings.EqualFold(t, "f") || t == "0" {
		return false, true
	}
	return false, false
}

// ToBoolValue coerces a non-null storage.Value (bool, numeric, or PG/SQL text) to a bool.
func ToBoolValue(v Value) (bool, bool) {
	if v.IsNull {
		return false, false
	}
	switch v.Type {
	case TypeBool:
		return v.BVal, true
	case TypeInt:
		return v.IVal != 0, true
	case TypeFloat, TypeReal:
		return v.FVal != 0, true
	case TypeVarChar:
		return ParseBoolText(v.SVal)
	}
	return false, false
}

// ToBoolAny coerces bool, storage.Value, int, int64, or PG/SQL boolean text strings to a bool.
func ToBoolAny(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case Value:
		return ToBoolValue(x)
	case int:
		return x != 0, true
	case int64:
		return x != 0, true
	case string:
		return ParseBoolText(x)
	}
	return false, false
}
